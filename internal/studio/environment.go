package studio

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gogf/gf/v2/database/gdb"
	"golang.org/x/crypto/scrypt"
)

const (
	environmentEntry = "build-studio-environment-v1"
	environmentLimit = 64 << 20
	environmentSalt  = 16
)

type environmentTable struct {
	name, label, columns, update string
}

// Only portable configuration tables are included. Project links live in a separate table.
var environmentTables = []environmentTable{
	{"app_setting", "应用设置", "key,value", "ON CONFLICT(key) DO UPDATE SET value=excluded.value"},
	{"pipeline_tag", "流水线标签", "id,name,code", "ON CONFLICT(id) DO UPDATE SET name=excluded.name,code=excluded.code"},
	{"global_variable", "全局变量", "id,name,value,value_type", "ON CONFLICT DO UPDATE SET value=excluded.value,value_type=excluded.value_type WHERE global_variable.name=excluded.name"},
	{"custom_tool", "自定义工具", "name,definition", "ON CONFLICT(name) DO UPDATE SET definition=excluded.definition"},
	{"credential", "凭证", "id,metadata,secret", "ON CONFLICT(id) DO UPDATE SET metadata=excluded.metadata,secret=excluded.secret"},
	{"pipeline", "流水线", "id,version", "ON CONFLICT(id) DO UPDATE SET version=max(pipeline.version,excluded.version)"},
	{"pipeline_version", "流水线版本", "id,version,definition", "ON CONFLICT(id,version) DO UPDATE SET definition=excluded.definition WHERE pipeline_version.definition=excluded.definition"},
}

type environmentData map[string][][]string

func (s *Studio) ExportEnvironment(ctx context.Context, path, password string) error {
	if len([]rune(password)) < 8 || len(password) > 1024 {
		return fmt.Errorf("备份密码至少需要 8 个字符，最多 1024 字节")
	}
	data := make(environmentData)
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		for _, table := range environmentTables {
			columns := strings.Split(table.columns, ",")
			rows, err := tx.GetAll("SELECT " + table.columns + " FROM " + table.name + " ORDER BY rowid")
			if err != nil {
				return err
			}
			for _, row := range rows {
				values := make([]string, len(columns))
				for i, col := range columns {
					values[i] = row[col].String()
				}
				if table.name == "credential" {
					sealed, err := base64.StdEncoding.DecodeString(values[2])
					if err != nil {
						return fmt.Errorf("凭证密文无法读取")
					}
					plain, err := s.openSecret(values[0], sealed)
					if err != nil {
						return fmt.Errorf("无法解密凭证，请检查当前机器上的凭证")
					}
					values[2] = base64.StdEncoding.EncodeToString(plain)
					clear(plain)
				}
				data[table.name] = append(data[table.name], values)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	plain, err := json.Marshal(data)
	if err != nil {
		return err
	}
	defer clear(plain)
	if len(plain) > environmentLimit {
		return fmt.Errorf("环境配置超过 64 MiB")
	}
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	_, err = gz.Write(plain)
	if err = errors.Join(err, gz.Close()); err != nil {
		return err
	}
	defer clear(compressed.Bytes())
	salt := make([]byte, environmentSalt)
	rand.Read(salt)
	aead, err := environmentCipher(password, salt)
	if err != nil {
		return err
	}
	sealed := aead.Seal(salt, nil, compressed.Bytes(), []byte(environmentEntry))
	file, err := os.CreateTemp(filepath.Dir(path), ".environment-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	archive := zip.NewWriter(file)
	entry, err := archive.CreateHeader(&zip.FileHeader{Name: environmentEntry, Method: zip.Store})
	if err != nil {
		return err
	}
	_, err = entry.Write(sealed)
	if err = errors.Join(err, archive.Close(), file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (s *Studio) ImportEnvironment(ctx context.Context, path, password string) error {
	if len(password) == 0 || len(password) > 1024 {
		return fmt.Errorf("请输入有效的备份密码")
	}
	data, err := readEnvironment(path, password)
	if err != nil {
		return err
	}
	s.settingsMu.Lock()
	quitOnClose := s.quitOnClose
	var buildConcurrency, buildTimeoutMinutes int
	err = s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		for _, table := range environmentTables {
			count := strings.Count(table.columns, ",") + 1
			query := "INSERT INTO " + table.name + " (" + table.columns + ") VALUES (" + strings.Repeat("?,", count-1) + "?) " + table.update
			for _, row := range data[table.name] {
				if len(row) != count || row[0] == "" {
					return fmt.Errorf("备份中的%s格式无效", table.label)
				}
				if table.name == "custom_tool" {
					if _, err := findTool(row[0]); err == nil {
						continue
					}
				}
				if table.name == "credential" {
					if err := s.prepareImportedCredential(row); err != nil {
						return err
					}
				}
				args := make([]any, count)
				for i, value := range row {
					args[i] = value
				}
				result, err := tx.Exec(query, args...)
				if err != nil {
					return fmt.Errorf("导入%s失败，请检查与本机配置是否冲突", table.label)
				}
				if changed, err := result.RowsAffected(); err != nil || changed == 0 {
					return fmt.Errorf("备份中的%s与本机配置冲突", table.label)
				}
			}
		}
		setting, err := tx.GetValue("SELECT value FROM app_setting WHERE key = 'quit_on_close'")
		if err != nil {
			return err
		}
		quitOnClose = setting.Bool()
		buildConcurrency, err = buildConcurrencySetting.read(tx)
		if err != nil {
			return err
		}
		buildTimeoutMinutes, err = buildTimeoutSetting.read(tx)
		return err
	})
	if err == nil {
		s.quitOnClose = quitOnClose
		s.buildTimeoutMinutes = buildTimeoutMinutes
		s.applyBuildConcurrency(buildConcurrency)
	}
	s.settingsMu.Unlock()
	if err == nil {
		s.changed()
	}
	return err
}

func (s *Studio) prepareImportedCredential(row []string) error {
	var metadata Credential
	if err := json.Unmarshal([]byte(row[1]), &metadata); err != nil || metadata.ID != row[0] || !validID(metadata.ID) {
		return fmt.Errorf("备份中的凭证格式无效")
	}
	plain, err := base64.StdEncoding.DecodeString(row[2])
	if err != nil {
		return fmt.Errorf("备份中的凭证密文无效")
	}
	defer clear(plain)
	sealed, err := s.sealSecret(row[0], plain)
	if err != nil {
		return fmt.Errorf("无法在本机保存导入的凭证")
	}
	metadata.Revision = id()
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	row[1], row[2] = string(encoded), base64.StdEncoding.EncodeToString(sealed)
	return nil
}

func readEnvironment(path, password string) (environmentData, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("无法打开环境备份 ZIP · %w", err)
	}
	defer archive.Close()
	if len(archive.File) != 1 || archive.File[0].Name != environmentEntry ||
		archive.File[0].UncompressedSize64 > environmentLimit+1<<20 {
		return nil, fmt.Errorf("此文件不是受支持的 Build Studio 环境备份")
	}
	entry, err := archive.File[0].Open()
	if err != nil {
		return nil, err
	}
	defer entry.Close()
	sealed, err := io.ReadAll(io.LimitReader(entry, environmentLimit+1<<20))
	if err != nil || len(sealed) <= environmentSalt {
		return nil, fmt.Errorf("环境备份内容无法读取")
	}
	aead, err := environmentCipher(password, sealed[:environmentSalt])
	if err != nil {
		return nil, err
	}
	compressed, err := aead.Open(nil, nil, sealed[environmentSalt:], []byte(environmentEntry))
	if err != nil {
		return nil, fmt.Errorf("备份密码错误或文件已损坏")
	}
	defer clear(compressed)
	gz, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	plain, err := io.ReadAll(io.LimitReader(gz, environmentLimit+1))
	defer clear(plain)
	var data environmentData
	if err != nil || len(plain) > environmentLimit || json.Unmarshal(plain, &data) != nil || data == nil {
		return nil, fmt.Errorf("环境备份配置格式无效")
	}
	return data, nil
}

func environmentCipher(password string, salt []byte) (cipher.AEAD, error) {
	key, err := scrypt.Key([]byte(password), salt, 32768, 8, 1, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

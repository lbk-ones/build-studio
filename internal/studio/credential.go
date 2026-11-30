package studio

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/gogf/gf/v2/database/gdb"
	"golang.org/x/crypto/ssh"
)

type Credential struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Host     string `json:"host"`
	Username string `json:"username"`
	Auth     string `json:"auth"`
	HostKey  string `json:"hostKey"`
	Revision string `json:"revision"`
}

type CredentialRequest struct {
	Credential   Credential `json:"credential"`
	Secret       string     `json:"secret"`
	Passphrase   string     `json:"passphrase"`
	SessionToken string     `json:"sessionToken,omitempty"`
}

type credentialSecret struct {
	Secret       string
	Passphrase   string
	SessionToken string `json:"SessionToken,omitempty"`
}

func (s *Studio) Credentials() ([]Credential, error) {
	return listJSON[Credential](s.db.Model("credential").Order("json_extract(metadata, '$.name') COLLATE NOCASE"), "metadata")
}

// credential 只读取凭证元数据，供预览检查凭证类型并记录其修订号。
func (s *Studio) credential(id string) (Credential, error) {
	item, err := readJSON[Credential](s.db.Model("credential").Where("id", id), "metadata")
	if err == errRecordMissing {
		return item, fmt.Errorf("凭证不存在，请重新选择")
	}
	return item, err
}

func (s *Studio) SaveCredential(request CredentialRequest) (Credential, error) {
	item := request.Credential
	item.Name, item.Host, item.Username = strings.TrimSpace(item.Name), strings.TrimSpace(item.Host), strings.TrimSpace(item.Username)
	item.HostKey = strings.TrimSpace(item.HostKey)
	if item.Name == "" || len(item.Name) > 150 {
		return item, fmt.Errorf("请输入凭证名称")
	}
	switch item.Kind {
	case "ssh", "git", "registry", "ftp", "smtp":
		if _, _, err := splitEndpoint(item.Host); err != nil {
			return item, err
		}
		if item.Username == "" || strings.ContainsAny(item.Username, "\r\n\x00") {
			return item, fmt.Errorf("请输入有效的用户名")
		}
	case "s3":
		var err error
		item.Host, err = normalizeS3Endpoint(item.Host)
		if err != nil {
			return item, err
		}
		if item.Username == "" || strings.ContainsAny(item.Username, " /,\t\r\n\x00") {
			return item, fmt.Errorf("请输入有效的 Access Key ID")
		}
		request.SessionToken = strings.TrimSpace(request.SessionToken)
		if len(request.SessionToken) > 65536 || strings.ContainsAny(request.SessionToken, "\x00\r\n") {
			return item, fmt.Errorf("S3 会话令牌过长或格式无效")
		}
		if request.SessionToken != "" && request.Secret == "" {
			return item, fmt.Errorf("填写 S3 会话令牌时，请同时填写 Secret Access Key")
		}
	case "generic":
	default:
		return item, fmt.Errorf("不支持的凭证类型")
	}
	if item.Kind != "ssh" {
		item.Auth, item.HostKey = "password", ""
	} else if item.Auth != "key" && item.Auth != "password" {
		return item, fmt.Errorf("请选择 SSH 认证方式")
	}
	if item.HostKey != "" {
		if hash, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(item.HostKey, "SHA256:")); !strings.HasPrefix(item.HostKey, "SHA256:") || err != nil || len(hash) != 32 {
			return item, fmt.Errorf("主机指纹须使用 OpenSSH 的 SHA256 格式")
		}
	}
	if len(request.Secret) > 65536 || len(request.Passphrase) > 4096 ||
		(item.Auth != "key" && strings.ContainsAny(request.Secret, "\x00\r\n")) {
		return item, fmt.Errorf("凭证密文输入过长或格式无效")
	}
	creating := item.ID == ""
	if creating {
		item.ID = id()
	}
	item.Revision = id()
	err := s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		var sealed string
		if !creating {
			row, err := tx.Model("credential").Where("id", item.ID).One()
			if err != nil {
				return err
			}
			if row.IsEmpty() {
				return fmt.Errorf("凭证不存在")
			}
			var existing Credential
			if err := json.Unmarshal(row["metadata"].Bytes(), &existing); err != nil {
				return err
			}
			if existing.Revision != request.Credential.Revision {
				return fmt.Errorf("凭证已更新，请重新打开")
			}
			if request.Secret == "" && (existing.Kind != item.Kind || existing.Auth != item.Auth ||
				!strings.EqualFold(existing.Host, item.Host) || existing.Username != item.Username) {
				return fmt.Errorf("变更连接或认证信息时，请重新填写密文")
			}
			sealed = row["secret"].String()
		}
		if request.Secret != "" {
			if item.Auth == "key" {
				if _, err := parseSSHKey(request.Secret, request.Passphrase); err != nil {
					return err
				}
			} else {
				request.Passphrase = ""
			}
			secret := credentialSecret{
				Secret:     request.Secret,
				Passphrase: request.Passphrase,
			}
			if item.Kind == "s3" {
				secret.SessionToken = request.SessionToken
			}
			plain, err := json.Marshal(secret)
			if err != nil {
				return err
			}
			data, err := s.sealSecret(item.ID, plain)
			clear(plain)
			if err != nil {
				return err
			}
			sealed = base64.StdEncoding.EncodeToString(data)
		}
		if sealed == "" {
			return fmt.Errorf("请输入密码、令牌或私钥")
		}
		metadata, err := json.Marshal(item)
		if err != nil {
			return err
		}
		if creating {
			_, err = tx.Model("credential").Insert(gdb.Map{"id": item.ID, "metadata": string(metadata), "secret": sealed})
		} else {
			_, err = tx.Model("credential").Where("id", item.ID).Update(gdb.Map{"metadata": string(metadata), "secret": sealed})
		}
		if err != nil {
			// ORM write errors may include parameter values.
			return fmt.Errorf("写入凭证失败")
		}
		return nil
	})
	return item, err
}

func (s *Studio) DeleteCredential(id string) error {
	return s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		count, err := pipelineVersions(tx).
			Where("EXISTS (SELECT 1 FROM json_each(pv.definition, '$.stages') AS stage, json_each(stage.value, '$.steps') AS step WHERE json_extract(step.value, '$.credentialId')=? OR json_extract(step.value, '$.post.credentialId')=?)", id, id).Count()
		if err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("该凭证仍被 %d 条流水线使用，请先解除引用", count)
		}
		_, err = tx.Model("credential").Where("id", id).Delete()
		return err
	})
}

// credentialSecret 读取凭证元数据并解密秘密字段。提供修订号时先核对它是否仍与计划一致。
// 凭证更新后，使用旧修订号的步骤需要重新预览。
func (s *Studio) credentialSecret(id, revision string) (Credential, credentialSecret, error) {
	var item Credential
	var secret credentialSecret
	row, err := s.db.Model("credential").Where("id", id).One()
	if err != nil {
		return item, secret, err
	}
	if row.IsEmpty() {
		return item, secret, fmt.Errorf("凭证不存在，请重新选择")
	}
	if err := json.Unmarshal(row["metadata"].Bytes(), &item); err != nil {
		return item, secret, err
	}
	if revision != "" && item.Revision != revision {
		return item, secret, fmt.Errorf("凭证 %s 已更新，请重新预览", item.Name)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(row["secret"].String())
	if err != nil {
		return item, secret, fmt.Errorf("凭证密文无法读取")
	}
	plain, err := s.openSecret(id, ciphertext)
	if err != nil {
		return item, secret, fmt.Errorf("无法解密凭证 %s: %w", item.Name, err)
	}
	defer clear(plain)
	err = json.Unmarshal(plain, &secret)
	return item, secret, err
}

var hostnamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

func splitEndpoint(value string) (string, string, error) {
	u, err := url.Parse("https://" + value)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return "", "", fmt.Errorf("请输入主机名或主机名:端口")
	}
	host, port := u.Hostname(), u.Port()
	if net.ParseIP(host) == nil && !hostnamePattern.MatchString(host) {
		return "", "", fmt.Errorf("主机名无效")
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", "", fmt.Errorf("端口范围为 1–65535")
		}
	}
	return strings.ToLower(host), port, nil
}

func endpoint(value, defaultPort string) (string, string, error) {
	host, port, err := splitEndpoint(value)
	if err != nil {
		return "", "", err
	}
	if port == "" {
		port = defaultPort
	}
	return host, net.JoinHostPort(host, port), nil
}

func parseSSHKey(key, passphrase string) (ssh.Signer, error) {
	var signer ssh.Signer
	var err error
	if passphrase == "" {
		signer, err = ssh.ParsePrivateKey([]byte(key))
	} else {
		signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(key), []byte(passphrase))
	}
	if err != nil {
		return nil, fmt.Errorf("无法读取 SSH 私钥，请检查私钥和口令")
	}
	return signer, nil
}

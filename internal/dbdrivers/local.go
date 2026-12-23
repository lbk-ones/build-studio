package dbdrivers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Administrators can add a vendor build without delegating code selection or
// JDBC URL construction to the controller. Only files next to local.json may
// be selected. A different label or port cannot change the inherited protocol.
type localDriver struct {
	Extends      string  `json:"extends"`
	URLPrefix    *string `json:"urlPrefix"`
	Version      string  `json:"version"`
	DisplayName  string  `json:"displayName"`
	Port         *int    `json:"port"`
	Class        string  `json:"class"`
	RequiredJava int     `json:"requiredJava"`
	Jars         []struct {
		File   string `json:"file"`
		SHA256 string `json:"sha256"`
	} `json:"jars"`
}

var (
	displayPattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}\p{M} ._+·/()（）-]{0,79}$`)
	versionPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,63}$`)
	classPattern   = regexp.MustCompile(`^[a-zA-Z_$][a-zA-Z0-9_$]*(\.[a-zA-Z_$][a-zA-Z0-9_$]*)+$`)
	jarPattern     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,119}\.jar$`)
	hashPattern    = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func (m *Manager) readLocal() error {
	dir, err := os.OpenRoot(m.root)
	if err != nil {
		return errors.New("无法读取驱动目录")
	}
	defer dir.Close()
	const manifest = "local.json"
	info, err := dir.Lstat(manifest)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	const maxBytes = 256 << 10
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return errors.New("驱动 local.json 必须为 256 KiB 以内的本地文件")
	}
	f, err := dir.Open(manifest)
	if err != nil {
		return errors.New("无法读取驱动 local.json")
	}
	defer f.Close()
	var configs []localDriver
	dec := json.NewDecoder(io.LimitReader(f, maxBytes+1))
	dec.DisallowUnknownFields()
	if dec.Decode(&configs) != nil || dec.Decode(new(any)) != io.EOF || len(configs) > 64 {
		return errors.New("驱动 local.json 配置错误，请检查 JSON 字段和驱动数量")
	}
	names := make(map[string]string)
	for i, c := range configs {
		e, ok := m.entry(c.Extends)
		if c.Extends == "generic" {
			if c.Class == "" || c.Port == nil || c.URLPrefix == nil || !validGenericPrefix(*c.URLPrefix) {
				return fmt.Errorf("驱动 local.json 第 %d 项的通用 JDBC 驱动需指定 class、port 和独立网络协议前缀 jdbc:协议名://", i+1)
			}
			// This template has no JAR or ID of its own. Only the complete
			// manifest entry below can become visible to a controller.
			e = entry{Driver: Driver{Engine: "generic", Name: "通用 JDBC", URLPrefix: *c.URLPrefix, Port: *c.Port}}
			ok = true
		} else if c.URLPrefix != nil {
			return fmt.Errorf("驱动 local.json 第 %d 项继承内置协议时不可指定 urlPrefix", i+1)
		}
		if !ok || e.Kind == "custom" || NativeEngine(e.Engine) || !versionPattern.MatchString(c.Version) ||
			len(c.Jars) == 0 || len(c.Jars) > 16 {
			return fmt.Errorf("驱动 local.json 第 %d 项的继承、版本或文件列表错误", i+1)
		}
		if c.DisplayName != "" {
			if !displayPattern.MatchString(c.DisplayName) || strings.TrimSpace(c.DisplayName) != c.DisplayName {
				return fmt.Errorf("驱动 local.json 第 %d 项的显示名称无效", i+1)
			}
			e.Name = c.DisplayName
		}
		if c.Port != nil {
			if e.Port == 0 || *c.Port < 1 || *c.Port > 65535 {
				return fmt.Errorf("驱动 local.json 第 %d 项不可设置该默认端口", i+1)
			}
			e.Port = *c.Port
		}
		if c.Class != "" {
			if len(c.Class) > 240 || !classPattern.MatchString(c.Class) {
				return fmt.Errorf("驱动 local.json 第 %d 项的类名无效", i+1)
			}
			e.Class = c.Class
		}
		e.ID = e.Engine + "@" + c.Version
		if _, exists := m.entry(e.ID); exists {
			return errors.New("驱动 local.json 中的驱动 ID 重复")
		}
		e.Version = c.Version
		e.Kind = "custom"
		// A local JAR shares the parent's dialect, not its bytecode target.
		e.RequiredJava = 17
		if c.RequiredJava != 0 {
			if c.RequiredJava < 17 {
				return fmt.Errorf("驱动 local.json 第 %d 项的 requiredJava 不能低于 17", i+1)
			}
			e.RequiredJava = c.RequiredJava
		}
		e.Detail = "本地配置的驱动，沿用 " + c.Extends + " 的连接协议"
		if c.Extends == "generic" {
			e.Detail = "通用 JDBC · 标准 SQL · " + e.URLPrefix + "主机:端口/数据库"
		}
		e.Size = 0
		e.files = nil
		for _, jar := range c.Jars {
			key := strings.ToLower(jar.File)
			sha := strings.ToLower(jar.SHA256)
			if !filepath.IsLocal(jar.File) || !jarPattern.MatchString(jar.File) || !hashPattern.MatchString(sha) ||
				hashPattern.MatchString(strings.TrimSuffix(key, ".jar")) ||
				(names[key] != "" && names[key] != sha) {
				return fmt.Errorf("驱动 local.json 第 %d 项的 JAR 名称或校验值无效", i+1)
			}
			names[key] = sha
			info, err := dir.Lstat(jar.File)
			if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxJarBytes {
				return fmt.Errorf("驱动 local.json 第 %d 项缺少有效的本地 JAR", i+1)
			}
			e.Size += info.Size()
			e.files = append(e.files, artifact{Size: info.Size(), SHA256: sha, local: jar.File})
		}
		m.entries = append(m.entries, e)
	}
	return nil
}

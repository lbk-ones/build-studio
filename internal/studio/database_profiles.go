package studio

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
	"github.com/gogf/gf/v2/database/gdb"
)

const databaseProfiles = "agent_database_profile"

type DatabaseProfile struct {
	ID                 string            `json:"id"`
	AgentID            string            `json:"agentId"`
	Name               string            `json:"name"`
	Engine             string            `json:"engine"`
	DriverID           string            `json:"driverId"`
	Host               string            `json:"host"`
	Database           string            `json:"database"`
	User               string            `json:"user"`
	Color              string            `json:"color"`
	Group              string            `json:"group"`
	Port               int               `json:"port"`
	SSL                bool              `json:"ssl"`
	TrustedCertificate string            `json:"trustedCertificate,omitempty"`
	ReadOnly           bool              `json:"readOnly"`
	HasPassword        bool              `json:"hasPassword"`
	Options            map[string]string `json:"options,omitempty"`
	Pool               p.DBPoolSettings  `json:"pool,omitzero"`
}

type DatabaseSettings struct {
	Profile          DatabaseProfile `json:"profile"`
	Password         string          `json:"password"`
	SentinelPassword string          `json:"sentinelPassword,omitempty"`
	ClearPassword    bool            `json:"clearPassword"`
}

func databaseBinding(node AgentNode) string {
	cert := ""
	if node.TLSCertificate != nil {
		cert = node.TLSCertificate.PEM
	}
	return secretHash(node.ID + "\x00" + node.Address + "\x00" + cert)
}

func (p DatabaseProfile) passwordKey(binding string) string {
	// Keep mutable labels, group, color and read-only preferences out of the identity.
	identity := []any{p.AgentID, p.Engine, p.DriverID, p.Host, p.Port, p.Database, p.User, p.SSL, p.TrustedCertificate, binding}
	// Keep the original binding for profiles saved before JDBC options existed.
	if len(p.Options) > 0 {
		identity = append(identity, p.Options)
	}
	data, _ := json.Marshal(identity)
	return "database:" + p.ID + ":" + secretHash(string(data))
}

func (v *DatabaseProfile) normalize() error {
	v.Name = strings.TrimSpace(v.Name)
	v.Host = strings.TrimSpace(v.Host)
	v.Database = strings.TrimSpace(v.Database)
	v.Group = strings.TrimSpace(v.Group)
	v.User = strings.TrimSpace(v.User)
	if v.AgentID != agentruntime.LocalDatabaseID && !p.ValidID(v.AgentID) || v.ID != "" && !p.ValidID(v.ID) {
		return errors.New("请选择有效的数据库连接和连接方式")
	}
	if v.Name == "" || len(v.Name) > 200 || len(v.Group) > 200 || len(v.Color) > 32 {
		return errors.New("请填写连接名称，连接名或分组不能超过 200 字节")
	}
	if v.Engine == "" || !p.ValidLabel(v.Engine) || v.DriverID == "" || len(v.DriverID) > 200 || len(v.User) > 512 || len(v.Database) > 1024 ||
		strings.ContainsAny(v.DriverID+v.User+v.Database, "\x00\r\n") {
		return errors.New("数据库类型、驱动、数据库名或用户名无效")
	}
	engine := dbdrivers.ProfileEngine(v.Engine, v.DriverID)
	if engine == "" {
		return errors.New("请选择有效的 JDBC 驱动")
	}
	if dbdrivers.FileEngine(engine) {
		v.Host, v.Port, v.SSL = "", 0, false
		if v.Database == "" {
			return errors.New("请输入数据库文件名或 :memory:")
		}
	} else if v.Host == "" || len(v.Host) > 255 || strings.ContainsAny(v.Host, "\r\n\x00/?#@;\\ ") || v.Port < 1 || v.Port > 65535 {
		return errors.New("请填写可访问的数据库主机和 1 至 65535 的端口")
	}
	if engine == "redis" {
		if _, err := dbdrivers.ParseRedisOptions(v.Database, v.Options); err != nil {
			return err
		}
	} else if err := dbdrivers.ValidateOptions(dbdrivers.Driver{Engine: engine}, v.Options); err != nil {
		return err
	}
	if err := v.Pool.Validate(); err != nil {
		return err
	}
	var err error
	v.TrustedCertificate, err = agentwire.DatabaseCertificate(v.TrustedCertificate, v.SSL, v.Host)
	return err
}

func (s *Studio) DatabaseProfiles() ([]DatabaseProfile, error) {
	return listJSON[DatabaseProfile](s.db.Model(databaseProfiles).Order("json_extract(record,'$.group'),json_extract(record,'$.name'),id"), "record")
}

func (s *Studio) encodeDatabaseSecret(key, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	data := []byte(value)
	defer clear(data)
	ciphertext, err := s.sealSecret(key, data)
	if err != nil {
		return "", fmt.Errorf("无法加密数据库凭据或 SQL 内容: %w", err)
	}
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

func (s *Studio) decodeDatabaseSecret(key, secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	ciphertext, err := base64.StdEncoding.DecodeString(secret)
	if err != nil {
		return "", err
	}
	data, err := s.openSecret(key, ciphertext)
	if err != nil {
		return "", err
	}
	defer clear(data)
	return string(data), nil
}

// Read existing credentials and the Agent identity in one snapshot. Passwords
// are only decrypted for the exact endpoint to which they were originally bound.
func (s *Studio) databaseSettings(tx gdb.TX, input DatabaseSettings, load bool) (DatabaseProfile, string, string, error) {
	v := input.Profile
	password := input.Password
	oldSecret := ""
	if v.ID != "" {
		row, err := tx.Model(databaseProfiles).Where("id", v.ID).One()
		if err != nil {
			return v, "", "", err
		}
		if row.IsEmpty() {
			return v, "", "", errors.New("数据库连接已删除，请刷新列表")
		}
		if load {
			if err := json.Unmarshal(row["record"].Bytes(), &v); err != nil {
				return v, "", "", err
			}
		}
		oldSecret = row["secret"].String()
	}
	if err := v.normalize(); err != nil {
		return v, "", "", err
	}
	if len(password) > 8192 || strings.IndexByte(password, 0) >= 0 || input.ClearPassword && password != "" {
		return v, "", "", errors.New("数据库密码格式无效")
	}
	binding := agentruntime.LocalDatabaseID
	if v.AgentID != agentruntime.LocalDatabaseID {
		node, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", v.AgentID), "record")
		if err != nil || node.Management == agentRevoked {
			return v, "", "", errors.New("Agent 不存在或已移除，请重新选择")
		}
		binding = databaseBinding(node)
	}
	// Sentinel authentication is opt-in. Store both passwords in the same
	// endpoint-bound encrypted record. Legacy single secrets stay unchanged.
	auth := v.Options["sentinelAuth"] == "true"
	if input.SentinelPassword != "" && (!auth || input.ClearPassword || len(input.SentinelPassword) > 8192 || strings.ContainsRune(input.SentinelPassword, 0)) {
		return v, "", "", errors.New("Sentinel 密码格式无效")
	}
	if auth && (password != "" || input.SentinelPassword != "") {
		if input.SentinelPassword == "" {
			return v, "", "", errors.New("修改认证信息时请同时填写 Sentinel 密码")
		}
		data, err := json.Marshal([2]string{password, input.SentinelPassword})
		if err != nil {
			return v, "", "", err
		}
		password = string(data)
	}
	if !input.ClearPassword && password == "" && oldSecret != "" {
		var err error
		password, err = s.decodeDatabaseSecret(v.passwordKey(binding), oldSecret)
		if err != nil {
			return v, "", "", errors.New("数据库目标、驱动、连接方式或证书已变更，或无法解密原密码。请重新输入或清除密码")
		}
	}
	if auth && password == "" {
		return v, "", "", errors.New("请填写 Sentinel 密码或关闭 Sentinel 认证")
	}
	v.HasPassword = password != ""
	return v, password, binding, nil
}

func (s *Studio) DatabaseSave(ctx context.Context, input DatabaseSettings) (DatabaseProfile, error) {
	var saved DatabaseProfile
	if input.Profile.ID != "" {
		release, err := s.reserveDatabaseProfile(input.Profile.ID, true)
		if err != nil {
			return saved, err
		}
		defer release()
	}
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		v, password, binding, err := s.databaseSettings(tx, input, false)
		if err != nil {
			return err
		}
		if v.ID == "" {
			v.ID = p.ID()
		}
		secret, err := s.encodeDatabaseSecret(v.passwordKey(binding), password)
		if err != nil {
			return err
		}
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		// Preserve encrypted favorites on edits. REPLACE would delete them.
		var nodeID any = v.AgentID
		if v.AgentID == agentruntime.LocalDatabaseID {
			nodeID = nil
		}
		_, err = tx.Exec(`INSERT INTO agent_database_profile(id,agent_id,record,secret) VALUES(?,?,?,?)
            ON CONFLICT(id) DO UPDATE SET agent_id=excluded.agent_id,record=excluded.record,secret=excluded.secret`,
			v.ID, nodeID, string(data), secret)
		saved = v
		return err
	})
	return saved, err
}

// Serialize open/edit/remove for one profile without holding a global lock
// during storage or network I/O. Unrelated profiles remain independent.
func (s *Studio) reserveDatabaseProfile(id string, edit bool) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.databaseProfileOps[id] {
		return nil, errors.New("正在打开或修改该数据库连接，请稍后重试")
	}
	if edit {
		g := s.agents
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.localDB != nil {
			for _, db := range g.localDB.databases {
				if db.profileID == id {
					return nil, errors.New("请先断开该数据库连接")
				}
			}
		}
		for _, link := range g.sessions {
			for _, db := range link.databases {
				if db.profileID == id {
					return nil, errors.New("请先断开该数据库连接")
				}
			}
		}
	}
	s.databaseProfileOps[id] = true
	return func() {
		s.mu.Lock()
		delete(s.databaseProfileOps, id)
		s.mu.Unlock()
	}, nil
}

func (s *Studio) DatabaseRemove(id string) error {
	release, err := s.reserveDatabaseProfile(id, true)
	if err != nil {
		return err
	}
	defer release()
	_, err = s.db.Model(databaseProfiles).Where("id", id).Delete()
	return err
}

func (s *Studio) DatabaseNotes(id string) (string, error) {
	value, err := s.db.Model(databaseProfiles).Where("id", id).Value("notes")
	if err != nil {
		return "", err
	}
	if value.IsNil() {
		return "", errRecordMissing
	}
	notes, err := s.decodeDatabaseSecret("database-notes:"+id, value.String())
	if err != nil {
		return "", errors.New("无法解密 SQL 收藏")
	}
	return notes, nil
}

func (s *Studio) DatabaseSaveNotes(ctx context.Context, id, notes string) error {
	if len(notes) > 256<<10 {
		return errors.New("单个连接的 SQL 收藏不能超过 256 KiB")
	}
	return s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		value, err := s.encodeDatabaseSecret("database-notes:"+id, notes)
		if err != nil {
			return err
		}
		res, err := tx.Exec("UPDATE agent_database_profile SET notes=? WHERE id=?", value, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errRecordMissing
		}
		return nil
	})
}

func (s *Studio) databaseConnect(ctx context.Context, input DatabaseSettings, test bool) (p.DBResponse, error) {
	var request agentwire.DatabaseRequest
	var profile DatabaseProfile
	var binding string
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		v, password, b, err := s.databaseSettings(tx, input, !test)
		if err != nil {
			return err
		}
		profile, binding = v, b
		var sentinelPassword string
		if v.Options["sentinelAuth"] == "true" {
			var pair [2]string
			if json.Unmarshal([]byte(password), &pair) != nil || pair[1] == "" {
				return errors.New("无法读取 Sentinel 认证信息，请重新填写")
			}
			password, sentinelPassword = pair[0], pair[1]
		}
		request = agentwire.DatabaseRequest{Operation: "open", SessionID: p.ID(), Endpoint: &agentwire.DatabaseEndpoint{
			Engine: dbdrivers.ProfileEngine(v.Engine, v.DriverID), DriverID: v.DriverID, Host: v.Host, Port: v.Port, Database: v.Database, SSL: v.SSL,
			User: v.User, Password: password, SentinelPassword: sentinelPassword, ReadOnly: v.ReadOnly, TrustedCertificate: v.TrustedCertificate, Options: v.Options, Pool: v.Pool,
		}}
		if test {
			request.Operation = "test"
		}
		return nil
	})
	if err != nil {
		return p.DBResponse{}, err
	}
	result, err := s.databaseCall(ctx, profile.AgentID, profile.ID, binding, request, nil)
	return result.Response, err
}

func (s *Studio) DatabaseTest(ctx context.Context, input DatabaseSettings) (p.DBResponse, error) {
	return s.databaseConnect(ctx, input, true)
}

func (s *Studio) DatabaseOpen(ctx context.Context, id string) (p.DBResponse, error) {
	if !p.ValidID(id) {
		return p.DBResponse{}, errors.New("无效的数据库连接 ID")
	}
	release, err := s.reserveDatabaseProfile(id, false)
	if err != nil {
		return p.DBResponse{}, err
	}
	defer release()
	return s.databaseConnect(ctx, DatabaseSettings{Profile: DatabaseProfile{ID: id}}, false)
}

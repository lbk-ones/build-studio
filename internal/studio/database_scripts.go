package studio

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	p "build-studio/pkg/agentprotocol"
	"github.com/gogf/gf/v2/database/gdb"
)

// SQLScript contains the complete editor document. List requests only return
// metadata. The SQL is encrypted separately for each profile and script.
type SQLScript struct {
	ID        string `json:"id"`
	ProfileID string `json:"profileId"`
	Name      string `json:"name"`
	Scope     string `json:"scope"`
	UpdatedAt int64  `json:"updatedAt"`
	SidebarAt int64  `json:"sidebarAt,omitempty"`
	Revision  string `json:"revision"`
	SQL       string `json:"sql,omitempty"`
}

func (v SQLScript) key() string { return "database-script:" + v.ProfileID + ":" + v.ID }

func scriptMetadata(row gdb.Record) SQLScript {
	return SQLScript{
		ID: row["id"].String(), ProfileID: row["profile_id"].String(), Name: row["name"].String(),
		Scope: row["scope"].String(), UpdatedAt: row["updated_at"].Int64(), SidebarAt: row["sidebar_at"].Int64(),
		Revision: row["revision"].String(),
	}
}

func (s *Studio) DatabaseScripts(profileID string) ([]SQLScript, error) {
	if !p.ValidID(profileID) {
		return nil, errors.New("无效的数据库连接")
	}
	rows, err := s.db.Model("database_script").Fields("id,profile_id,name,scope,updated_at,sidebar_at,revision").Where("profile_id", profileID).Order("updated_at DESC,name").All()
	if err != nil {
		return nil, err
	}
	items := make([]SQLScript, 0, len(rows))
	for _, row := range rows {
		items = append(items, scriptMetadata(row))
	}
	return items, nil
}

func (s *Studio) DatabaseReadScript(profileID, id string) (SQLScript, error) {
	row, err := s.db.Model("database_script").Where("profile_id=? AND id=?", profileID, id).One()
	if err != nil {
		return SQLScript{}, err
	}
	if row.IsEmpty() {
		return SQLScript{}, errors.New("脚本已删除，请刷新列表")
	}
	item := scriptMetadata(row)
	item.SQL, err = s.decodeDatabaseSecret(item.key(), row["secret"].String())
	if err != nil {
		return SQLScript{}, errors.New("无法解密此 SQL 脚本")
	}
	return item, nil
}

var errScriptChanged = errors.New("脚本已被修改或删除，请重新打开或另存为新脚本")

// Only a first save or an explicit open from the library moves a script to
// the top. Keep a stable order even for actions in the same millisecond.
func nextScriptSidebarTime(tx gdb.TX, profileID string) (int64, error) {
	last, err := tx.GetValue("SELECT COALESCE(MAX(sidebar_at),0) FROM database_script WHERE profile_id=?", profileID)
	if err != nil {
		return 0, err
	}
	return max(time.Now().UnixMilli(), last.Int64()+1), nil
}

func (s *Studio) DatabaseMarkScriptOpened(ctx context.Context, profileID, id, revision string) error {
	return s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		at, err := nextScriptSidebarTime(tx, profileID)
		if err != nil {
			return err
		}
		result, err := tx.Exec("UPDATE database_script SET sidebar_at=? WHERE profile_id=? AND id=? AND revision=?", at, profileID, id, revision)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return errScriptChanged
		}
		return nil
	})
}

func (s *Studio) DatabaseStoreScript(ctx context.Context, v SQLScript) (SQLScript, error) {
	v.Name = strings.TrimSpace(v.Name)
	if !p.ValidID(v.ProfileID) || (v.ID != "" && !p.ValidID(v.ID)) {
		return SQLScript{}, errors.New("无效的连接或脚本 ID")
	}
	if v.Name == "" || utf8.RuneCountInString(v.Name) > 100 || strings.ContainsAny(v.Name, "\x00\r\n") || len(v.Scope) > 4096 || strings.ContainsRune(v.Scope, 0) {
		return SQLScript{}, errors.New("请输入 1 到 100 字的脚本名称和有效的数据库范围")
	}
	// A new query can be named and saved before its first line is written.
	if len(v.SQL) > 8<<20 || strings.ContainsRune(v.SQL, 0) || !utf8.ValidString(v.SQL) {
		return SQLScript{}, errors.New("请输入不超过 8 MiB 的有效 SQL 脚本")
	}
	create := v.ID == ""
	if create {
		v.ID = p.ID()
	}
	previous := v.Revision
	v.Revision = p.ID()
	v.UpdatedAt = time.Now().UnixMilli()
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		exists, err := tx.Model(databaseProfiles).Where("id", v.ProfileID).Count()
		if err != nil {
			return err
		}
		if exists == 0 {
			return errors.New("数据库连接已删除")
		}
		taken, err := tx.Model("database_script").Where("profile_id=? AND name=? AND id<>?", v.ProfileID, v.Name, v.ID).Count()
		if err != nil {
			return err
		}
		if taken != 0 {
			return errors.New("当前连接下已有同名脚本，请使用其他名称")
		}
		secret, err := s.encodeDatabaseSecret(v.key(), v.SQL)
		if err != nil {
			return err
		}
		if create {
			v.SidebarAt, err = nextScriptSidebarTime(tx, v.ProfileID)
			if err != nil {
				return err
			}
			_, err = tx.Exec("INSERT INTO database_script(id,profile_id,name,scope,updated_at,sidebar_at,revision,secret) VALUES(?,?,?,?,?,?,?,?)", v.ID, v.ProfileID, v.Name, v.Scope, v.UpdatedAt, v.SidebarAt, v.Revision, secret)
			return err
		}
		result, err := tx.Exec("UPDATE database_script SET name=?,scope=?,updated_at=?,revision=?,secret=? WHERE id=? AND profile_id=? AND revision=?", v.Name, v.Scope, v.UpdatedAt, v.Revision, secret, v.ID, v.ProfileID, previous)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return errScriptChanged
		}
		// The library may have opened this revision since the editor read it.
		at, err := tx.GetValue("SELECT sidebar_at FROM database_script WHERE id=?", v.ID)
		if err != nil {
			return err
		}
		v.SidebarAt = at.Int64()
		return nil
	})
	if err != nil {
		return SQLScript{}, err
	}
	return v, nil
}

func (s *Studio) DatabaseDeleteScript(ctx context.Context, profileID, id, revision string) error {
	result, err := s.db.Exec(ctx, "DELETE FROM database_script WHERE profile_id=? AND id=? AND revision=?", profileID, id, revision)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errScriptChanged
	}
	return nil
}

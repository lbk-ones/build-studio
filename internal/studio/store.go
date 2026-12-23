package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "github.com/gogf/gf/contrib/drivers/sqlite/v2"
	"github.com/gogf/gf/v2/database/gdb"
)

const schema = `
CREATE TABLE IF NOT EXISTS app_setting (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS project (
	id TEXT PRIMARY KEY,
	path_key TEXT NOT NULL,
	definition TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS project_import_history (
	id INTEGER PRIMARY KEY,
	source TEXT NOT NULL,
	source_key TEXT NOT NULL,
	value TEXT NOT NULL,
	UNIQUE (source, source_key)
);
CREATE TABLE IF NOT EXISTS pipeline (
	id TEXT PRIMARY KEY,
	version INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS pipeline_version (
	id TEXT NOT NULL REFERENCES pipeline(id) ON DELETE CASCADE,
	version INTEGER NOT NULL,
	definition TEXT NOT NULL,
	PRIMARY KEY (id, version)
);
CREATE TABLE IF NOT EXISTS execution (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	number INTEGER NOT NULL,
	created_at TEXT NOT NULL,
	status TEXT NOT NULL,
	record TEXT NOT NULL,
	snapshot TEXT NOT NULL,
	UNIQUE (project_id, number)
);
CREATE INDEX IF NOT EXISTS execution_created_at ON execution(created_at DESC);
CREATE TABLE IF NOT EXISTS artifact (
	id TEXT PRIMARY KEY,
	execution_id TEXT NOT NULL REFERENCES execution(id),
	size INTEGER NOT NULL,
	created_at TEXT NOT NULL,
	record TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS toolchain (
	name TEXT PRIMARY KEY,
	path TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tool_version (
	name TEXT NOT NULL,
	version TEXT NOT NULL,
	path TEXT NOT NULL,
	managed INTEGER NOT NULL,
	PRIMARY KEY (name, version),
	UNIQUE (name, path)
);
CREATE TABLE IF NOT EXISTS custom_tool (
	name TEXT PRIMARY KEY,
	definition TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS credential (
	id TEXT PRIMARY KEY,
	metadata TEXT NOT NULL,
	secret TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS pipeline_tag (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	code TEXT NOT NULL UNIQUE
);
CREATE TABLE IF NOT EXISTS global_variable (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	value TEXT NOT NULL,
	value_type TEXT NOT NULL DEFAULT 'text'
);
`

func openStore(root string) (gdb.DB, error) {
	ctx := context.Background()
	dir := filepath.Join(root, "data")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.ToSlash(filepath.Join(dir, "build-studio.db"))
	if runtime.GOOS == "windows" && len(path) >= 2 && path[1] == ':' {
		path = "/" + path
	}
	uri := url.URL{
		Scheme: "file",
		Path:   path,
	}
	uri.RawQuery = "_pragma=busy_timeout%285000%29&_pragma=foreign_keys%281%29&_pragma=synchronous%28NORMAL%29"
	db, err := gdb.New(gdb.ConfigNode{
		Type:             "sqlite",
		Name:             uri.String(),
		MaxOpenConnCount: 1,
		MaxIdleConnCount: 1,
	})
	if err != nil {
		return nil, err
	}
	version, err := db.GetValue(ctx, "PRAGMA user_version")
	if err != nil {
		db.Close(ctx)
		return nil, err
	}
	if version.Int() > 15 {
		db.Close(ctx)
		return nil, fmt.Errorf("数据库版本 %d 需要更新的 Build Studio", version.Int())
	}
	if _, err := db.Exec(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		db.Close(ctx)
		return nil, err
	}
	err = db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		if _, err := tx.Exec(schema); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT INTO app_setting (key, value) VALUES (?, ?), (?, ?)
			ON CONFLICT(key) DO NOTHING
		`, buildConcurrencySetting.key, buildConcurrencySetting.defaultValue,
			buildTimeoutSetting.key, buildTimeoutSetting.defaultValue); err != nil {
			return err
		}
		if version.Int() < 4 {
			if _, err := tx.Exec(`
				INSERT OR IGNORE INTO pipeline_tag (id, name, code) VALUES
					(?, '开发', 'dev'), ('qa', '测试', 'qa'), ('pre', '预发布', 'pre'), ('prd', '生产', 'prd');
			`, defaultTagID); err != nil {
				return err
			}
		}
		if version.Int() < 5 {
			if _, err := tx.Exec(`
				CREATE TABLE project_v5 (
					id TEXT PRIMARY KEY,
					path_key TEXT NOT NULL,
					definition TEXT NOT NULL
				);
				INSERT INTO project_v5 SELECT id, path_key, definition FROM project;
				DROP TABLE project;
				ALTER TABLE project_v5 RENAME TO project;
				CREATE UNIQUE INDEX project_path_name ON project (path_key, json_extract(definition, '$.name'));
			`); err != nil {
				return err
			}
		}
		if version.Int() < 6 {
			column, err := tx.GetValue("SELECT name FROM pragma_table_info('global_variable') WHERE name = 'value_type'")
			if err != nil {
				return err
			}
			if column.IsNil() {
				if _, err := tx.Exec("ALTER TABLE global_variable ADD COLUMN value_type TEXT NOT NULL DEFAULT 'text'"); err != nil {
					return err
				}
			}
		}
		if version.Int() < 8 {
			if err := seedDeploymentVariables(tx, version.Int() == 7); err != nil {
				return err
			}
		}
		if version.Int() < 9 {
			if err := seedProjectImportHistory(tx); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`
			CREATE TABLE IF NOT EXISTS project_pipeline (
				pipeline_id TEXT PRIMARY KEY REFERENCES pipeline(id) ON DELETE CASCADE,
				project_id TEXT NOT NULL REFERENCES project(id) ON DELETE CASCADE
			);
			CREATE TABLE IF NOT EXISTS project_order (
				project_id TEXT PRIMARY KEY REFERENCES project(id) ON DELETE CASCADE,
				position INTEGER NOT NULL
			);
		`)
		if err != nil {
			return err
		}
		if version.Int() < 11 {
			if _, err := tx.Exec("DROP TABLE IF EXISTS agent_pair"); err != nil {
				return err
			}
		}
		// 本机连接使用 NULL 外键，不创建虚拟 Agent。旧连接、加密凭据、收藏原样迁移。
		if version.Int() < 14 {
			required, err := tx.GetValue(`SELECT "notnull" FROM pragma_table_info('agent_database_profile') WHERE name='agent_id'`)
			if err != nil {
				return err
			}
			if required.Int() == 1 {
				if _, err := tx.Exec(`
					CREATE TABLE database_profile_v14 (
						id TEXT PRIMARY KEY, agent_id TEXT REFERENCES agent_node(id),
						record TEXT NOT NULL, secret TEXT NOT NULL, notes TEXT NOT NULL DEFAULT ''
					);
					INSERT INTO database_profile_v14 SELECT id,agent_id,record,secret,notes FROM agent_database_profile;
					DROP TABLE agent_database_profile;
					ALTER TABLE database_profile_v14 RENAME TO agent_database_profile;
				`); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(agentSchema); err != nil {
			return err
		}
		if version.Int() < 15 {
			column, err := tx.GetValue("SELECT name FROM pragma_table_info('database_script') WHERE name = 'sidebar_at'")
			if err != nil {
				return err
			}
			if column.IsNil() {
				// Older scripts only have a modification time. Preserve their
				// existing order once, before edits and sidebar order diverge.
				if _, err := tx.Exec(`ALTER TABLE database_script ADD COLUMN sidebar_at INTEGER NOT NULL DEFAULT 0;
					UPDATE database_script SET sidebar_at=updated_at;`); err != nil {
					return err
				}
			}
		}
		if version.Int() < 13 {
			for _, column := range []struct{ name, definition string }{
				{"created_at", "TEXT NOT NULL DEFAULT ''"}, {"history_hidden", "INTEGER NOT NULL DEFAULT 0"},
				{"progress", "TEXT NOT NULL DEFAULT ''"},
			} {
				value, err := tx.GetValue("SELECT name FROM pragma_table_info('agent_command') WHERE name = ?", column.name)
				if err != nil {
					return err
				}
				if value.IsNil() {
					if _, err := tx.Exec("ALTER TABLE agent_command ADD COLUMN " + column.name + " " + column.definition); err != nil {
						return err
					}
				}
			}
			_, err = tx.Exec("CREATE INDEX IF NOT EXISTS agent_operation_history ON agent_command(agent_id, history_hidden, created_at)")
			return err
		}
		return nil
	})
	if err != nil {
		db.Close(ctx)
		return nil, err
	}
	// GoFrame 首次读取表名和字段时会持有元数据缓存锁并向连接池借用连接。
	// 本地库只有一个连接。迁移提交后、启动后台重连前预热，避免事务持有
	// 连接等待缓存锁，同时重连持有缓存锁等待连接。
	if _, err := db.GetCore().GetTablesWithCache(); err != nil {
		db.Close(ctx)
		return nil, fmt.Errorf("读取本地数据库表名: %w", err)
	}
	// SQLite 保留建表时的大小写，GoFrame 的缓存键区分大小写。
	// 只按模型中的规范名称预热，跳过其他工具留下的表。
	for _, table := range []string{
		"app_setting", "project", "project_import_history", "project_order", "project_pipeline",
		"pipeline", "pipeline_version", "pipeline_tag", "execution", "artifact",
		"toolchain", "tool_version", "custom_tool", "credential", "global_variable",
		"agent_node", "agent_connection", "agent_controller_identity", "agent_controller_renewal", databaseProfiles, "database_script", "agent_remote_task", "agent_command", "agent_transfer",
	} {
		if _, err := db.TableFields(ctx, table); err != nil {
			db.Close(ctx)
			return nil, fmt.Errorf("读取本地表 %s 的字段: %w", table, err)
		}
	}
	return db, nil
}

func seedDeploymentVariables(tx gdb.TX, migrateLegacyNames bool) error {
	for _, variable := range deploymentVariables {
		if migrateLegacyNames {
			legacyName := strings.TrimSuffix(variable.Name, "_")
			if _, err := tx.Exec(`
				UPDATE global_variable SET id = ?, name = ?
				WHERE name = ? AND NOT EXISTS (SELECT 1 FROM global_variable WHERE name = ?);
			`, variable.ID, variable.Name, legacyName, variable.Name); err != nil {
				return err
			}
		}
		// 新名称已有记录时，保留已保存的内容和高亮类型。
		if _, err := tx.Exec(`
			INSERT INTO global_variable (id, name, value, value_type) VALUES (?, ?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET id = excluded.id;
		`, variable.ID, variable.Name, variable.Value, variable.ValueType); err != nil {
			return err
		}
	}
	return nil
}

type modeler interface {
	Model(...any) *gdb.Model
}

var errRecordMissing = errors.New("记录不存在")

// listJSON 按查询设定的过滤条件和顺序读取指定 JSON 列，逐条反序列化为 T。
// 查询或解码失败时返回错误，正常无记录时返回空切片。
func listJSON[T any](model *gdb.Model, field string) ([]T, error) {
	rows, err := model.Fields(field).Array()
	if err != nil {
		return nil, err
	}
	result := make([]T, 0, len(rows))
	for _, value := range rows {
		var item T
		if err := json.Unmarshal(value.Bytes(), &item); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, nil
}

// readJSON 从查询结果读取单个 JSON 值并反序列化为 T。缺少记录时返回统一的 errRecordMissing。
func readJSON[T any](model *gdb.Model, field string) (T, error) {
	var item T
	value, err := model.Value(field)
	if err != nil {
		return item, err
	}
	if value.IsNil() {
		return item, errRecordMissing
	}
	err = json.Unmarshal(value.Bytes(), &item)
	return item, err
}

// stamp 生成固定九位小数精度的 UTC 时间字符串，使数据库可直接按文本排序和进行时间范围查询。
func stamp() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
}

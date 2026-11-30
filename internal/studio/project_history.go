package studio

import (
	"context"
	"encoding/json"

	"github.com/gogf/gf/v2/database/gdb"
)

const projectImportHistoryLimit = 20

// ProjectImportHistory 返回最近成功导入的项目来源，从最近使用的开始。
func (s *Studio) ProjectImportHistory(ctx context.Context) ([]ProjectImportSource, error) {
	rows, err := s.db.GetAll(ctx, `
		SELECT source, value FROM project_import_history ORDER BY id DESC LIMIT ?
	`, projectImportHistoryLimit)
	if err != nil {
		return nil, err
	}
	history := make([]ProjectImportSource, 0, len(rows))
	for _, row := range rows {
		entry := ProjectImportSource{Source: row["source"].String(), Value: row["value"].String()}
		if entry.Source == standalonePipelineSource {
			if err := json.Unmarshal([]byte(entry.Value), &entry); err != nil {
				return nil, err
			}
		}
		history = append(history, entry)
	}
	return history, nil
}

func recordProjectImport(tx gdb.TX, entry ProjectImportSource) error {
	key, value := entry.Value, entry.Value
	switch entry.Source {
	case "local":
		key = pathKey(value)
	case standalonePipelineSource:
		data, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		value = string(data)
	}
	// 重新写入的来源获得新的 ID，移动到历史记录顶部。
	if _, err := tx.Exec("INSERT OR REPLACE INTO project_import_history (source, source_key, value) VALUES (?, ?, ?)", entry.Source, key, value); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM project_import_history WHERE id IN (SELECT id FROM project_import_history ORDER BY id DESC LIMIT -1 OFFSET ?)", projectImportHistoryLimit)
	return err
}

func seedProjectImportHistory(tx gdb.TX) error {
	rows, err := tx.GetAll(`
		SELECT json_extract(definition, '$.source') AS source,
			json_extract(definition, '$.path') AS path,
			json_extract(definition, '$.remote') AS remote
		FROM project WHERE json_valid(definition) ORDER BY rowid ASC
	`)
	if err != nil {
		return err
	}
	for _, row := range rows {
		source := row["source"].String()
		path, remote := row["path"].String(), row["remote"].String()
		var value string
		switch {
		case source == "local" && path != "":
			value = path
		case source == "git" && validGit(remote):
			value = remote
		default:
			continue
		}
		if err := recordProjectImport(tx, ProjectImportSource{Source: source, Value: value}); err != nil {
			return err
		}
	}
	return nil
}

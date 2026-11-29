package studio

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/gogf/gf/v2/database/gdb"
)

func (s *Studio) DeleteArtifact(ctx context.Context, id string) error {
	if id == "" {
		return fmt.Errorf("请选择要删除的制品")
	}
	_, err := s.deleteArtifacts(ctx, artifactDeletion{id: id})
	return err
}

func (s *Studio) DeleteAllArtifacts(ctx context.Context) (int, error) {
	return s.deleteArtifacts(ctx, artifactDeletion{all: true})
}

type artifactDeletion struct {
	id, projectID, executionID string
	patterns                   []string
	all                        bool
}

type trashedArtifact struct {
	source string
	trash  string
}

func (s *Studio) deleteArtifacts(ctx context.Context, selected artifactDeletion) (int, error) {
	s.artifactMu.Lock()
	defer s.artifactMu.Unlock()
	base := filepath.Join(s.root, "artifacts")
	if err := os.MkdirAll(base, 0700); err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	if err := root.MkdirAll(".trash", 0700); err != nil {
		return 0, err
	}
	var moved []trashedArtifact
	var files []string
	count := 0
	err = s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		model := tx.Model("artifact")
		if selected.id != "" {
			model = model.Where("id", selected.id)
		}
		if selected.executionID != "" {
			run, err := tx.Model("execution").Where("id", selected.executionID).Where("project_id", selected.projectID).Count()
			if err != nil {
				return err
			}
			if run == 0 {
				return fmt.Errorf("目标执行不存在或不属于当前项目")
			}
			model = model.Where("execution_id", selected.executionID)
		}
		items, err := listJSON[Artifact](model, "record")
		if err != nil {
			return err
		}
		var matchedIDs []string
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			source, err := artifactRelative(base, item)
			if err != nil {
				return err
			}
			archivePath := strings.SplitN(filepath.ToSlash(source), "/", 5)[4]
			if len(selected.patterns) > 0 && !matchesArtifactPath(selected.patterns, archivePath) {
				continue
			}
			if !selected.all {
				matchedIDs = append(matchedIDs, item.ID)
			}
			files = append(files, source)
			trash := filepath.Join(".trash", item.ID)
			info, err := root.Lstat(source)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("制品 %s 的文件类型无效", item.Name)
			}
			if _, err := root.Lstat(trash); !os.IsNotExist(err) {
				return fmt.Errorf("制品 %s 的删除暂存路径已占用", item.Name)
			}
			if err := root.Rename(source, trash); err != nil {
				return err
			}
			moved = append(moved, trashedArtifact{
				source,
				trash,
			})
		}
		if selected.all {
			result, err := tx.Exec("DELETE FROM artifact")
			if err != nil {
				return err
			}
			deleted, err := result.RowsAffected()
			count = int(deleted)
			return err
		}
		count = len(matchedIDs)
		for ids := range slices.Chunk(matchedIDs, 500) {
			if _, err := tx.Model("artifact").WhereIn("id", ids).Delete(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		for _, file := range moved {
			err = errors.Join(err, root.Rename(file.trash, file.source))
		}
		return 0, err
	}
	for _, file := range moved {
		if failure := root.Remove(file.trash); failure != nil && !os.IsNotExist(failure) {
			err = errors.Join(err, failure)
		}
	}
	for _, path := range files {
		pruneArtifactDirs(root, path)
	}
	if count != 0 {
		s.changed()
	}
	return count, err
}

func matchesArtifactPath(patterns []string, name string) bool {
	for _, rule := range patterns {
		rule = path.Clean(rule)
		if rule == "." || doublestar.MatchUnvalidated(rule, name) ||
			(!strings.ContainsAny(rule, "*?[{") && strings.HasPrefix(name, rule+"/")) {
			return true
		}
	}
	return false
}

func artifactRelative(base string, item Artifact) (string, error) {
	rel, err := filepath.Rel(base, item.Path)
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if err != nil || !filepath.IsLocal(rel) || len(parts) < 5 || parts[1] != item.ExecutionID || parts[3] != "files" || !validID(item.ID) {
		return "", fmt.Errorf("制品 %s 的归档路径无效", item.Name)
	}
	return rel, nil
}

func pruneArtifactDirs(root *os.Root, relative string) {
	parts := strings.Split(filepath.ToSlash(relative), "/")
	bundle := filepath.Join(parts[:3]...)
	for dir := filepath.Dir(relative); dir != bundle; dir = filepath.Dir(dir) {
		if err := root.Remove(dir); err != nil && !os.IsNotExist(err) {
			return
		}
	}
	_ = root.Remove(filepath.Join(bundle, "manifest.json"))
	_ = root.Remove(bundle)
}

func (s *Studio) recoverArtifactTrash() error {
	base := filepath.Join(s.root, "artifacts")
	root, err := os.OpenRoot(base)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".trash")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !validID(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		trash := filepath.Join(".trash", entry.Name())
		item, err := s.Artifact(entry.Name())
		switch err {
		case errRecordMissing:
			err = root.Remove(trash)
		case nil:
			var relative string
			relative, err = artifactRelative(base, item)
			if err == nil {
				err = root.Rename(trash, relative)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

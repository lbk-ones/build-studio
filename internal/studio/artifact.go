package studio

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/gogf/gf/v2/database/gdb"
)

func validatePattern(pattern string) error {
	if !filepath.IsLocal(filepath.FromSlash(pattern)) || strings.Contains(pattern, "\\") || !doublestar.ValidatePattern(pattern) {
		return fmt.Errorf("归档规则必须是工作目录内的 Glob 路径")
	}
	for _, segment := range strings.Split(pattern, "/") {
		if segment == ".." {
			return fmt.Errorf("归档规则不能访问上级目录")
		}
	}
	return nil
}

func (s *Studio) Artifacts() ([]Artifact, error) {
	return listJSON[Artifact](s.db.Model("artifact").OrderDesc("created_at"), "record")
}

func (s *Studio) Artifact(id string) (Artifact, error) {
	return readJSON[Artifact](s.db.Model("artifact").Where("id", id), "record")
}

func (s *Studio) archive(ctx context.Context, plan Plan, run Execution, index int, step PlannedStep, output *logWriter) error {
	source, err := os.OpenRoot(plan.Dir)
	if err != nil {
		return err
	}
	defer source.Close()
	base := filepath.Join(s.root, "artifacts", run.ProjectID, run.ID)
	if err := os.MkdirAll(base, 0700); err != nil {
		return err
	}
	target := filepath.Join(base, fmt.Sprintf("%03d", index+1))
	tmp, err := os.MkdirTemp(base, ".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	items := make([]Artifact, 0)
	err = doublestar.GlobWalk(source.FS(), step.Pattern, func(relative string, entry os.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if !entry.Type().IsRegular() || strings.HasSuffix(name, "-sources.jar") ||
			strings.HasSuffix(name, "-javadoc.jar") || strings.HasSuffix(name, ".tmp") {
			return nil
		}
		relative = filepath.FromSlash(relative)
		input, err := source.Open(relative)
		if err != nil {
			return err
		}
		defer input.Close()
		info, err := input.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("仅支持归档普通文件: %s", relative)
		}
		dest := filepath.Join(tmp, "files", relative)
		size, digest, err := copyArtifact(ctx, input, dest, info.Mode())
		if err != nil {
			return err
		}
		items = append(items, Artifact{ID: id(), ExecutionID: run.ID, ProjectName: run.ProjectName,
			Name: name, Path: filepath.Join(target, "files", relative), Commit: plan.Project.Commit,
			Size: size, SHA256: digest, CreatedAt: stamp()})
		output.Note("%s · SHA-256 %s", relative, digest)
		return output.Err()
	}, doublestar.WithNoFollow(), doublestar.WithFailOnIOErrors())
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return fmt.Errorf("没有找到匹配 %s 的制品", step.Pattern)
	}
	manifest, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "manifest.json"), manifest, 0600); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.artifactMu.Lock()
	defer s.artifactMu.Unlock()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, item := range items {
		data, err := json.Marshal(item)
		if err != nil {
			return err
		}
		if _, err := tx.Model("artifact").Insert(gdb.Map{"id": item.ID, "execution_id": item.ExecutionID,
			"size": item.Size, "created_at": item.CreatedAt, "record": string(data)}); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		return fmt.Errorf("制品归档路径已占用")
	}
	if err := os.Rename(tmp, target); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		_ = os.RemoveAll(target)
		return err
	}
	return nil
}

func copyArtifact(ctx context.Context, input *os.File, dest string, mode os.FileMode) (int64, string, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return 0, "", err
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|mode.Perm()&0100)
	if err != nil {
		return 0, "", err
	}
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(out, hash), &contextReader{ctx: ctx, reader: input})
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return size, fmt.Sprintf("%x", hash.Sum(nil)), err
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

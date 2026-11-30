package studio

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/gogf/gf/v2/database/gdb"
)

// archivePatterns 按行读取归档规则，去掉空行和首尾空白，将路径分隔符统一为 /。
func archivePatterns(input string) []string {
	var patterns []string
	for line := range strings.SplitSeq(input, "\n") {
		if pattern := strings.TrimSpace(line); pattern != "" {
			patterns = append(patterns, filepath.ToSlash(pattern))
		}
	}
	return patterns
}

// validatePattern 检查规则能否用于工作目录内的 Glob 匹配，并拒绝带有上级目录路径段的规则。
func validatePattern(pattern string) error {
	if !filepath.IsLocal(filepath.FromSlash(pattern)) || strings.Contains(pattern, "\\") || !doublestar.ValidatePattern(pattern) {
		return fmt.Errorf("匹配规则必须是相对路径或 Glob")
	}
	for _, segment := range strings.Split(pattern, "/") {
		if segment == ".." {
			return fmt.Errorf("匹配规则不能包含上级目录")
		}
	}
	return nil
}

func (s *Studio) Artifacts() ([]Artifact, error) {
	return listJSON[Artifact](s.db.Model("artifact").OrderDesc("created_at"), "record")
}

func (s *Studio) ArtifactGroups(ctx context.Context, executionID string) ([]ArtifactGroup, error) {
	query := s.db.Model("artifact", "a").Ctx(ctx).
		LeftJoin("execution", "e", "e.id = a.execution_id").
		Fields("a.record AS artifact_record, e.project_id AS project_id, e.number AS execution_number, json_extract(e.record, '$.pipeline') AS pipeline, json_extract(e.record, '$.agentName') AS agent_name").
		Order("a.created_at DESC, a.id")
	if executionID != "" {
		query = query.Where("a.execution_id", executionID)
	}
	rows, err := query.All()
	if err != nil {
		return nil, err
	}

	positions := make(map[string]int)
	groups := make([]ArtifactGroup, 0)
	for _, row := range rows {
		var item Artifact
		if err := json.Unmarshal(row["artifact_record"].Bytes(), &item); err != nil {
			return nil, err
		}
		projectID := row["project_id"].String()
		if projectID != "" {
			relative, err := filepath.Rel(s.artifactDir(projectID, item.ExecutionID), item.Path)
			if err == nil && relative != "." && filepath.IsLocal(relative) {
				item.RelativePath = filepath.ToSlash(relative)
			}
		}
		i, exists := positions[item.ExecutionID]
		if !exists {
			i = len(groups)
			positions[item.ExecutionID] = i
			groups = append(groups, ArtifactGroup{
				ExecutionID: item.ExecutionID,
				ProjectID:   projectID,
				ProjectName: item.ProjectName,
				Number:      row["execution_number"].Int(),
				Pipeline:    row["pipeline"].String(),
				AgentName:   row["agent_name"].String(),
				Tag:         item.Tag,
				CreatedAt:   item.CreatedAt,
			})
		}
		group := &groups[i]
		group.Size += item.Size
		group.Items = append(group.Items, item)
	}
	return groups, nil
}

func (s *Studio) Artifact(id string) (Artifact, error) {
	return readJSON[Artifact](s.db.Model("artifact").Where("id", id), "record")
}

// artifactDir 根据项目和执行 ID 构造制品根目录。同一次执行的各归档步骤在该目录下分别存放文件。
func (s *Studio) artifactDir(projectID, executionID string) string {
	return filepath.Join(s.root, "artifacts", projectID, executionID)
}

// archive 将符合规则的文件归档到本次执行的步骤目录，并记录文件大小、SHA-256、来源提交等元数据。
// 先在临时目录收集文件并生成清单，再发布目录和数据库记录。步骤序号从 0 开始，目录名使用从 1 开始的序号。
func (s *Studio) archive(ctx context.Context, plan Plan, run Execution, index int, step PlannedStep, output *logWriter) error {
	source, err := os.OpenRoot(plan.Dir)
	if err != nil {
		return err
	}
	defer source.Close()
	base := s.artifactDir(run.ProjectID, run.ID)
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
	seen := make(map[string]bool)
	matched := false
	// 同一路径可能命中多个规则，只归档一份。跳过非普通文件以及源码包、文档包和临时文件。
	collect := func(relative string, entry os.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if !entry.Type().IsRegular() || strings.HasSuffix(name, "-sources.jar") ||
			strings.HasSuffix(name, "-javadoc.jar") || strings.HasSuffix(name, ".tmp") {
			return nil
		}
		matched = true
		relative = filepath.Clean(filepath.FromSlash(relative))
		if seen[relative] {
			return nil
		}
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
		items = append(items, Artifact{
			ID:          id(),
			ExecutionID: run.ID,
			ProjectName: run.ProjectName,
			Tag:         run.Tag,
			Name:        name,
			Path:        filepath.Join(target, "files", relative),
			Commit:      plan.Project.Commit,
			Size:        size,
			SHA256:      digest,
			CreatedAt:   stamp(),
		})
		seen[relative] = true
		output.Note("%s · SHA-256 %s", relative, digest)
		return output.Err()
	}
	patterns := archivePatterns(step.Pattern)
	// 仅指定现有目录时递归匹配目录中的文件。保留各条规则未命中的日志，全部未命中时返回错误。
	for _, rule := range patterns {
		pattern := strings.TrimPrefix(rule, "./")
		if !strings.ContainsAny(rule, "*?[{") {
			pattern = path.Clean(rule)
			info, err := source.Lstat(filepath.FromSlash(pattern))
			if err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("读取归档路径 %s: %w", rule, err)
			}
			if info != nil && info.IsDir() {
				pattern = path.Join(pattern, "**")
			}
		}
		matched = false
		if err := doublestar.GlobWalk(source.FS(), pattern, collect, doublestar.WithNoFollow(), doublestar.WithFailOnIOErrors()); err != nil {
			return fmt.Errorf("归档规则 %s: %w", rule, err)
		}
		if !matched {
			output.Note("归档规则未匹配到制品：%s", rule)
		}
	}
	if err := output.Err(); err != nil {
		return err
	}
	if len(items) == 0 {
		return fmt.Errorf("没有找到匹配以下规则的制品：%s", strings.Join(patterns, "、"))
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
	// 与制品删除串行执行发布流程。目录改名成功后提交数据库，提交失败时清理已发布的目录。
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

// copyArtifact 在目标路径独占创建文件，复制时统计字节数并计算 SHA-256。
// 读取过程响应上下文取消。写入后检查同步和关闭文件时产生的错误。
func copyArtifact(ctx context.Context, input *os.File, dest string, mode os.FileMode) (int64, string, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return 0, "", err
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|mode.Perm()&0100)
	if err != nil {
		return 0, "", err
	}
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(out, hash), &contextReader{
		ctx:    ctx,
		reader: input,
	})
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return size, fmt.Sprintf("%x", hash.Sum(nil)), err
}

// contextReader 为普通读取器添加取消检查，供文件复制和上传过程使用。
type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

// Read 在每次读取数据前检查上下文，取消或超时后立即返回对应的错误。
func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

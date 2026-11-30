package studio

import (
	"build-studio/internal/process"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gogf/gf/v2/database/gdb"
)

var scpGit = regexp.MustCompile(`^[a-zA-Z0-9._-]+@[a-zA-Z0-9.-]+:[^\s]+$`)

func orderedProjects(db modeler) *gdb.Model {
	return db.Model("project").
		LeftJoin("project_order", "project_order.project_id = project.id").
		Order("project_order.position IS NOT NULL, project_order.position, project.rowid DESC")
}

// Projects 先列出新导入的项目，再按用户保存的顺序列出其余项目。
func (s *Studio) Projects() ([]Project, error) {
	return listJSON[Project](orderedProjects(s.db), "definition")
}

// MoveProject 将项目移到另一个项目前面或后面，保留其余项目的相对顺序。
func (s *Studio) MoveProject(ctx context.Context, projectID, anchorID string, after bool) error {
	return s.moveProject(ctx, projectID, anchorID, after, false)
}

func (s *Studio) MoveProjectInGroup(ctx context.Context, projectID, anchorID string, after bool) error {
	return s.moveProject(ctx, projectID, anchorID, after, true)
}

func (s *Studio) moveProject(ctx context.Context, projectID, anchorID string, after, byGroup bool) error {
	moved := false
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		projects, err := listJSON[Project](orderedProjects(tx), "definition")
		if err != nil {
			return err
		}
		source := slices.IndexFunc(projects, func(p Project) bool { return p.ID == projectID })
		if source < 0 {
			return fmt.Errorf("项目列表已变化，请刷新后重试")
		}
		tags := make(map[string]string)
		for _, template := range templates {
			tags[template.ID] = pipelineTagID(template.TagID)
		}
		rows, err := tx.GetAll("SELECT p.id, json_extract(pv.definition, '$.tagId') AS tag FROM pipeline p JOIN pipeline_version pv ON pv.id=p.id AND pv.version=p.version")
		if err != nil {
			return err
		}
		for _, row := range rows {
			tags[row["id"].String()] = pipelineTagID(row["tag"].String())
		}
		project := projects[source]
		var ids []string
		var positions []int
		for i, candidate := range projects {
			if pipelineTagID(tags[candidate.PipelineID]) == pipelineTagID(tags[project.PipelineID]) &&
				(!byGroup || candidate.Group == project.Group) {
				ids, positions = append(ids, candidate.ID), append(positions, i)
			}
		}
		from, to := slices.Index(ids, projectID), slices.Index(ids, anchorID)
		if to < 0 {
			return fmt.Errorf("项目只能在同一标签内排序，分组列表中还须属于同一项目分组")
		}
		if from == to {
			return nil
		}
		if from < to {
			to--
		}
		if after {
			to++
		}
		if from == to {
			return nil
		}
		ids = slices.Insert(slices.Delete(ids, from, from+1), to, projectID)
		for i, position := range positions {
			projects[position].ID = ids[i]
		}
		for position, project := range projects {
			if _, err := tx.Exec(`
				INSERT INTO project_order (project_id, position) VALUES (?, ?)
				ON CONFLICT(project_id) DO UPDATE SET position = excluded.position
			`, project.ID, position); err != nil {
				return err
			}
		}
		moved = true
		return nil
	})
	if err == nil && moved {
		s.changed()
	}
	return err
}

// project 按项目 ID 从数据库读取项目定义，供执行预览确定工作目录和关联流水线。
func (s *Studio) project(projectID string) (Project, error) {
	return readJSON[Project](s.db.Model("project").Where("id", projectID), "definition")
}

func (s *Studio) Import(ctx context.Context, request ImportRequest) (Project, error) {
	p := Project{
		ID:     id(),
		Name:   strings.TrimSpace(request.Name),
		Source: request.Source,
	}
	value := strings.TrimSpace(request.Value)
	if p.Source == standalonePipelineSource {
		return s.addPipelineProject(ctx, p, value, request.Pipeline)
	}
	if value == "" {
		return p, fmt.Errorf("请选择项目目录或输入 Git 仓库地址")
	}
	dir := value
	if p.Source == "git" {
		if !validGit(value) {
			return p, fmt.Errorf("请输入 HTTP、HTTPS 或 SSH 仓库地址")
		}
		if p.Name == "" {
			p.Name = strings.TrimSuffix(path.Base(strings.TrimRight(value, "/")), ".git")
			if scpGit.MatchString(value) {
				_, gitPath, _ := strings.Cut(value, ":")
				p.Name = strings.TrimSuffix(path.Base(gitPath), ".git")
			}
		}
		if err := validateName(p.Name); err != nil {
			return p, err
		}
		git, err := exec.LookPath("git")
		if err != nil {
			return p, fmt.Errorf("未找到 Git，请在系统 PATH 中配置 Git")
		}
		workspaces := filepath.Join(s.root, "workspaces")
		if err := os.MkdirAll(workspaces, 0700); err != nil {
			return p, err
		}
		dir = filepath.Join(workspaces, p.ID)
		imported := false
		defer func() {
			if !imported {
				_ = os.RemoveAll(dir)
			}
		}()
		cloneCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		var output bytes.Buffer
		args, env, err := s.gitAuthentication(value, request.CredentialID, "", nil)
		if err != nil {
			return p, err
		}
		args = append(args, gitCloneArgs()...)
		err = process.Run(cloneCtx, git, workspaces, append(args, "--", value, dir), env, &output, &output)
		if err != nil {
			if request.CredentialID != "" {
				return p, fmt.Errorf("克隆失败，请检查仓库地址、凭证权限和网络连接: %w", err)
			}
			return p, fmt.Errorf("克隆失败: %s", strings.TrimSpace(output.String())+" "+err.Error())
		}
		p, err = s.addProject(ctx, p, dir, value)
		imported = err == nil
		return p, err
	}
	if p.Source != "local" {
		return p, fmt.Errorf("未知项目来源")
	}
	return s.addProject(ctx, p, dir, "")
}

func validGit(value string) bool {
	if scpGit.MatchString(value) {
		return true
	}
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.Path == "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if u.User != nil {
		if _, hasPassword := u.User.Password(); hasPassword || u.Scheme != "ssh" {
			return false
		}
	}
	return u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "ssh"
}

func (s *Studio) addProject(ctx context.Context, p Project, dir, sourceValue string) (Project, error) {
	root, err := canonicalDir(dir)
	if err != nil {
		return p, err
	}
	p.Path, p.WorkDir = root, "."
	if p.Name == "" {
		p.Name = filepath.Base(root)
	}
	if err := validateName(p.Name); err != nil {
		return p, err
	}
	p.Kind = detectKind(root)
	p.PipelineID = "custom"
	for _, template := range templates {
		if template.ID == p.Kind {
			p.PipelineID = template.ID
			break
		}
	}
	refreshGit(ctx, &p)
	if p.Source == "local" {
		sourceValue = root
	}
	err = s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		name, err := availableProjectName(tx, p.Name)
		if err != nil {
			return err
		}
		p.Name = name
		if err := insertProject(tx, p); err != nil {
			return err
		}
		return recordProjectImport(tx, ProjectImportSource{Source: p.Source, Value: sourceValue})
	})
	if err != nil {
		return p, err
	}
	s.changed()
	return p, nil
}

func (s *Studio) addPipelineProject(ctx context.Context, p Project, pipelineID string, draft *Pipeline) (Project, error) {
	if err := validateName(p.Name); err != nil {
		return p, fmt.Errorf("项目名称 · %w", err)
	}
	if (draft == nil) == (pipelineID == "") || (draft != nil && draft.ID != "") {
		return p, fmt.Errorf("请选择已有流水线或自定义新建流水线")
	}
	p.Kind, p.WorkDir, p.PipelineID = standalonePipelineSource, ".", pipelineID
	var pipeline Pipeline
	if draft != nil {
		pipeline = *draft
		if strings.TrimSpace(pipeline.Name) == "" {
			pipeline.Name = p.Name
		}
		if err := s.normalizePipeline(&pipeline); err != nil {
			return p, err
		}
	}
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		name, err := availableProjectName(tx, p.Name)
		if err != nil {
			return err
		}
		if draft != nil {
			if pipeline.Name == p.Name {
				pipeline.Name = name
			}
			if err := writePipeline(tx, &pipeline); err != nil {
				return err
			}
			p.PipelineID = pipeline.ID
		} else if _, err := pipelineDefinition(tx, pipelineID); err != nil {
			return err
		}
		p.Name = name
		if err := insertProject(tx, p); err != nil {
			return err
		}
		if draft != nil {
			if err := linkProjectPipeline(tx, p.ID, p.PipelineID); err != nil {
				return err
			}
		}
		return recordProjectImport(tx, ProjectImportSource{Source: p.Source, Value: p.PipelineID, Name: p.Name})
	})
	if err != nil {
		return p, err
	}
	s.changed()
	return p, nil
}

func insertProject(tx gdb.TX, p Project) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO project (id, path_key, definition) VALUES (?, ?, ?)", p.ID, pathKey(p.Path), string(data)); err != nil {
		return projectWriteError(err)
	}
	return nil
}

// availableProjectName 在导入事务内查找可用的项目名称。
func availableProjectName(tx gdb.TX, name string) (string, error) {
	rows, err := tx.GetAll("SELECT json_extract(definition, '$.name') AS name FROM project")
	if err != nil {
		return "", err
	}
	names := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		names[row["name"].String()] = struct{}{}
	}
	if _, exists := names[name]; !exists {
		return name, nil
	}
	for number := 2; ; number++ {
		suffix := fmt.Sprintf("（%d）", number)
		prefix := name
		if limit := maxNameBytes - len(suffix); len(prefix) > limit {
			for !utf8.RuneStart(prefix[limit]) {
				limit--
			}
			prefix = strings.TrimRight(prefix[:limit], " .")
		}
		candidate := prefix + suffix
		if _, exists := names[candidate]; !exists {
			return candidate, nil
		}
	}
}

func projectWriteError(err error) error {
	if strings.Contains(err.Error(), "UNIQUE constraint failed: index 'project_path_name'") {
		return fmt.Errorf("此目录下已有同名项目")
	}
	return err
}

func (s *Studio) SaveProject(p Project) (Project, error) {
	return s.saveProject(p, p.ID, false)
}

func (s *Studio) CopyProject(sourceID string, p Project) (Project, error) {
	return s.saveProject(p, sourceID, true)
}

func (s *Studio) saveProject(p Project, sourceID string, copyProject bool) (Project, error) {
	tx, err := s.db.Begin(context.Background())
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	existing, err := readJSON[Project](tx.Model("project").Where("id", sourceID), "definition")
	if err != nil {
		return p, err
	}
	p.Name, p.Group = strings.TrimSpace(p.Name), strings.TrimSpace(p.Group)
	if err := validateName(p.Name); err != nil {
		return p, err
	}
	p.Path, p.Source = existing.Path, existing.Source
	p.ID = existing.ID
	if copyProject {
		p.ID, p.Favorite = id(), false
	}
	p.Remote, p.Branch, p.Commit, p.Dirty = existing.Remote, existing.Branch, existing.Commit, existing.Dirty
	if p.Source == standalonePipelineSource {
		p.Kind, p.WorkDir = standalonePipelineSource, "."
	} else {
		dir, err := workDir(p)
		if err != nil {
			return p, err
		}
		if p.Kind == "" {
			p.Kind = detectKind(dir)
		}
	}
	if p.PipelineID == "" {
		return p, fmt.Errorf("请选择默认流水线")
	}
	if _, err := pipelineDefinition(tx, p.PipelineID); err != nil {
		return p, err
	}
	if p.WorkflowPipelineID != "" {
		if _, err := pipelineDefinition(tx, p.WorkflowPipelineID); err != nil {
			return p, fmt.Errorf("执行工作流 · %w", err)
		}
	}
	data, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	if copyProject {
		_, err = tx.Exec("INSERT INTO project (id, path_key, definition) VALUES (?, ?, ?)", p.ID, pathKey(p.Path), string(data))
	} else {
		_, err = tx.Model("project").Where("id", p.ID).Update(gdb.Map{"definition": string(data)})
	}
	if err != nil {
		return p, projectWriteError(err)
	}
	if err := tx.Commit(); err != nil {
		return p, err
	}
	s.changed()
	return p, nil
}

func (s *Studio) DeleteProject(projectID string) error {
	_, err := s.db.Model("project").Where("id", projectID).Delete()
	if err == nil {
		s.changed()
	}
	return err
}

func detectKind(dir string) string {
	root := os.DirFS(dir)
	hasTaskfile := false
	for _, name := range []string{"Taskfile.yml", "Taskfile.yaml", "taskfile.yml", "taskfile.yaml", "Taskfile.dist.yml", "Taskfile.dist.yaml", "taskfile.dist.yml", "taskfile.dist.yaml"} {
		if info, err := fs.Stat(root, name); err == nil && info.Mode().IsRegular() {
			hasTaskfile = true
			break
		}
	}
	markers := []struct{ file, kind string }{
		{
			"pom.xml",
			"maven",
		}, {
			"build.gradle",
			"gradle",
		}, {
			"build.gradle.kts",
			"gradle",
		},
		{
			"go.mod",
			"go",
		}, {
			"pnpm-lock.yaml",
			"pnpm",
		}, {
			"package-lock.json",
			"npm",
		},
		{
			"yarn.lock",
			"yarn",
		}, {
			"package.json",
			"npm",
		}, {
			"pubspec.yaml",
			"flutter",
		},
		{
			"Cargo.toml",
			"cargo",
		}, {
			"*.csproj",
			"dotnet",
		}, {
			"CMakeLists.txt",
			"cmake",
		},
		{
			"pyproject.toml",
			"python",
		}, {
			"Dockerfile",
			"docker",
		}, {
			"Makefile",
			"make",
		},
	}
	for _, marker := range markers {
		files, _ := fs.Glob(root, marker.file)
		for _, file := range files {
			if stat, err := fs.Stat(root, file); err == nil && stat.Mode().IsRegular() {
				if marker.kind == "go" && hasTaskfile && !hasGoMainPackage(dir) {
					return "task"
				}
				return marker.kind
			}
		}
	}
	if hasTaskfile {
		return "task"
	}
	return "custom"
}

func hasGoMainPackage(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := entry.Name()
		if entry.IsDir() {
			if file != dir {
				if name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
					return fs.SkipDir
				}
				if info, err := os.Stat(filepath.Join(file, "go.mod")); err == nil && info.Mode().IsRegular() {
					return fs.SkipDir
				}
			}
			return nil
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") ||
			strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			return nil
		}
		pkg, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.PackageClauseOnly)
		if err == nil && pkg.Name.Name == "main" {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// refreshGit 更新项目的 Git 基本状态，供执行前比较提交、分支和工作区改动状态。
func refreshGit(ctx context.Context, p *Project) {
	refreshGitWithDetails(ctx, p, nil)
}

type gitVariables struct {
	tag, log string
}

// refreshGitWithDetails 通过 Git 命令读取项目根目录所在仓库的基本状态，可同时采集当前提交的标签和日志。
// 每次先清空旧状态，Git 不可用或目录不在工作树内时保留空状态。所有查询共享八秒的时限。
func refreshGitWithDetails(ctx context.Context, p *Project, details *gitVariables) {
	p.Commit, p.Branch, p.Remote, p.Dirty = "", "", "", false
	git, err := exec.LookPath("git")
	if err != nil {
		return
	}
	ctx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	call := func(args ...string) string {
		var out bytes.Buffer
		if process.Run(ctx, git, p.Path, args, []string{"GIT_OPTIONAL_LOCKS=0"}, &out, nil) != nil {
			return ""
		}
		return strings.TrimSpace(out.String())
	}
	if call("rev-parse", "--is-inside-work-tree") != "true" {
		return
	}
	p.Commit = call("rev-parse", "HEAD")
	if details != nil && p.Commit != "" {
		tags := call("tag", "--points-at", p.Commit, "--sort=refname")
		details.tag, _, _ = strings.Cut(tags, "\n")
		details.tag = strings.TrimSpace(details.tag)
		details.log = call("log", "-1", "--date=iso-strict", "--format=【%h】%cd   %an  %s", p.Commit, "--")
	}
	p.Branch = call("branch", "--show-current")
	p.Dirty = call("-c", "core.fsmonitor=false", "status", "--porcelain") != ""
	remote := call("remote", "get-url", "origin")
	if parsed, err := url.Parse(remote); err == nil && parsed.Hostname() != "" {
		if parsed.Scheme != "ssh" {
			parsed.User = nil
		} else if parsed.User != nil {
			parsed.User = url.User(parsed.User.Username())
		}
		parsed.RawQuery, parsed.Fragment = "", ""
		p.Remote = parsed.String()
	} else if scpGit.MatchString(remote) {
		p.Remote = remote
	}
}

// canonicalDir 将目录转为绝对路径，解析符号链接并确认结果是可访问的目录。
func canonicalDir(value string) (string, error) {
	dir, err := filepath.Abs(value)
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		return "", fmt.Errorf("目录不可用: %w", err)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("目录不可用: %s", dir)
	}
	return dir, nil
}

// pathKey 生成用于目录判重和调度互斥的路径键。Windows 和 macOS 下会统一转为小写。
func pathKey(p string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(p)
	}
	return p
}

// workDir 解析项目配置的相对工作目录，空配置默认使用项目根目录。
// 解析符号链接后再次检查目录是否仍位于项目内，返回供预览和执行使用的绝对路径。
func workDir(p Project) (string, error) {
	if p.WorkDir == "" {
		p.WorkDir = "."
	}
	return workspaceSubdir(p.Path, p.WorkDir)
}

func workspaceSubdir(root, workDir string) (string, error) {
	if !filepath.IsLocal(workDir) {
		return "", fmt.Errorf("工作目录必须位于项目内")
	}
	dir, err := canonicalDir(filepath.Join(root, workDir))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("工作目录必须位于项目内")
	}
	return dir, nil
}

const maxNameBytes = 150

func validateName(value string) error {
	if value == "" || value == "." || value == ".." || len(value) > maxNameBytes ||
		strings.Trim(value, ". ") != value || strings.ContainsAny(value, "/\\:*?\"<>|\r\n\x00") {
		return fmt.Errorf("请输入有效名称（最多 %d 字节，不含文件路径字符）", maxNameBytes)
	}
	return nil
}

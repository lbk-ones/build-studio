package studio

import (
	"build-studio/internal/process"
	"build-studio/internal/toolpreset"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
)

var versionLabel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,63}$`)

// toolConfiguration 在同一读取事务中加载全局工具路径和已登记版本，并检查每个版本的可执行文件当前是否可用。
func (s *Studio) toolConfiguration() (map[string]string, map[string][]ToolVersion, error) {
	tx, err := s.db.Begin(context.Background())
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	defaults, err := tx.Model("toolchain").Fields("name,path").All()
	if err != nil {
		return nil, nil, err
	}
	paths := make(map[string]string, len(defaults))
	for _, row := range defaults {
		paths[row["name"].String()] = row["path"].String()
	}
	rows, err := tx.Model("tool_version").Fields("name,version,path,managed").OrderDesc("rowid").All()
	if err != nil {
		return nil, nil, err
	}
	versions := make(map[string][]ToolVersion)
	for _, row := range rows {
		name := row["name"].String()
		version := ToolVersion{
			Version: row["version"].String(),
			Path:    row["path"].String(),
			Managed: row["managed"].Bool(),
		}
		_, err := explicitTool(version.Path)
		version.Available = err == nil
		versions[name] = append(versions[name], version)
	}
	return paths, versions, nil
}

// toolCatalog 合并内置和自定义工具定义，按工具标识应用自定义定义，供预览解析显示名称。
func (s *Studio) toolCatalog() ([]Tool, error) {
	custom, err := listJSON[ToolDefinition](s.db.Model("custom_tool").OrderAsc("name"), "definition")
	if err != nil {
		return nil, err
	}
	result := append([]Tool{}, tools...)
	for _, item := range custom {
		tool := Tool{
			Name:       item.Name,
			Label:      item.Label,
			VersionArg: item.VersionArgs,
		}
		if i := slices.IndexFunc(result, func(entry Tool) bool { return entry.Name == item.Name }); i >= 0 {
			result[i] = tool
		} else {
			result = append(result, tool)
		}
	}
	return result, nil
}

func (s *Studio) findTool(name string) (Tool, error) {
	custom, err := readJSON[ToolDefinition](s.db.Model("custom_tool").Where("name", name), "definition")
	if err == errRecordMissing {
		return findTool(name)
	}
	return Tool{
		Name:       custom.Name,
		Label:      custom.Label,
		VersionArg: custom.VersionArgs,
	}, err
}

var toolNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func (s *Studio) AddTool(item ToolDefinition) error {
	item.Name = strings.ToLower(strings.TrimSpace(item.Name))
	item.Label = strings.TrimSpace(item.Label)
	if !toolNamePattern.MatchString(item.Name) || item.Label == "" || len(item.Label) > 100 {
		return fmt.Errorf("请输入有效的工具标识和显示名称")
	}
	if _, err := findTool(item.Name); err == nil {
		return fmt.Errorf("工具 %s 已存在", item.Name)
	}
	path, err := explicitTool(strings.TrimSpace(item.Path))
	if err != nil {
		return err
	}
	item.Path = ""
	if len(item.VersionArgs) == 0 {
		item.VersionArgs = []string{"--version"}
	}
	data, err := json.Marshal(item)
	if err != nil {
		return err
	}
	err = s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		if _, err := tx.Model("custom_tool").Insert(gdb.Map{"name": item.Name, "definition": string(data)}); err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return fmt.Errorf("工具 %s 已存在", item.Name)
			}
			return err
		}
		return setToolPath(tx, item.Name, path)
	})
	if err == nil {
		s.changed()
	}
	return err
}

func (s *Studio) Tools() ([]Tool, error) {
	catalog, err := s.toolCatalog()
	if err != nil {
		return nil, err
	}
	paths, versions, err := s.toolConfiguration()
	if err != nil {
		return nil, err
	}
	for i, item := range catalog {
		catalog[i] = configuredTool(item, paths, versions[item.Name])
	}
	return catalog, nil
}

func configuredTool(item Tool, paths map[string]string, versions []ToolVersion) Tool {
	item.Configured = paths[item.Name]
	item.Path, _ = resolveTool(item.Name, "", nil, paths)
	item.Presets = toolpreset.Versions(item.Name, runtime.GOOS, runtime.GOARCH)
	item.Versions = append([]ToolVersion{}, versions...)
	for _, version := range versions {
		if version.Path == item.Configured {
			item.DefaultVersion = version.Version
			break
		}
	}
	return item
}

func setToolPath(db modeler, name, path string) error {
	_, err := db.Model("toolchain").OnConflict("name").Save(gdb.Map{"name": name, "path": path})
	return err
}

func (s *Studio) SetTool(name, path string) error {
	if _, err := s.findTool(name); err != nil {
		return err
	}
	path = strings.TrimSpace(path)
	if path == "" {
		_, err := s.db.Model("toolchain").Where("name", name).Delete()
		return err
	}
	resolved, err := explicitTool(path)
	if err != nil {
		return err
	}
	return setToolPath(s.db, name, resolved)
}

func (s *Studio) AddToolVersion(name, version, path string) error {
	if _, err := s.findTool(name); err != nil {
		return err
	}
	version = strings.TrimSpace(version)
	if !versionLabel.MatchString(version) {
		return fmt.Errorf("请输入版本号，例如 1.2.3，最多 64 个字母、数字或版本符号")
	}
	path, err := explicitTool(strings.TrimSpace(path))
	if err != nil {
		return err
	}
	return s.saveToolVersion(name, version, path, false)
}

func (s *Studio) SetToolVersion(name, version string) error {
	if _, err := s.findTool(name); err != nil {
		return err
	}
	return s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		path, err := tx.Model("tool_version").Where("name", name).Where("version", version).Value("path")
		if err != nil {
			return err
		}
		if path.IsNil() {
			return fmt.Errorf("%s %s 尚未配置", name, version)
		}
		if _, err := explicitTool(path.String()); err != nil {
			return err
		}
		return setToolPath(tx, name, path.String())
	})
}

func (s *Studio) saveToolVersion(name, version, path string, managed bool) error {
	return s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		row, err := tx.Model("tool_version").Where("name", name).Where("version", version).One()
		if err != nil {
			return err
		}
		var previous string
		if !row.IsEmpty() {
			previous = row["path"].String()
			if managed != row["managed"].Bool() {
				return fmt.Errorf("%s %s 已通过另一种方式配置", name, version)
			}
			if managed {
				if _, err := explicitTool(previous); err == nil {
					return fmt.Errorf("%s %s 已安装", name, version)
				}
			}
		}
		conflicting, err := tx.Model("tool_version").Where("name", name).Where("path", path).WhereNot("version", version).Value("version")
		if err != nil {
			return err
		}
		if !conflicting.IsNil() {
			return fmt.Errorf("该路径已登记为版本 %s", conflicting.String())
		}
		if _, err := tx.Model("tool_version").OnConflict("name,version").Save(gdb.Map{
			"name": name, "version": version, "path": path, "managed": managed,
		}); err != nil {
			return err
		}
		current, err := tx.Model("toolchain").Where("name", name).Value("path")
		if err != nil {
			return err
		}
		if current.IsNil() || current.String() == previous {
			return setToolPath(tx, name, path)
		}
		return nil
	})
}

func (s *Studio) CheckTool(ctx context.Context, name string) (Tool, error) {
	item, err := s.findTool(name)
	if err != nil {
		return item, err
	}
	paths, versions, err := s.toolConfiguration()
	if err != nil {
		return item, err
	}
	item = configuredTool(item, paths, versions[name])
	item.Path, err = resolveTool(item.Name, "", nil, paths)
	if err != nil {
		return item, err
	}
	item.Version, err = s.detectToolVersion(ctx, item, item.Path, paths, versions)
	return item, err
}

// CheckAllTools probes resolved defaults and every available registered version.
func (s *Studio) CheckAllTools(ctx context.Context) ([]Tool, error) {
	catalog, err := s.toolCatalog()
	if err != nil {
		return nil, err
	}
	paths, versions, err := s.toolConfiguration()
	if err != nil {
		return nil, err
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i := range catalog {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			item := configuredTool(catalog[i], paths, versions[catalog[i].Name])
			type result struct{ version, problem string }
			results := make(map[string]result)
			probe := func(path string) result {
				key := pathKey(path)
				if previous, ok := results[key]; ok {
					return previous
				}
				version, err := s.detectToolVersion(ctx, item, path, paths, versions)
				checked := result{version: version}
				if err != nil {
					checked.problem = err.Error()
				}
				results[key] = checked
				return checked
			}
			if item.Path != "" {
				checked := probe(item.Path)
				item.Version, item.CheckError = checked.version, checked.problem
			}
			for i := range item.Versions {
				version := &item.Versions[i]
				if version.Available {
					checked := probe(version.Path)
					version.DetectedVersion, version.CheckError = checked.version, checked.problem
				}
			}
			catalog[i] = item
		})
	}
	wg.Wait()
	return catalog, ctx.Err()
}

func (s *Studio) detectToolVersion(ctx context.Context, item Tool, path string, paths map[string]string, versions map[string][]ToolVersion) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var output bytes.Buffer
	env, err := toolEnvironment(item.Name, path, nil, paths, versions)
	if err != nil {
		return "", err
	}
	err = process.Run(ctx, path, s.root, item.VersionArg, environmentPairs(env), &output, &output)
	if err != nil {
		return "", fmt.Errorf("版本检测失败: %w", err)
	}
	first, _, _ := strings.Cut(strings.TrimSpace(output.String()), "\n")
	return strings.TrimSpace(first), nil
}

func findTool(name string) (Tool, error) {
	for _, item := range tools {
		if item.Name == name {
			return item, nil
		}
	}
	return Tool{}, fmt.Errorf("未知工具 %s", name)
}

// resolveTool 按工具配置解析可执行文件。优先检查项目路径、显式绝对路径及项目自带的 Maven 或 Gradle 包装脚本，
// 随后使用全局路径和该工具适用的环境查找规则，例如 PATH 或 JAVA_HOME。
func resolveTool(name, dir string, overrides, defaults map[string]string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("请选择或创建一条有效的流水线")
	}
	if path := overrides[name]; path != "" {
		return explicitTool(path)
	}
	if filepath.IsAbs(name) {
		return explicitTool(name)
	}
	if dir != "" {
		var wrapper string
		switch name {
		case "mvn":
			wrapper = "mvnw"
		case "gradle":
			wrapper = "gradlew"
		}
		if wrapper != "" {
			if runtime.GOOS == "windows" {
				wrapper += ".cmd"
				if name == "gradle" {
					wrapper = "gradlew.bat"
				}
			}
			candidate := filepath.Join(dir, wrapper)
			if _, err := os.Lstat(candidate); err == nil {
				return explicitTool(candidate)
			}
		}
	}
	if path := defaults[name]; path != "" {
		return explicitTool(path)
	}
	if name == "npm" || name == "npx" {
		if node := selectedPath("node", overrides, defaults); node != "" {
			if path, err := explicitTool(filepath.Join(filepath.Dir(node), name)); err == nil {
				return path, nil
			}
		}
	}
	if name == "java" && os.Getenv("JAVA_HOME") != "" {
		if path, err := exec.LookPath(filepath.Join(os.Getenv("JAVA_HOME"), "bin", "java")); err == nil {
			return path, nil
		}
	}
	if name == "bash" && runtime.GOOS == "windows" {
		return windowsBash(overrides, defaults)
	}
	if name == "powershell" {
		if path, err := exec.LookPath("pwsh"); err == nil && filepath.IsAbs(path) {
			return path, nil
		}
	}
	if name == "python" && runtime.GOOS == "windows" {
		return windowsPython()
	}
	if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
		return path, nil
	}
	if name == "python" {
		if path, err := exec.LookPath("python3"); err == nil && filepath.IsAbs(path) {
			return path, nil
		}
	}
	return "", fmt.Errorf("未找到 %s，请检查项目或工具链配置", name)
}

func windowsPython() (string, error) {
	aliasDir := filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps")
	dirs := filepath.SplitList(os.Getenv("PATH"))
	var aliases []string
	for _, name := range []string{"python", "python3"} {
		for _, dir := range dirs {
			if !filepath.IsAbs(dir) {
				continue
			}
			path, err := exec.LookPath(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			if !strings.EqualFold(filepath.Clean(dir), aliasDir) {
				return path, nil
			}
			aliases = append(aliases, path)
		}
	}
	// Store installations can also use these aliases. The install-only shortcuts fail with --version.
	for _, path := range aliases {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := process.Run(ctx, path, filepath.Dir(path), []string{"--version"}, nil, io.Discard, io.Discard)
		cancel()
		if err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("未找到可用的 Python，请安装 Python 或在工具链中指定解释器路径")
}

func windowsBash(overrides, defaults map[string]string) (string, error) {
	if path, err := exec.LookPath("bash"); err == nil && filepath.IsAbs(path) {
		dir := filepath.Dir(path)
		windows := os.Getenv("SystemRoot")
		if !strings.EqualFold(dir, filepath.Join(windows, "System32")) && !strings.EqualFold(dir, filepath.Join(windows, "SysWOW64")) {
			return path, nil
		}
	}
	git, err := resolveTool("git", "", overrides, defaults)
	if err == nil {
		root := filepath.Dir(filepath.Dir(git))
		if strings.HasPrefix(strings.ToLower(filepath.Base(root)), "mingw") {
			root = filepath.Dir(root)
		}
		if path, err := explicitTool(filepath.Join(root, "bin", "bash.exe")); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("未找到 Bash，请安装 Git Bash 或在工具链中指定 Bash 路径")
}

func explicitTool(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("工具必须使用绝对路径: %s", path)
	}
	if resolved, err := exec.LookPath(filepath.Clean(path)); err == nil {
		return resolved, nil
	}
	return "", fmt.Errorf("工具路径不可执行: %s", path)
}

func selectedPath(name string, overrides, defaults map[string]string) string {
	if path := overrides[name]; path != "" {
		return path
	}
	return defaults[name]
}

// toolVersionAtPath 根据实际可执行文件路径查找已登记版本，路径键会按平台处理大小写。
func toolVersionAtPath(versions []ToolVersion, path string) string {
	for _, version := range versions {
		if pathKey(version.Path) == pathKey(path) {
			return version.Version
		}
	}
	return ""
}

// availableToolVersion 在已登记版本中查找指定且当前可执行的版本，不可用时返回配置错误。
func availableToolVersion(versions []ToolVersion, name, version string) (ToolVersion, error) {
	index := slices.IndexFunc(versions, func(item ToolVersion) bool { return item.Version == version && item.Available })
	if index < 0 {
		return ToolVersion{}, fmt.Errorf("%s %s 不可用，请在工具链中安装或登记该版本", name, version)
	}
	return versions[index], nil
}

// toolEnvironment 根据步骤固定版本、项目工具和全局配置构造进程环境变量。
// 工具目录按优先级去重后放在系统 PATH 之前，并按所选工具设置 Go 或 Java 所需的环境变量。
func toolEnvironment(name, pinnedPath string, overrides, defaults map[string]string, versions map[string][]ToolVersion) (map[string]string, error) {
	env := make(map[string]string)
	var dirs []string
	seen := make(map[string]bool)
	addDir := func(path string) {
		dir := filepath.Dir(path)
		if key := pathKey(dir); !seen[key] {
			seen[key] = true
			dirs = append(dirs, dir)
		}
	}
	if pinnedPath != "" {
		addDir(pinnedPath)
	}
	// Explicit project choices take priority over global defaults in child processes.
	for _, paths := range []map[string]string{overrides, defaults} {
		for _, key := range slices.Sorted(maps.Keys(paths)) {
			path := paths[key]
			if path == "" || path != selectedPath(key, overrides, defaults) {
				continue
			}
			if resolved, err := explicitTool(path); err == nil {
				addDir(resolved)
			}
		}
	}
	if len(dirs) > 0 {
		if system := os.Getenv("PATH"); system != "" {
			dirs = append(dirs, system)
		}
		env["PATH"] = strings.Join(dirs, string(os.PathListSeparator))
	}
	if toolVersionAtPath(versions["go"], selectedPath("go", overrides, defaults)) != "" {
		env["GOTOOLCHAIN"] = "local"
		env["GOROOT"] = ""
	}
	if name == "mvn" || name == "gradle" || name == "groovy" || toolVersionAtPath(versions["java"], selectedPath("java", overrides, defaults)) != "" {
		javaHome, err := configuredJavaHome(overrides, defaults)
		if err != nil {
			return nil, err
		}
		if javaHome != "" {
			env["JAVA_HOME"] = javaHome
		}
	}
	if len(env) == 0 {
		return nil, nil
	}
	return env, nil
}

// environmentPairs 将计划中的环境变量映射转换成 KEY=VALUE 列表，供进程启动时叠加到继承的环境里。
func environmentPairs(values map[string]string) []string {
	env := make([]string, 0, len(values))
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	return env
}

func configuredJavaHome(overrides, defaults map[string]string) (string, error) {
	path := selectedPath("java", overrides, defaults)
	if path == "" {
		return "", nil
	}
	path, err := explicitTool(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	dir := filepath.Dir(path)
	if !strings.EqualFold(filepath.Base(dir), "bin") {
		return "", fmt.Errorf("配置的 Java 可执行文件必须位于 JDK 的 bin 目录")
	}
	return filepath.Dir(dir), nil
}

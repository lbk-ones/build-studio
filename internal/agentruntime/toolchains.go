package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"build-studio/internal/agentwire"
	"build-studio/internal/toolpreset"
	p "build-studio/pkg/agentprotocol"
)

type installedTool struct {
	p.ToolRef
	Executable string `json:"executable"`
	SHA256     string `json:"sha256"`
}

var defaultTools = []string{"act", "bash", "cargo", "cmake", "docker", "dotnet", "flutter", "git", "go", "gradle",
	"groovy", "helm", "java", "javac", "kind", "kubectl", "kustomize", "make", "mvn", "node", "npm", "npx", "pnpm", "powershell", "pwsh", "python", "python3", "rustc", "task",
	"wails", "wails3", "yarn"}

func (r *Runtime) capabilities() p.Capabilities {
	result := p.Capabilities{Platform: r.platform(), Resources: r.resources(), Executors: []string{"process", "archive"},
		Plugins: []p.ToolRef{}, MaxConcurrency: r.config.MaxConcurrency,
		AuthorizedDirectories: slices.Sorted(maps.Keys(r.config.Directories)), Toolchains: []p.ToolRef{}, ToolPresets: true}
	result.Shell = &p.ShellPolicy{Enabled: r.config.Shell.Enabled, Native: r.config.Shell.nativeEnabled(), AllowlistEnabled: &r.config.Shell.AllowlistEnabled}
	result.Database = r.config.Database.policy()
	if r.config.Shell.Enabled && r.config.Shell.AllowlistEnabled {
		result.Shell.Commands = slices.Sorted(maps.Keys(r.config.Shell.Allowlist))
	}
	names := append(slices.Clone(defaultTools), r.config.SystemTools...)
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		if p.ValidLabel(name) {
			if _, err := systemTool(name); err == nil {
				result.Toolchains = append(result.Toolchains, p.ToolRef{Name: name})
			}
		}
	}
	tools, _ := os.ReadDir(filepath.Join(r.root, "toolchains"))
	for _, tool := range tools {
		if !tool.IsDir() || !p.ValidLabel(tool.Name()) {
			continue
		}
		versions, _ := os.ReadDir(filepath.Join(r.root, "toolchains", tool.Name()))
		for _, version := range versions {
			if version.IsDir() && p.ValidToolVersion(version.Name()) {
				ref := p.ToolRef{Name: tool.Name(), Version: version.Name()}
				if _, err := r.managedTool(ref); err == nil {
					result.Toolchains = append(result.Toolchains, ref)
				}
			}
		}
	}
	available := make(map[string]bool, len(result.Toolchains))
	for _, ref := range result.Toolchains {
		if ref.Version == "" {
			available[ref.Name] = true
		}
	}
	for _, alias := range slices.Sorted(maps.Keys(bundledTools)) {
		if available[alias] {
			continue
		}
		if _, err := r.defaultTool(alias); err == nil {
			result.Toolchains = append(result.Toolchains, p.ToolRef{Name: alias})
		}
	}
	return result
}

func systemTool(name string) (string, error) {
	if name == "powershell" {
		if file, err := exec.LookPath("pwsh"); err == nil {
			return file, nil
		}
	}
	file, err := exec.LookPath(name)
	if err != nil && name == "python" && runtime.GOOS != "windows" {
		file, err = exec.LookPath("python3")
	}
	return file, err
}

var bundledTools = map[string]string{"npm": "node", "npx": "node", "javac": "java"}

func (r *Runtime) defaultTool(name string) (string, error) {
	file, err := systemTool(name)
	if err == nil {
		return file, nil
	}
	if !p.ValidLabel(name) {
		return "", err
	}
	if parent := bundledTools[name]; parent != "" {
		if binary, lookupErr := r.defaultManagedTool(parent); lookupErr == nil {
			suffix := ""
			if runtime.GOOS == "windows" {
				suffix = ".exe"
				if parent == "node" {
					suffix = ".cmd"
				}
			}
			if file := filepath.Join(filepath.Dir(binary), name+suffix); regularFile(file) {
				return file, nil
			}
		}
	}
	return r.defaultManagedTool(name)
}

func (r *Runtime) defaultManagedTool(name string) (string, error) {
	return r.matchManagedTool(name, nil)
}

func (r *Runtime) matchManagedTool(name string, accept func(version, file string) bool) (string, error) {
	find := func(version string) string {
		file, err := r.managedTool(p.ToolRef{Name: name, Version: version})
		if err != nil || (accept != nil && !accept(version, file)) {
			return ""
		}
		return file
	}
	// Prefer the catalog's current recommended version before scanning manually installed versions.
	for _, version := range toolpreset.Versions(name, runtime.GOOS, runtime.GOARCH) {
		if file := find(version); file != "" {
			return file, nil
		}
	}
	versions, _ := os.ReadDir(filepath.Join(r.root, "toolchains", name))
	for i := len(versions) - 1; i >= 0; i-- {
		if versions[i].IsDir() {
			if file := find(versions[i].Name()); file != "" {
				return file, nil
			}
		}
	}
	return "", fmt.Errorf("Agent 上没有可用的工具 %s", name)
}

func regularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (r *Runtime) removeTool(ref p.ToolRef) error {
	if !p.ValidLabel(ref.Name) || !p.ValidToolVersion(ref.Version) {
		return fmt.Errorf("invalid toolchain release")
	}
	parent := filepath.Join(r.root, "toolchains", ref.Name)
	if _, err := os.Stat(parent); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	unlock, err := lockRoot(filepath.Join(parent, ref.Version+".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	target := filepath.Join(parent, ref.Version)
	tombstone := filepath.Join(parent, ".remove-"+p.ID())
	r.mu.Lock()
	if r.inUse[ref] > 0 {
		r.mu.Unlock()
		return fmt.Errorf("toolchain version is in use")
	}
	err = os.Rename(target, tombstone)
	r.mu.Unlock()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.RemoveAll(tombstone)
}

func (r *Runtime) managedTool(ref p.ToolRef) (string, error) {
	if !p.ValidLabel(ref.Name) || !p.ValidToolVersion(ref.Version) {
		return "", fmt.Errorf("invalid toolchain identifier")
	}
	dir := filepath.Join(r.root, "toolchains", ref.Name, ref.Version)
	var manifest installedTool
	if err := agentwire.ReadJSON(filepath.Join(dir, ".buildstudio-tool.json"), &manifest); err != nil {
		return "", err
	}
	if manifest.ToolRef != ref {
		return "", fmt.Errorf("toolchain manifest does not match installed path")
	}
	return packageBinary(dir, manifest.Executable)
}

func packageBinary(dir, executable string) (string, error) {
	relative, ok := agentwire.LocalPath(executable)
	if !ok || relative == "." {
		return "", fmt.Errorf("invalid package executable path")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Stat(relative)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("package executable not found: %s", executable)
	}
	return filepath.Join(dir, relative), nil
}

func (r *Runtime) resolveTool(name, version, cwd string, requirements []p.ToolRef) (string, []string, error) {
	if version != "" {
		if !slices.Contains(requirements, p.ToolRef{Name: name, Version: version}) {
			return "", nil, fmt.Errorf("missing toolchain specification for %s %s", name, version)
		}
	}
	var bins, env []string
	var executable string
	javaConfigured := false
	nodeConfigured := false
	gitConfigured := name == "git"
	for _, ref := range requirements {
		if ref.Version == "" || ref.Name == name && ref.Version != version && version != "" {
			continue
		}
		if ref.Name == "git" {
			gitConfigured = true
		}
		// Different pinned releases of another tool do not override one another.
		ambiguous := false
		if ref.Name != name {
			for _, other := range requirements {
				ambiguous = ambiguous || other.Name == ref.Name && other.Version != ref.Version
			}
		}
		if ambiguous {
			continue
		}
		file, err := r.managedTool(ref)
		if err != nil {
			return "", nil, fmt.Errorf("toolchain %s %s: %w", ref.Name, ref.Version, err)
		}
		bin := filepath.Dir(file)
		if !slices.Contains(bins, bin) {
			bins = append(bins, bin)
		}
		if ref.Name == name && ref.Version == version {
			executable = file
		}
		if ref.Name == "node" {
			nodeConfigured = true
		}
		if ref.Name == "java" || ref.Name == "jdk" {
			javaConfigured = true
			env = append(env, "JAVA_HOME="+filepath.Dir(bin))
		}
	}
	if executable == "" {
		var err error
		if strings.ContainsAny(name, "/\\") {
			executable, err = packageBinary(cwd, strings.TrimPrefix(name, "./"))
		} else {
			executable, err = systemTool(name)
			if err != nil {
				executable, err = r.defaultTool(name)
				if err == nil {
					bins = append(bins, filepath.Dir(executable))
				}
			}
		}
		if err != nil {
			return "", nil, err
		}
	}
	if !nodeConfigured && (name == "pnpm" || name == "yarn") {
		if _, err := systemTool("node"); err != nil {
			if node, err := r.defaultManagedTool("node"); err == nil {
				bins = append(bins, filepath.Dir(node))
			}
		}
	}
	if !javaConfigured && os.Getenv("JAVA_HOME") == "" && (name == "mvn" || name == "gradle" || name == "groovy") {
		if _, err := systemTool("java"); err != nil {
			if java, err := r.defaultManagedTool("java"); err == nil {
				bin := filepath.Dir(java)
				bins = append(bins, bin)
				env = append(env, "JAVA_HOME="+filepath.Dir(bin))
			}
		}
	}
	// Build scripts and tools such as Go and Flutter also invoke Git by name.
	if !gitConfigured {
		if _, err := systemTool("git"); err != nil {
			if git, err := r.defaultManagedTool("git"); err == nil {
				bins = append(bins, filepath.Dir(git))
			}
		}
	}
	if len(bins) != 0 {
		env = append(env, "PATH="+strings.Join(append(bins, os.Getenv("PATH")), string(os.PathListSeparator)))
	}
	return executable, env, nil
}

func (r *Runtime) installTool(parent context.Context, owner *controller, spec p.ToolSpec, report agentwire.ToolProgress) (string, error) {
	if !p.ValidLabel(spec.Name) || !p.ValidToolVersion(spec.Version) || spec.Platform != runtime.GOOS+"-"+runtime.GOARCH {
		return "", fmt.Errorf("invalid toolchain install specification")
	}
	var release toolpreset.Release
	digest := spec.SHA256
	if spec.Preset {
		var ok bool
		release, ok = toolpreset.Resolve(spec.Name, spec.Version, runtime.GOOS, runtime.GOARCH)
		if !ok || spec.Package != nil || spec.DownloadURL != "" || spec.VerifyCommand != "" {
			return "", fmt.Errorf("当前 Agent 平台没有 %s %s 的安装预设", spec.Name, spec.Version)
		}
		spec.Executable = release.Executable
		if spec.Name == "git" {
			spec.VerifyCommand, spec.VerifyArguments = spec.Executable, []string{"--version"}
		}
	} else {
		if spec.Package != nil {
			digest = spec.Package.SHA256
		}
		if !p.ValidSHA(digest) || (spec.Package == nil) == (spec.DownloadURL == "") ||
			(spec.InstallType != "zip" && spec.InstallType != "tar.gz" && spec.InstallType != "archive") ||
			(spec.VerifyCommand != "" && spec.VerifyCommand != spec.Executable && spec.VerifyCommand != spec.Name) {
			return "", fmt.Errorf("invalid toolchain package specification")
		}
	}
	parentDir := filepath.Join(r.root, "toolchains", spec.Name)
	if err := os.MkdirAll(parentDir, 0700); err != nil {
		return "", err
	}
	unlock, err := lockRoot(filepath.Join(parentDir, spec.Version+".lock"))
	if err != nil {
		return "", err
	}
	defer unlock()
	target := filepath.Join(parentDir, spec.Version)
	var installed installedTool
	err = agentwire.ReadJSON(filepath.Join(target, ".buildstudio-tool.json"), &installed)
	if err == nil {
		if !spec.Preset && (installed.SHA256 != digest || installed.Executable != spec.Executable) {
			return "", fmt.Errorf("installed toolchain version has different content")
		}
		return r.managedTool(spec.ToolRef)
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	tmp, err := os.MkdirTemp(parentDir, ".install-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	dest := filepath.Join(tmp, "files")
	if err := os.Mkdir(dest, 0700); err != nil {
		return "", err
	}
	if spec.Preset {
		digest, err = r.installPreset(ctx, dest, spec.Version, release, report)
	} else {
		err = unpackToolPackage(ctx, owner, spec, digest, tmp, dest, report)
	}
	if err != nil {
		return "", err
	}
	binary, err := packageBinary(dest, spec.Executable)
	if err != nil {
		return "", err
	}
	if spec.VerifyCommand != "" {
		report.Step(p.ToolVerifying, 0, 0)
		verify, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		if err := r.runCommand(verify, binary, dest, spec.VerifyArguments, nil, nil, nil, nil); err != nil {
			return "", fmt.Errorf("toolchain verification command failed: %w", err)
		}
	}
	installed = installedTool{ToolRef: spec.ToolRef, Executable: spec.Executable, SHA256: digest}
	if err := agentwire.WriteJSON(filepath.Join(dest, ".buildstudio-tool.json"), installed); err != nil {
		return "", err
	}
	if err := os.Rename(dest, target); err != nil {
		return "", err
	}
	return r.managedTool(spec.ToolRef)
}

func unpackToolPackage(ctx context.Context, owner *controller, spec p.ToolSpec, digest, tmp, dest string, report agentwire.ToolProgress) error {
	archive := filepath.Join(tmp, "download")
	var err error
	zipped := spec.InstallType == "zip"
	if spec.Package != nil {
		archive, err = owner.incomingFile(*spec.Package)
		if spec.InstallType == "archive" {
			zipped = strings.HasSuffix(strings.ToLower(spec.Package.FileName), ".zip")
		}
	} else {
		err = downloadExternalTool(ctx, spec.DownloadURL, digest, archive, report)
		if spec.InstallType == "archive" {
			zipped = strings.HasSuffix(strings.ToLower(spec.DownloadURL), ".zip")
		}
	}
	if err != nil {
		return err
	}
	report.Step(p.ToolInstalling, 0, 0)
	return agentwire.UnpackTool(ctx, archive, dest, zipped)
}

func (r *Runtime) installPreset(ctx context.Context, dir, version string, release toolpreset.Release, report agentwire.ToolProgress) (string, error) {
	run := func(ctx context.Context, executable, dir string, args, env []string, stdout, stderr io.Writer) error {
		return r.runCommand(ctx, executable, dir, args, env, nil, stdout, stderr)
	}
	switch {
	case release.FlutterRevision != "":
		report.Step(p.ToolInstalling, 0, 0)
		git, err := r.defaultTool("git")
		if err != nil {
			return "", fmt.Errorf("安装 Flutter 需要先在 Agent 上配置 Git")
		}
		env := []string{"PATH=" + filepath.Dir(git) + string(os.PathListSeparator) + os.Getenv("PATH")}
		return "", toolpreset.InstallFlutter(ctx, dir, version, release, git, env, run)
	case release.GoPackage != "":
		report.Step(p.ToolInstalling, 0, 0)
		goPath, err := r.defaultTool("go")
		if err != nil {
			return "", fmt.Errorf("请先在 Agent 上安装 Go，再安装 Wails")
		}
		return "", toolpreset.InstallGoCommand(ctx, dir, goPath, release, run)
	default:
		return toolpreset.InstallArchive(ctx, dir, release, report)
	}
}

func downloadExternalTool(ctx context.Context, address, digest, archive string, report agentwire.ToolProgress) error {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return fmt.Errorf("authorized toolchain download requires HTTPS")
	}
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || req.URL.Host != parsed.Host || len(via) > 5 {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	report.Step(p.ToolDownloading, 0, 0)
	return agentwire.RetryTransfer(ctx, func(requestCtx context.Context) error {
		req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, address, nil)
		if err != nil {
			return err
		}
		result, err := client.Do(req)
		if err != nil {
			return err
		}
		defer result.Body.Close()
		if result.StatusCode != http.StatusOK || result.ContentLength > agentwire.FileLimit {
			return fmt.Errorf("invalid download response: HTTP %d", result.StatusCode)
		}
		f, err := os.OpenFile(archive, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		n, err := agentwire.CopyToolDownload(f, io.LimitReader(result.Body, agentwire.FileLimit+1), result.ContentLength, report)
		if err := errors.Join(err, f.Close()); err != nil || n > agentwire.FileLimit {
			return fmt.Errorf("invalid toolchain package size or stream: %v", err)
		}
		report.Step(p.ToolVerifying, 0, 0)
		_, actual, err := agentwire.Digest(requestCtx, archive)
		if err != nil || actual != digest {
			return fmt.Errorf("toolchain package checksum mismatch")
		}
		return nil
	})
}

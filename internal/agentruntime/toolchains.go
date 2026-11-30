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
	p "build-studio/pkg/agentprotocol"
)

type installedTool struct {
	p.ToolRef
	Executable string `json:"executable"`
	SHA256     string `json:"sha256"`
}

var defaultTools = []string{"act", "bash", "cargo", "cmake", "docker", "dotnet", "flutter", "git", "go", "gradle",
	"groovy", "java", "javac", "make", "mvn", "node", "npm", "pnpm", "powershell", "pwsh", "python", "python3", "rustc", "task",
	"wails", "wails3", "yarn"}

func (r *Runtime) capabilities() p.Capabilities {
	result := p.Capabilities{Platform: r.platform(), Resources: r.resources(), Executors: []string{"process", "archive"},
		Plugins: []p.ToolRef{}, MaxConcurrency: r.config.MaxConcurrency,
		AuthorizedDirectories: slices.Sorted(maps.Keys(r.config.Directories)), Toolchains: []p.ToolRef{}}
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
			if version.IsDir() && p.ValidLabel(version.Name()) {
				ref := p.ToolRef{Name: tool.Name(), Version: version.Name()}
				if _, err := r.managedTool(ref); err == nil {
					result.Toolchains = append(result.Toolchains, ref)
				}
			}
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

func (r *Runtime) removeTool(ref p.ToolRef) error {
	if !p.ValidLabel(ref.Name) || !p.ValidLabel(ref.Version) {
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
	if !p.ValidLabel(ref.Name) || !p.ValidLabel(ref.Version) {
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
	for _, ref := range requirements {
		if ref.Version == "" || ref.Name == name && ref.Version != version && version != "" {
			continue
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
		if ref.Name == "java" || ref.Name == "jdk" {
			env = append(env, "JAVA_HOME="+filepath.Dir(bin))
		}
	}
	if len(bins) != 0 {
		env = append(env, "PATH="+strings.Join(append(bins, os.Getenv("PATH")), string(os.PathListSeparator)))
	}
	if executable != "" {
		return executable, env, nil
	}
	if strings.ContainsAny(name, "/\\") {
		name = strings.TrimPrefix(name, "./")
		file, err := packageBinary(cwd, name)
		return file, env, err
	}
	file, err := systemTool(name)
	return file, env, err
}

func (r *Runtime) installTool(parent context.Context, spec p.ToolSpec) (string, error) {
	if !p.ValidLabel(spec.Name) || !p.ValidLabel(spec.Version) || spec.Platform != runtime.GOOS+"-"+runtime.GOARCH ||
		(spec.InstallType != "zip" && spec.InstallType != "tar.gz" && spec.InstallType != "archive") ||
		spec.VerifyCommand != "" && spec.VerifyCommand != spec.Executable && spec.VerifyCommand != spec.Name {
		return "", fmt.Errorf("invalid toolchain install specification")
	}
	digest := spec.SHA256
	if spec.Package != nil {
		digest = spec.Package.SHA256
	}
	if !p.ValidSHA(digest) || (spec.Package == nil) == (spec.DownloadURL == "") {
		return "", fmt.Errorf("toolchain package must have one source and a SHA-256 digest")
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
		if installed.SHA256 != digest || installed.Executable != spec.Executable {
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
	archive := filepath.Join(tmp, "download")
	zipped := spec.InstallType == "zip"
	if spec.Package != nil {
		archive, err = r.incomingFile(*spec.Package)
		if spec.InstallType == "archive" {
			zipped = strings.HasSuffix(strings.ToLower(spec.Package.FileName), ".zip")
		}
	} else {
		err = downloadExternalTool(ctx, spec.DownloadURL, digest, archive)
		if spec.InstallType == "archive" {
			zipped = strings.HasSuffix(strings.ToLower(spec.DownloadURL), ".zip")
		}
	}
	if err != nil {
		return "", err
	}
	dest := filepath.Join(tmp, "files")
	if err := os.Mkdir(dest, 0700); err != nil {
		return "", err
	}
	if err := agentwire.UnpackTool(ctx, archive, dest, zipped); err != nil {
		return "", err
	}
	binary, err := packageBinary(dest, spec.Executable)
	if err != nil {
		return "", err
	}
	if spec.VerifyCommand != "" {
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

func downloadExternalTool(ctx context.Context, address, digest, archive string) error {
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
		n, err := io.Copy(f, io.LimitReader(result.Body, agentwire.FileLimit+1))
		if err := errors.Join(err, f.Close()); err != nil || n > agentwire.FileLimit {
			return fmt.Errorf("invalid toolchain package size or stream: %v", err)
		}
		_, actual, err := agentwire.Digest(requestCtx, archive)
		if err != nil || actual != digest {
			return fmt.Errorf("toolchain package checksum mismatch")
		}
		return nil
	})
}

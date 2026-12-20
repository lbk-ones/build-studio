package toolpreset

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

type Runner func(context.Context, string, string, []string, []string, io.Writer, io.Writer) error

const maxToolDownload = 1 << 30

var toolHTTPClient = &http.Client{
	Timeout: 5 * time.Minute,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) >= 10 {
			return fmt.Errorf("工具下载重定向无效")
		}
		return nil
	},
}

func InstallFlutter(ctx context.Context, dir, version string, release Release, git string, env []string, run Runner) error {
	var output bytes.Buffer
	gitEnv := []string{"GIT_TERMINAL_PROMPT=0"}
	args := []string{"clone", "--quiet", "--depth", "1", "--branch", version}
	if runtime.GOOS == "windows" {
		args = append(args, "--config", "core.longpaths=true")
	}
	args = append(args, "--", "https://github.com/flutter/flutter.git", "flutter")
	if err := run(ctx, git, dir, args, gitEnv, &output, &output); err != nil {
		return fmt.Errorf("下载 Flutter 源码失败: %w\n%s", err, strings.TrimSpace(output.String()))
	}
	output.Reset()
	sdk := filepath.Join(dir, "flutter")
	if err := run(ctx, git, sdk, []string{"rev-parse", "HEAD"}, gitEnv, &output, &output); err != nil {
		return fmt.Errorf("读取 Flutter SDK 版本失败: %w", err)
	}
	if strings.TrimSpace(output.String()) != release.FlutterRevision {
		return fmt.Errorf("Flutter %s 的 Git 提交与官方发布记录不符", version)
	}
	output.Reset()
	runner := filepath.Join(dir, filepath.FromSlash(release.Executable))
	env = append(env, "FLUTTER_SUPPRESS_ANALYTICS=true", "CI=true")
	if err := run(ctx, runner, sdk, []string{"--version"}, env, &output, &output); err != nil {
		return fmt.Errorf("初始化 Flutter SDK 失败: %w\n%s", err, tailOutput(output.String()))
	}
	return nil
}

func InstallGoCommand(ctx context.Context, dir, goPath string, release Release, run Runner) error {
	var output bytes.Buffer
	err := run(ctx, goPath, dir, []string{"install", release.GoPackage}, []string{
		"GOBIN=" + dir, "GOTOOLCHAIN=auto", "GOROOT=", "GOFLAGS=", "GO111MODULE=on", "GOWORK=off",
		"GOOS=" + runtime.GOOS, "GOARCH=" + runtime.GOARCH,
	}, &output, &output)
	if err != nil {
		return fmt.Errorf("Go 安装失败 · %w\n%s", err, tailOutput(output.String()))
	}
	return nil
}

func tailOutput(value string) string {
	value = strings.TrimSpace(value)
	return value[max(0, len(value)-3000):]
}

func expectedChecksum(ctx context.Context, release Release, filename string, size int) ([]byte, error) {
	if encoded, ok := strings.CutPrefix(release.Checksum, "sha256:"); ok {
		want, err := hex.DecodeString(encoded)
		if err != nil || len(want) != size {
			return nil, fmt.Errorf("安装包校验值无效：%s", filename)
		}
		return want, nil
	}
	if encoded, ok := strings.CutPrefix(release.Checksum, "sha512-"); ok {
		want, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(want) != size {
			return nil, fmt.Errorf("安装包校验值无效：%s", filename)
		}
		return want, nil
	}
	checksum, err := fetchTool(ctx, release.Checksum)
	if err != nil {
		return nil, err
	}
	defer checksum.Body.Close()
	return archiveChecksum(checksum.Body, filename, size)
}

func InstallArchive(ctx context.Context, dir string, release Release, report agentwire.ToolProgress) (string, error) {
	report.Step(p.ToolDownloading, 0, 0)
	sha := sha256.New()
	var digest hash.Hash = sha
	if strings.HasSuffix(release.Checksum, ".sha512") || strings.HasPrefix(release.Checksum, "sha512-") {
		digest = sha512.New()
	}
	filename := path.Base(release.URL)
	want, err := expectedChecksum(ctx, release, filename, digest.Size())
	if err != nil {
		return "", err
	}
	archive, err := os.CreateTemp(dir, ".download-")
	if err != nil {
		return "", err
	}
	defer os.Remove(archive.Name())
	body, err := fetchTool(ctx, release.URL)
	if err != nil {
		archive.Close()
		return "", err
	}
	defer body.Body.Close()
	writer := io.MultiWriter(archive, digest)
	if digest != sha {
		writer = io.MultiWriter(writer, sha)
	}
	size, copyErr := agentwire.CopyToolDownload(writer, io.LimitReader(body.Body, maxToolDownload+1), body.ContentLength, report)
	if err := errors.Join(copyErr, archive.Close()); err != nil {
		return "", err
	}
	report.Step(p.ToolVerifying, 0, 0)
	if size > maxToolDownload || !bytes.Equal(digest.Sum(nil), want) {
		return "", fmt.Errorf("下载文件超出大小限制或校验失败：%s", filename)
	}
	report.Step(p.ToolInstalling, 0, 0)
	if err := agentwire.UnpackTool(ctx, archive.Name(), dir, strings.HasSuffix(filename, ".zip")); err != nil {
		return "", err
	}
	if release.NodeEntry != "" {
		if err := installNodeLauncher(dir, release); err != nil {
			return "", err
		}
	}
	if release.gitLauncher {
		if err := installGitLauncher(dir); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(sha.Sum(nil)), nil
}

// Unix dugite binaries use /libexec/git-core by default. Resolve the bundled
// helpers and templates at invocation time, after the install directory moves.
func installGitLauncher(dir string) error {
	binary := filepath.Join(dir, "bin", "git")
	if err := os.Rename(binary, binary+".real"); err != nil {
		return err
	}
	return writeLauncher(binary, `#!/bin/sh
root=$(CDPATH= cd -- "${0%/*}/.." && pwd) || exit 1
export GIT_EXEC_PATH="$root/libexec/git-core"
export GIT_TEMPLATE_DIR="${GIT_TEMPLATE_DIR:-$root/share/git-core/templates}"
if [ -f "$root/ssl/cacert.pem" ]; then
    export PREFIX="$root"
    export GIT_SSL_CAINFO="${GIT_SSL_CAINFO:-$root/ssl/cacert.pem}"
fi
exec "$root/bin/git.real" "$@"
`)
}

// The Agent moves the whole directory after verification. Resolve the script
// relative to the launcher and use the Node selected for the build at runtime.
func installNodeLauncher(dir string, release Release) error {
	entry := filepath.FromSlash(release.NodeEntry)
	if info, err := os.Stat(filepath.Join(dir, entry)); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("安装包缺少入口文件 %s", release.NodeEntry)
	}
	script := "#!/bin/sh\nexec node \"${0%/*}/" + release.NodeEntry + "\" \"$@\"\n"
	if strings.HasSuffix(release.Executable, ".cmd") {
		script = "@echo off\r\nsetlocal\r\nset \"NoDefaultCurrentDirectoryInExePath=1\"\r\nnode.exe \"%~dp0" + entry + "\" %*\r\n"
	}
	return writeLauncher(filepath.Join(dir, release.Executable), script)
}

func writeLauncher(filename, script string) error {
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if err != nil {
		return err
	}
	_, err = file.WriteString(script)
	return errors.Join(err, file.Close())
}

func fetchTool(ctx context.Context, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := toolHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("下载 %s 失败（HTTP %d）", path.Base(req.URL.Path), resp.StatusCode)
	}
	return resp, nil
}

func archiveChecksum(r io.Reader, filename string, size int) ([]byte, error) {
	scanner := bufio.NewScanner(io.LimitReader(r, 1<<20))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 || (len(fields) > 1 && strings.TrimPrefix(fields[len(fields)-1], "*") != filename) {
			continue
		}
		if digest, err := hex.DecodeString(fields[0]); err == nil && len(digest) == size {
			return digest, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("未找到 %s 的校验值", filename)
}

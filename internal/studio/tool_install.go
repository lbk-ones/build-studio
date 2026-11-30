package studio

import (
	"bufio"
	"build-studio/internal/agentwire"
	"build-studio/internal/process"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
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
	"slices"
	"strings"
	"time"
)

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

func (s *Studio) InstallToolVersions(ctx context.Context, name string, requested []string) error {
	item, err := findTool(name)
	if err != nil {
		return err
	}
	presets := presetVersions(name)
	if len(requested) == 0 {
		return fmt.Errorf("请选择要安装的版本")
	}
	for _, version := range requested {
		if !slices.Contains(presets, version) {
			return fmt.Errorf("当前平台没有 %s %s 的安装预设", item.Label, version)
		}
	}
	s.mu.Lock()
	if s.closed || s.restarting || s.toolInstalls[name] != nil {
		s.mu.Unlock()
		return fmt.Errorf("%s 无法开始安装，应用正在退出或该工具正在安装", item.Label)
	}
	ctx, cancel := context.WithCancel(ctx)
	s.toolInstalls[name] = cancel
	s.wg.Add(1)
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.toolInstalls, name)
		s.mu.Unlock()
		s.wg.Done()
	}()

	paths, installed, err := s.toolConfiguration()
	if err != nil {
		return err
	}
	var failures []error
	for _, version := range presets {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !slices.Contains(requested, version) {
			continue
		}
		index := slices.IndexFunc(installed[name], func(item ToolVersion) bool { return item.Version == version })
		if index >= 0 {
			if installed[name][index].Available {
				continue
			}
			if !installed[name][index].Managed {
				failures = append(failures, fmt.Errorf("%s %s 的本地路径不可用，请重新登记", item.Label, version))
				continue
			}
		}
		if err := s.installToolVersion(ctx, name, version, paths); err != nil {
			failures = append(failures, fmt.Errorf("%s %s · %w", item.Label, version, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Studio) CancelToolInstall(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancel := s.toolInstalls[name]; cancel != nil {
		cancel()
	}
}

func (s *Studio) installToolVersion(ctx context.Context, name, version string, paths map[string]string) error {
	parent := filepath.Join(s.root, "tools", name)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(parent, version+"-")
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(dir)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 12*time.Minute)
	defer cancel()
	release := presetRelease(name, version)
	if name == "flutter" {
		err = installFlutter(ctx, dir, version, release.executable, paths)
	} else if release.goPackage != "" {
		err = installGoCommand(ctx, dir, release.goPackage, paths)
	} else {
		err = downloadTool(ctx, dir, release)
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	executable, err := explicitTool(filepath.Join(dir, filepath.FromSlash(release.executable)))
	if err != nil {
		return err
	}
	if err := s.saveToolVersion(name, version, executable, true); err != nil {
		return err
	}
	complete = true
	return nil
}

func installFlutter(ctx context.Context, dir, version, executable string, paths map[string]string) error {
	index := slices.IndexFunc(flutterStable, func(release struct{ version, revision string }) bool {
		return release.version == version
	})
	if index < 0 {
		return fmt.Errorf("没有 Flutter %s 的安装预设", version)
	}
	git, err := resolveTool("git", "", nil, paths)
	if err != nil {
		return fmt.Errorf("安装 Flutter 需要 Git，请先在工具链中配置 Git")
	}
	var output bytes.Buffer
	gitEnv := []string{"GIT_TERMINAL_PROMPT=0"}
	args := []string{"clone", "--quiet", "--depth", "1", "--branch", version}
	if runtime.GOOS == "windows" {
		args = append(args, "--config", "core.longpaths=true")
	}
	args = append(args, "--", "https://github.com/flutter/flutter.git", "flutter")
	err = process.Run(ctx, git, dir, args, gitEnv, &output, &output)
	if err != nil {
		return fmt.Errorf("下载 Flutter 源码失败: %w\n%s", err, strings.TrimSpace(output.String()))
	}
	output.Reset()
	sdk := filepath.Join(dir, "flutter")
	if err := process.Run(ctx, git, sdk, []string{"rev-parse", "HEAD"}, gitEnv, &output, &output); err != nil {
		return fmt.Errorf("读取 Flutter SDK 版本失败: %w", err)
	}
	if strings.TrimSpace(output.String()) != flutterStable[index].revision {
		return fmt.Errorf("Flutter %s 的 Git 提交与官方发布记录不符", version)
	}
	output.Reset()
	env, err := toolEnvironment("flutter", git, nil, paths, nil)
	if err != nil {
		return err
	}
	if env == nil {
		env = make(map[string]string)
	}
	env["FLUTTER_SUPPRESS_ANALYTICS"] = "true"
	env["CI"] = "true"
	runner := filepath.Join(dir, filepath.FromSlash(executable))
	if err := process.Run(ctx, runner, sdk, []string{"--version"}, environmentPairs(env), &output, &output); err != nil {
		message := strings.TrimSpace(output.String())
		if len(message) > 3000 {
			message = message[len(message)-3000:]
		}
		return fmt.Errorf("初始化 Flutter SDK 失败: %w\n%s", err, message)
	}
	return nil
}

func installGoCommand(ctx context.Context, dir, pkg string, paths map[string]string) error {
	goPath, err := resolveTool("go", "", nil, paths)
	if err != nil {
		return fmt.Errorf("安装需要 Go，请先在工具链中配置 Go")
	}
	var output bytes.Buffer
	err = process.Run(ctx, goPath, dir, []string{"install", pkg}, []string{
		"GOBIN=" + dir, "GOTOOLCHAIN=auto", "GOROOT=", "GOFLAGS=", "GO111MODULE=on", "GOWORK=off",
		"GOOS=" + runtime.GOOS, "GOARCH=" + runtime.GOARCH,
	}, &output, &output)
	if err != nil {
		message := strings.TrimSpace(output.String())
		if len(message) > 3000 {
			message = message[len(message)-3000:]
		}
		return fmt.Errorf("Go 安装失败 · %w\n%s", err, message)
	}
	return nil
}

func downloadTool(ctx context.Context, dir string, release toolRelease) error {
	checksum, err := fetchTool(ctx, release.checksum)
	if err != nil {
		return err
	}
	defer checksum.Close()
	var digest hash.Hash = sha256.New()
	if strings.HasSuffix(release.checksum, ".sha512") {
		digest = sha512.New()
	}
	filename := path.Base(release.url)
	want, err := archiveChecksum(checksum, filename, digest.Size())
	if err != nil {
		return err
	}
	archive, err := os.CreateTemp(dir, ".download-")
	if err != nil {
		return err
	}
	defer os.Remove(archive.Name())
	body, err := fetchTool(ctx, release.url)
	if err != nil {
		archive.Close()
		return err
	}
	defer body.Close()
	size, copyErr := io.Copy(io.MultiWriter(archive, digest), io.LimitReader(body, maxToolDownload+1))
	if err := errors.Join(copyErr, archive.Close()); err != nil {
		return err
	}
	if size > maxToolDownload || !bytes.Equal(digest.Sum(nil), want) {
		return fmt.Errorf("下载文件超出大小限制或校验失败：%s", filename)
	}
	return agentwire.UnpackTool(ctx, archive.Name(), dir, strings.HasSuffix(filename, ".zip"))
}

func fetchTool(ctx context.Context, address string) (io.ReadCloser, error) {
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
	return resp.Body, nil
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

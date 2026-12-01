package studio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"build-studio/internal/process"
	"build-studio/internal/toolpreset"
)

func (s *Studio) InstallToolVersions(ctx context.Context, name string, requested []string) error {
	item, err := findTool(name)
	if err != nil {
		return err
	}
	presets := toolpreset.Versions(name, runtime.GOOS, runtime.GOARCH)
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
	release, ok := toolpreset.Resolve(name, version, runtime.GOOS, runtime.GOARCH)
	if !ok {
		return fmt.Errorf("当前平台没有 %s %s 的安装预设", name, version)
	}
	err = installLocalPreset(ctx, dir, version, release, paths)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	executable, err := explicitTool(filepath.Join(dir, filepath.FromSlash(release.Executable)))
	if err != nil {
		return err
	}
	if err := s.saveToolVersion(name, version, executable, true); err != nil {
		return err
	}
	complete = true
	return nil
}

func installLocalPreset(ctx context.Context, dir, version string, release toolpreset.Release, paths map[string]string) error {
	switch {
	case release.FlutterRevision != "":
		git, err := resolveTool("git", "", nil, paths)
		if err != nil {
			return fmt.Errorf("安装 Flutter 需要 Git，请先在工具链中配置 Git")
		}
		env, err := toolEnvironment("flutter", git, nil, paths, nil)
		if err != nil {
			return err
		}
		return toolpreset.InstallFlutter(ctx, dir, version, release, git, environmentPairs(env), process.Run)
	case release.GoPackage != "":
		goPath, err := resolveTool("go", "", nil, paths)
		if err != nil {
			return fmt.Errorf("安装需要 Go，请先在工具链中配置 Go")
		}
		return toolpreset.InstallGoCommand(ctx, dir, goPath, release, process.Run)
	default:
		_, err := toolpreset.InstallArchive(ctx, dir, release, nil)
		return err
	}
}

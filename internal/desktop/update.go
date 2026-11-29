package desktop

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

// Version is replaced by the linker in release builds.
var Version = "0.1.0"

const updateRepository = "lbk-ones/build-studio"

type UpdateInfo struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
}

type verifiedGitHubProvider struct{ *github.Provider }

func (p verifiedGitHubProvider) Check(ctx context.Context, request updater.CheckRequest) (*updater.Release, error) {
	release, err := p.Provider.Check(ctx, request)
	if err != nil || release == nil {
		return release, err
	}
	if release.Verification == nil || release.Verification.DigestAlgo != "sha256" || len(release.Verification.Digest) != 32 {
		return nil, fmt.Errorf("发布版本 %s 缺少适用安装包的 SHA-256 校验值", release.Version)
	}
	return release, nil
}

// releaseAsset matches the portable packages published by the release workflow.
func releaseAsset(request updater.CheckRequest, assets []github.ReleaseAsset) int {
	var name string
	switch {
	case request.Platform == "windows" && request.Arch == "amd64":
		name = "buildstudio-windows-amd64.exe"
	case request.Platform == "linux" && request.Arch == "amd64":
		name = "buildstudio-linux-amd64.tar.gz"
	case request.Platform == "darwin" && (request.Arch == "amd64" || request.Arch == "arm64"):
		name = "buildstudio-darwin-universal.zip"
	default:
		return -1
	}
	for i, asset := range assets {
		if asset.Name == name {
			return i
		}
	}
	return -1
}

func isReleaseBuild() bool {
	return productionBuild && os.Getenv("BUILD_STUDIO_DEV") != "1"
}

// ConfigureUpdater connects production builds to the project's GitHub Releases.
func ConfigureUpdater(app *application.App) error {
	if !isReleaseBuild() {
		return nil
	}
	provider, err := github.New(github.Config{
		Repository: updateRepository, ChecksumAsset: "SHA256SUMS", AssetMatcher: releaseAsset,
	})
	if err != nil {
		return err
	}
	return app.Updater.Init(updater.Config{
		CurrentVersion: Version,
		Providers:      []updater.Provider{verifiedGitHubProvider{provider}},
		Window:         updater.WindowNone,
	})
}

func (s *Service) CheckForUpdate(ctx context.Context) (*UpdateInfo, error) {
	if !s.updateMu.TryLock() {
		return nil, fmt.Errorf("更新操作正在进行")
	}
	defer s.updateMu.Unlock()
	s.updateDigest = ""
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	release, err := s.app.Updater.Check(ctx)
	if err != nil || release == nil {
		return nil, err
	}
	s.updateDigest = hex.EncodeToString(release.Verification.Digest)
	return &UpdateInfo{Version: release.Version, Notes: release.Notes}, nil
}

func (s *Service) DownloadUpdate(ctx context.Context) error {
	if !s.updateMu.TryLock() {
		return fmt.Errorf("更新操作正在进行")
	}
	defer s.updateMu.Unlock()
	if s.app.Updater.State() != updater.StateAvailable {
		return fmt.Errorf("请先检查可用的更新")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	return s.app.Updater.DownloadAndInstall(ctx)
}

func (s *Service) RestartForUpdate(ctx context.Context) error {
	if !s.updateMu.TryLock() {
		return fmt.Errorf("更新操作正在进行")
	}
	defer s.updateMu.Unlock()
	if s.app.Updater.State() != updater.StateReady {
		return fmt.Errorf("请先下载并校验更新")
	}
	return s.core.RestartWhenIdle(func() error { return s.restartStagedUpdate(ctx) })
}

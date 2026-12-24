package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/updater"
	"golang.org/x/mod/semver"
)

const releasesPage = "https://github.com/lbk-ones/build-studio/releases"

// Only version discovery uses /latest. Both files must come from the same
// release, even if another version is published before the user confirms.
type releaseProvider struct {
	transport http.RoundTripper
}

func (releaseProvider) Name() string { return "github-releases" }

func validReleaseTag(tag string) bool {
	return tag != "" && semver.Canonical(tag) == tag && semver.Prerelease(tag) == ""
}

func releaseAsset(platform, arch string) (name, filetype string) {
	switch {
	case platform == "windows" && arch == "amd64":
		return "buildstudio-windows-amd64.exe", "exe"
	case platform == "linux" && arch == "amd64":
		return "buildstudio-linux-amd64.tar.gz", "tar.gz"
	case platform == "darwin" && (arch == "amd64" || arch == "arm64"):
		return "buildstudio-darwin-universal.zip", "zip"
	default:
		return "", ""
	}
}

func (p releaseProvider) get(ctx context.Context, endpoint string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releasesPage+endpoint, nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{Transport: p.transport, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		// Read the tag from Location without fetching the HTML page.
		if endpoint == "/latest" {
			return http.ErrUseLastResponse
		}
		if len(via) < 5 && next.URL.Scheme == "https" && next.URL.User == nil {
			switch next.URL.Host {
			case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
				return nil
			}
		}
		return errors.New("GitHub Releases 返回了无效的下载重定向")
	}}
	resp, err := client.Do(req)
	if err != nil {
		// Do not expose temporary signed URLs in the update dialog or logs.
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return nil, fmt.Errorf("访问 GitHub Releases 失败: %w", err)
	}
	if resp.StatusCode == http.StatusOK || (endpoint == "/latest" && resp.StatusCode >= 300 && resp.StatusCode < 400) {
		return resp, nil
	}
	resp.Body.Close()
	return nil, fmt.Errorf("GitHub Releases %s 返回 HTTP %d", endpoint, resp.StatusCode)
}

func (p releaseProvider) latest(ctx context.Context) (string, error) {
	resp, err := p.get(ctx, "/latest")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	location, err := resp.Location()
	if err == nil && resp.StatusCode != http.StatusOK {
		tag, ok := strings.CutPrefix(location.String(), releasesPage+"/tag/")
		if ok && validReleaseTag(tag) {
			return tag, nil
		}
	}
	return "", errors.New("GitHub Releases 未返回有效的正式版本标签")
}

func (p releaseProvider) checksum(ctx context.Context, tag, filename string) ([]byte, error) {
	resp, err := p.get(ctx, "/download/"+tag+"/SHA256SUMS")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const maxSize = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return nil, fmt.Errorf("读取 SHA256SUMS 失败: %w", err)
	}
	if len(data) > maxSize {
		return nil, errors.New("SHA256SUMS 文件过大")
	}
	var digest []byte
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != filename {
			continue
		}
		if digest != nil {
			return nil, fmt.Errorf("%s 的 SHA256SUMS 含有重复的 %s 记录", tag, filename)
		}
		digest, err = hex.DecodeString(fields[0])
		if err != nil || len(digest) != sha256.Size {
			return nil, fmt.Errorf("%s 的 %s SHA-256 校验值无效", tag, filename)
		}
	}
	if digest == nil {
		return nil, fmt.Errorf("%s 缺少 %s 的 SHA-256 校验值", tag, filename)
	}
	return digest, nil
}

func (p releaseProvider) Check(ctx context.Context, req updater.CheckRequest) (*updater.Release, error) {
	current := "v" + strings.TrimPrefix(req.CurrentVersion, "v")
	if !semver.IsValid(current) {
		return nil, errors.New("无法识别当前客户端版本")
	}
	tag, err := p.latest(ctx)
	if err != nil || semver.Compare(tag, current) <= 0 {
		return nil, err
	}
	filename, filetype := releaseAsset(req.Platform, req.Arch)
	if filename == "" {
		return nil, fmt.Errorf("没有适用于 %s/%s 的更新包", req.Platform, req.Arch)
	}
	digest, err := p.checksum(ctx, tag, filename)
	if err != nil {
		return nil, err
	}
	return &updater.Release{
		Version: strings.TrimPrefix(tag, "v"), Name: "Build Studio " + tag, Channel: "stable",
		Artifact: updater.Artifact{
			Filename: filename, Filetype: filetype, Platform: req.Platform, Arch: req.Arch,
		},
		Verification: &updater.Verification{DigestAlgo: "sha256", Digest: digest},
	}, nil
}

func (p releaseProvider) Download(ctx context.Context, release *updater.Release, dst io.Writer, progress func(int64, int64)) error {
	tag := "v" + release.Version
	asset := release.Artifact
	name, _ := releaseAsset(asset.Platform, asset.Arch)
	if !validReleaseTag(tag) || name == "" || name != asset.Filename {
		return errors.New("更新包版本或文件名无效")
	}
	if v := release.Verification; v == nil || v.DigestAlgo != "sha256" || len(v.Digest) != sha256.Size {
		return errors.New("更新包缺少 SHA-256 校验值")
	}
	resp, err := p.get(ctx, "/download/"+tag+"/"+name)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// Wails hashes the stream written to dst and verifies it before staging.
	var written int64
	buf := make([]byte, 128<<10)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			count, err := dst.Write(buf[:n])
			if err != nil {
				return err
			}
			if count != n {
				return io.ErrShortWrite
			}
			written += int64(n)
			if progress != nil {
				progress(written, resp.ContentLength)
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("读取更新包失败: %w", readErr)
		}
	}
}

package desktop

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

func TestReleaseAssetMatchesPublishedPackages(t *testing.T) {
	assets := []github.ReleaseAsset{
		{Name: "buildstudio-windows-amd64-installer.exe"},
		{Name: "buildstudio-windows-amd64.exe"},
		{Name: "buildstudio-linux-amd64.tar.gz"},
		{Name: "buildstudio-darwin-universal.zip"},
	}
	for _, test := range []struct {
		platform, arch string
		index          int
	}{
		{"windows", "amd64", 1}, {"linux", "amd64", 2},
		{"darwin", "amd64", 3}, {"darwin", "arm64", 3}, {"linux", "arm64", -1},
	} {
		if got := releaseAsset(updater.CheckRequest{Platform: test.platform, Arch: test.arch}, assets); got != test.index {
			t.Errorf("%s/%s matched asset %d, want %d", test.platform, test.arch, got, test.index)
		}
	}
}

func TestGitHubUpdateRequiresPackageChecksum(t *testing.T) {
	const filename = "buildstudio-windows-amd64.exe"
	digest := sha256.Sum256([]byte("test artifact"))
	for _, test := range []struct {
		name, currentVersion     string
		checksum, update, reject bool
	}{
		{name: "verified update", currentVersion: "1.0.0", checksum: true, update: true},
		{name: "missing checksum", currentVersion: "1.0.0", reject: true},
		{name: "current version", currentVersion: "1.1.0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/" + updateRepository + "/releases/latest":
					assets := []map[string]string{{"name": filename}}
					if test.checksum {
						assets = append(assets, map[string]string{"name": "SHA256SUMS", "url": "http://" + r.Host + "/checksums"})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.1.0", "assets": assets})
				case "/checksums":
					fmt.Fprintf(w, "%x  %s\n", digest, filename)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			githubProvider, err := github.New(github.Config{
				Repository: updateRepository, BaseURL: server.URL, ChecksumAsset: "SHA256SUMS", AssetMatcher: releaseAsset,
			})
			if err != nil {
				t.Fatal(err)
			}
			provider := verifiedGitHubProvider{githubProvider}
			release, err := provider.Check(t.Context(), updater.CheckRequest{
				CurrentVersion: test.currentVersion, Platform: "windows", Arch: "amd64",
			})
			if (err != nil) != test.reject || (release != nil) != test.update {
				t.Fatalf("unexpected update check: %+v (%v)", release, err)
			}
		})
	}
}

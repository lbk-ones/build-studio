package desktop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (rt releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := rt(r)
	if resp != nil {
		resp.Request = r
	}
	return resp, err
}

func releaseResponse(status int, location, data string) *http.Response {
	header := http.Header{}
	if location != "" {
		header.Set("Location", location)
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(data)), ContentLength: int64(len(data))}
}

const testPackage = "buildstudio-windows-amd64.exe"

func TestReleaseAssetMatchesPublishedPackages(t *testing.T) {
	for _, test := range []struct{ platform, arch, filename string }{
		{"windows", "amd64", testPackage},
		{"linux", "amd64", "buildstudio-linux-amd64.tar.gz"},
		{"darwin", "amd64", "buildstudio-darwin-universal.zip"},
		{"darwin", "arm64", "buildstudio-darwin-universal.zip"},
		{"linux", "arm64", ""},
	} {
		if got, _ := releaseAsset(test.platform, test.arch); got != test.filename {
			t.Errorf("%s/%s matched %s, want %s", test.platform, test.arch, got, test.filename)
		}
	}
}

func TestReleaseVersionCheck(t *testing.T) {
	for _, test := range []struct {
		tag, current string
		reject       bool
	}{
		{"v1.0.32", "1.0.32", false}, {"v1.0.9", "v1.0.32", false},
		{"v1.0.32-rc1", "1.0.31", true}, {"v1.0", "1.0.0", true},
		{"v1.0.32+other", "1.0.31", true}, {"v1.0.32/other", "1.0.31", true},
		{"v1.0.32", "broken", true},
	} {
		t.Run(test.tag+"-"+test.current, func(t *testing.T) {
			p := releaseProvider{transport: releaseTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != releasesPage+"/latest" {
					t.Fatalf("unexpected URL %s", req.URL)
				}
				return releaseResponse(302, releasesPage+"/tag/"+test.tag, ""), nil
			})}
			release, err := p.Check(t.Context(), updater.CheckRequest{CurrentVersion: test.current, Platform: "windows", Arch: "amd64"})
			if release != nil || (err != nil) != test.reject {
				t.Fatalf("unexpected result: %+v (%v)", release, err)
			}
		})
	}
}

func TestReleaseCheckFailsClosed(t *testing.T) {
	good := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte("artifact")), testPackage)
	for _, tc := range []struct {
		name, location string
		status         int
		sums           string
	}{
		{"missing", "", 404, ""}, {"empty", "", 200, ""},
		{"other asset", "", 200, good[:66] + "installer-" + testPackage + "\n"},
		{"corrupt", "", 200, strings.Repeat("x", 64) + "  " + testPackage},
		{"truncated", "", 200, good[2:]}, {"duplicate", "", 200, good + good},
		{"oversized", "", 200, good + strings.Repeat(" ", 64<<10)},
		{"unexpected redirect", "https://example.org/other", 302, ""},
		{"insecure redirect", "http://release-assets.githubusercontent.com/other", 302, ""},
		{"other repository", "https://github.com/other/project/releases/tag/v1.0.50", 302, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := releaseProvider{transport: releaseTransport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.String() {
				case releasesPage + "/latest":
					if tc.name == "other repository" {
						return releaseResponse(302, tc.location, ""), nil
					}
					return releaseResponse(302, releasesPage+"/tag/v1.0.32", ""), nil
				case releasesPage + "/download/v1.0.32/SHA256SUMS":
					return releaseResponse(tc.status, tc.location, tc.sums), nil
				}
				t.Fatalf("unexpected request %s", req.URL)
				return nil, nil
			})}
			got, err := p.Check(t.Context(), updater.CheckRequest{CurrentVersion: "1.0.9", Platform: "windows", Arch: "amd64"})
			if err == nil || got != nil {
				t.Fatalf("unverified release %+v, %v", got, err)
			}
		})
	}
}

type updateTestHost struct{ updater.Host }

func (updateTestHost) Emit(string, ...any) bool { return false }

func TestDirectReleaseDownloadAndVerify(t *testing.T) {
	const artifact = "test payload"
	for _, body := range []string{artifact, "changed payload"} {
		t.Run(body, func(t *testing.T) {
			calls := []string{
				releasesPage + "/latest",
				releasesPage + "/download/v1.0.32/SHA256SUMS",
				"https://release-assets.githubusercontent.com/checksum",
				releasesPage + "/download/v1.0.32/" + testPackage,
				"https://release-assets.githubusercontent.com/package",
			}
			next := 0
			p := releaseProvider{transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
				if next >= len(calls) || r.URL.String() != calls[next] || r.Header.Get("Authorization") != "" {
					t.Fatalf("unexpected request %d: %s", next, r.URL)
				}
				next++
				switch next {
				case 1:
					return releaseResponse(302, "/lbk-ones/build-studio/releases/tag/v1.0.32", ""), nil
				case 2, 4:
					return releaseResponse(302, calls[next], ""), nil
				case 3:
					return releaseResponse(200, "", fmt.Sprintf("%x *%s\r\n", sha256.Sum256([]byte(artifact)), testPackage)), nil
				default:
					return releaseResponse(200, "", body), nil
				}
			})}
			u := updater.New(updateTestHost{})
			if err := u.Init(updater.Config{CurrentVersion: "1.0.9", Platform: "windows", Arch: "amd64", Providers: []updater.Provider{p}, Window: updater.WindowNone}); err != nil {
				t.Fatal(err)
			}
			rel, err := u.Check(t.Context())
			if err != nil || rel == nil || rel.Version != "1.0.32" || next != 3 {
				t.Fatalf("check: %+v, %v", rel, err)
			}
			err = u.DownloadAndInstall(t.Context())
			if next != len(calls) {
				t.Fatalf("only %d requests: %v", next, err)
			}
			if body != artifact {
				if err == nil || !strings.Contains(err.Error(), "digest mismatch") || u.DownloadedPath() != "" || u.State() != updater.StateError {
					t.Fatalf("expected checksum rejection, state=%s: %v", u.State(), err)
				}
				return
			}
			if err != nil || u.State() != updater.StateReady {
				t.Fatalf("download error %v", err)
			}
			staged := u.DownloadedPath()
			defer os.Remove(filepath.Dir(staged))
			defer os.Remove(staged)
			if data, err := os.ReadFile(staged); err != nil || string(data) != artifact {
				t.Fatalf("staged package: %s, %v", data, err)
			}
		})
	}
}

func TestAgentReleaseTags(t *testing.T) {
	tags, err := readReleaseTags(strings.NewReader(`<feed xmlns="http://www.w3.org/2005/Atom">
<entry><link href="` + releasesPage + `/tag/v1.2.3"/></entry>
<entry><link href="https://example.com/tag/v1.2.2"/></entry>
<entry><link href="` + releasesPage + `/tag/v1.2.1/other"/></entry></feed>`))
	if err != nil || len(tags) != 1 || tags[0] != "v1.2.3" {
		t.Fatalf("%v %v", tags, err)
	}
}

func TestLiveAgentReleaseTags(t *testing.T) {
	if os.Getenv("BUILD_STUDIO_TEST_RELEASE") != "1" {
		t.Skip("set BUILD_STUDIO_TEST_RELEASE=1 for the public release feed")
	}
	tags, err := (&Service{}).AgentReleaseTags(t.Context())
	if err != nil || len(tags) == 0 {
		t.Fatalf("release feed: %v, tags: %v", err, tags)
	}
	t.Log("recent tags", tags)
}

// Opt-in smoke test. Stream the actual public release into a hash, never run it.
func TestLiveReleaseDownload(t *testing.T) {
	if os.Getenv("BUILD_STUDIO_TEST_RELEASE") != "1" {
		t.Skip("set BUILD_STUDIO_TEST_RELEASE=1 for a real release download")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	p := releaseProvider{}
	req := updater.CheckRequest{CurrentVersion: "0.0.0", Platform: "windows", Arch: "amd64"}
	rel, err := p.Check(ctx, req)
	if err != nil || rel == nil {
		t.Fatalf("check: %v", err)
	}
	t.Log("found", rel.Version, rel.Artifact.Filename)
	h := sha256.New()
	var size int64
	if err := p.Download(ctx, rel, h, func(n, total int64) { size = n }); err != nil {
		t.Fatal(err)
	}
	if size == 0 || !bytes.Equal(rel.Verification.Digest, h.Sum(nil)) {
		t.Fatal("SHA-256 mismatch")
	}
	t.Logf("verified %d bytes, SHA-256 %x", size, h.Sum(nil))
}

package toolpreset

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"build-studio/internal/process"
	p "build-studio/pkg/agentprotocol"
)

func TestResolveForTargetPlatform(t *testing.T) {
	cases := []struct{ name, os, arch, urlSuffix, executable string }{
		{"git", "windows", "amd64", "-windows-x64.tar.gz", "cmd/git.exe"},
		{"git", "windows", "arm64", "-windows-arm64.tar.gz", "cmd/git.exe"},
		{"git", "linux", "amd64", "-ubuntu-x64.tar.gz", "bin/git"},
		{"git", "linux", "arm64", "-ubuntu-arm64.tar.gz", "bin/git"},
		{"git", "darwin", "amd64", "-macOS-x64.tar.gz", "bin/git"},
		{"git", "darwin", "arm64", "-macOS-arm64.tar.gz", "bin/git"},
		{"go", "linux", "arm64", "linux-arm64.tar.gz", "go/bin/go"},
		{"node", "windows", "amd64", "win-x64.zip", "node.exe"},
		{"node", "darwin", "arm64", "darwin-arm64.tar.gz", "/bin/node"},
		{"pnpm", "windows", "arm64", ".tgz", "pnpm.cmd"},
		{"yarn", "linux", "amd64", ".tgz", "yarn"},
		{"python", "windows", "arm64", "aarch64-pc-windows-msvc-install_only.tar.gz", "python/python.exe"},
		{"mvn", "linux", "arm64", "-bin.tar.gz", "/bin/mvn"},
	}
	for _, item := range cases {
		t.Run(item.name+"-"+item.os+"-"+item.arch, func(t *testing.T) {
			versions := Versions(item.name, item.os, item.arch)
			if len(versions) == 0 {
				t.Fatal("missing platform presets")
			}
			release, ok := Resolve(item.name, versions[0], item.os, item.arch)
			if !ok || !strings.HasSuffix(release.URL, item.urlSuffix) || !strings.HasSuffix(release.Executable, item.executable) {
				t.Fatalf("unexpected release: %+v", release)
			}
			if item.name == "git" {
				if !strings.HasPrefix(release.Checksum, "sha256:") || release.gitLauncher != (item.os != "windows") {
					t.Fatalf("invalid Git preset: %+v", release)
				}
				if _, err := expectedChecksum(t.Context(), release, "", sha256.Size); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	if _, ok := Resolve("java", java8Version, "darwin", "arm64"); ok {
		t.Fatal("accepted an unsupported preset")
	}
}

func TestInstallArchiveChecksPublisherDigest(t *testing.T) {
	const executable = "bin/tool"
	var contents bytes.Buffer
	archive := zip.NewWriter(&contents)
	file, err := archive.Create(executable)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("fixture")); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	data := contents.Bytes()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tool.zip":
			_, _ = w.Write(data)
		case "/valid.sha512":
			_, _ = fmt.Fprintf(w, "%x  tool.zip\n", sha512.Sum512(data))
		case "/invalid.sha512":
			_, _ = fmt.Fprintf(w, "%0128x  tool.zip\n", 0)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	target := t.TempDir()
	release := Release{URL: server.URL + "/tool.zip", Checksum: server.URL + "/valid.sha512", Executable: executable}
	var progress []p.ToolInstallProgress
	digest, err := InstallArchive(t.Context(), target, release, func(update p.ToolInstallProgress) { progress = append(progress, update) })
	if err != nil || digest != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("installation digest %s, %v", digest, err)
	}
	if len(progress) < 4 || progress[0].Stage != p.ToolDownloading || progress[len(progress)-3].Bytes != int64(len(data)) ||
		progress[len(progress)-2].Stage != p.ToolVerifying || progress[len(progress)-1].Stage != p.ToolInstalling {
		t.Fatalf("download and installation progress: %+v", progress)
	}
	if body, err := os.ReadFile(filepath.Join(target, executable)); err != nil || string(body) != "fixture" {
		t.Fatalf("installed executable: %q, %v", body, err)
	}
	release.Checksum = server.URL + "/invalid.sha512"
	if _, err := InstallArchive(t.Context(), t.TempDir(), release, nil); err == nil {
		t.Fatal("installed an archive with the wrong checksum")
	}
	release.Checksum = fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	if _, err := InstallArchive(t.Context(), t.TempDir(), release, nil); err != nil {
		t.Fatal(err)
	}
	release.Checksum = "sha256:" + strings.Repeat("0", 64)
	if _, err := InstallArchive(t.Context(), t.TempDir(), release, nil); err == nil {
		t.Fatal("accepted an archive with a mismatched pinned checksum")
	}
	sum := sha512.Sum512(data)
	release.Checksum = "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	release.NodeEntry, release.Executable = executable, "pnpm"
	dir := t.TempDir()
	if _, err := InstallArchive(t.Context(), dir, release, nil); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "pnpm"))
	if err != nil || !strings.Contains(string(body), `exec node "${0%/*}/bin/tool" "$@"`) {
		t.Fatalf("missing relative launcher: %q (%v)", body, err)
	}
	sum[0] ^= 1
	release.Checksum = "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	if _, err := InstallArchive(t.Context(), t.TempDir(), release, nil); err == nil {
		t.Fatal("accepted a tampered npm archive")
	}
}

func TestNodeCLIPresets(t *testing.T) {
	for _, name := range []string{"pnpm", "yarn"} {
		for _, version := range Versions(name, "linux", "amd64") {
			release, ok := Resolve(name, version, "linux", "amd64")
			if !ok || !strings.HasPrefix(release.URL, "https://registry.npmjs.org/") ||
				!strings.HasSuffix(release.URL, "-"+version+".tgz") || !strings.HasPrefix(release.NodeEntry, "package/bin/") ||
				!strings.HasPrefix(release.Checksum, "sha512-") {
				t.Fatalf("invalid npm preset: %+v", release)
			}
			if _, err := expectedChecksum(t.Context(), release, "", sha512.Size); err != nil {
				t.Fatal(err)
			}
			win, ok := Resolve(name, version, "windows", "amd64")
			if !ok || win.Executable != name+".cmd" || win.Checksum != release.Checksum {
				t.Fatalf("invalid Windows preset: %+v", win)
			}
			if err := installNodeLauncher(t.TempDir(), win); err == nil {
				t.Fatal("accepted an archive without its CLI")
			}
		}
	}
}

func TestNodeCLIRegistryInstall(t *testing.T) {
	if os.Getenv("BUILDSTUDIO_TEST_NPM_REGISTRY") != "1" {
		t.Skip("requires npm registry access and Node.js >= 22.13")
	}
	for _, name := range []string{"pnpm", "yarn"} {
		for _, version := range Versions(name, runtime.GOOS, runtime.GOARCH) {
			t.Run(name+"-"+version, func(t *testing.T) {
				release, _ := Resolve(name, version, runtime.GOOS, runtime.GOARCH)
				dir := t.TempDir()
				if _, err := InstallArchive(t.Context(), dir, release, nil); err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(t.TempDir(), "installed version")
				if err := os.Rename(dir, target); err != nil {
					t.Fatal(err)
				}
				var output bytes.Buffer
				err := process.Run(t.Context(), filepath.Join(target, release.Executable), t.TempDir(), []string{"--version"}, nil, &output, &output)
				if err != nil || strings.TrimSpace(output.String()) != version {
					t.Fatalf("got %q, %v", output.String(), err)
				}
			})
		}
	}
}

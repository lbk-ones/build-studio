package toolpreset

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

func TestResolveForTargetPlatform(t *testing.T) {
	cases := []struct{ name, os, arch, urlSuffix, executable string }{
		{"go", "linux", "arm64", "linux-arm64.tar.gz", "go/bin/go"},
		{"node", "windows", "amd64", "win-x64.zip", "node.exe"},
		{"node", "darwin", "arm64", "darwin-arm64.tar.gz", "/bin/node"},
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
}

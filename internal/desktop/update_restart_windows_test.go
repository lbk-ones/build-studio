package desktop

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsUpdateRefusesModifiedStagedPackageBeforeExit(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "当前 [Build Studio] & 工具.exe")
	staged := filepath.Join(root, "已下载 [Build Studio] & 工具.exe")
	for path, contents := range map[string]string{target: "current executable", staged: "modified package"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	digest := sha256.Sum256([]byte("verified package"))
	err := startWindowsUpdate(t.Context(), target, staged, fmt.Sprintf("%x", digest), root, os.Getpid())
	if err == nil || !strings.Contains(err.Error(), "SHA-256 校验失败") {
		t.Fatalf("expected script to reject the hash before asking the app to exit, got %v", err)
	}
	if contents, err := os.ReadFile(target); err != nil || string(contents) != "current executable" {
		t.Fatalf("current executable changed: %q (%v)", contents, err)
	}
}

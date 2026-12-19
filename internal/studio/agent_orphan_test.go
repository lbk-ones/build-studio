package studio

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestClearOrphanedUnit(t *testing.T) {
	// 本机 SSH 测试服务器仅捕获脚本。先检查原路径，再将全部路径映射到临时目录。
	scripts := make(chan string, 1)
	addr, pin := testSSHServer(t, "test", func(script string) error {
		scripts <- script
		return nil
	})
	conn, err := connectSSH(t.Context(), Credential{Host: addr, Username: "tester", HostKey: pin}, credentialSecret{Secret: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, scope := range []struct {
		name, base, wants, ctl string
	}{
		{"root", "/etc/systemd/system", "multi-user.target.wants", "systemctl --no-ask-password"},
		{"user", "/fixture/.config/systemd/user", "default.target.wants", "systemctl --user --no-ask-password"},
	} {
		t.Run(scope.name, func(t *testing.T) {
			host := deployHost{root: scope.name == "root", dir: "/fixture/buildstudio-agent-18765"}
			if err := host.clearOrphanedUnit(conn); err != nil {
				t.Fatal(err)
			}
			script := <-scripts
			for _, want := range []string{
				"dir=" + host.dir, "unit=buildstudio-agent-18765.service",
				"link=" + scope.base + "/$unit", "wants=" + scope.base + "/" + scope.wants + "/$unit",
				scope.ctl + " daemon-reload", scope.ctl + " show --property=LoadState",
			} {
				if !strings.Contains(script, want) {
					t.Fatalf("missing %q in cleanup script", want)
				}
			}
			script = strings.NewReplacer(scope.base, "$HOME/units", "/fixture", "$HOME").Replace(script)
			if strings.Contains(script, "/systemctl") || strings.Contains(script, "/etc/") {
				t.Fatal("unexpected host path in test script")
			}
			t.Run("shell", func(t *testing.T) { testOrphanLinks(t, script, scope.wants) })
		})
	}
}

// PATH 指向空目录，systemctl 只由本函数模拟。unlink 只允许操作当前用例创建的两个路径。
const orphanTestCommands = `
readlink() { "$READLINK" "$1"; }
unlink() {
  case "$1" in "$LINK"|"$WANTS") "$UNLINK" "$1" ;; *) return 1 ;; esac
}
systemctl() {
  [ "$1" != --user ] || shift
  [ "$1" = --no-ask-password ] || return 1
  shift
  case "$*" in
    "show --property=FragmentPath --value $unit") echo "$FRAGMENT" ;;
    "show --property=ActiveState --value $unit") echo "$STATE" ;;
    "reset-failed $unit") echo reset ;;
    daemon-reload) [ ! -L "$LINK" ] && [ ! -L "$WANTS" ] && echo reload ;;
    "show --property=LoadState --value $unit") echo not-found ;;
    *) return 1 ;;
  esac
}
`

func testOrphanLinks(t *testing.T, script, wantsDir string) {
	sh, err := exec.LookPath("sh")
	if runtime.GOOS == "windows" || err != nil {
		t.Skip("requires POSIX sh and symbolic links")
	}
	readlink, err := exec.LookPath("readlink")
	if err != nil {
		t.Fatal(err)
	}
	unlink, err := exec.LookPath("unlink")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, state, events string
	}{
		{"dangling", "inactive", "reload\n"},
		{"failed", "failed", "reset\nreload\n"},
		{"active", "active", ""},
		{"other fragment", "inactive", ""},
		{"wrong target", "inactive", ""},
		{"regular file", "inactive", ""},
		{"live unit", "inactive", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const unit = "buildstudio-agent-18765.service"
			dir := t.TempDir()
			target := filepath.Join(dir, "buildstudio-agent-18765", unit)
			link := filepath.Join(dir, "units", unit)
			wants := filepath.Join(dir, "units", wantsDir, unit)
			if err := os.MkdirAll(filepath.Dir(wants), 0700); err != nil {
				t.Fatal(err)
			}
			fragment, destination := link, target
			switch tc.name {
			case "other fragment":
				fragment = filepath.Join(dir, "unrelated", unit)
			case "wrong target":
				destination += ".other"
			case "live unit":
				if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if tc.name == "regular file" {
				if err := os.WriteFile(wants, nil, 0600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(destination, wants); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), sh, "-c", orphanTestCommands+script)
			cmd.Dir = dir
			cmd.Env = []string{"HOME=" + dir, "PATH=" + filepath.Join(dir, "empty"), "STATE=" + tc.state,
				"FRAGMENT=" + fragment, "LINK=" + link, "WANTS=" + wants, "READLINK=" + readlink, "UNLINK=" + unlink}
			out, err := cmd.CombinedOutput()
			remove := tc.events != ""
			if (err == nil) != remove || string(out) != tc.events {
				t.Fatalf("cleanup events %q, error %v, wanted %q", out, err, tc.events)
			}
			for _, name := range []string{link, wants} {
				_, err := os.Lstat(name)
				if remove && !errors.Is(err, os.ErrNotExist) || !remove && err != nil {
					t.Fatalf("unexpected state of %s after cleanup: %v", name, err)
				}
			}
		})
	}
}

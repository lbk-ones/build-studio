package studio

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"build-studio/internal/agentruntime"
	p "build-studio/pkg/agentprotocol"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func deployTestShell(t *testing.T) string {
	t.Helper()
	if sh, err := exec.LookPath("sh"); err == nil {
		return sh
	}
	if runtime.GOOS == "windows" {
		sh := filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "sh.exe")
		if _, err := os.Stat(sh); err == nil {
			return sh
		}
	}
	t.Skip("需要 POSIX sh")
	return ""
}

func TestDeployWaitForService(t *testing.T) {
	sh := deployTestShell(t)
	target := deployHost{service: "buildstudio-agent-18765.service"}
	// 模拟 systemd 已报告 active，但前两次读到空 PID 或仍指向旧程序。
	root := t.TempDir()
	for _, name := range []string{"1", "2"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name, "buildstudio-agent"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	const stub = `checks=0
sleep() { checks=$((checks+1)); }
systemctl() {
  case "$*" in
    *is-active*) return 0 ;;
    *MainPID*) echo "$checks" ;;
    *) exit 2 ;;
  esac
}
`
	for _, match := range []bool{true, false} {
		pid := "../$pid/buildstudio-agent"
		if !match {
			pid = "../1/buildstudio-agent"
		}
		script := strings.ReplaceAll(target.waitForService(), "/proc/$pid/exe", pid)
		cmd := exec.CommandContext(t.Context(), sh, "-c", stub+script)
		cmd.Dir = filepath.Join(root, "2")
		if out, err := cmd.CombinedOutput(); (err == nil) != match {
			t.Fatalf("match=%t: %v %s", match, err, out)
		}
	}
}

func TestDeployHost(t *testing.T) {
	for _, input := range []string{
		"Darwin\narm64\n501\n/Users/dev", "Linux\ni686\n0\n/root",
		"Linux\nx86_64\n0\n/root; echo", "Linux\narm64\n0\n/root/../tmp",
		"Linux\narm64\n0\n/tmp/%h", "Linux\narm64\n0\nrelative",
	} {
		if _, err := parseDeployHost(input, "18765", true); err == nil {
			t.Fatalf("invalid host accepted: %q", input)
		}
	}
	for _, port := range []string{"x", "0", "1; echo", "65536"} {
		if _, err := parseDeployHost("Linux\namd64\n0\n/root", port, true); err == nil {
			t.Fatalf("invalid port accepted: %q", port)
		}
	}
	root, err := parseDeployHost("Linux\nx86_64\n0\n/root\n", "18765", true)
	if err != nil || root.arch != "amd64" || root.dir != "/root/buildstudio-agent-18765" ||
		strings.Contains(root.systemctl(), "--user") || !strings.Contains(root.unit(), "WantedBy=multi-user.target") {
		t.Fatalf("system service: %+v, %v", root, err)
	}
	user, err := parseDeployHost("Linux\naarch64\n1001\n/home/dev\n", "30000", true)
	if err != nil || user.arch != "arm64" || !strings.Contains(user.systemctl(), "--user") ||
		!strings.Contains(user.unit(), "WantedBy=default.target") || !strings.Contains(user.unit(), "WorkingDirectory=/home/dev/buildstudio-agent-30000") {
		t.Fatalf("user service: %+v, %v", user, err)
	}
	background, err := parseDeployHost("Linux\narm64\n1001\n/home/dev\n", "30000", false)
	if err != nil || background.service != "" {
		t.Fatalf("unexpected service for background launch: %+v, %v", background, err)
	}
}

// 将内存 SFTP 的配置原子替换同步到测试 Agent 读取的本地文件。
type mirrorAgentConfig struct {
	sftp.PosixRenameFileCmder
	target string
	mirror func() error
}

func (m mirrorAgentConfig) PosixRename(req *sftp.Request) error {
	if err := m.PosixRenameFileCmder.PosixRename(req); err != nil {
		return err
	}
	if req.Target == m.target {
		return m.mirror()
	}
	return nil
}

// 在内存 SFTP 服务器上检查上传的文件。模拟 Linux 命令，使用收到的配置、证书和私钥启动真实 Agent。
func TestAgentSSHDeployment(t *testing.T) {
	t.Run("default", func(t *testing.T) { testAgentSSHDeployment(t, nil, true) })
	t.Run("systemd to nohup", func(t *testing.T) { testAgentSSHDeployment(t, nil, false) })
	t.Run("shell disabled", func(t *testing.T) { testAgentSSHDeployment(t, new(false), true) })
}

func testAgentSSHDeployment(t *testing.T, shellEnabled *bool, replaceAutostart bool) {
	wantShell := shellEnabled == nil || *shellEnabled
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cert, err := GenerateAgentCertificate("127.0.0.1", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	node := AgentNodeRequest{ID: p.ID(), Name: "deploy", Address: "https://" + listener.Addr().String(), Enabled: true,
		Password: s.GenerateAgentPassword(), MaxConcurrency: 2, TLSCertificate: &cert.PEM}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	remote := "/tester/buildstudio-agent-" + port
	unit := "buildstudio-agent-" + port + ".service"
	files := sftp.InMemHandler()
	if err := files.FileCmd.Filecmd(sftp.NewRequest("Mkdir", "/tester")); err != nil {
		t.Fatal(err)
	}
	readAt := func(dir, name string) ([]byte, error) {
		r := sftp.NewRequest("Get", dir+"/"+name)
		r.Flags = 1 // SSH_FXF_READ
		file, err := files.FileGet.Fileread(r)
		if err != nil {
			return nil, err
		}
		return io.ReadAll(io.NewSectionReader(file, 0, 1<<20))
	}
	read := func(name string) ([]byte, error) { return readAt(remote, name) }
	stat := func(name string) error {
		_, err := files.FileList.Filelist(sftp.NewRequest("Stat", name))
		return err
	}
	program := bytes.Repeat([]byte("test-agent"), 20000)
	programs := fstest.MapFS{"agentbin/buildstudio-agent-linux-arm64.zst": {Data: compressedAgent(t, program)}}
	root, replacementRoot := t.TempDir(), t.TempDir()
	var ignoreNewConfig atomic.Bool
	files.FileCmd = mirrorAgentConfig{files.FileCmd.(sftp.PosixRenameFileCmder), remote + "/agent.json", func() error {
		if ignoreNewConfig.Load() {
			return nil
		}
		data, err := read("agent.json")
		if err != nil {
			return err
		}
		name := filepath.Join(root, "agent.json")
		if err := os.WriteFile(name+".next", data, 0600); err != nil {
			return err
		}
		return os.Rename(name+".next", name)
	}}
	replacementPassword := s.GenerateAgentPassword()
	var commands, starts, linger, restarts atomic.Int32
	var stops, cleanups, stagedChecks atomic.Int32
	var running, denyOwnership, denyRemoval atomic.Bool
	var failChecksum, denyLinger, failRestart atomic.Bool
	updated := bytes.Repeat([]byte("new-agent"), 13000)
	done := make(chan error, 1)
	firstCtx, stopFirst := context.WithCancel(ctx)
	defer stopFirst()
	startAgent := func(parent context.Context, socket net.Listener, dir string, initial bool) error {
		var cfg agentruntime.Config
		data, err := read("agent.json")
		if err != nil || json.Unmarshal(data, &cfg) != nil || cfg.Listen != "0.0.0.0:"+port ||
			cfg.TLSCertFile != "server.crt" || cfg.TLSKeyFile != "server.key" ||
			cfg.ControllerCertificates[cfg.AgentID] == "" || bytes.Contains(data, []byte("PRIVATE KEY")) {
			return errors.New("unexpected configuration")
		}
		if initial && (cfg.Shell.Enabled != wantShell || cfg.Shell.AllowlistEnabled) {
			return fmt.Errorf("deployed shell enabled=%t allowlist=%t, want %t and false", cfg.Shell.Enabled, cfg.Shell.AllowlistEnabled, wantShell)
		}
		if initial && cfg.Database.Enabled == wantShell {
			return errors.New("database policy should be independent of shell")
		}
		if initial && !wantShell && (!cfg.Database.ReadOnly || cfg.Database.FileAccess ||
			cfg.Database.MaxSessions != 3 || cfg.Database.IdleMinutes != 7 ||
			len(cfg.Database.AllowedHosts) != 1 || cfg.Database.AllowedHosts[0] != "db.internal:3306") {
			return fmt.Errorf("database policy lost in deployment: %+v", cfg.Database)
		}
		// 从切换后的正式目录读取证书，预上传和校验失败不能覆盖运行中实例的证书。
		for _, name := range []string{cfg.TLSCertFile, cfg.TLSKeyFile} {
			b, err := read(name)
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
				return err
			}
		}
		cfg.TLSCertFile = filepath.Join(dir, cfg.TLSCertFile)
		cfg.TLSKeyFile = filepath.Join(dir, cfg.TLSKeyFile)
		agent, err := agentruntime.Open(dir, "deploy-test", cfg)
		if err != nil {
			return err
		}
		running.Store(true)
		go func() {
			err := agent.Serve(parent, socket)
			agent.Close()
			done <- err
		}()
		return nil
	}
	stopAgent := func() error {
		if !running.Swap(false) {
			return errors.New("no running agent")
		}
		stopFirst()
		return <-done
	}
	startOnSamePort := func(dir string) error {
		socket, err := net.Listen("tcp", listener.Addr().String())
		if err != nil {
			return err
		}
		firstCtx, stopFirst = context.WithCancel(ctx)
		if err := startAgent(firstCtx, socket, dir, false); err != nil {
			stopFirst()
			socket.Close()
			return err
		}
		return nil
	}
	var reloadConfig atomic.Bool
	run := func(cmd string, channel ssh.Channel) error {
		commands.Add(1)
		if strings.Contains(cmd, node.Password) || strings.Contains(cmd, replacementPassword) || strings.Contains(cmd, "PRIVATE KEY") {
			t.Error("secret in SSH command")
			return errors.New("secret")
		}
		switch {
		case cmd == deployInspect:
			_, err := io.WriteString(channel, "Linux\naarch64\n1001\n/tester\n")
			return err
		case cmd == "cd "+remote+" && ./buildstudio-agent --version":
			_, err := io.WriteString(channel, "1.2.0\n")
			return err
		case strings.Contains(cmd, "rm -rf"):
			_, target, ok := strings.Cut(cmd, "rm -rf --one-file-system -- ")
			target = strings.TrimSpace(target)
			suffix, previous := strings.CutPrefix(target, remote+".previous-")
			if !ok || !previous || !p.ValidID(suffix) {
				t.Error("cleanup targeted an unexpected directory")
				return errors.New("wrong cleanup path")
			}
			if err := stat(target + "/old-data"); err != nil {
				t.Error("cleanup did not target the previous installation")
				return errors.New("wrong installation")
			}
			cleanups.Add(1)
			return nil
		case strings.Contains(cmd, "systemctl --user --no-ask-password stop "+unit):
			for _, action := range []string{"reset-failed " + unit, "disable " + unit, "daemon-reload", "show --property=LoadState --value " + unit} {
				if !strings.Contains(cmd, "systemctl --user --no-ask-password "+action) {
					t.Errorf("missing systemd cleanup action %s", action)
					return errors.New("incomplete systemd cleanup")
				}
			}
			if denyRemoval.Load() {
				return errors.New("service cleanup denied")
			}
			stops.Add(1)
			return stopAgent()
		case strings.Contains(cmd, "command -v sha256sum") && strings.Contains(cmd, "command -v nohup"):
			return nil
		case strings.Contains(cmd, "nohup ./buildstudio-agent") && strings.Contains(cmd, " >agent.log"):
			if replaceAutostart || stops.Load() != 1 || stat(remote+"/"+unit) == nil {
				return errors.New("old systemd service still present")
			}
			starts.Add(1)
			return startOnSamePort(replacementRoot)
		case strings.Contains(cmd, "show --property=FragmentPath --value "+unit):
			if denyOwnership.Load() {
				return errors.New("unrelated service")
			}
			return nil
		case strings.Contains(cmd, "LoadState") && !strings.Contains(cmd, "enable-linger"):
			return nil
		case strings.Contains(cmd, "enable-linger"):
			linger.Add(1)
			if denyLinger.Load() {
				return errors.New("permission denied")
			}
			return nil
		case strings.Contains(cmd, "[ -f agent.log ]") && strings.Contains(cmd, "command -v nohup"):
			return nil
		case strings.Contains(cmd, "old=./buildstudio-agent\n") && strings.HasSuffix(cmd, restartBackground):
			restarts.Add(1)
			return nil
		case strings.Contains(cmd, "cd "+remote+"/"+updateDir+" && sha256sum --check"):
			manifest, err := io.ReadAll(channel)
			var expected string
			if b, err := read(updateDir + "/next"); err == nil {
				if !bytes.Equal(b, updated) {
					t.Error("wrong staged program")
				}
				expected = fmt.Sprintf("%x  next\n", sha256.Sum256(b))
			}
			if next, err := read(updateDir + "/agent.json.next"); err == nil {
				expected += fmt.Sprintf("%x  agent.json.next\n", sha256.Sum256(next))
			}
			if err != nil || expected == "" || string(manifest) != expected {
				t.Error("wrong staged update or checksum")
				return errors.New("invalid update")
			}
			if failChecksum.Load() {
				return errors.New("checksum failed")
			}
			return nil
		case strings.Contains(cmd, "systemctl --user --no-ask-password restart "+unit) &&
			strings.Contains(cmd, "is-active --quiet "+unit) && !strings.Contains(cmd, "enable "):
			restarts.Add(1)
			if failRestart.Swap(false) {
				return errors.New("cannot start new agent")
			}
			if reloadConfig.Swap(false) {
				// 模拟 systemd 停止旧实例并在原地址用修改后的配置启动真实 Agent。
				if err := stopAgent(); err != nil {
					return err
				}
				return startOnSamePort(root)
			}
			return nil
		case strings.Contains(cmd, "sha256sum --check"):
			dir := remote
			if strings.Contains(cmd, "cd "+remote+".install && sha256sum --check") {
				dir += ".install"
				stagedChecks.Add(1)
			}
			manifest, err := io.ReadAll(channel)
			if err != nil || failChecksum.Load() {
				return errors.New("checksum failed")
			}
			names := []string{"server.key", "server.crt", "agent.json", "buildstudio-agent"}
			if dir == remote || replaceAutostart {
				names = append(names, unit)
			}
			for _, name := range names {
				b, err := readAt(dir, name)
				if err != nil || !bytes.Contains(manifest, fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(b), name)) {
					t.Errorf("missing or invalid %s: %v", name, err)
					return errors.New("invalid upload")
				}
				if name == "buildstudio-agent" && !bytes.Equal(b, program) {
					return errors.New("wrong program")
				}
			}
			return nil
		case strings.Contains(cmd, "systemctl --user") && strings.Contains(cmd, "enable "+remote+"/"+unit) &&
			strings.Contains(cmd, "start "+unit) && strings.Contains(cmd, "is-enabled --quiet "+unit) && strings.Contains(cmd, "is-active --quiet "+unit):
			if starts.Add(1) == 1 {
				return startAgent(firstCtx, listener, root, true)
			}
			return startOnSamePort(replacementRoot)
		}
		return errors.New("unexpected SSH command")
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	server := &ssh.ServerConfig{NoClientAuth: true}
	server.AddHostKey(signer)
	addr := serveSSHWithFiles(t, server, files, run)
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	credential, err := s.SaveCredential(CredentialRequest{
		Credential: Credential{Kind: "ssh", Name: "tester", Host: addr, Username: "tester", Auth: "password"}, Secret: "test-only",
	})
	if err != nil {
		t.Fatal(err)
	}
	req := AgentDeployRequest{Node: node, Autostart: true, ShellEnabled: shellEnabled, CredentialID: credential.ID, Revision: credential.Revision}
	if !wantShell {
		req.Database = &AgentDatabaseSetup{Enabled: true, ReadOnly: true, MaxSessions: 3, IdleMinutes: 7, AllowedHosts: []string{"db.internal:3306"}}
	}
	deploy := func() (AgentDeployResult, error) {
		return s.DeployAgent(ctx, req, *cert, programs, func(string) {})
	}
	check, err := deploy()
	if err != nil || check.Fingerprint != ssh.FingerprintSHA256(signer.PublicKey()) || commands.Load() != 0 {
		t.Fatalf("first-use challenge: %+v, %v", check, err)
	}
	req.ConfirmedFingerprint = "wrong"
	if _, err = deploy(); err == nil || commands.Load() != 0 {
		t.Fatal("accepted wrong SSH fingerprint")
	}
	req.ConfirmedFingerprint, req.Revision = check.Fingerprint, "stale"
	if _, err = deploy(); err == nil || commands.Load() != 0 {
		t.Fatal("accepted stale SSH credentials")
	}
	req.Revision = credential.Revision
	failChecksum.Store(true)
	if _, err = deploy(); err == nil || !strings.Contains(err.Error(), "SHA-256") || starts.Load() != 0 || linger.Load() != 0 {
		t.Fatalf("checksum failure did not block start: %v", err)
	}
	if _, err := read("server.key"); err == nil {
		t.Fatal("failed upload left the private key behind")
	}
	failChecksum.Store(false)
	denyLinger.Store(true)
	if _, err = deploy(); err == nil || !strings.Contains(err.Error(), "linger") || starts.Load() != 0 || linger.Load() != 1 {
		t.Fatalf("linger permission failure did not block start: %v", err)
	}
	if _, err := read("agent.json"); err == nil {
		t.Fatal("denied autostart left the configuration behind")
	}
	denyLinger.Store(false)
	result, err := deploy()
	if err != nil || result.TestError != "" || result.NodeID != node.ID || result.Directory != remote ||
		result.Service != unit || !result.UserService || !s.agents.online(node.ID) {
		t.Fatalf("deployment result: %+v, %v", result, err)
	}
	defer func() {
		cancel()
		if running.Load() {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	}()
	checkShell := func(t *testing.T, enabled bool) {
		t.Helper()
		got, err := s.updateNode(node.ID)
		if err != nil {
			t.Fatal(err)
		}
		policy := got.Capabilities.Shell
		if policy == nil || policy.Enabled != enabled || policy.Native != enabled || policy.AllowlistEnabled == nil || *policy.AllowlistEnabled {
			t.Fatalf("reported shell policy %+v, want enabled and native %t with allowlist off", policy, enabled)
		}
	}
	checkShell(t, wantShell)
	if wantShell {
		t.Run("overwrite", func(t *testing.T) {
			if err := files.FileCmd.Filecmd(sftp.NewRequest("Mkdir", remote+"/old-data")); err != nil {
				t.Fatal(err)
			}
			before := map[string][]byte{}
			for _, name := range []string{"agent.json", "server.crt", "server.key", "buildstudio-agent", unit} {
				data, err := read(name)
				if err != nil {
					t.Fatal(err)
				}
				before[name] = data
			}
			assertOriginal := func() {
				t.Helper()
				if starts.Load() != 1 || stops.Load() != 0 || cleanups.Load() != 0 || stat(remote+"/old-data") != nil {
					t.Fatal("failed replacement interrupted the existing installation")
				}
				if err := s.TestAgent(ctx, node.ID); err != nil {
					t.Fatal("original Agent is no longer reachable", err)
				}
				for name, original := range before {
					if got, err := read(name); err != nil || !bytes.Equal(original, got) {
						t.Fatalf("failed replacement changed %s: %v", name, err)
					}
				}
				if err := stat(remote + ".install"); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("staging directory left after failed deployment: %v", err)
				}
			}

			cert, err = GenerateAgentCertificate("127.0.0.1", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			req.Node.ID, req.Node.Password, req.Node.TLSCertificate = p.ID(), replacementPassword, &cert.PEM
			if _, err := deploy(); err == nil {
				t.Fatal("same address accepted without overwrite")
			}
			assertOriginal()
			req.Overwrite, req.Autostart = true, replaceAutostart
			denyOwnership.Store(true)
			if _, err := deploy(); err == nil {
				t.Fatal("unverified service ownership accepted")
			}
			denyOwnership.Store(false)
			assertOriginal()
			checked := stagedChecks.Load()
			failChecksum.Store(true)
			if _, err := deploy(); err == nil || !strings.Contains(err.Error(), "SHA-256") || stagedChecks.Load() != checked+1 {
				t.Fatalf("staged checksum failure did not block replacement: %v", err)
			}
			failChecksum.Store(false)
			assertOriginal()

			denyRemoval.Store(true)
			if _, err := deploy(); err == nil || !strings.Contains(err.Error(), "未清空") {
				t.Fatalf("systemd cleanup failure did not block replacement: %v", err)
			}
			denyRemoval.Store(false)
			assertOriginal()

			result, err := deploy()
			if err != nil || result.NodeID != req.Node.ID || result.TestError != "" || result.Warning != "" || result.Directory != remote ||
				(result.Service == unit) != replaceAutostart || result.UserService != replaceAutostart {
				t.Fatalf("replacement result: %+v, %v", result, err)
			}
			if stops.Load() != 1 || starts.Load() != 2 || cleanups.Load() != 1 || stagedChecks.Load() != checked+3 {
				t.Fatalf("unexpected replacement sequence: stops=%d starts=%d cleanups=%d staging=%d", stops.Load(), starts.Load(), cleanups.Load(), stagedChecks.Load())
			}
			if err := stat(remote + "/old-data"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("old data carried over into the new installation: %v", err)
			}
			var cfg agentruntime.Config
			raw, err := read("agent.json")
			if err != nil || json.Unmarshal(raw, &cfg) != nil || cfg.AgentID != req.Node.ID || cfg.Password != replacementPassword || !cfg.Shell.Enabled || cfg.Shell.AllowlistEnabled {
				t.Fatal("replacement did not use the new identity and shell settings")
			}
			if pem, err := read("server.crt"); err != nil || string(pem) != cert.PEM || bytes.Equal(pem, before["server.crt"]) {
				t.Fatal("replacement did not install a new certificate")
			}
			nodes, err := s.Agents()
			if err != nil || len(nodes) != 1 || nodes[0].ID != req.Node.ID || nodes[0].Address != node.Address ||
				nodes[0].SSHCredentialID != credential.ID || nodes[0].TLSCertificate == nil || nodes[0].TLSCertificate.PEM != cert.PEM {
				t.Fatal("replacement did not replace the local registration and trust binding", err)
			}
			if count, err := s.db.Model("agent_connection").Where("agent_id", node.ID).Count(); err != nil || count != 0 {
				t.Fatal("old connection credentials were retained", err)
			}
			if err := s.TestAgent(ctx, req.Node.ID); err != nil {
				t.Fatal("replacement Agent is unreachable", err)
			}
		})
		return
	}
	// 另用显式关闭 Shell 的节点验证更新不依赖 Shell，并在重启后加载开启配置。
	if _, err := deploy(); err == nil || starts.Load() != 1 {
		t.Fatal("duplicate installation accepted")
	}
	t.Run("update", func(t *testing.T) {
		saved, err := s.updateNode(node.ID)
		if err != nil || saved.SSHCredentialID != credential.ID {
			t.Fatal("missing deployment credential", err)
		}
		choices, err := s.AgentUpdateCredentials(node.ID)
		if err != nil || len(choices) != 1 || choices[0].ID != credential.ID {
			t.Fatal("SSH credential lookup requires shell or lost the credential", err)
		}
		before := map[string][]byte{}
		for _, name := range []string{"agent.json", "server.crt", "server.key", unit} {
			before[name], err = read(name)
			if err != nil {
				t.Fatal(err)
			}
		}
		programs := fstest.MapFS{"agentbin/buildstudio-agent-linux-arm64.zst": {Data: compressedAgent(t, updated)}}
		request := AgentUpdateRequest{NodeID: node.ID, Address: node.Address, CredentialID: credential.ID, Revision: credential.Revision}
		update := func() (AgentUpdateResult, error) { return s.UpdateAgent(ctx, request, programs, func(string) {}) }
		checkFiles := func(want []byte) {
			t.Helper()
			for name, original := range before {
				data, err := read(name)
				if err != nil || !bytes.Equal(data, original) {
					t.Fatalf("%s changed: %v", name, err)
				}
			}
			if data, err := read("buildstudio-agent"); err != nil || !bytes.Equal(data, want) {
				t.Fatalf("unexpected executable: %v", err)
			}
			for _, name := range []string{"next", "previous", "candidate"} {
				if _, err := read(updateDir + "/" + name); err == nil {
					t.Fatalf("temporary file %s left behind", name)
				}
			}
		}
		probe, err := update()
		if err != nil || probe.Fingerprint != check.Fingerprint {
			t.Fatalf("check host: %+v, %v", probe, err)
		}
		request.ConfirmedFingerprint = probe.Fingerprint
		client, _, err := s.agentDeploySSH(ctx, "127.0.0.1", credential.ID, credential.Revision, probe.Fingerprint)
		if err != nil || client == nil {
			t.Fatal("failed to open authenticated SSH session", err)
		}
		target := deployHost{dir: remote}
		if err := target.checkInstalledVersion(client, "1.2.0"); err != nil {
			t.Fatal(err)
		}
		if err := target.checkInstalledVersion(client, "1.0.0"); err == nil {
			t.Fatal("accepted stale reported version")
		}
		client.Close()
		request.Revision = "stale"
		if _, err := update(); err == nil {
			t.Fatal("accepted stale revision")
		}
		request.Revision = credential.Revision
		request.Address = "https://other.example.com"
		if _, err := update(); err == nil {
			t.Fatal("accepted stale node address")
		}
		request.Address = node.Address
		// 模拟旧版登记的节点，没有保存部署凭证。
		saved.SSHCredentialID = ""
		if err := writeAgentNode(s.db, saved); err != nil {
			t.Fatal(err)
		}
		other := saved
		other.ID = p.ID()
		if err := writeAgentNode(s.db, other); err != nil {
			t.Fatal(err)
		}
		request.NodeID = other.ID
		if _, err := update(); err == nil || !strings.Contains(err.Error(), "节点 ID") || restarts.Load() != 0 {
			t.Fatalf("wrong installation accepted: %v", err)
		}
		request.NodeID = node.ID
		saved.Health.RunningTasks = 1
		if err := writeAgentNode(s.db, saved); err != nil {
			t.Fatal(err)
		}
		if _, err := update(); err == nil || !strings.Contains(err.Error(), "构建任务") {
			t.Fatalf("busy agent accepted: %v", err)
		}
		saved.Health.RunningTasks = 0
		if err := writeAgentNode(s.db, saved); err != nil {
			t.Fatal(err)
		}
		failChecksum.Store(true)
		if _, err := update(); err == nil || !strings.Contains(err.Error(), "SHA-256") || restarts.Load() != 0 {
			t.Fatalf("bad checksum accepted: %v", err)
		}
		checkFiles(program)
		failChecksum.Store(false)
		failRestart.Store(true)
		if _, err := update(); err == nil || !strings.Contains(err.Error(), "已恢复旧程序并通过连接测试") || restarts.Load() != 2 {
			t.Fatalf("rollback: %v", err)
		}
		checkFiles(program)
		if got, err := s.updateNode(node.ID); err != nil || got.SSHCredentialID != "" {
			t.Fatal("failed update changed credential binding", err)
		}
		s.agents.mu.Lock()
		previous := s.agents.sessions[node.ID]
		s.agents.mu.Unlock()
		result, err := update()
		if err != nil || result.Version != "deploy-test" || result.Warning != "" || restarts.Load() != 3 || !s.agents.online(node.ID) {
			t.Fatalf("update result: %+v, %v", result, err)
		}
		s.agents.mu.Lock()
		current := s.agents.sessions[node.ID]
		s.agents.mu.Unlock()
		if current == previous {
			t.Fatal("tested old session")
		}
		checkFiles(updated)
		if got, err := s.updateNode(node.ID); err != nil || got.SSHCredentialID != credential.ID || got.TLSCertificate.PEM != cert.PEM {
			t.Fatal("successful update lost credential or TLS binding", err)
		}
	})
	t.Run("restart", func(t *testing.T) {
		request := AgentUpdateRequest{NodeID: node.ID, Address: node.Address, CredentialID: credential.ID, Revision: credential.Revision}
		restart := func() (AgentUpdateResult, error) {
			return s.RestartAgent(ctx, request, func(stage string) {
				if strings.Contains(stage, "上传") || strings.Contains(stage, "替换") {
					t.Errorf("restart tried to change the executable: %s", stage)
				}
			})
		}
		initial := restarts.Load()
		probe, err := restart()
		if err != nil || probe.Fingerprint != check.Fingerprint || restarts.Load() != initial {
			t.Fatalf("restart skipped SSH trust: %+v, %v", probe, err)
		}
		request.ConfirmedFingerprint = probe.Fingerprint
		request.Revision = "stale"
		if _, err := restart(); err == nil {
			t.Fatal("accepted stale SSH credential for restart")
		}
		request.Revision = credential.Revision
		s.agents.mu.Lock()
		previous := s.agents.sessions[node.ID]
		previous.shell = &agentShellRun{expires: time.Now().Add(time.Minute), update: p.ShellEvent{State: p.Running}}
		s.agents.mu.Unlock()
		if _, err := restart(); err == nil || !strings.Contains(err.Error(), "Shell") {
			t.Fatalf("active Shell did not block restart: %v", err)
		}
		s.agents.mu.Lock()
		previous.shell = nil
		s.agents.mu.Unlock()

		conn, _, err := s.agentDeploySSH(ctx, "127.0.0.1", credential.ID, credential.Revision, probe.Fingerprint)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		client, err := sftp.NewClient(conn)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		writeConfig := func(data []byte) {
			t.Helper()
			if err := client.Remove(remote + "/agent.json"); err != nil {
				t.Fatal(err)
			}
			if err := (deployFile{"agent.json", data, 0600}).upload(client, remote+"/agent.json"); err != nil {
				t.Fatal(err)
			}
		}
		original, err := read("agent.json")
		if err != nil {
			t.Fatal(err)
		}
		for _, invalid := range [][]byte{
			[]byte("{"),
			bytes.Replace(original, []byte(node.ID), []byte(p.ID()), 1),
			bytes.Replace(original, []byte("0.0.0.0:"+port), []byte("bad listen"), 1),
			bytes.Replace(original, []byte("server.key"), nil, 1),
			bytes.Replace(original, []byte("controllerCertificates"), []byte("missingCertificates"), 1),
		} {
			writeConfig(invalid)
			if _, err := restart(); err == nil || !strings.Contains(err.Error(), "agent.json") || strings.Contains(err.Error(), node.Password) {
				t.Fatalf("expected safe configuration error: %v", err)
			}
		}
		if restarts.Load() != initial {
			t.Fatal("restarted before passing safety checks")
		}
		writeConfig(bytes.Replace(original, []byte(`"enabled": false`), []byte(`"enabled": true`), 1))
		before := map[string][]byte{}
		for _, name := range []string{"agent.json", "server.crt", "server.key", "buildstudio-agent", unit} {
			before[name], err = read(name)
			if err != nil {
				t.Fatal(err)
			}
		}
		failRestart.Store(true)
		if _, err := restart(); err == nil || !strings.Contains(err.Error(), "重启") || restarts.Load() != initial+1 {
			t.Fatalf("restart failure should not trigger rollback or a second restart: %v", err)
		}
		reloadConfig.Store(true)
		result, err := restart()
		if err != nil || result.Version != "deploy-test" || result.Warning != "" || restarts.Load() != initial+2 {
			t.Fatalf("systemd restart: %+v, %v", result, err)
		}
		checkShell(t, true)
		s.agents.mu.Lock()
		current := s.agents.sessions[node.ID]
		s.agents.mu.Unlock()
		if previous == current || !s.agents.online(node.ID) || s.agents.isUpdating(node.ID) {
			t.Fatal("restart did not release the node and verify a new session")
		}
		for name, original := range before {
			if got, err := read(name); err != nil || !bytes.Equal(got, original) {
				t.Fatalf("restart changed %s: %v", name, err)
			}
		}
		t.Run("legacy multi-controller certificate enrollment", func(t *testing.T) {
			other, err := Open(t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			second := node
			second.ID, second.Password = p.ID(), other.GenerateAgentPassword()
			if _, err := other.AddAgent(second); err != nil {
				t.Fatal(err)
			}
			secondSSH, err := other.SaveCredential(CredentialRequest{
				Credential: Credential{Kind: "ssh", Name: "second", Host: addr, Username: "tester", Auth: "password"}, Secret: "test-only",
			})
			if err != nil {
				t.Fatal(err)
			}
			secondRequest := request
			secondRequest.NodeID, secondRequest.CredentialID, secondRequest.Revision = second.ID, secondSSH.ID, secondSSH.Revision
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(before["agent.json"], &raw); err != nil {
				t.Fatal(err)
			}
			delete(raw, "controllerCertificates")
			raw["controllers"], _ = json.Marshal(map[string]string{second.ID: second.Password})
			raw["custom"] = json.RawMessage(`{"exact":9007199254740993,"nested":["keep"]}`)
			legacy, err := json.Marshal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(legacy, &raw); err != nil {
				t.Fatal(err)
			}
			writeConfig(legacy)
			bundle := fstest.MapFS{"agentbin/buildstudio-agent-linux-arm64.zst": {Data: compressedAgent(t, updated)}}
			update := func(studio *Studio, req AgentUpdateRequest) (AgentUpdateResult, error) {
				return studio.UpdateAgent(ctx, req, bundle, func(string) {})
			}
			edited := append(bytes.Clone(legacy), '\n')
			_, err = s.UpdateAgent(ctx, request, bundle, func(stage string) {
				if strings.Contains(stage, "校验上传文件") {
					writeConfig(edited)
				}
			})
			if err == nil || !strings.Contains(err.Error(), "其他操作修改") {
				t.Fatalf("concurrent edit ignored: %v", err)
			}
			if data, err := read("agent.json"); err != nil || !bytes.Equal(data, edited) {
				t.Fatal("overwrote concurrent edit", err)
			}
			writeConfig(legacy)
			failRestart.Store(true)
			if _, err := update(s, request); err == nil || !strings.Contains(err.Error(), "已恢复旧程序") {
				t.Fatalf("migration rollback: %v", err)
			}
			if data, err := read("agent.json"); err != nil || !bytes.Equal(data, legacy) {
				t.Fatal("rollback did not restore the exact legacy configuration", err)
			}
			reloadConfig.Store(true)
			result, err := update(s, request)
			if err != nil || result.EnrollmentOnly || !strings.Contains(result.Warning, "1 个控制端") {
				t.Fatalf("first migration: %+v %v", result, err)
			}
			firstData, err := read("agent.json")
			var cfg agentruntime.Config
			if err != nil || json.Unmarshal(firstData, &cfg) != nil || len(cfg.PendingControllerIDs) != 1 || cfg.PendingControllerIDs[0] != second.ID ||
				len(cfg.ControllerCertificates) != 1 || cfg.ControllerCertificates[node.ID] == "" || cfg.Controllers[second.ID] != second.Password {
				t.Fatal("first migration did not preserve pending controller", err)
			}
			beforeEnroll := restarts.Load()
			s.agents.mu.Lock()
			firstSession := s.agents.sessions[node.ID]
			s.agents.mu.Unlock()
			if !wantShell {
				// 模拟旧进程没有加载新配置，连接验证失败时必须原样回退，不得补做程序更新。
				ignoreNewConfig.Store(true)
				only := secondRequest
				only.EnrollOnly = true
				_, err := update(other, only)
				ignoreNewConfig.Store(false)
				if err == nil || !strings.Contains(err.Error(), "未重启 Agent") || restarts.Load() != beforeEnroll {
					t.Fatalf("unsupported enrollment should fail without restart: %v", err)
				}
				if got, err := read("agent.json"); err != nil || !bytes.Equal(got, firstData) {
					t.Fatal("failed enrollment did not restore agent.json", err)
				}
			}
			// 不提供任何可执行程序，待登记控制端应自动走仅上传配置的路径。
			secondRequest.ExpectedVersion = "0.0.1" // 离线期间缓存的旧版本
			result, err = other.UpdateAgent(ctx, secondRequest, nil, func(string) {})
			if err != nil || result.Warning != "" || !result.EnrollmentOnly || result.Version != "deploy-test" {
				t.Fatalf("automatic online enrollment: %+v %v", result, err)
			}
			data, err := read("agent.json")
			var final agentruntime.Config
			if err != nil || json.Unmarshal(data, &final) != nil || len(final.PendingControllerIDs) != 0 || len(final.ControllerCertificates) != 2 ||
				final.ControllerCertificates[node.ID] != cfg.ControllerCertificates[node.ID] ||
				final.ControllerCertificates[second.ID] != testClientCertificate(t, other, second.ID) || bytes.Contains(data, []byte("PRIVATE KEY")) {
				t.Fatal("second enrollment changed an existing binding or exposed a private key", err)
			}
			var merged map[string]json.RawMessage
			if err := json.Unmarshal(data, &merged); err != nil {
				t.Fatal(err)
			}
			for name, value := range raw {
				if !bytes.Equal(merged[name], value) {
					t.Fatalf("changed field %s", name)
				}
			}
			secondRequest.EnrollOnly = true
			result, err = other.UpdateAgent(ctx, secondRequest, nil, func(stage string) {
				if strings.Contains(stage, "上传") || strings.Contains(stage, "合并") {
					t.Errorf("repeated enrollment changed files: %s", stage)
				}
			})
			if err != nil || !result.EnrollmentOnly || restarts.Load() != beforeEnroll {
				t.Fatalf("expected idempotent enrollment without restart: %+v %v", result, err)
			}
			if err := s.TestAgent(ctx, node.ID); err != nil {
				t.Fatal("first controller unavailable", err)
			}
			s.agents.mu.Lock()
			sameSession := firstSession != nil && firstSession == s.agents.sessions[node.ID]
			s.agents.mu.Unlock()
			if !sameSession {
				t.Fatal("registration interrupted the first controller session")
			}
			if stat(remote+"/"+updateDir) == nil {
				t.Fatal("left credentials in the staging directory")
			}
		})
		beforeNohup := restarts.Load()
		if err := client.Remove(remote + "/" + unit); err != nil {
			t.Fatal(err)
		}
		if _, err := restart(); err != nil || restarts.Load() != beforeNohup+1 {
			t.Fatalf("nohup restart: %v", err)
		}
	})
}

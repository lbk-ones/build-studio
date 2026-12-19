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
	"path/filepath"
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

// 在内存 SFTP 服务器上检查上传的文件。模拟 Linux 命令，使用收到的配置、证书和私钥启动真实 Agent。
func TestAgentSSHDeployment(t *testing.T) {
	t.Run("default", func(t *testing.T) { testAgentSSHDeployment(t, nil) })
	t.Run("shell disabled", func(t *testing.T) { testAgentSSHDeployment(t, new(false)) })
}

func testAgentSSHDeployment(t *testing.T, shellEnabled *bool) {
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
	read := func(name string) ([]byte, error) {
		r := sftp.NewRequest("Get", remote+"/"+name)
		r.Flags = 1 // SSH_FXF_READ
		file, err := files.FileGet.Fileread(r)
		if err != nil {
			return nil, err
		}
		return io.ReadAll(io.NewSectionReader(file, 0, 1<<20))
	}
	program := bytes.Repeat([]byte("test-agent"), 20000)
	programs := fstest.MapFS{"agentbin/buildstudio-agent-linux-arm64": &fstest.MapFile{Data: program}}
	root := t.TempDir()
	var commands, starts, linger, restarts atomic.Int32
	var failChecksum, denyLinger, failRestart atomic.Bool
	updated := bytes.Repeat([]byte("new-agent"), 13000)
	done := make(chan error, 1)
	firstCtx, stopFirst := context.WithCancel(ctx)
	defer stopFirst()
	startAgent := func(parent context.Context, socket net.Listener, initial bool) error {
		var cfg agentruntime.Config
		data, err := read("agent.json")
		if err != nil || json.Unmarshal(data, &cfg) != nil || cfg.Listen != "0.0.0.0:"+port ||
			cfg.TLSCertFile != "server.crt" || cfg.TLSKeyFile != "server.key" {
			return errors.New("unexpected configuration")
		}
		if initial && (cfg.Shell.Enabled != wantShell || cfg.Shell.AllowlistEnabled) {
			return fmt.Errorf("deployed shell enabled=%t allowlist=%t, want %t and false", cfg.Shell.Enabled, cfg.Shell.AllowlistEnabled, wantShell)
		}
		cfg.TLSCertFile = filepath.Join(root, cfg.TLSCertFile)
		cfg.TLSKeyFile = filepath.Join(root, cfg.TLSKeyFile)
		agent, err := agentruntime.Open(root, "deploy-test", cfg)
		if err != nil {
			return err
		}
		go func() {
			err := agent.Serve(parent, socket)
			agent.Close()
			done <- err
		}()
		return nil
	}
	var reloadConfig atomic.Bool
	run := func(cmd string, channel ssh.Channel) error {
		commands.Add(1)
		if strings.Contains(cmd, node.Password) || strings.Contains(cmd, "PRIVATE KEY") {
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
		case strings.Contains(cmd, "LoadState") && !strings.Contains(cmd, "enable-linger"):
			return nil
		case strings.Contains(cmd, "enable-linger"):
			linger.Add(1)
			if denyLinger.Load() {
				return errors.New("permission denied")
			}
			return nil
		case strings.Contains(cmd, "show --property=FragmentPath --value "+unit):
			return nil
		case strings.Contains(cmd, "[ -f agent.log ]") && strings.Contains(cmd, "command -v nohup"):
			return nil
		case strings.Contains(cmd, "old=./buildstudio-agent\n") && strings.HasSuffix(cmd, restartBackground):
			restarts.Add(1)
			return nil
		case strings.Contains(cmd, "cd "+remote+"/"+updateDir+" && sha256sum --check"):
			manifest, err := io.ReadAll(channel)
			b, readErr := read(updateDir + "/next")
			if err != nil || readErr != nil || !bytes.Equal(b, updated) ||
				string(manifest) != fmt.Sprintf("%x  next\n", sha256.Sum256(b)) {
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
				stopFirst()
				if err := <-done; err != nil {
					done <- err
					return err
				}
				socket, err := net.Listen("tcp", listener.Addr().String())
				if err == nil {
					err = startAgent(ctx, socket, false)
				}
				if err != nil {
					if socket != nil {
						socket.Close()
					}
					done <- err
					return err
				}
			}
			return nil
		case strings.Contains(cmd, "sha256sum --check"):
			manifest, err := io.ReadAll(channel)
			if err != nil || failChecksum.Load() {
				return errors.New("checksum failed")
			}
			for _, name := range []string{"server.key", "server.crt", "agent.json", "buildstudio-agent", unit} {
				b, err := read(name)
				if err != nil || !bytes.Contains(manifest, fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(b), name)) {
					t.Errorf("missing or invalid %s: %v", name, err)
					return errors.New("invalid upload")
				}
				if name == "buildstudio-agent" && !bytes.Equal(b, program) {
					return errors.New("wrong program")
				}
				if name == "server.key" || name == "server.crt" {
					if err := os.WriteFile(filepath.Join(root, name), b, 0600); err != nil {
						return err
					}
				}
			}
			return nil
		case strings.Contains(cmd, "systemctl --user") && strings.Contains(cmd, "enable "+remote+"/"+unit) &&
			strings.Contains(cmd, "start "+unit) && strings.Contains(cmd, "is-enabled --quiet "+unit) && strings.Contains(cmd, "is-active --quiet "+unit):
			starts.Add(1)
			return startAgent(firstCtx, listener, true)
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
		if err := <-done; err != nil {
			t.Fatal(err)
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
	// 另用显式关闭 Shell 的节点验证更新不依赖 Shell，并在重启后加载开启配置。
	if wantShell {
		return
	}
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
		programs := fstest.MapFS{"agentbin/buildstudio-agent-linux-arm64": &fstest.MapFile{Data: updated}}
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
		if err := client.Remove(remote + "/" + unit); err != nil {
			t.Fatal(err)
		}
		if _, err := restart(); err != nil || restarts.Load() != initial+3 {
			t.Fatalf("nohup restart: %v", err)
		}
	})
}

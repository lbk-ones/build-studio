package agentruntime

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

// Run the test binary itself, never a machine-dependent system shell. The stream
// waits for an acknowledgement on disk so the two writes cannot be coalesced.
func TestAgentShellHelper(t *testing.T) {
	if len(os.Args) != 4 || os.Args[2] != "--" {
		return
	}
	switch os.Args[3] {
	case "stream":
		fmt.Print("ready\nmasked-")
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat("continue"); err == nil {
				break
			}
			if time.Now().After(deadline) {
				os.Exit(99)
			}
		}
		fmt.Fprint(os.Stderr, "token / 你好 / controller-password\n")
	case "fail":
		os.Exit(23)
	case "large":
		chunk := bytes.Repeat([]byte("z"), 32<<10)
		for range p.ShellOutputLimit/len(chunk) + 1 {
			_, _ = os.Stdout.Write(chunk)
		}
	default:
		t.Fatal("unexpected test helper argument")
	}
	os.Exit(0)
}

func TestAgentShellConfigModes(t *testing.T) {
	for _, tc := range []struct {
		config string
		native bool
	}{
		{`{}`, false},
		{`{"enabled":true}`, true},
		{`{"enabled":true,"allowlistEnabled":false,"allowlist":{"disk":["ignored"]}}`, true},
		{`{"enabled":true,"allowlistEnabled":true}`, false},
		{`{"enabled":true,"native":false}`, true},
		{`{"enabled":true,"native":true,"allowlistEnabled":true}`, false},
		{`{"enabled":false,"native":true}`, false},
	} {
		var cfg ShellConfig
		if err := json.Unmarshal([]byte(tc.config), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.nativeEnabled() != tc.native {
			t.Errorf("wrong terminal policy for %s", tc.config)
		}
		data, err := json.Marshal(cfg)
		if err != nil || bytes.Contains(data, []byte(`"native"`)) {
			t.Errorf("unexpected shell config: %s %v", data, err)
		}
	}
}

func TestAgentShellRequiresTLSAndFixedCommands(t *testing.T) {
	cfg := Config{Listen: "127.0.0.1:0", AgentID: p.ID(), Password: "test-password", Shell: ShellConfig{Enabled: true}}
	if r, err := Open(t.TempDir(), "test", cfg); err == nil {
		r.Close()
		t.Fatal("enabled a Shell without TLS")
	}
	cfg.TLSCertFile = "cert.pem"
	if err := cfg.validateShell(); err == nil {
		t.Fatal("accepted a certificate without its private key")
	}
	cfg.TLSKeyFile = "key.pem"
	cfg.Shell.Directory = "relative"
	if err := cfg.validateShell(); err == nil {
		t.Fatal("accepted relative shell directory")
	}
	cfg.Shell.AllowlistEnabled = true
	for _, argv := range [][]string{nil, {"relative"}, {os.Args[0], "invalid\x00argument"}} {
		cfg.Shell.Allowlist = map[string][]string{"example": argv}
		if err := cfg.validateShell(); err == nil {
			t.Errorf("accepted invalid command %q", argv)
		}
	}
}

type shellPeer struct {
	ctx context.Context
	ws  *websocket.Conn
	r   *Runtime
}

func (s shellPeer) send(t *testing.T, kind, id string, payload any) {
	t.Helper()
	if err := agentwire.Send(s.ctx, s.ws, kind, id, payload); err != nil {
		t.Fatal(err)
	}
}

func (s shellPeer) read(t *testing.T, kind string) p.Envelope {
	t.Helper()
	msg, err := agentwire.Read(s.ctx, s.ws)
	if err != nil || msg.Type != kind {
		t.Fatalf("expected %s, got %s: %v", kind, msg.Type, err)
	}
	return msg
}

func (s shellPeer) start(t *testing.T, name string) string {
	t.Helper()
	id := p.ID()
	s.send(t, p.ShellRun, id, p.ShellRequest{Name: name})
	return id
}

func (s shellPeer) event(t *testing.T, id string) p.ShellEvent {
	t.Helper()
	msg := s.read(t, p.ShellUpdate)
	event, err := p.Decode[p.ShellEvent](msg)
	if err != nil || msg.CorrelationID != id {
		t.Fatalf("invalid Shell update for %s, got %s: %v", id, msg.CorrelationID, err)
	}
	return event
}

func connectShell(t *testing.T, enabled bool) shellPeer {
	t.Helper()
	return connectShellPolicy(t, enabled, true, []string{"fail", "large", "stream"})
}

func connectShellPolicy(t *testing.T, enabled, restricted bool, aliases []string) shellPeer {
	t.Helper()
	return connectPeer(t, enabled, restricted, aliases, 30)
}

func connectPeer(t *testing.T, enabled, restricted bool, aliases []string, heartbeatSeconds int) shellPeer {
	t.Helper()
	root := t.TempDir()
	t.Setenv("PATH", root) // Keep the capabilities scan independent of the host's installed tools.
	// Borrow httptest's certificate and its client trust pool for the real ServeTLS listener.
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	key, err := x509.MarshalPKCS8PrivateKey(fixture.TLS.Certificates[0].PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	writePEM := func(name, kind string, data []byte) string {
		file := filepath.Join(root, name)
		if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	cfg := Config{
		Listen: "127.0.0.1:0", AgentID: p.ID(), Password: "controller-password",
		TLSCertFile: writePEM("cert.pem", "CERTIFICATE", fixture.Certificate().Raw),
		TLSKeyFile:  writePEM("key.pem", "PRIVATE KEY", key),
		RedactEnv:   []string{"BUILDSTUDIO_SHELL_TEST_SECRET"},
	}
	t.Setenv(cfg.RedactEnv[0], "masked-token")
	identity := registerTestController(t, &cfg, cfg.AgentID)
	fixture.Client().Transport.(*http.Transport).TLSClientConfig.Certificates = []tls.Certificate{identity}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Shell.Enabled = enabled
	cfg.Shell.AllowlistEnabled = restricted
	cfg.Shell.Allowlist = make(map[string][]string)
	for _, name := range aliases {
		cfg.Shell.Allowlist[name] = []string{self, "-test.run=^TestAgentShellHelper$", "--", name}
	}
	r, err := Open(root, "test", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	done := make(chan error, 1)
	go func() { done <- r.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+ln.Addr().String()+p.WebSocketPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth(cfg.AgentID, cfg.Password)
	ws, resp, err := websocket.Dial(ctx, req.URL.String(), &websocket.DialOptions{HTTPClient: fixture.Client(), HTTPHeader: req.Header})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	ws.SetReadLimit(p.FrameLimit)
	if resp.TLS == nil || resp.TLS.Version != tls.VersionTLS13 || len(resp.TLS.VerifiedChains) == 0 {
		t.Fatal("expected an authenticated TLS 1.3 connection")
	}
	s := shellPeer{ctx, ws, r}
	hello := s.read(t, p.Hello)
	s.send(t, p.Welcome, hello.CorrelationID, p.SessionInfo{ProtocolVersion: p.Version, HeartbeatInterval: heartbeatSeconds, MaxConcurrency: 1})
	report := s.read(t, p.CapabilitiesReport)
	caps, err := p.Decode[p.Capabilities](report)
	var want []string
	if enabled && restricted {
		want = aliases
	}
	if err != nil || caps.Shell == nil || caps.Shell.Enabled != enabled || caps.Shell.AllowlistEnabled == nil ||
		*caps.Shell.AllowlistEnabled != restricted || caps.Shell.Native != (enabled && !restricted) || !slices.Equal(caps.Shell.Commands, want) ||
		bytes.Contains(report.Payload, []byte("TestAgentShellHelper")) {
		t.Fatalf("unexpected Shell capabilities: %s", report.Payload)
	}
	resume := s.read(t, p.Resume)
	s.send(t, p.ResumeResult, resume.CorrelationID, p.ResumeResponse{})
	return s
}

func TestAgentShellDisabledByDefault(t *testing.T) {
	s := connectShell(t, false)
	if result := s.event(t, s.start(t, "fail")); result.State != p.Failed || result.Error == "" || result.ExitCode != nil {
		t.Fatalf("expected refusal even for an allowlisted name, got %+v", result)
	}
}

func TestAgentShellHostPathNegotiation(t *testing.T) {
	s := connectShellPolicy(t, true, false, nil)
	for _, host := range []bool{false, true} {
		session := p.ID()
		s.send(t, p.TerminalCall, p.ID(), p.TerminalRequest{SessionID: session, Action: p.TermOpen, FilesOnly: true, HostFiles: host})
		opened, err := p.Decode[p.TerminalResponse](s.read(t, p.TerminalReply))
		if err != nil || opened.Error != "" || opened.SessionID != session {
			t.Fatal("open failed", opened, err)
		}
		if !host {
			if opened.File != nil {
				t.Fatalf("legacy connection got host path: %+v", opened.File)
			}
		} else if opened.File == nil || !strings.HasSuffix(opened.File.Home, "/"+s.r.config.AgentID+"/terminal") {
			t.Fatalf("missing initial directory: %+v", opened.File)
		}
		s.send(t, p.TerminalCall, p.ID(), p.TerminalRequest{SessionID: session, Action: p.TermClose})
	}
}

func TestAgentShellPolicySwitch(t *testing.T) {
	for _, tc := range []struct {
		name                string
		enabled, restricted bool
		aliases             []string
		message             string
	}{
		{"disabled", false, false, nil, "未开放"},
		{"interactive", true, false, nil, "白名单"},
		{"inactive aliases", true, false, []string{"fail"}, "白名单"},
		{"deny all", true, true, nil, "白名单"},
		{"restricted", true, true, []string{"stream"}, "白名单"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := connectShellPolicy(t, tc.enabled, tc.restricted, tc.aliases)
			// Exercise both file-only and terminal requests against restricted nodes.
			// An interactive node also accepts file-only requests without extra switches.
			for _, filesOnly := range []bool{true, false} {
				if tc.enabled && !tc.restricted && !filesOnly {
					continue
				}
				id := p.ID()
				s.send(t, p.TerminalCall, id, p.TerminalRequest{SessionID: p.ID(), Action: p.TermOpen, FilesOnly: filesOnly, HostFiles: true, Cols: 80, Rows: 24})
				msg := s.read(t, p.TerminalReply)
				resp, err := p.Decode[p.TerminalResponse](msg)
				allowed := tc.enabled && !tc.restricted
				if err != nil || (resp.Error == "") != allowed || msg.CorrelationID != id {
					t.Fatalf("native access, want allowed=%t: %+v %v", allowed, resp, err)
				}
				if allowed {
					s.send(t, p.TerminalCall, p.ID(), p.TerminalRequest{SessionID: resp.SessionID, Action: p.TermClose})
				}
			}
			if result := s.event(t, s.start(t, "fail")); result.State != p.Failed || result.ExitCode != nil || !strings.Contains(result.Error, tc.message) {
				t.Fatalf("unexpected command response: %+v", result)
			}
		})
	}
}

func TestAgentShellAllowlistAndExitCode(t *testing.T) {
	s := connectShell(t, true)
	if result := s.event(t, s.start(t, "fail extra")); result.State != p.Failed || result.Error == "" || result.ExitCode != nil {
		t.Fatalf("expected exact alias matching, got %+v", result)
	}
	if result := s.event(t, s.start(t, "fail")); result.State != p.Failed || result.ExitCode == nil || *result.ExitCode != 23 {
		t.Fatalf("expected exit code 23, got %+v", result)
	}
}

func TestAgentShellStreamAndCleanup(t *testing.T) {
	for _, action := range []string{"finish", "cancel", "disconnect"} {
		t.Run(action, func(t *testing.T) {
			s := connectShell(t, true)
			owner := s.r.controllers[s.r.config.AgentID]
			id := s.start(t, "stream")
			if first := s.event(t, id); first.State != p.Running || first.Data != "ready\n" {
				t.Fatalf("expected live output without a partial secret, got %+v", first)
			}
			if busy := s.event(t, s.start(t, "fail")); busy.State != p.Failed || busy.ExitCode != nil || busy.Error == "" {
				t.Fatalf("concurrency limit not enforced: %+v", busy)
			}
			switch action {
			case "finish":
				entries, err := os.ReadDir(owner.work)
				if err != nil || len(entries) != 1 {
					t.Fatalf("expected one temporary workspace, got %v: %v", entries, err)
				}
				if err := os.WriteFile(filepath.Join(owner.work, entries[0].Name(), "continue"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				var output strings.Builder
				for {
					event := s.event(t, id)
					output.WriteString(event.Data)
					if event.State != p.Running {
						if event.State != p.Succeeded || event.ExitCode == nil || *event.ExitCode != 0 || output.String() != "*** / 你好 / ***\n" {
							t.Fatalf("invalid output %q or completion %+v", output.String(), event)
						}
						break
					}
				}
			case "cancel":
				s.send(t, p.ShellCancel, id, struct{}{})
				if result := s.event(t, id); result.State != p.Cancelled || result.ExitCode != nil {
					t.Fatalf("expected cancellation, got %+v", result)
				}
			case "disconnect":
				_ = s.ws.CloseNow()
			}
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				s.r.mu.Lock()
				free := s.r.running == 0 && len(owner.running) == 0
				s.r.mu.Unlock()
				if free {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("Shell did not release its concurrency slot")
				}
			}
			if entries, err := os.ReadDir(owner.work); err != nil || len(entries) != 0 {
				t.Fatalf("temporary workspace remains: %v, %v", entries, err)
			}
		})
	}
}

func TestAgentShellOutputLimit(t *testing.T) {
	s := connectShell(t, true)
	id := s.start(t, "large")
	total := 0
	for {
		event := s.event(t, id)
		total += len(event.Data)
		if event.State != p.Running {
			if event.State != p.Failed || event.Error == "" || total == 0 || total > p.ShellOutputLimit {
				t.Fatalf("output limit: received %d bytes, state %s, error %q", total, event.State, event.Error)
			}
			break
		}
	}
}

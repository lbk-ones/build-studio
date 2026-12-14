package studio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

func TestAgentSSHBoundToHostAndPolicy(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	addr, fp := testSSHServer(t, "test-only", nil)
	save := func(host string) Credential {
		t.Helper()
		item, err := s.SaveCredential(CredentialRequest{
			Credential: Credential{Name: host, Kind: "ssh", Host: host, Username: "tester", Auth: "password", HostKey: fp},
			Secret:     "test-only",
		})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	same, other := save(addr), save("localhost:2222")
	nodeID := p.ID()
	session := &agentSession{ready: true, client: agentwire.NewClient("https://127.0.0.1:18765", nodeID, "")}
	session.last.Store(time.Now().Unix())
	defer session.client.Close()
	s.agents.mu.Lock()
	s.agents.sessions[nodeID] = session
	s.agents.mu.Unlock()
	set := func(policy *p.ShellPolicy) {
		s.agents.mu.Lock()
		defer s.agents.mu.Unlock()
		session.setShellPolicy(ctx, policy)
	}
	open := func(cred Credential) (SSHConnection, error) {
		return s.AgentSSHOpen(t.Context(), nodeID, cred.ID, cred.Revision, "", 0, 0, true)
	}
	for _, policy := range []*p.ShellPolicy{nil, {Enabled: true}, {Enabled: true, AllowlistEnabled: new(true)}, {AllowlistEnabled: new(false)}} {
		set(policy)
		if _, err := open(same); err == nil {
			t.Fatal("SSH should not be available for an unknown, legacy, restricted or disabled policy")
		}
	}
	interactive := &p.ShellPolicy{Enabled: true, AllowlistEnabled: new(false)}
	set(interactive)
	if choices, err := s.AgentSSHCredentials(nodeID); err != nil || len(choices) != 1 || choices[0].ID != same.ID {
		t.Fatalf("wrong SSH choices: %v %v", choices, err)
	}
	if _, err := open(other); err == nil || !strings.Contains(err.Error(), "不匹配") {
		t.Fatalf("cross-host SSH connection not rejected locally: %v", err)
	}
	connected, err := open(same)
	if err != nil || connected.ID == "" {
		t.Fatalf("connect: %v", err)
	}
	set(interactive)
	if _, err := s.SSHList(t.Context(), connected.ID, "."); err != nil {
		t.Fatalf("repeating policy disconnected SSH: %v", err)
	}
	set(&p.ShellPolicy{Enabled: true, AllowlistEnabled: new(true)})
	if _, err := s.sshSession(connected.ID); err == nil {
		t.Fatal("agent-scoped SSH session survived policy change")
	}
	set(interactive)
	connected, err = open(same)
	if err != nil || connected.ID == "" {
		t.Fatalf("reconnect: %v", err)
	}
	stop()
	if _, err := s.sshSession(connected.ID); err == nil {
		t.Fatal("agent-scoped SSH session survived agent disconnect")
	}
}

func TestAgentSSHHostMatching(t *testing.T) {
	for _, tc := range []struct {
		host, target string
		match        bool
	}{
		{"LOCALHOST", "localhost:2222", true},
		{"2001:db8::1", "[2001:db8:0:0:0:0:0:1]:22", true},
		{"example.com", "example.com.invalid:22", false},
		{"example.com", "user@example.com", false},
	} {
		scope := agentSSHScope{host: tc.host}
		if scope.matches(Credential{Kind: "ssh", Host: tc.target}) != tc.match {
			t.Errorf("unexpected match for %q and %q", tc.host, tc.target)
		}
	}
}

func TestDesktopAgentShellSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	peers := make(chan *websocket.Conn, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		peers <- conn
	}))
	defer server.Close()
	ws, _, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	peer := <-peers
	defer peer.CloseNow()
	s := &Studio{}
	s.agents = newAgentConnections(s)
	defer s.agents.close()
	nodeID := p.ID()
	session := &agentSession{conn: ws, client: agentwire.NewClient("http://localhost", nodeID, ""), ready: true}
	session.last.Store(time.Now().Unix())
	s.agents.sessions[nodeID] = session
	refused := func(name string) {
		t.Helper()
		if _, err := s.StartAgentShell(ctx, nodeID, name); err == nil {
			t.Fatalf("unexpectedly allowed %q", name)
		}
	}
	session.shellPolicy = &p.ShellPolicy{Enabled: true, Commands: []string{"disk"}}
	refused("disk") // 即使节点上报已启用，控制端也不能向 HTTP 地址发送命令。
	session.shellPolicy = nil
	session.client = agentwire.NewClient(server.URL, nodeID, "")
	defer session.client.Close()
	refused("disk") // 老版本 Agent 未上报能力。
	session.shellPolicy = &p.ShellPolicy{Commands: []string{"disk"}}
	refused("disk")
	session.shellPolicy.Enabled = true
	session.shellPolicy.AllowlistEnabled = new(false)
	refused("disk")
	session.shellPolicy.AllowlistEnabled = nil // 老版本仅支持别名
	refused("disk --other")
	refused("unknown")
	session.last.Store(time.Now().Unix() - 60)
	refused("disk")
	session.last.Store(time.Now().Unix())
	run, err := s.StartAgentShell(ctx, nodeID, "disk")
	if err != nil || !s.Busy() {
		t.Fatalf("start command: %s, %v", run, err)
	}
	if s.RestartWhenIdle(func() error { return nil }) == nil {
		t.Fatal("installation should wait for running command")
	}
	refused("disk")
	msg, err := agentwire.Read(ctx, peer)
	request, decodeErr := p.Decode[p.ShellRequest](msg)
	if err != nil || decodeErr != nil || request.Name != "disk" || msg.CorrelationID != run || msg.Type != p.ShellRun {
		t.Fatalf("unexpected command: %v %v %v", msg, err, decodeErr)
	}
	event := func(id, state, text string) {
		t.Helper()
		message, err := p.Message(p.ShellUpdate, id, p.ShellEvent{State: state, Data: text})
		if err != nil {
			t.Fatal(err)
		}
		if err = s.agents.handle(ctx, nodeID, session, message); err != nil {
			t.Fatal(err)
		}
	}
	event(p.ID(), p.Succeeded, "unrelated")
	event(run, p.Running, "第一")
	event(run, p.Running, "行\n")
	part, err := s.ReadAgentShell(ctx, nodeID, run)
	if err != nil || part.State != p.Running || part.Data != "第一行\n" {
		t.Fatalf("unexpected batch: %+v %v", part, err)
	}
	if err := s.StopAgentShell(ctx, nodeID, run); err != nil {
		t.Fatal(err)
	}
	msg, err = agentwire.Read(ctx, peer)
	if err != nil || msg.Type != p.ShellCancel || msg.CorrelationID != run {
		t.Fatalf("cancel: %v %v", msg, err)
	}
	event(run, p.Running, "last")
	event(run, p.Cancelled, "")
	event(run, p.Running, "late")
	end, err := s.ReadAgentShell(ctx, nodeID, run)
	if err != nil || end.State != p.Cancelled || end.Data != "last" || s.Busy() {
		t.Fatalf("end command: %+v %v", end, err)
	}
	if _, err := s.ReadAgentShell(ctx, nodeID, run); err == nil {
		t.Fatal("expired command was still readable")
	}
}

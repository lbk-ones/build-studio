package studio

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func TestAgentNativePolicy(t *testing.T) {
	id := p.ID()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &Studio{sshSessions: map[string]*sshSession{}}
	s.agents = newAgentConnections(s)
	defer s.agents.close()
	client := agentwire.NewClient("https://localhost", id, "", nil, tls.Certificate{})
	defer client.Close()
	link := &agentSession{ctx: ctx, client: client, ready: true}
	link.last.Store(time.Now().Unix())
	s.agents.sessions[id] = link
	for _, policy := range []*p.ShellPolicy{
		nil, {Enabled: true}, {Enabled: true, AllowlistEnabled: new(false)},
		{Enabled: true, Native: true}, {Native: true, AllowlistEnabled: new(false)},
		{Enabled: true, Native: true, AllowlistEnabled: new(true)},
	} {
		link.setShellPolicy(policy)
		if _, err := s.AgentTerminalOpen(ctx, id, 80, 24, false); err == nil {
			t.Fatalf("unsafe policy accepted %+v", policy)
		}
	}
	allowed := &p.ShellPolicy{Enabled: true, Native: true, AllowlistEnabled: new(false)}
	link.client = agentwire.NewClient("http://localhost", id, "", nil, tls.Certificate{})
	defer link.client.Close()
	link.setShellPolicy(allowed)
	if _, err := s.AgentTerminalOpen(ctx, id, 0, 0, true); err == nil {
		t.Fatal("HTTP file session accepted")
	}
	link.client = client
	n, err := s.reserveTerminal(id, false)
	if err != nil {
		t.Fatal(err)
	}
	link.setShellPolicy(allowed)
	if n.h.ctx.Err() != nil {
		t.Fatal("unchanged policy ended terminal")
	}
	link.setShellPolicy(nil)
	if n.h.ctx.Err() == nil {
		t.Fatal("revoked session still alive")
	}
	cancel()
	s.releaseTerminal(n)
}

// Exercise the real TLS listener and desktop connection, without any SSH server or credential.
func TestAgentNativeTerminalAndFiles(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 35*time.Second)
	defer stop()
	cert, err := GenerateAgentCertificate("127.0.0.1", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := t.TempDir()
	home := filepath.Join(dir, "terminal")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := agentruntime.Config{AgentID: p.ID(), Password: "native-test-only", Listen: listener.Addr().String(), TLSCertFile: cert.CertificatePath, TLSKeyFile: cert.KeyPath,
		Shell: agentruntime.ShellConfig{Enabled: true, Directory: home}}
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg.ControllerCertificates = map[string]string{cfg.AgentID: testClientCertificate(t, s, cfg.AgentID)}
	agent, err := agentruntime.Open(t.TempDir(), "test", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	done := make(chan error, 1)
	go func() { done <- agent.Serve(ctx, listener) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	node, err := s.AddAgent(AgentNodeRequest{ID: cfg.AgentID, Name: "Native", MaxConcurrency: 1, Address: "https://" + cfg.Listen, Password: cfg.Password, TLSCertificate: &cert.PEM, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool { return s.agents.online(node.ID) })
	term, err := s.AgentTerminalOpen(ctx, node.ID, 100, 30, false)
	if err != nil {
		t.Fatal(err)
	}
	h, err := s.sshSession(term.ID)
	if err != nil || h.client != nil || h.native == nil {
		t.Fatal("not native", err)
	}
	files, err := s.AgentTerminalOpen(ctx, node.ID, 0, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	fh, err := s.sshSession(files.ID)
	if err != nil || h.native.link != fh.native.link {
		t.Fatal("not multiplexed", err)
	}
	if err := s.SSHWrite(files.ID, "echo nope\r"); err == nil {
		t.Fatal("files-only accepted input")
	}
	if err := s.SSHResize(term.ID, 96, 26); err != nil {
		t.Fatal(err)
	}
	// More than one output window. Pause reading the terminal while making
	// other requests on the same socket, then verify it resumes without loss.
	command := "i=0; while [ $i -lt 21000 ]; do echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; i=$((i+1)); done; echo native-$i\r"
	marker := "native-21000"
	if runtime.GOOS == "windows" {
		command = "for /L %i in (1,1,21000) do @echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\rset BS_TEST=21000\recho native-%BS_TEST%\r"
	}
	if err := s.SSHWrite(term.ID, command); err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool { return len(h.output) == p.TerminalWindow })
	if err := s.TestAgent(ctx, node.ID); err != nil {
		t.Fatal("blocked heartbeat", err)
	}
	remote := path.Join("/", filepath.ToSlash(dir))
	for _, id := range []string{term.ID, files.ID} {
		initial, err := s.SSHList(ctx, id, ".")
		if err != nil || initial.Path != remote+"/terminal" || !initial.HostFiles || initial.Windows != (runtime.GOOS == "windows") {
			t.Fatal("initial directory", initial, err)
		}
		parent, err := s.SSHList(ctx, id, "..")
		if err != nil || parent.Path != remote || len(parent.Entries) != 1 || parent.Entries[0].Name != "terminal" {
			t.Fatal("parent directory", parent, err)
		}
	}
	dataDir := remote + "/data"
	if err := s.SSHMkdir(term.ID, dataDir); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "hello.bin")
	payload := bytes.Repeat([]byte{0, 1, 2, 3, 0xff}, 160000)
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SSHUpload(ctx, files.ID, dataDir, source, func(SSHProgress) { s.SSHCancelTransfer(files.ID) }); ok || err != nil {
		t.Fatalf("cancel %v %v", ok, err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "data")); err != nil || len(entries) != 0 {
		t.Fatal("temp leak", entries, err)
	}
	if ok, err := s.SSHUpload(ctx, term.ID, dataDir, source, nil); !ok || err != nil {
		t.Fatal("upload", err)
	}
	if ok, err := s.SSHUpload(ctx, term.ID, dataDir, source, nil); ok || err == nil {
		t.Fatal("overwrote existing file")
	}
	if err := s.SSHRename(files.ID, dataDir+"/hello.bin", dataDir+"/new.bin"); err != nil {
		t.Fatal(err)
	}
	list, err := s.SSHList(ctx, term.ID, dataDir)
	if err != nil || len(list.Entries) != 1 || list.Entries[0].Name != "new.bin" {
		t.Fatal("list", list, err)
	}
	target := filepath.Join(t.TempDir(), "download.bin")
	if ok, err := s.SSHDownload(ctx, files.ID, dataDir+"/new.bin", target, nil); !ok || err != nil {
		t.Fatal("download", err)
	}
	if data, err := os.ReadFile(target); err != nil || !bytes.Equal(data, payload) {
		t.Fatal("file mismatch", err)
	}
	if err := s.SSHRemove(files.ID, dataDir+"/new.bin"); err != nil {
		t.Fatal(err)
	}
	if err := s.SSHRemove(files.ID, dataDir); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for !strings.Contains(out.String(), marker) {
		read, err := s.SSHRead(ctx, term.ID)
		if err != nil || read.Closed {
			t.Fatalf("terminal stream ended early at %d bytes: %v %s", out.Len(), err, read.Error)
		}
		data, err := base64.StdEncoding.DecodeString(read.Data)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(data)
	}
	if out.Len() < p.TerminalWindow*p.TerminalChunk {
		t.Fatal("missing output", out.Len())
	}
	if err := s.SSHWrite(term.ID, "exit 0\r"); err != nil {
		t.Fatal(err)
	}
	for {
		read, err := s.SSHRead(ctx, term.ID)
		if err != nil || read.Error != "" {
			t.Fatal(err, read.Error)
		}
		if read.Closed {
			break
		}
	}
	if _, err := s.SSHList(ctx, files.ID, "."); err != nil {
		t.Fatal("other tab disconnected", err)
	}
	second, err := s.AgentTerminalOpen(ctx, node.ID, 80, 24, false)
	if err != nil {
		t.Fatal(err)
	}
	s.agents.disconnect(node.ID)
	for _, id := range []string{files.ID, second.ID} {
		waitAgent(t, ctx, func() bool { _, err := s.sshSession(id); return err != nil })
	}
	if s.SSHWrite(second.ID, "echo stale\r") == nil {
		t.Fatal("replayed input after disconnect")
	}
}

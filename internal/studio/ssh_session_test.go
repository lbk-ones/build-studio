package studio

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestSSHFirstUseAndFiles(t *testing.T) {
	const password = "test-only"
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	addr, fingerprint := testSSHServer(t, password, nil)
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	item, err := s.SaveCredential(CredentialRequest{
		Credential: Credential{Name: "files", Kind: "ssh", Host: addr, Username: "tester", Auth: "password"},
		Secret:     password,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SSHOpen(ctx, item.ID, "stale", "", 0, 0, true); err == nil {
		t.Fatal("stale credential revision accepted")
	}
	open := func(confirm string) (SSHConnection, error) {
		return s.SSHOpen(ctx, item.ID, item.Revision, confirm, 0, 0, true)
	}
	challenge, err := open("")
	if err != nil || challenge.ID != "" || challenge.Fingerprint != fingerprint {
		t.Fatalf("host key challenge: %+v, %v", challenge, err)
	}
	if _, err := open(fingerprint + "changed"); err == nil {
		t.Fatal("changed host key accepted")
	}
	connected, err := open(fingerprint)
	if err != nil || connected.ID == "" {
		t.Fatalf("SFTP connection: %+v, %v", connected, err)
	}
	sessionID := connected.ID
	if !s.Busy() || s.RestartWhenIdle(func() error { return nil }) == nil {
		t.Fatal("restart should be blocked by an active SSH session")
	}
	if err := s.SSHWrite(sessionID, "test"); err == nil {
		t.Fatal("input accepted in files-only mode")
	}
	if err := s.SSHMkdir(sessionID, "/files"); err != nil {
		t.Fatal(err)
	}
	list, err := s.SSHList(ctx, sessionID, ".")
	if err != nil || list.Path != "/" || len(list.Entries) != 1 || !list.Entries[0].Directory {
		t.Fatalf("root list: %+v, %v", list, err)
	}
	data := bytes.Repeat([]byte("SSH 传输\x00"), 50000)
	local := filepath.Join(t.TempDir(), "test.bin")
	if err := os.WriteFile(local, data, 0600); err != nil {
		t.Fatal(err)
	}
	stop := func(p SSHProgress) { s.SSHCancelTransfer(p.ID) }
	if ok, err := s.SSHUpload(ctx, sessionID, "/files", local, stop); err != nil || ok {
		t.Fatalf("cancel upload: %t, %v", ok, err)
	}
	list, err = s.SSHList(ctx, sessionID, "/files")
	if err != nil || len(list.Entries) != 0 {
		t.Fatalf("upload cancellation left files: %+v, %v", list, err)
	}
	var progress SSHProgress
	if ok, err := s.SSHUpload(ctx, sessionID, "/files", local, func(p SSHProgress) { progress = p }); err != nil || !ok || progress.Total != int64(len(data)) || progress.Transferred != progress.Total || progress.ID != sessionID {
		t.Fatalf("upload: %t, %+v, %v", ok, progress, err)
	}
	if _, err := s.SSHUpload(ctx, sessionID, "/files", local, nil); err == nil {
		t.Fatal("upload overwrote existing file")
	}
	if err := s.SSHRemove(sessionID, "/files"); err == nil {
		t.Fatal("removed a non-empty directory")
	}
	for _, bad := range []string{"/", "/files/..", "/files//test.bin", "test.bin", "/files/\x00"} {
		if err := s.SSHRemove(sessionID, bad); err == nil {
			t.Fatalf("removed invalid path %q", bad)
		}
	}
	if err := s.SSHRename(sessionID, "/files/test.bin", "/files/renamed.bin"); err != nil {
		t.Fatal(err)
	}
	list, err = s.SSHList(ctx, sessionID, "/files")
	if err != nil || len(list.Entries) != 1 || list.Entries[0].Name != "renamed.bin" || list.Entries[0].Size != int64(len(data)) {
		t.Fatalf("file list: %+v, %v", list, err)
	}
	dest := filepath.Join(t.TempDir(), "result")
	const remote = "/files/renamed.bin"
	if ok, err := s.SSHDownload(ctx, sessionID, remote, dest, stop); err != nil || ok {
		t.Fatalf("cancel download: %t, %v", ok, err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("partial download not cleaned up: %v", err)
	}
	if ok, err := s.SSHDownload(ctx, sessionID, remote, dest, nil); err != nil || !ok {
		t.Fatalf("download: %t, %v", ok, err)
	}
	if _, err := s.SSHDownload(ctx, sessionID, remote, dest, nil); err == nil {
		t.Fatal("download overwrote existing file")
	}
	if result, err := os.ReadFile(dest); err != nil || !bytes.Equal(result, data) {
		t.Fatalf("download mismatch: %d bytes, %v", len(result), err)
	}
	for _, p := range []string{remote, "/files"} {
		if err := s.SSHRemove(sessionID, p); err != nil {
			t.Fatal(err)
		}
	}
	s.SSHClose(sessionID)
	output, err := s.SSHRead(ctx, sessionID)
	if err != nil || !output.Closed || s.Busy() {
		t.Fatalf("closed SFTP connection: %+v, %v", output, err)
	}
	if _, err := s.SSHList(ctx, sessionID, "."); err == nil {
		t.Fatal("closed SFTP session is still usable")
	}

	// A user confirmation can never override a conflicting key in known_hosts or the credential.
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	other, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	line := knownhosts.Line([]string{addr}, other.PublicKey())
	if err := os.WriteFile(filepath.Join(home, ".ssh", "known_hosts"), []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := open(fingerprint); err == nil {
		t.Fatal("known_hosts mismatch ignored")
	}
	item.HostKey = ssh.FingerprintSHA256(other.PublicKey())
	item, err = s.SaveCredential(CredentialRequest{Credential: item})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open(fingerprint); err == nil {
		t.Fatal("credential pin ignored")
	}
}

func TestSSHInteractiveSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, host, _ := ed25519.GenerateKey(rand.Reader)
	_, user, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(host)
	if err != nil {
		t.Fatal(err)
	}
	userKey, err := ssh.NewPublicKey(user.Public())
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if bytes.Equal(key.Marshal(), userKey.Marshal()) {
			return nil, nil
		}
		return nil, ssh.ErrNoAuth
	}}
	config.AddHostKey(signer)
	input := strings.Repeat("中文\r\n\x03", 14000)
	// 本地测试服务器只回显终端字节，另开一个内存 SFTP 子系统。
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		server, channels, reqs, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(reqs)
		for incoming := range channels {
			ch, requests, err := incoming.Accept()
			if err != nil {
				return
			}
			go func() {
				defer ch.Close()
				for req := range requests {
					switch req.Type {
					case "pty-req", "shell":
						_ = req.Reply(true, nil)
					case "subsystem":
						_ = req.Reply(true, nil)
						files := sftp.NewRequestServer(ch, sftp.InMemHandler())
						defer files.Close()
						_ = files.Serve()
						return
					case "window-change":
						var size struct{ Cols, Rows, Width, Height uint32 }
						if ssh.Unmarshal(req.Payload, &size) != nil || size.Cols != 114 || size.Rows != 45 {
							return
						}
						if _, err := io.CopyN(ch, ch, int64(len(input))); err != nil {
							return
						}
						_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
						return
					default:
						_ = req.Reply(false, nil)
					}
				}
			}()
		}
	}()
	key, err := ssh.MarshalPrivateKey(user, "test")
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.SaveCredential(CredentialRequest{
		Credential: Credential{Name: "interactive", Kind: "ssh", Host: listener.Addr().String(), Username: "tester", Auth: "key", HostKey: ssh.FingerprintSHA256(signer.PublicKey())},
		Secret:     string(pem.EncodeToMemory(key)),
	})
	if err != nil {
		t.Fatal(err)
	}
	opened, done := context.WithCancel(ctx)
	connection, err := s.SSHOpen(opened, item.ID, item.Revision, "", 80, 24, false)
	done()
	if err != nil || connection.ID == "" {
		t.Fatalf("connect: %+v, %v", connection, err)
	}
	if err := s.SSHResize(connection.ID, 114, 45); err != nil {
		t.Fatal(err)
	}
	if files, err := s.SSHList(ctx, connection.ID, "."); err != nil || files.Path != "/" {
		t.Fatalf("SFTP while terminal is active: %+v, %v", files, err)
	}
	if err := s.SSHWrite(connection.ID, strings.Repeat("a", 256<<10+1)); err == nil {
		t.Fatal("oversize input accepted")
	}
	if err := s.SSHWrite(connection.ID, input); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for {
		output, err := s.SSHRead(ctx, connection.ID)
		if err != nil || output.Error != "" {
			t.Fatalf("read: %+v, %v", output, err)
		}
		raw, err := base64.StdEncoding.DecodeString(output.Data)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, raw...)
		if output.Closed {
			break
		}
	}
	if string(got) != input {
		t.Fatalf("terminal stream mismatch: received %d bytes, expected %d", len(got), len(input))
	}
	if err := s.SSHWrite(connection.ID, input); err == nil {
		t.Fatal("write after EOF")
	}
}

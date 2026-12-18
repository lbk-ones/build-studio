package studio

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestSSHDeliveryUsesVault(t *testing.T) {
	const password = "local-test-vault-secret"
	addr, fingerprint := testSSHServer(t, password, nil)
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "release.txt"), []byte("release data"), 0600); err != nil {
		t.Fatal(err)
	}
	item, err := s.SaveCredential(CredentialRequest{
		Credential: Credential{
			Name:     "测试主机",
			Kind:     "ssh",
			Host:     addr,
			Username: "tester",
			Auth:     "password",
			HostKey:  fingerprint,
		},
		Secret: password,
	})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := s.db.Model("credential").Where("id", item.ID).Value("secret")
	if err != nil || sealed.String() == "" || strings.Contains(sealed.String(), password) {
		t.Fatalf("credential was not sealed: %v", err)
	}
	notice := make(chan string, 1)
	s.SetDesktopNotifier(func(title, message string) { notice <- title + ": " + message })
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "Delivery",
		Stages: []Stage{{
			Name: "Publish",
			Steps: []Step{
				{
					Name:         "Upload",
					Component:    uploadComponent,
					CredentialID: item.ID,
					Settings: map[string]string{
						"source": "*.txt", "directory": "/releases", "protocol": "sftp",
					},
				},
				{
					Name:         "Remote",
					Component:    sshComponent,
					CredentialID: item.ID,
					Settings:     map[string]string{"script": "health-check"},
				},
				{
					Name:      "Notify",
					Component: notifyComponent,
					Settings:  map[string]string{"title": "完成", "message": "${project.name}", "channel": "desktop"},
				},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCredential(item.ID); err == nil {
		t.Fatal("a referenced credential was deleted")
	}
	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  work,
		Name:   "Delivery fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	project.PipelineID = pipeline.ID
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	request := RunRequest{
		ProjectID: project.ID,
	}
	plan, err := s.Preview(t.Context(), request)
	if err != nil || len(plan.Problems) != 0 {
		t.Fatalf("preview: %v, %v", plan.Problems, err)
	}
	data, err := json.Marshal(plan)
	if err != nil || bytes.Contains(data, []byte(password)) || plan.Steps[0].CredentialName != item.Name {
		t.Fatalf("preview credential metadata is invalid: %v", err)
	}
	request.Approval = plan.Approval
	run, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	log, err := s.ReadLog(run.ID, 0)
	if err != nil || !strings.Contains(log.Text, "remote command passed") || strings.Contains(log.Text, password) {
		t.Fatalf("unexpected deployment log: %q, %v", log.Text, err)
	}
	select {
	case got := <-notice:
		if got != "完成: Delivery fixture" {
			t.Fatalf("unexpected notification: %s", got)
		}
	default:
		t.Fatal("missing desktop notification")
	}
	client, err := connectSSH(t.Context(), item, credentialSecret{
		Secret: password,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	sftpClient, err := sftp.NewClient(client)
	if err != nil {
		t.Fatal(err)
	}
	defer sftpClient.Close()
	f, err := sftpClient.Open("/releases/release.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	content, err := io.ReadAll(f)
	if err != nil || string(content) != "release data" {
		t.Fatalf("uploaded content: %q, %v", content, err)
	}
}

func testSSHServer(t *testing.T, password string, execute func(string) error) (string, string) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, supplied []byte) (*ssh.Permissions, error) {
			if meta.User() != "tester" || string(supplied) != password {
				return nil, ssh.ErrNoAuth
			}
			return nil, nil
		},
	}
	config.AddHostKey(signer)
	return serveTestSSH(t, config, execute), ssh.FingerprintSHA256(signer.PublicKey())
}

func serveTestSSH(t *testing.T, config *ssh.ServerConfig, execute func(string) error) string {
	t.Helper()
	var run func(string, ssh.Channel) error
	if execute != nil {
		run = func(cmd string, _ ssh.Channel) error { return execute(cmd) }
	}
	return serveSSHWithFiles(t, config, sftp.InMemHandler(), run)
}

func serveSSHWithFiles(t *testing.T, config *ssh.ServerConfig, files sftp.Handlers, execute func(string, ssh.Channel) error) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	files.FileCmd = testSFTPPermissions{FileCmder: files.FileCmd}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
				server, channels, requests, err := ssh.NewServerConn(conn, config)
				if err != nil {
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					if incoming.ChannelType() != "session" {
						_ = incoming.Reject(ssh.UnknownChannelType, "session required")
						continue
					}
					ch, reqs, err := incoming.Accept()
					if err != nil {
						return
					}
					go func() {
						defer ch.Close()
						for req := range reqs {
							var value struct{ Text string }
							if ssh.Unmarshal(req.Payload, &value) != nil {
								_ = req.Reply(false, nil)
								continue
							}
							switch {
							case req.Type == "subsystem" && value.Text == "sftp":
								_ = req.Reply(true, nil)
								remote := sftp.NewRequestServer(ch, files)
								defer remote.Close()
								_ = remote.Serve()
								return
							case req.Type == "exec" && (value.Text == "health-check" || execute != nil):
								_ = req.Reply(true, nil)
								var status uint32
								if execute != nil {
									if err := execute(value.Text, ch); err != nil {
										status = 1
										_, _ = io.WriteString(ch.Stderr(), err.Error())
									}
								} else {
									_, _ = io.WriteString(ch, "remote command passed\n")
								}
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{
									status,
								}))
								return
							default:
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
			}()
		}
	}()
	return listener.Addr().String()
}

type testSFTPPermissions struct{ sftp.FileCmder }

func (f testSFTPPermissions) PosixRename(request *sftp.Request) error {
	return f.FileCmder.(sftp.PosixRenameFileCmder).PosixRename(request)
}

func (f testSFTPPermissions) Filecmd(request *sftp.Request) error {
	if request.Method == "Setstat" && request.AttrFlags().Permissions {
		return nil
	}
	return f.FileCmder.Filecmd(request)
}

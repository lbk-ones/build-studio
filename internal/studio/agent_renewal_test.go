package studio

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func expiringPair(t *testing.T, pair tls.Certificate, expiry time.Time) tls.Certificate {
	t.Helper()
	template := *pair.Leaf
	template.NotAfter = expiry
	template.NotBefore = expiry.AddDate(0, -2, 0)
	template.SerialNumber = nil
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, template.PublicKey, pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	pair.Certificate = [][]byte{der}
	pair.Leaf, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return pair
}

func TestAgentAutomaticRenewal(t *testing.T) {
	root := t.TempDir()
	server := testServerCertificate(t)
	pair, err := tls.LoadX509KeyPair(server.CertificatePath, server.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	old := expiringPair(t, pair, time.Now().Add(24*time.Hour))
	if err := agentwire.AtomicWrite(server.CertificatePath, []byte(agentwire.CertificatePEM(old.Leaf))); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := agentruntime.Config{Listen: listener.Addr().String(), TLSCertFile: server.CertificatePath, TLSKeyFile: server.KeyPath,
		Controllers: map[string]string{}, ControllerCertificates: map[string]string{}}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	type controller struct {
		studio  *Studio
		id      string
		old     tls.Certificate
		profile DatabaseProfile
	}
	var clients []controller
	for i := range 3 {
		s, err := Open(t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		id := p.ID()
		_, identity, err := s.controllerIdentity(id, true)
		if err != nil {
			t.Fatal(err)
		}
		expires := time.Now().Add(24 * time.Hour)
		if i == 2 {
			expires = time.Now().Add(-24 * time.Hour)
		}
		identity = expiringPair(t, identity, expires)
		public := agentwire.CertificatePEM(identity.Leaf)
		if _, err := s.db.Exec(ctx, "UPDATE agent_controller_identity SET certificate=? WHERE agent_id=?", public, id); err != nil {
			t.Fatal(err)
		}
		cfg.Controllers[id] = s.GenerateAgentPassword()
		cfg.ControllerCertificates[id] = public
		serverPEM := agentwire.CertificatePEM(old.Leaf)
		node, err := s.AddAgent(AgentNodeRequest{ID: id, Name: "renew", Address: "https://" + cfg.Listen, Enabled: true, MaxConcurrency: 1, Password: cfg.Controllers[id], TLSCertificate: &serverPEM})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			// 一台桌面端离线期间跨过服务端原证书有效期。
			node.TLSCertificate = agentCertificateInfo(expiringPair(t, pair, time.Now().Add(-24*time.Hour)).Leaf)
			if err := writeAgentNode(s.db, node); err != nil {
				t.Fatal(err)
			}
			s.agents.reload(id)
		}
		profile, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: DatabaseProfile{Name: "saved", Engine: "mysql", DriverID: "mysql@8.4.0", AgentID: id, Host: "localhost", User: "alice", Port: 3306, Database: "demo", SSL: true}, Password: "preserve"})
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, controller{s, id, identity, profile})
	}
	configPath := filepath.Join(root, "agent.json")
	data, _ := json.Marshal(cfg)
	data = append([]byte(`{"custom":9007199254740993,`), data[1:]...)
	if err := agentwire.AtomicWrite(configPath, data); err != nil {
		t.Fatal(err)
	}
	agent, err := agentruntime.Open(root, "renewal", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	done := make(chan error, 1)
	go func() { done <- agent.Serve(ctx, listener) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for i, item := range clients {
		s, id := item.studio, item.id
		if i == 2 {
			// 此控制端离线直到自身证书过期。模拟 SSH 写入原密钥签署的新绑定，
			// 本机尚未收到确认，重连时须凭暂存证书验证远端并完成切换。
			if s.agents.online(id) {
				t.Fatal("expired client accepted")
			}
			before, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			update, err := s.prepareAgentConfig(before, id, false, true)
			if err != nil || !update.enroll || update.data == nil {
				t.Fatal("expired SSH recovery", err)
			}
			if err := agentwire.AtomicWrite(configPath, update.data); err != nil {
				t.Fatal(err)
			}
			s.agents.reload(id)
		}
		waitAgent(t, ctx, func() bool {
			node, err := s.updateNode(id)
			if err != nil || !s.agents.online(id) || node.TLSCertificate == nil {
				return false
			}
			next, err := node.TLSCertificate.forEndpoint(node.Address)
			_, identity, identityErr := s.controllerIdentity(id, false)
			return err == nil && identityErr == nil && agentwire.ValidRenewal(old.Leaf, next, x509.ExtKeyUsageServerAuth) && agentwire.ValidRenewal(item.old.Leaf, identity.Leaf, x509.ExtKeyUsageClientAuth)
		})
		if err := s.TestAgent(ctx, id); err != nil {
			t.Fatal(err)
		}
		if saved, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: item.profile}); err != nil || !saved.HasPassword {
			t.Fatal("database binding lost", err)
		}
		var current agentruntime.Config
		if err := agentwire.ReadJSON(configPath, &current); err != nil || current.ControllerCertificates[id] != testClientCertificate(t, s, id) {
			t.Fatal("controller renewal not persisted", err)
		}
		node, _ := s.updateNode(id)
		cert, err := ReadAgentCertificate(server.CertificatePath)
		if err != nil || node.TLSCertificate.PEM != cert.PEM {
			t.Fatal("server binding not persisted", err)
		}
		pin, _ := node.TLSCertificate.forEndpoint(node.Address)
		oldClient := agentwire.NewClient(node.Address, id, cfg.Controllers[id], pin, item.old)
		if err := oldClient.SyncCertificate(ctx, ""); err == nil {
			t.Fatal("retired certificate accepted")
		}
		oldClient.Close()
		s.agents.mu.Lock()
		session := s.agents.sessions[id]
		s.agents.mu.Unlock()
		if err := session.client.SyncCertificate(ctx, ""); err != nil {
			t.Fatal("new certificate not usable", err)
		}
	}
	data, err = os.ReadFile(configPath)
	if err != nil || !bytes.Contains(data, []byte(`"custom":9007199254740993`)) || bytes.Contains(data, []byte("PRIVATE KEY")) {
		t.Fatal("changed other configuration or leaked key")
	}
	for _, item := range clients {
		if err := item.studio.TestAgent(ctx, item.id); err != nil {
			t.Fatal("existing client disconnected", err)
		}
	}
}

func TestAgentRenewalPolicy(t *testing.T) {
	id := p.ID()
	client := func() tls.Certificate {
		public, key, err := agentwire.GenerateControllerCertificate(id)
		if err != nil {
			t.Fatal(err)
		}
		pair, err := tls.X509KeyPair([]byte(public), key)
		if err != nil {
			t.Fatal(err)
		}
		return pair
	}
	identity := client()
	old := expiringPair(t, identity, time.Now().Add(time.Hour))
	if _, err := agentwire.RenewCertificate(identity, x509.ExtKeyUsageClientAuth); err == nil {
		t.Fatal("renewed outside expiry window")
	}
	next, err := agentwire.RenewCertificate(old, x509.ExtKeyUsageClientAuth)
	if err != nil {
		t.Fatal(err)
	}
	if agentwire.ValidRenewal(old.Leaf, client().Leaf, x509.ExtKeyUsageClientAuth) ||
		agentwire.ValidRenewal(next.Leaf, old.Leaf, x509.ExtKeyUsageClientAuth) ||
		agentwire.ValidRenewal(old.Leaf, next.Leaf, x509.ExtKeyUsageServerAuth) {
		t.Fatal("accepted another key, rollback or use")
	}
	next.Leaf.Signature[0] ^= 1
	if agentwire.ValidRenewal(old.Leaf, next.Leaf, x509.ExtKeyUsageClientAuth) {
		t.Fatal("accepted invalid self signature")
	}
}

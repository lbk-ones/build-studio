package agentruntime

import (
	"bufio"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func registerTestController(t *testing.T, cfg *Config, id string) tls.Certificate {
	t.Helper()
	public, key, err := agentwire.GenerateControllerCertificate(id)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair([]byte(public), key)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ControllerCertificates == nil {
		cfg.ControllerCertificates = make(map[string]string)
	}
	cfg.ControllerCertificates[id] = public
	return pair
}

func testAgentConfig(t *testing.T, id, password string) Config {
	t.Helper()
	cfg := Config{Listen: "127.0.0.1:0", AgentID: id, Password: password, TLSCertFile: "server.crt", TLSKeyFile: "server.key"}
	registerTestController(t, &cfg, id)
	return cfg
}

func TestPendingControllerNotTrusted(t *testing.T) {
	id, other := p.ID(), p.ID()
	cfg := testAgentConfig(t, id, "first")
	cfg.Controllers = map[string]string{other: "second"}
	cfg.PendingControllerIDs = []string{other}
	server, err := cfg.serverTLS()
	if err != nil {
		t.Fatal(err)
	}
	missing := registerTestController(t, &cfg, other)
	if server.ClientAuth != tls.RequireAndVerifyClientCert || len(server.ClientCAs.Subjects()) != 1 ||
		server.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{missing.Leaf}}) == nil {
		t.Fatal("pending controller entered TLS trust pool")
	}
	if cfg.ValidateTLS() == nil {
		t.Fatal("pending and active simultaneously")
	}
	delete(cfg.ControllerCertificates, other)
	for _, pending := range [][]string{{p.ID()}, {other, other}, {id, other}} {
		cfg.PendingControllerIDs = pending
		if cfg.ValidateTLS() == nil {
			t.Fatal("accepted invalid pending controller list")
		}
	}
	delete(cfg.ControllerCertificates, id)
	if cfg.ValidateTLS() == nil {
		t.Fatal("accepted configuration with no active certificate")
	}
}

func TestOnlineControllerEnrollment(t *testing.T) {
	first, second, third := p.ID(), p.ID(), p.ID()
	cfg := testAgentConfig(t, first, "first")
	cfg.ConfigPath = filepath.Join(t.TempDir(), "custom-config.json")
	cfg.Controllers = map[string]string{second: "second", third: "third"}
	cfg.PendingControllerIDs = []string{second, third}
	server, err := cfg.serverTLS()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{root: t.TempDir(), config: cfg, tlsConfig: server}
	listener := r.liveCertificates(tls.Certificate{}).listener()
	write := func(next Config) {
		t.Helper()
		if err := agentwire.WriteJSON(cfg.ConfigPath, next); err != nil {
			t.Fatal(err)
		}
	}
	check := func(pair tls.Certificate, allowed bool, count int) {
		t.Helper()
		current, err := listener.GetConfigForClient(nil)
		if err != nil || current.MinVersion != tls.VersionTLS13 || current.ClientAuth != tls.RequireAndVerifyClientCert ||
			!current.SessionTicketsDisabled || len(current.ClientCAs.Subjects()) != count {
			t.Fatalf("unexpected online TLS settings: %v", err)
		}
		err = current.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{pair.Leaf}})
		if (err == nil) != allowed {
			t.Fatalf("controller %s allowed=%v, want %v", pair.Leaf.Subject.CommonName, err == nil, allowed)
		}
	}
	next := cfg
	next.ControllerCertificates = maps.Clone(cfg.ControllerCertificates)
	two := registerTestController(t, &next, second)
	check(two, false, 1)
	write(next) // 同一 ID 不能同时出现在待登记和已登记列表中。
	check(two, false, 1)
	next.PendingControllerIDs = []string{third}
	write(next)
	check(two, true, 2)
	if err := agentwire.AtomicWrite(cfg.ConfigPath, []byte("{")); err != nil {
		t.Fatal(err)
	}
	check(two, true, 2)
	for _, id := range []string{first, second} {
		conflict := next
		conflict.ControllerCertificates = maps.Clone(next.ControllerCertificates)
		other := registerTestController(t, &conflict, id)
		write(conflict)
		check(other, false, 2)
		check(two, true, 2)
	}
	unknown := next
	unknown.Controllers = maps.Clone(cfg.Controllers)
	unknown.ControllerCertificates = maps.Clone(next.ControllerCertificates)
	id := p.ID()
	unknown.Controllers[id] = "new"
	intruder := registerTestController(t, &unknown, id)
	write(unknown)
	check(intruder, false, 2)
	both := next
	both.ControllerCertificates = maps.Clone(next.ControllerCertificates)
	both.PendingControllerIDs = nil
	three := registerTestController(t, &both, third)
	write(both)
	check(three, true, 3)
	check(two, true, 3)
	write(next) // 回退最后一次登记，只撤销第三个控制端的信任。
	check(three, false, 2)
	check(two, true, 2)
}

func TestServerRenewalKeepsEstablishedTLS(t *testing.T) {
	root := t.TempDir()
	id := p.ID()
	cfg := testAgentConfig(t, id, "password")
	identity := registerTestController(t, &cfg, id)
	cfg.TLSCertFile = filepath.Join(root, "server.crt")
	cfg.TLSKeyFile = filepath.Join(root, "server.key")
	key := registerTestController(t, &Config{}, p.ID())
	template := &x509.Certificate{
		Subject: pkix.Name{CommonName: "127.0.0.1"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Leaf.PublicKey, key.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := agentwire.AtomicWrite(cfg.TLSKeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})); err != nil {
		t.Fatal(err)
	}
	if err := agentwire.AtomicWrite(cfg.TLSCertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
	if err != nil {
		t.Fatal(err)
	}
	base, err := cfg.serverTLS()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{root: root, config: cfg, tlsConfig: base}
	live := r.liveCertificates(pair)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	server.TLS = live.listener()
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(pair.Leaf)
	conn, err := tls.Dial("tcp", server.Listener.Addr().String(), &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{identity}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	client := agentwire.NewClient(server.URL, id, cfg.Password, pair.Leaf, identity)
	defer client.Close()
	if err := client.SyncCertificate(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if err := live.renewServer(); err != nil {
		t.Fatal(err)
	}
	// 续期前建立的连接仍然可以发出请求，新的连接自动同步新证书。
	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if err := client.SyncCertificate(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	next := client.ServerCertificate()
	if resp.StatusCode != 204 || !agentwire.ValidRenewal(pair.Leaf, next, x509.ExtKeyUsageServerAuth) {
		t.Fatal("server certificate did not switch in place")
	}
	if err := live.renewServer(); err != nil || !live.server.Load().Leaf.Equal(next) {
		t.Fatal("renewed twice", err)
	}
}

func TestRequiredAgentTLS(t *testing.T) {
	id, other := p.ID(), p.ID()
	for _, tc := range []string{"plaintext", "no key", "missing pin", "wrong id", "unknown id", "missing second pin", "malformed"} {
		t.Run(tc, func(t *testing.T) {
			cfg := testAgentConfig(t, id, "test")
			switch tc {
			case "plaintext":
				cfg.TLSCertFile, cfg.TLSKeyFile = "", ""
			case "no key":
				cfg.TLSKeyFile = ""
			case "missing pin":
				cfg.ControllerCertificates = nil
			case "wrong id":
				cfg.AgentID = other
				cfg.ControllerCertificates = map[string]string{other: cfg.ControllerCertificates[id]}
			case "unknown id":
				registerTestController(t, &cfg, other)
			case "missing second pin":
				cfg.Controllers = map[string]string{other: "different"}
			case "malformed":
				cfg.ControllerCertificates[id] = "invalid"
			}
			if agent, err := Open(t.TempDir(), "test", cfg); err == nil {
				agent.Close()
				t.Fatal("invalid TLS configuration accepted")
			}
		})
	}
}

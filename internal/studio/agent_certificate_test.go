package studio

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func TestAgentCertificateHost(t *testing.T) {
	for input, want := range map[string]string{
		"worker": "worker", "https://Build-01.example.org:18765/": "build-01.example.org",
		"127.0.0.1:18765": "127.0.0.1", "[::1]:18765": "::1", "2001:db8::42": "2001:db8::42",
	} {
		if got, err := AgentCertificateHost(input); err != nil || got != want {
			t.Errorf("%q: %q %v", input, got, err)
		}
	}
	for _, input := range []string{"", "127.0.0.999", "0.0.0.0", "::", "*.example.net", "ssh://example.net",
		"user:pass@example.net", "foo..bar", "host:65536", "host:", "[worker]:123", "example.net/path", "bad name"} {
		if got, err := AgentCertificateHost(input); err == nil {
			t.Errorf("invalid host %q accepted as %q", input, got)
		}
	}
}

func TestAgentCertificateValidity(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, start := range []time.Time{now.Add(-2 * time.Hour), now.Add(time.Hour)} {
		template := &x509.Certificate{
			DNSNames:  []string{"worker.example.org"},
			NotBefore: start,
			NotAfter:  start.Add(time.Hour),
		}
		der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		value := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		if _, err := parseAgentCertificate(string(value)); err == nil {
			t.Fatal("accepted an expired or not yet valid certificate")
		}
	}
}

func TestAgentCertificateFiles(t *testing.T) {
	dir := t.TempDir()
	for _, host := range []string{"worker.example.org", "127.0.0.1", "::1"} {
		cert, err := GenerateAgentCertificate(host, dir)
		if err != nil {
			t.Fatal(err)
		}
		if cert.Host != host || !strings.HasPrefix(cert.Fingerprint, "SHA256:") ||
			filepath.Base(cert.KeyPath) != "server.key" || filepath.Base(cert.CertificatePath) != "server.crt" ||
			filepath.Dir(filepath.Dir(cert.KeyPath)) != dir {
			t.Fatal("unexpected certificate metadata")
		}
		keyPair, err := tls.LoadX509KeyPair(cert.CertificatePath, cert.KeyPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := keyPair.Leaf.VerifyHostname(host); err != nil {
			t.Fatal(err)
		}
		if keyPair.Leaf.VerifyHostname("unrelated.example.org") == nil || keyPair.Leaf.IsCA {
			t.Fatal("certificate scope too broad")
		}
		serialised, err := json.Marshal(cert)
		if err != nil || bytes.Contains(serialised, []byte("PRIVATE KEY")) {
			t.Fatal("private key included in certificate response")
		}
		loaded, err := ReadAgentCertificate(cert.CertificatePath)
		if err != nil || loaded.PEM != cert.PEM || loaded.Fingerprint != cert.Fingerprint || loaded.KeyPath != "" {
			t.Fatal("certificate import failed", err)
		}
		if _, err := ReadAgentCertificate(cert.KeyPath); err == nil {
			t.Fatal("private key accepted as certificate")
		}
		if _, err := parseAgentCertificate(cert.PEM + cert.PEM); err == nil {
			t.Fatal("multiple certificates accepted")
		}
		if runtime.GOOS != "windows" {
			for path, mode := range map[string]os.FileMode{filepath.Dir(cert.KeyPath): 0700, cert.KeyPath: 0600} {
				if info, err := os.Stat(path); err != nil || info.Mode().Perm()&^mode != 0 {
					t.Fatal("unexpected private file permissions", path)
				}
			}
		}
	}
}

func TestAgentCertificateNodeTrust(t *testing.T) {
	dir := t.TempDir()
	cert, err := GenerateAgentCertificate("127.0.0.1", dir)
	if err != nil {
		t.Fatal(err)
	}
	other, err := GenerateAgentCertificate("127.0.0.1", dir)
	if err != nil || other.CertificatePath == cert.CertificatePath || other.Fingerprint == cert.Fingerprint {
		t.Fatal("certificate was reused", err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	config := agentruntime.Config{AgentID: p.ID(), Password: "test-password", Listen: listener.Addr().String(), TLSCertFile: cert.CertificatePath, TLSKeyFile: cert.KeyPath}
	studio, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer studio.Close()
	config.ControllerCertificates = map[string]string{config.AgentID: testClientCertificate(t, studio, config.AgentID)}
	_, identity, err := studio.controllerIdentity(config.AgentID, false)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := agentruntime.Open(t.TempDir(), "test", config)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	done := make(chan error, 1)
	go func() { done <- agent.Serve(ctx, listener) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	address := "https://" + config.Listen
	wrong, err := other.forEndpoint(address)
	if err != nil {
		t.Fatal(err)
	}
	for _, client := range []*agentwire.Client{
		agentwire.NewClient(address, config.AgentID, config.Password, nil, identity),
		agentwire.NewClient(address, config.AgentID, config.Password, wrong, identity),
	} {
		defer client.Close()
		if ws, err := client.Dial(ctx); err == nil {
			ws.CloseNow()
			t.Fatal("untrusted agent accepted")
		}
	}
	// 同一 ID 新签发的证书也不受信任。两种情形都应在 TLS 层失败，不能返回业务 HTTP 响应。
	public, key, err := agentwire.GenerateControllerCertificate(config.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := tls.X509KeyPair([]byte(public), key)
	if err != nil {
		t.Fatal(err)
	}
	for _, client := range []*http.Client{testAgentHTTP(t, cert), testAgentHTTP(t, cert, stranger)} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+p.WebSocketPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(config.AgentID, config.Password)
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			t.Fatalf("unregistered client reached HTTP: %s", resp.Status)
		}
	}
	if resp, err := http.Get("http://" + config.Listen + p.WebSocketPath); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("plaintext reached HTTP handler: %s", resp.Status)
		}
	}
	request := AgentNodeRequest{ID: config.AgentID, Name: "TLS test", MaxConcurrency: 1, Address: address, Password: config.Password, TLSCertificate: &cert.PEM, Enabled: true}
	node, err := studio.AddAgent(request)
	if err != nil {
		t.Fatal(err)
	}
	if node.TLSCertificate == nil || node.TLSCertificate.Fingerprint != cert.Fingerprint || node.TLSCertificate.KeyPath != "" || node.TLSCertificate.CertificatePath != "" {
		t.Fatal("invalid persisted certificate metadata")
	}
	waitAgent(t, ctx, func() bool { return studio.agents.online(node.ID) })
	if err := studio.TestAgent(ctx, node.ID); err != nil {
		t.Fatal(err)
	}
	request.Password = ""
	request.TLSCertificate = nil
	request.Enabled = false
	node, err = studio.SaveAgent(request)
	if err != nil || node.TLSCertificate == nil {
		t.Fatal("dropped pinned certificate on edit", err)
	}
	request.Address = "https://other.example.org:18765"
	if _, err := studio.SaveAgent(request); err == nil {
		t.Fatal("hostname mismatch accepted")
	}
	request.Address = "http://" + config.Listen
	if _, err := studio.SaveAgent(request); err == nil {
		t.Fatal("pinned certificate became plaintext")
	}
	request.TLSCertificate = new(string)
	if _, err := studio.SaveAgent(request); err == nil {
		t.Fatal("unbound plaintext node accepted")
	}
	request.Address = address
	node, err = studio.SaveAgent(request)
	if err != nil || node.TLSCertificate != nil {
		t.Fatal("failed to clear certificate", err)
	}
}

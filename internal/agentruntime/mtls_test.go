package agentruntime

import (
	"crypto/tls"
	"testing"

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

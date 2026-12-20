package dbworker

import (
	"encoding/pem"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHiveTLSLoopback(t *testing.T) {
	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("JDK 17+ not installed")
	}
	dir := t.TempDir()
	jar := filepath.Join(dir, "probe.jar")
	for _, args := range [][]string{
		{"javac", "--release", "17", "-proc:none", "-d", dir, filepath.Join("testdata", "HiveTLSProbe.java")},
		{"jar", "--create", "--file", jar, "-C", dir, "HiveTLSProbe.class"},
	} {
		cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
		cmd.Env = append(os.Environ(), javaEnv...)
		if log, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build TLS probe: %v %s", err, log)
		}
	}
	server := httptest.NewUnstartedServer(nil)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// Each probe gets a new worker. Trust from the first connection must
	// neither override hostname verification nor leak to the next connection.
	for _, tc := range []struct{ name, host, trust, want string }{
		{"trusted", host, cert, "TLS accepted"},
		{"wrong-host", "wrong.invalid", cert, "TLS rejected"},
		{"untrusted", host, "", "TLS rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Engine: "hive", Class: "HiveTLSProbe", CacheDir: dir, Jars: []string{jar},
				URL: "jdbc:hive2://" + net.JoinHostPort(tc.host, port) + "/default;ssl=true", TrustedCertificate: tc.trust}
			session, _, err := Open(t.Context(), cfg)
			if session != nil {
				session.Close()
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

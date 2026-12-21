package agentruntime

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func TestIncomingPackageResumesFromSavedChunk(t *testing.T) {
	root := t.TempDir()
	nodeID, password := p.ID(), "test-agent-password"
	data := bytes.Repeat([]byte{'a'}, int(agentwire.ChunkSize)+19)
	manifest := p.Transfer{ID: p.ID(), Token: p.ID(), FileName: "source.zip", Direction: "download",
		Size: int64(len(data)), ChunkSize: agentwire.ChunkSize, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	cfg := Config{Listen: "127.0.0.1:0", AgentID: nodeID, Password: password, TLSCertFile: "server.crt", TLSKeyFile: "server.key"}
	identity := registerTestController(t, &cfg, nodeID)
	openServer := func() (*httptest.Server, func()) {
		agent, err := Open(root, "test", cfg)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			owner := agent.authorized(r)
			if owner == nil {
				http.Error(w, "authentication required", http.StatusUnauthorized)
				return
			}
			owner.transferHTTP(w, r)
		}))
		server.TLS = agent.tlsConfig.Clone()
		server.StartTLS()
		server.Client().Transport.(*http.Transport).TLSClientConfig.Certificates = []tls.Certificate{identity}
		close := sync.OnceFunc(func() { server.Close(); agent.Close() })
		t.Cleanup(close)
		return server, close
	}
	request := func(server *httptest.Server, method, route, token string, body []byte, status int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+p.TransfersPath+route, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(nodeID, password)
		req.Header.Set(agentwire.TransferTokenHeader, token)
		req.Header.Set("X-Chunk-SHA256", fmt.Sprintf("%x", sha256.Sum256(body)))
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		reply, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != status {
			t.Fatalf("%s %s: got status %d and %q (%v), want %d", method, route, response.StatusCode, reply, err, status)
		}
		return reply
	}
	server, close := openServer()
	buf, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	request(server, http.MethodPost, "", "", buf, http.StatusNoContent)
	base := "/" + manifest.ID
	request(server, http.MethodPut, base+"/chunks/0", manifest.Token, data[:agentwire.ChunkSize], http.StatusNoContent)
	close()

	restarted, close := openServer()
	defer close()
	request(restarted, http.MethodGet, base, p.ID(), nil, http.StatusNotFound)
	reply := request(restarted, http.MethodGet, base, manifest.Token, nil, http.StatusOK)
	var state p.TransferStatus
	if err := json.Unmarshal(reply, &state); err != nil || state.Complete || len(state.Received) != 1 || state.Received[0] != 0 {
		t.Fatalf("saved chunks after restart: %+v, %v", state, err)
	}
	filename := filepath.Join(t.TempDir(), "source.zip")
	if err := os.WriteFile(filename, data, 0600); err != nil {
		t.Fatal(err)
	}
	client := agentwire.NewClient(restarted.URL, nodeID, password, restarted.Certificate(), identity)
	defer client.Close()
	var progress []p.ToolInstallProgress
	if err := client.Upload(t.Context(), manifest, filename, func(update p.ToolInstallProgress) { progress = append(progress, update) }); err != nil {
		t.Fatal(err)
	}
	if len(progress) < 4 || progress[1].Bytes != agentwire.ChunkSize ||
		progress[len(progress)-2].Bytes != manifest.Size || progress[len(progress)-1].Stage != p.ToolUploadVerify {
		t.Fatalf("resumed upload progress: %+v", progress)
	}
	content := filepath.Join(root, "controllers", nodeID, "incoming", manifest.ID, "content")
	if size, digest, err := agentwire.Digest(t.Context(), content); err != nil || size != manifest.Size || digest != manifest.SHA256 {
		t.Fatalf("completed package: size %d, SHA-256 %s, %v", size, digest, err)
	}
}

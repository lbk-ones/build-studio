package agentruntime

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	openServer := func() *httptest.Server {
		agent := &Runtime{root: root, config: Config{AgentID: nodeID, Password: password}}
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !agent.authorized(r) {
				http.Error(w, "authentication required", http.StatusUnauthorized)
				return
			}
			agent.transferHTTP(w, r)
		}))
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
	server := openServer()
	t.Cleanup(server.Close)
	buf, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	request(server, http.MethodPost, "", "", buf, http.StatusNoContent)
	base := "/" + manifest.ID
	request(server, http.MethodPut, base+"/chunks/0", manifest.Token, data[:agentwire.ChunkSize], http.StatusNoContent)
	server.Close()

	restarted := openServer()
	defer restarted.Close()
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
	client := agentwire.NewClient(restarted.URL, nodeID, password)
	defer client.Close()
	if err := client.Upload(t.Context(), manifest, filename); err != nil {
		t.Fatal(err)
	}
	content := filepath.Join(root, "transfers", "incoming", manifest.ID, "content")
	if size, digest, err := agentwire.Digest(t.Context(), content); err != nil || size != manifest.Size || digest != manifest.SHA256 {
		t.Fatalf("completed package: size %d, SHA-256 %s, %v", size, digest, err)
	}
}

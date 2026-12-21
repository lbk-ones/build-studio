package agentruntime

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func TestLegacyTasksAndTransfersStayWithTheirController(t *testing.T) {
	root := t.TempDir()
	first, second := p.ID(), p.ID()
	firstPassword, secondPassword := "first-password", "second-password"
	legacyDir := filepath.Join(root, "journal", "tasks")
	if err := os.MkdirAll(legacyDir, 0700); err != nil {
		t.Fatal(err)
	}
	ref := p.TaskRef{TaskID: p.ID(), Attempt: 1}
	if _, err := createTaskJournal(legacyDir, storedTask{TaskRef: ref}); err != nil {
		t.Fatal(err)
	}
	config := testAgentConfig(t, first, firstPassword)
	config.Controllers = map[string]string{second: secondPassword}
	registerTestController(t, &config, second)
	agent, err := Open(root, "test", config)
	if err != nil {
		t.Fatal(err)
	}
	agent.Close()

	config.AgentID, config.Password = "", ""
	config.Controllers[first] = firstPassword
	agent, err = Open(root, "test", config)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	a, b := agent.controllers[first], agent.controllers[second]
	if status := agent.taskStatuses(a); len(status) != 1 || status[0].TaskRef != ref || status[0].State != p.Interrupted {
		t.Fatalf("legacy task was not recovered for its original owner: %+v", status)
	}
	if status := agent.taskStatuses(b); len(status) != 0 {
		t.Fatalf("second controller received the first controller's tasks: %+v", status)
	}
	if err := agent.acknowledge(b, p.Cursor{TaskRef: ref, ThroughSequence: 1}); err == nil {
		t.Fatal("another controller acknowledged a private task")
	}
	artifact, err := agent.stageArtifact(t.Context(), a.tasks[ref.Key()], "1", "proof.txt", bytes.NewBufferString("owner-only"))
	if err != nil {
		t.Fatal(err)
	}
	request := func(node, password, method, path, token string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, p.TransfersPath+path, bytes.NewReader(body))
		cert, err := agentwire.ParseControllerCertificate(node, config.ControllerCertificates[node])
		if err != nil {
			t.Fatal(err)
		}
		req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}, VerifiedChains: [][]*x509.Certificate{{cert}}}
		req.SetBasicAuth(node, password)
		req.Header.Set(agentwire.TransferTokenHeader, token)
		recorder := httptest.NewRecorder()
		if owner := agent.authorized(req); owner != nil {
			owner.transferHTTP(recorder, req)
		} else {
			recorder.WriteHeader(http.StatusUnauthorized)
		}
		return recorder
	}
	artifactPath := "/artifacts/" + ref.Key() + "/" + artifact.TransferID + "/content"
	if reply := request(second, secondPassword, http.MethodGet, artifactPath, artifact.Token, nil); reply.Code != http.StatusNotFound {
		t.Fatalf("cross-controller artifact status %d", reply.Code)
	}
	if reply := request(first, firstPassword, http.MethodGet, artifactPath, artifact.Token, nil); reply.Code != http.StatusOK || reply.Body.String() != "owner-only" {
		t.Fatalf("owner artifact status %d, body %q", reply.Code, reply.Body.String())
	}
	if reply := request(first, secondPassword, http.MethodGet, artifactPath, artifact.Token, nil); reply.Code != http.StatusUnauthorized {
		t.Fatalf("a different controller's password was accepted (%d)", reply.Code)
	}
	upload := p.Transfer{ID: p.ID(), Token: p.ID(), Direction: "download", FileName: "source.zip", Size: artifact.Size,
		SHA256: artifact.SHA256, ChunkSize: agentwire.ChunkSize, ExpiresAt: time.Now().UTC().Add(time.Hour)}
	data, err := json.Marshal(upload)
	if err != nil {
		t.Fatal(err)
	}
	if got := request(first, firstPassword, http.MethodPost, "", "", data).Code; got != http.StatusNoContent {
		t.Fatalf("register incoming: %d", got)
	}
	if got := request(second, secondPassword, http.MethodGet, "/"+upload.ID, upload.Token, nil).Code; got != http.StatusNotFound {
		t.Fatalf("cross-controller incoming status %d", got)
	}
}

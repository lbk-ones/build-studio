package agentwire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	p "build-studio/pkg/agentprotocol"
)

func TestAgentRefusesPlaintextAndOneWayTLS(t *testing.T) {
	id := p.ID()
	public, key, err := GenerateControllerCertificate(id)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := tls.X509KeyPair([]byte(public), key)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	})
	plain, legacy := httptest.NewServer(handler), httptest.NewTLSServer(handler)
	defer plain.Close()
	defer legacy.Close()
	if _, err := NormalizeAddress(plain.URL); err == nil {
		t.Fatal("accepted plaintext address")
	}
	for _, server := range []*httptest.Server{plain, legacy} {
		client := NewClient(server.URL, id, "test-password", server.Certificate(), identity)
		if ws, err := client.Dial(t.Context()); err == nil {
			ws.CloseNow()
			t.Fatal("connected without mutual TLS")
		}
		if resp, err := client.transferRequest(t.Context(), http.MethodGet, "", "", nil, nil); err == nil {
			resp.Body.Close()
			t.Fatal("transfer without mutual TLS")
		}
		client.Close()
	}
	if requests.Load() != 0 {
		t.Fatal("sent credentials without mutual TLS")
	}
}

func TestDownloadResumesFromVerifiedChunk(t *testing.T) {
	content := bytes.Repeat([]byte{'a'}, int(ChunkSize)+19)
	transfer := p.Transfer{ID: p.ID(), Token: p.ID(), Direction: "upload", Size: int64(len(content)),
		ChunkSize: ChunkSize, SHA256: fmt.Sprintf("%x", sha256.Sum256(content))}
	task := p.TaskRef{TaskID: p.ID(), Attempt: 1}
	var attempts atomic.Int32
	id := p.ID()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != p.TransfersPath+"/artifacts/"+task.Key()+"/"+transfer.ID+"/content" ||
			r.Header.Get(TransferTokenHeader) != transfer.Token ||
			r.Header.Get("X-Chunk-Offset") != strconv.FormatInt(transfer.ChunkSize, 10) {
			http.Error(w, "expected resumed request", http.StatusBadRequest)
			return
		}
		if user, password, ok := r.BasicAuth(); !ok || user != id || password != "test-password" {
			http.Error(w, "expected Basic authentication", http.StatusUnauthorized)
			return
		}
		tail := content[transfer.ChunkSize:]
		digest := fmt.Sprintf("%x", sha256.Sum256(tail))
		if attempts.Add(1) == 1 {
			digest = "bad-checksum"
		}
		w.Header().Set("X-Chunk-SHA256", digest)
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(tail)
	}))
	public, key, err := GenerateControllerCertificate(id)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := tls.X509KeyPair([]byte(public), key)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(public))
	server.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots}
	server.StartTLS()
	defer server.Close()
	target := filepath.Join(t.TempDir(), "source.zip")
	if err := os.WriteFile(target+".part", content[:transfer.ChunkSize], 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := NewClient(server.URL, id, "test-password", server.Certificate(), identity)
	defer client.Close()
	if err := client.Download(ctx, task, transfer, target); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(data, content) || attempts.Load() != 2 {
		t.Fatalf("download: %d bytes, %d attempts, %v", len(data), attempts.Load(), err)
	}
}

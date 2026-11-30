package agentwire

import (
	"bytes"
	"context"
	"crypto/sha256"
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

func TestDownloadResumesFromVerifiedChunk(t *testing.T) {
	content := bytes.Repeat([]byte{'a'}, int(ChunkSize)+19)
	transfer := p.Transfer{ID: p.ID(), Token: p.ID(), Direction: "upload", Size: int64(len(content)),
		ChunkSize: ChunkSize, SHA256: fmt.Sprintf("%x", sha256.Sum256(content))}
	task := p.TaskRef{TaskID: p.ID(), Attempt: 1}
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != p.TransfersPath+"/artifacts/"+task.Key()+"/"+transfer.ID+"/content" ||
			r.Header.Get(TransferTokenHeader) != transfer.Token ||
			r.Header.Get("X-Chunk-Offset") != strconv.FormatInt(transfer.ChunkSize, 10) {
			http.Error(w, "expected resumed request", http.StatusBadRequest)
			return
		}
		if user, password, ok := r.BasicAuth(); !ok || user != "test-node" || password != "test-password" {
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
	defer server.Close()
	target := filepath.Join(t.TempDir(), "source.zip")
	if err := os.WriteFile(target+".part", content[:transfer.ChunkSize], 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := NewClient(server.URL, "test-node", "test-password")
	defer client.Close()
	if err := client.Download(ctx, task, transfer, target); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(data, content) || attempts.Load() != 2 {
		t.Fatalf("download: %d bytes, %d attempts, %v", len(data), attempts.Load(), err)
	}
}

package agentruntime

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

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func TestDownloadResumesFromVerifiedChunk(t *testing.T) {
	content := bytes.Repeat([]byte{'a'}, int(agentwire.ChunkSize)+19)
	transfer := p.Transfer{ID: p.ID(), Token: p.ID(), Direction: "download", Size: int64(len(content)),
		ChunkSize: agentwire.ChunkSize, SHA256: fmt.Sprintf("%x", sha256.Sum256(content))}
	var attempts atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != p.TransfersPath+"/"+transfer.ID+"/content" ||
			r.Header.Get("Authorization") != "Bearer "+transfer.Token ||
			r.Header.Get("X-Chunk-Offset") != strconv.FormatInt(transfer.ChunkSize, 10) {
			http.Error(w, "expected resumed request", http.StatusBadRequest)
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
	r := &Runtime{httpURL: server.URL, http: server.Client()}
	if err := r.download(ctx, transfer, target); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(data, content) || attempts.Load() != 2 {
		t.Fatalf("download: %d bytes, %d attempts, %v", len(data), attempts.Load(), err)
	}
}

func TestTaskOutputRedactsAcrossWrites(t *testing.T) {
	ref := p.TaskRef{TaskID: p.ID(), Attempt: 1}
	task, err := createTaskJournal(t.TempDir(), storedTask{TaskRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{secrets: []string{"secret-value"}}
	output := taskOutput{r: r, task: task, stream: "stdout"}
	for _, part := range [][]byte{[]byte("early\n"), []byte("secret-"), []byte("value "), {0xe4, 0xbd}, {0xa0}} {
		if _, err := output.Write(part); err != nil {
			t.Fatal(err)
		}
	}
	if err := output.flush(true); err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	for seq := uint64(1); seq <= task.seq; seq++ {
		event, err := task.read(seq)
		if err != nil {
			t.Fatal(err)
		}
		buffer.WriteString(event.Event.Data)
	}
	if buffer.String() != "early\n*** 你" {
		t.Fatalf("journal contents: %q", buffer.String())
	}
}

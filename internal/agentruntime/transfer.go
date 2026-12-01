package agentruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

const incomingLifetime = 24 * time.Hour

func (c *controller) incomingDir(id string) string {
	return filepath.Join(c.incoming, id)
}

func (c *controller) incomingFile(t p.Transfer) (string, error) {
	if !agentwire.ValidTransfer(t, "download") {
		return "", fmt.Errorf("invalid incoming transfer manifest")
	}
	dir := c.incomingDir(t.ID)
	var stored p.Transfer
	if err := agentwire.ReadJSON(filepath.Join(dir, "manifest.json"), &stored); err != nil || stored != t {
		return "", fmt.Errorf("Agent did not receive the required file")
	}
	return filepath.Join(dir, "content"), nil
}

func (r *Runtime) stageArtifact(ctx context.Context, task *taskJournal, stepID, name string, source io.Reader) (p.Artifact, error) {
	t := p.Transfer{ID: p.ID(), Token: p.ID(), Direction: "upload", FileName: path.Base(name), ChunkSize: agentwire.ChunkSize}
	dir := filepath.Join(task.dir, "artifacts", t.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return p.Artifact{}, err
	}
	if err := saveArtifact(ctx, dir, &t, source); err != nil {
		_ = os.RemoveAll(dir)
		return p.Artifact{}, err
	}
	return p.Artifact{Name: t.FileName, Size: t.Size, SHA256: t.SHA256, TransferID: t.ID,
		Token: t.Token, StepID: stepID, Path: name}, nil
}

func saveArtifact(ctx context.Context, dir string, t *p.Transfer, source io.Reader) error {
	file, err := os.OpenFile(filepath.Join(dir, "content"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(agentwire.ContextReader{Context: ctx, Reader: source}, agentwire.FileLimit+1))
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	if size > agentwire.FileLimit {
		return fmt.Errorf("artifact exceeds the transfer size limit")
	}
	t.Size, t.SHA256 = size, fmt.Sprintf("%x", hash.Sum(nil))
	return agentwire.WriteJSON(filepath.Join(dir, "manifest.json"), t)
}

func (c *controller) transferHTTP(w http.ResponseWriter, req *http.Request) {
	relative := strings.TrimPrefix(req.URL.Path, p.TransfersPath)
	parts := strings.Split(strings.TrimPrefix(relative, "/"), "/")
	if len(parts) == 4 && parts[0] == "artifacts" && parts[3] == "content" && req.Method == http.MethodGet {
		c.serveArtifact(w, req, parts[1], parts[2])
		return
	}
	c.transferMu.Lock()
	defer c.transferMu.Unlock()
	if relative == "" && req.Method == http.MethodPost {
		c.registerIncoming(w, req)
		return
	}
	if !p.ValidID(parts[0]) {
		http.NotFound(w, req)
		return
	}
	dir := c.incomingDir(parts[0])
	var t p.Transfer
	if err := agentwire.ReadJSON(filepath.Join(dir, "manifest.json"), &t); err != nil ||
		subtle.ConstantTimeCompare([]byte(req.Header.Get(agentwire.TransferTokenHeader)), []byte(t.Token)) != 1 {
		http.NotFound(w, req)
		return
	}
	_, err := os.Stat(filepath.Join(dir, "content"))
	complete := err == nil
	switch {
	case req.Method == http.MethodGet && len(parts) == 1:
		state := p.TransferStatus{Complete: complete, Received: []int{}}
		if !complete {
			entries, err := os.ReadDir(dir)
			if err != nil {
				http.Error(w, "transfer unavailable", http.StatusInternalServerError)
				return
			}
			for _, entry := range entries {
				if index, err := strconv.Atoi(entry.Name()); err == nil {
					state.Received = append(state.Received, index)
				}
			}
		}
		writeAgentJSON(w, state)
	case req.Method == http.MethodPut && len(parts) == 3 && parts[1] == "chunks":
		if err := putAgentChunk(w, req, dir, t, complete, parts[2]); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
	case req.Method == http.MethodPost && len(parts) == 2 && parts[1] == "complete":
		if !complete {
			if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(agentwire.UploadCompletionTimeout)); err != nil {
				http.Error(w, "transfer unavailable", http.StatusInternalServerError)
				return
			}
			if err := completeUpload(req.Context(), dir, t); err != nil {
				http.Error(w, "transfer incomplete or checksum mismatch", http.StatusConflict)
				return
			}
		}
		writeAgentJSON(w, p.TransferStatus{Complete: true})
	default:
		http.NotFound(w, req)
	}
}

func (c *controller) registerIncoming(w http.ResponseWriter, req *http.Request) {
	var incoming p.Transfer
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 32<<10)).Decode(&incoming); err != nil ||
		!agentwire.ValidTransfer(incoming, "download") {
		http.Error(w, "invalid incoming manifest", http.StatusBadRequest)
		return
	}
	dir := c.incomingDir(incoming.ID)
	manifest := filepath.Join(dir, "manifest.json")
	var existing p.Transfer
	err := agentwire.ReadJSON(manifest, &existing)
	if err == nil && existing != incoming {
		http.Error(w, "transfer ID already in use", http.StatusConflict)
		return
	}
	if err != nil && !os.IsNotExist(err) {
		http.Error(w, "transfer unavailable", http.StatusInternalServerError)
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		http.Error(w, "transfer unavailable", http.StatusInternalServerError)
		return
	}
	// Refresh the cache on a retry without altering the persisted task specification.
	if err := agentwire.WriteJSON(manifest, incoming); err != nil {
		http.Error(w, "transfer unavailable", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *controller) serveArtifact(w http.ResponseWriter, req *http.Request, key, id string) {
	taskID, rawAttempt, _ := strings.Cut(key, ".")
	attempt, err := strconv.Atoi(rawAttempt)
	task := p.TaskRef{TaskID: taskID, Attempt: attempt}
	if err != nil || !task.Valid() || !p.ValidID(id) {
		http.NotFound(w, req)
		return
	}
	dir := filepath.Join(c.taskDir(), task.Key(), "artifacts", id)
	var t p.Transfer
	if err := agentwire.ReadJSON(filepath.Join(dir, "manifest.json"), &t); err != nil ||
		subtle.ConstantTimeCompare([]byte(req.Header.Get(agentwire.TransferTokenHeader)), []byte(t.Token)) != 1 {
		http.NotFound(w, req)
		return
	}
	downloadChunk(w, req, dir, t)
}

func (r *Runtime) maintainIncoming(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		before := time.Now().Add(-incomingLifetime)
		for _, owner := range r.controllers {
			if err := owner.purgeIncoming(before); err != nil {
				log.Printf("Agent transfer cleanup: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *controller) purgeIncoming(before time.Time) error {
	c.transferMu.Lock()
	defer c.transferMu.Unlock()
	entries, err := os.ReadDir(c.incomingDir(""))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() && p.ValidID(entry.Name()) {
			dir := c.incomingDir(entry.Name())
			info, err := os.Stat(filepath.Join(dir, "manifest.json"))
			if os.IsNotExist(err) {
				info, err = entry.Info()
			}
			if err == nil && info.ModTime().Before(before) {
				if err := os.RemoveAll(dir); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func writeAgentJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func downloadChunk(w http.ResponseWriter, r *http.Request, dir string, t p.Transfer) {
	f, err := os.Open(filepath.Join(dir, "content"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if r.Header.Get("Range") == "" {
		http.ServeContent(w, r, t.FileName, time.Time{}, f)
		return
	}
	offset, err := strconv.ParseInt(r.Header.Get("X-Chunk-Offset"), 10, 64)
	if err != nil || offset < 0 || offset >= t.Size || offset%t.ChunkSize != 0 {
		http.Error(w, "invalid range", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	buf := make([]byte, min(t.ChunkSize, t.Size-offset))
	expected := fmt.Sprintf("bytes=%d-%d", offset, offset+int64(len(buf))-1)
	if r.Header.Get("Range") != expected {
		http.Error(w, "invalid range", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if _, err := f.ReadAt(buf, offset); err != nil {
		http.Error(w, "content unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("X-Chunk-SHA256", fmt.Sprintf("%x", sha256.Sum256(buf)))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+int64(len(buf))-1, t.Size))
	w.Header().Set("Content-Length", strconv.Itoa(len(buf)))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(buf)
}

func putAgentChunk(w http.ResponseWriter, r *http.Request, dir string, t p.Transfer, complete bool, rawIndex string) error {
	index, err := strconv.ParseInt(rawIndex, 10, 64)
	count := (t.Size + t.ChunkSize - 1) / t.ChunkSize
	if err != nil || index < 0 || index >= count {
		return fmt.Errorf("invalid chunk index")
	}
	if complete {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	size := min(t.ChunkSize, t.Size-index*t.ChunkSize)
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, size))
	if err != nil || int64(len(data)) != size || r.Header.Get("X-Chunk-SHA256") != fmt.Sprintf("%x", sha256.Sum256(data)) {
		return fmt.Errorf("invalid chunk size or checksum")
	}
	filename := filepath.Join(dir, strconv.FormatInt(index, 10))
	if old, err := os.ReadFile(filename); err == nil && !bytes.Equal(data, old) {
		return fmt.Errorf("chunk already uploaded with a different checksum")
	}
	if err := agentwire.AtomicWrite(filename, data); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func completeUpload(ctx context.Context, dir string, t p.Transfer) error {
	file, err := os.CreateTemp(dir, ".assemble-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	hash := sha256.New()
	writer := io.MultiWriter(file, hash)
	for offset := int64(0); offset < t.Size; offset += t.ChunkSize {
		chunk, err := os.Open(filepath.Join(dir, strconv.FormatInt(offset/t.ChunkSize, 10)))
		if err != nil {
			return err
		}
		n, err := io.Copy(writer, agentwire.ContextReader{Context: ctx, Reader: chunk})
		err = errors.Join(err, chunk.Close())
		if err != nil || n != min(t.ChunkSize, t.Size-offset) {
			return fmt.Errorf("incomplete chunk: %v", err)
		}
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != t.SHA256 {
		return fmt.Errorf("upload checksum mismatch")
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), filepath.Join(dir, "content")); err != nil {
		return err
	}
	for offset := int64(0); offset < t.Size; offset += t.ChunkSize {
		_ = os.Remove(filepath.Join(dir, strconv.FormatInt(offset/t.ChunkSize, 10)))
	}
	return nil
}

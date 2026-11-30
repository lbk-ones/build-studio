package studio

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
	"github.com/gogf/gf/v2/database/gdb"
)

const transferLifetime = 24 * time.Hour

type transferRecord struct {
	p.Transfer
	agentID, taskID, stepID, relative, tokenHash, status string
}

func scanAgentTransfer(row gdb.Record) transferRecord {
	return transferRecord{Transfer: p.Transfer{
		ID: row["id"].String(), Direction: row["direction"].String(), FileName: row["file_name"].String(),
		Size: row["size"].Int64(), SHA256: row["digest"].String(), ChunkSize: agentwire.ChunkSize,
		ExpiresAt: time.Unix(row["expires_at"].Int64(), 0).UTC(),
	}, agentID: row["agent_id"].String(), taskID: row["task_id"].String(), stepID: row["step_id"].String(),
		relative: row["relative_path"].String(), tokenHash: row["token_hash"].String(), status: row["status"].String()}
}

func newAgentTransfer(agentID, taskID, direction, name string, size int64, digest string) transferRecord {
	return transferRecord{
		Transfer: p.Transfer{ID: p.ID(), Direction: direction, FileName: name, Size: size, SHA256: digest,
			ChunkSize: agentwire.ChunkSize, Token: p.ID(), ExpiresAt: time.Now().UTC().Add(transferLifetime)},
		agentID: agentID, taskID: taskID, status: "PENDING",
	}
}

func insertTransfer(db modeler, t transferRecord) error {
	_, err := db.Model("agent_transfer").Insert(gdb.Map{
		"id": t.ID, "agent_id": t.agentID, "task_id": t.taskID, "direction": t.Direction, "step_id": t.stepID,
		"relative_path": t.relative, "file_name": t.FileName, "size": t.Size, "digest": t.SHA256,
		"token_hash": secretHash(t.Token), "expires_at": t.ExpiresAt.Unix(), "status": t.status,
	})
	return err
}

func (g *agentGateway) transferDir(id string) string {
	return filepath.Join(g.studio.root, "agent-gateway", "transfers", id)
}

func (g *agentGateway) prepareDownload(ctx context.Context, agentID, taskID, name string, generate func(io.Writer) error) (transferRecord, error) {
	t := newAgentTransfer(agentID, taskID, "download", name, 0, "")
	dir := g.transferDir(t.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return t, err
	}
	file := filepath.Join(dir, "content")
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		err = errors.Join(generate(f), f.Sync(), f.Close())
	}
	if err == nil {
		t.Size, t.SHA256, err = agentwire.Digest(ctx, file)
		if t.Size > agentwire.FileLimit {
			err = fmt.Errorf("传输文件超过大小限制")
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir)
	}
	t.status = "COMPLETE"
	return t, err
}

func (g *agentGateway) prepareUpload(ctx context.Context, agentID string, req p.UploadRequest) (p.Transfer, error) {
	t := newAgentTransfer(agentID, req.TaskID, "upload", req.FileName, req.Size, req.SHA256)
	if _, ok := agentwire.LocalPath(req.Path); !ok || req.Path == "." || !req.TaskRef.Valid() ||
		req.FileName != path.Base(req.Path) || !p.ValidSHA(req.SHA256) || req.Size < 0 || req.Size > agentwire.FileLimit {
		return t.Transfer, fmt.Errorf("invalid artifact manifest")
	}
	t.stepID, t.relative = req.StepID, req.Path
	err := g.studio.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		run, err := readJSON[Execution](tx.Model("execution").Where("id", req.TaskID), "record")
		if err != nil || run.AgentID != agentID || !Active(run.Status) {
			return fmt.Errorf("invalid artifact task")
		}
		record, err := tx.Model("agent_remote_task").Where("task_id", req.TaskID).Where("attempt", req.Attempt).One()
		if err != nil || len(record) == 0 {
			return fmt.Errorf("invalid artifact attempt")
		}
		plan, err := readJSON[Plan](tx.Model("execution").Where("id", req.TaskID), "snapshot")
		if err != nil {
			return err
		}
		index, err := strconv.Atoi(req.StepID)
		if err != nil || index < 1 || index > len(plan.Steps) || plan.Steps[index-1].Component != archiveComponent {
			return fmt.Errorf("invalid artifact step")
		}
		query := tx.Model("agent_transfer").Where("task_id", req.TaskID).Where("direction", "upload").
			Where("step_id", t.stepID).Where("relative_path", t.relative)
		row, err := query.One()
		if err != nil {
			return err
		}
		if len(row) > 0 {
			old := scanAgentTransfer(row)
			if old.Size != t.Size || old.SHA256 != t.SHA256 || old.status == "CANCELLED" {
				return fmt.Errorf("artifact transfer conflicts with existing content")
			}
			t.ID = old.ID
			_, err := query.Update(gdb.Map{"token_hash": secretHash(t.Token), "expires_at": t.ExpiresAt.Unix()})
			return err
		}
		if err := os.MkdirAll(g.transferDir(t.ID), 0700); err != nil {
			return err
		}
		return insertTransfer(tx, t)
	})
	return t.Transfer, err
}

func (g *agentGateway) transferHTTP(w http.ResponseWriter, r *http.Request) {
	agentID := certificateAgent(r)
	node, err := readJSON[AgentNode](g.studio.db.Model("agent_node").Where("id", agentID), "record")
	if agentID == "" || err != nil || node.Management != agentEnabled {
		http.Error(w, "Agent credentials required", http.StatusUnauthorized)
		return
	}
	if r.URL.Path == p.TransfersPath && r.Method == http.MethodPost {
		var input p.UploadRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&input); err != nil {
			http.Error(w, "invalid manifest", http.StatusBadRequest)
			return
		}
		g.transfers.Lock()
		t, err := g.prepareUpload(r.Context(), agentID, input)
		g.transfers.Unlock()
		if err != nil {
			http.Error(w, "artifact manifest rejected", http.StatusConflict)
			return
		}
		writeAgentJSON(w, t)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, p.TransfersPath+"/"), "/")
	if !p.ValidID(parts[0]) {
		http.NotFound(w, r)
		return
	}
	// Serialize mutations for the same store so completion and cancellation cannot race a chunk.
	g.transfers.Lock()
	locked := true
	defer func() {
		if locked {
			g.transfers.Unlock()
		}
	}()
	row, err := g.studio.db.Model("agent_transfer").Where("id", parts[0]).Where("agent_id", agentID).One()
	t := scanAgentTransfer(row)
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if err != nil || t.ID == "" || token == "" || t.status == "CANCELLED" || time.Now().After(t.ExpiresAt) ||
		subtle.ConstantTimeCompare([]byte(secretHash(token)), []byte(t.tokenHash)) != 1 {
		http.NotFound(w, r)
		return
	}
	dir := g.transferDir(t.ID)
	switch {
	case r.Method == http.MethodGet && len(parts) == 1:
		state := p.TransferStatus{Complete: t.status == "COMPLETE", Received: []int{}}
		if t.Direction == "upload" && !state.Complete {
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
	case r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "content" && t.Direction == "download":
		g.transfers.Unlock()
		locked = false
		g.downloadChunk(w, r, t)
	case r.Method == http.MethodPut && len(parts) == 3 && parts[1] == "chunks" && t.Direction == "upload":
		if err := putAgentChunk(w, r, dir, t, parts[2]); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
	case r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "complete" && t.Direction == "upload":
		if err := g.completeUpload(r.Context(), dir, t); err != nil {
			http.Error(w, "transfer incomplete or checksum mismatch", http.StatusConflict)
			return
		}
		writeAgentJSON(w, p.TransferStatus{Complete: true})
	case r.Method == http.MethodDelete && len(parts) == 1 && t.status != "COMPLETE":
		if _, err := g.studio.db.Model("agent_transfer").Where("id", t.ID).Update(gdb.Map{"status": "CANCELLED"}); err != nil {
			http.Error(w, "transfer unavailable", http.StatusInternalServerError)
			return
		}
		_ = os.RemoveAll(dir)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func writeAgentJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (g *agentGateway) downloadChunk(w http.ResponseWriter, r *http.Request, t transferRecord) {
	f, err := os.Open(filepath.Join(g.transferDir(t.ID), "content"))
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

func putAgentChunk(w http.ResponseWriter, r *http.Request, dir string, t transferRecord, rawIndex string) error {
	index, err := strconv.ParseInt(rawIndex, 10, 64)
	count := (t.Size + t.ChunkSize - 1) / t.ChunkSize
	if err != nil || index < 0 || index >= count {
		return fmt.Errorf("invalid chunk index")
	}
	if t.status == "COMPLETE" {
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

func (g *agentGateway) completeUpload(ctx context.Context, dir string, t transferRecord) error {
	if t.status == "COMPLETE" {
		return nil
	}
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
	if _, err := g.studio.db.Model("agent_transfer").Where("id", t.ID).Update(gdb.Map{"status": "COMPLETE"}); err != nil {
		return err
	}
	for offset := int64(0); offset < t.Size; offset += t.ChunkSize {
		_ = os.Remove(filepath.Join(dir, strconv.FormatInt(offset/t.ChunkSize, 10)))
	}
	return nil
}

func (g *agentGateway) maintainTransfers() {
	tick := time.NewTicker(15 * time.Minute)
	defer tick.Stop()
	for {
		if err := g.purgeTransfers(); err != nil && g.ctx.Err() == nil {
			log.Printf("Agent 传输清理: %v", err)
		}
		select {
		case <-g.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (g *agentGateway) purgeTransfers() error {
	g.transfers.Lock()
	defer g.transfers.Unlock()
	rows, err := g.studio.db.GetAll(g.ctx, `SELECT t.id FROM agent_transfer t
		LEFT JOIN execution e ON e.id=t.task_id
		LEFT JOIN agent_command c ON c.id=t.task_id
		WHERE t.expires_at < ? AND (
			t.status = 'CANCELLED' OR
			(e.status IS NOT NULL AND e.status NOT IN ('QUEUED','PREPARING','RUNNING','CANCELLING')) OR
			(c.status IS NOT NULL AND c.status NOT IN ('PENDING','SENT','ACKNOWLEDGED')))`, time.Now().Unix())
	if err != nil {
		return err
	}
	for _, row := range rows {
		id := row["id"].String()
		if !p.ValidID(id) {
			continue
		}
		if err := os.RemoveAll(g.transferDir(id)); err != nil {
			return err
		}
		if _, err := g.studio.db.Model("agent_transfer").Where("id", id).Delete(); err != nil {
			return err
		}
	}
	_, err = g.studio.db.Model("agent_pair").Where("expires_at < ?", time.Now().Unix()).Delete()
	return err
}

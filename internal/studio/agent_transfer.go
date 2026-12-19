package studio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/gogf/gf/v2/database/gdb"
)

const transferLifetime = 24 * time.Hour

type transferRecord struct {
	p.Transfer
	agentID, taskID, stepID, relative, status string
	direct                                    bool
}

func scanAgentTransfer(row gdb.Record) transferRecord {
	return transferRecord{Transfer: p.Transfer{
		ID: row["id"].String(), Direction: row["direction"].String(), FileName: row["file_name"].String(),
		Size: row["size"].Int64(), SHA256: row["digest"].String(), ChunkSize: agentwire.ChunkSize,
		ExpiresAt: time.Unix(row["expires_at"].Int64(), 0).UTC(),
	}, agentID: row["agent_id"].String(), taskID: row["task_id"].String(), stepID: row["step_id"].String(),
		relative: row["relative_path"].String(), status: row["status"].String()}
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

func (g *agentConnections) transferDir(id string) string {
	return filepath.Join(g.studio.root, "agent-gateway", "transfers", id)
}

func (g *agentConnections) prepareDownload(ctx context.Context, agentID, taskID, name string, generate func(io.Writer) error) (transferRecord, error) {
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

func (g *agentConnections) artifactTransferDir(taskID, transferID string) string {
	return filepath.Join(g.studio.root, "agent-gateway", "received", taskID, transferID)
}

func (g *agentConnections) fetchAgentArtifacts(ctx context.Context, client *agentwire.Client, agentID string, event p.Event) error {
	if !event.TaskRef.Valid() || !p.Terminal(event.State) {
		return fmt.Errorf("invalid Agent result")
	}
	if len(event.Artifacts) == 0 {
		return nil
	}
	row, err := g.studio.db.Model("agent_remote_task").Where("agent_id", agentID).
		Where("task_id", event.TaskID).Where("attempt", event.Attempt).One()
	if err != nil {
		return err
	}
	if row.IsEmpty() {
		return fmt.Errorf("artifact task does not belong to Agent")
	}
	seq := row["event_seq"].Uint64()
	if event.EventSeq <= seq {
		return nil
	}
	if event.EventSeq != seq+1 {
		return fmt.Errorf("Agent event sequence gap for task %s", event.TaskID)
	}
	plan, err := readJSON[Plan](g.studio.db.Model("execution").Where("id", event.TaskID), "snapshot")
	if err != nil {
		return err
	}
	ids := make(map[string]bool, len(event.Artifacts))
	files := make(map[string]bool, len(event.Artifacts))
	for _, item := range event.Artifacts {
		index, err := strconv.Atoi(item.StepID)
		_, safe := agentwire.LocalPath(item.Path)
		key := item.StepID + "/" + item.Path
		if err != nil || index < 1 || index > len(plan.Steps) || item.StepID != strconv.Itoa(index) ||
			plan.Steps[index-1].Local || plan.Steps[index-1].Component != archiveComponent || !safe || item.Path == "." ||
			item.Name != path.Base(item.Path) || ids[item.TransferID] || files[key] ||
			!p.ValidID(item.TransferID) || !p.ValidSHA(item.SHA256) || item.Size < 0 || item.Size > agentwire.FileLimit {
			return fmt.Errorf("invalid Agent artifact")
		}
		ids[item.TransferID], files[key] = true, true
		// Active work from a prior version may already have uploaded its artifact.
		if item.Token == "" {
			continue
		}
		if !p.ValidID(item.Token) {
			return fmt.Errorf("invalid Agent artifact token")
		}
		dir := g.artifactTransferDir(event.TaskID, item.TransferID)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		t := p.Transfer{ID: item.TransferID, Direction: "upload", FileName: item.Name, Size: item.Size,
			SHA256: item.SHA256, Token: item.Token, ChunkSize: agentwire.ChunkSize}
		if err := client.Download(ctx, event.TaskRef, t, filepath.Join(dir, "content")); err != nil {
			return err
		}
	}
	return nil
}

func (g *agentConnections) uploadAgentFile(ctx context.Context, session *agentSession, agentID, commandID, taskID string, t p.Transfer, tool bool) bool {
	session.workMu.Lock()
	defer session.workMu.Unlock()
	if session.staged == t.ID {
		session.staged = ""
		return true
	}
	if session.stageCancel == nil {
		upload, cancel := context.WithCancel(ctx)
		session.stageCommand, session.stageCancel = commandID, cancel
		session.jobs.Go(func() {
			defer cancel()
			var report agentwire.ToolProgress
			if tool {
				report = agentwire.ThrottleToolProgress(func(progress p.ToolInstallProgress) {
					if err := g.studio.updateToolProgress(upload, agentID, commandID, progress, "PENDING", "SENT"); err != nil && upload.Err() == nil {
						log.Printf("Agent 上传进度 %s: %v", commandID, err)
					}
				})
			} else {
				report = agentwire.ThrottleToolProgress(func(progress p.ToolInstallProgress) {
					phase, bytes := "uploading", progress.Bytes
					if progress.Stage == p.ToolUploadVerify {
						phase, bytes = "verifying", t.Size
					}
					g.sourceProgress(upload, taskID, phase, bytes)
				})
			}
			err := session.client.Upload(upload, t, filepath.Join(g.transferDir(t.ID), "content"), report)
			if err == nil && !tool {
				g.sourceProgress(upload, taskID, "assigned", t.Size)
			}
			session.workMu.Lock()
			session.stageCommand, session.stageCancel = "", nil
			if err == nil {
				session.staged = t.ID
			}
			session.workMu.Unlock()
			if err != nil && upload.Err() == nil {
				log.Printf("Agent 文件上传 %s: %v", t.ID, err)
				session.cancel()
			}
		})
	}
	return false
}

func (g *agentConnections) sourceProgress(ctx context.Context, taskID, phase string, bytes int64) {
	err := g.studio.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		run, err := readJSON[Execution](tx.Model("execution").Where("id", taskID), "record")
		if err != nil || run.Status != Preparing || (run.Phase != "uploading" && run.Phase != "verifying" && run.Phase != "assigned") {
			return err
		}
		run.Phase, run.SourceBytes = phase, bytes
		return writeExecutionRecord(tx, run)
	})
	if err != nil && ctx.Err() == nil {
		log.Printf("Agent 源码上传进度 %s: %v", taskID, err)
	}
	if err == nil {
		g.studio.changed()
	}
}

func (g *agentConnections) cancelFileUpload(agentID, commandID string) {
	g.mu.Lock()
	session := g.sessions[agentID]
	g.mu.Unlock()
	if session == nil {
		return
	}
	session.workMu.Lock()
	defer session.workMu.Unlock()
	if session.stageCommand == commandID && session.stageCancel != nil {
		session.stageCancel()
	}
}

func (g *agentConnections) maintainTransfers() {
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

func (g *agentConnections) purgeTransfers() error {
	g.transfers.Lock()
	defer g.transfers.Unlock()
	rows, err := g.studio.db.GetAll(g.ctx, `SELECT t.id, t.task_id FROM agent_transfer t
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
		if taskID := row["task_id"].String(); p.ValidID(taskID) {
			dir := g.artifactTransferDir(taskID, id)
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
			_ = os.Remove(filepath.Dir(dir))
		}
		if _, err := g.studio.db.Model("agent_transfer").Where("id", id).Delete(); err != nil {
			return err
		}
	}
	return nil
}

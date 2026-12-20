package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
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

func (g *agentConnections) dispatch(ctx context.Context, agentID string, session *agentSession) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	lastPing := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := time.Now()
		if now.Unix()-session.last.Load() >= 45 {
			return
		}
		if now.Sub(lastPing) >= 15*time.Second {
			ping, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := session.conn.Ping(ping)
			cancel()
			if err != nil {
				return
			}
			lastPing = now
		}
		g.mu.Lock()
		ready := session.ready && g.sessions[agentID] == session && g.updating != agentID
		g.mu.Unlock()
		if !ready {
			continue
		}
		rows, err := g.studio.db.Model("agent_command").Where("agent_id", agentID).
			WhereIn("status", []string{"PENDING", "SENT", "ACKNOWLEDGED"}).
			Where("(kind <> ? OR status <> 'ACKNOWLEDGED')", p.TaskAssign).
			Where("sent_at <= ?", now.Add(-5*time.Second).Unix()).Order("rowid").Limit(32).All()
		if err != nil {
			return
		}
		if g.isUpdating(agentID) {
			continue
		}
		for _, row := range rows {
			kind, commandID := row["kind"].String(), row["id"].String()
			payload := row["payload"].Bytes()
			var download *p.Transfer
			switch kind {
			case p.TaskAssign:
				var spec p.TaskSpec
				if err := json.Unmarshal(payload, &spec); err != nil {
					return
				}
				download = spec.Workspace.Bundle
			case p.ToolInstall, p.ToolUpdate:
				var spec p.ToolSpec
				if err := json.Unmarshal(payload, &spec); err != nil {
					return
				}
				download = spec.Package
			}
			if download != nil && !g.uploadAgentFile(ctx, session, agentID, commandID, row["task_id"].String(), *download, kind != p.TaskAssign) {
				continue
			}
			status := "SENT"
			if row["status"].String() == "ACKNOWLEDGED" {
				status = "ACKNOWLEDGED"
			}
			res, err := g.studio.db.Model("agent_command").Where("id", row["id"].String()).
				Where("status", row["status"].String()).Update(gdb.Map{"status": status, "sent_at": now.Unix()})
			if err != nil {
				return
			}
			n, err := res.RowsAffected()
			if err != nil {
				return
			}
			if n == 0 {
				continue
			}
			if download != nil {
				if err := agentwire.Send(ctx, session.conn, p.TransferPrepare, commandID, download); err != nil {
					return
				}
			}
			if err := agentwire.Send(ctx, session.conn, kind, commandID, json.RawMessage(payload)); err != nil {
				return
			}
		}
	}
}

func (g *agentConnections) handle(ctx context.Context, agentID string, session *agentSession, msg p.Envelope) error {
	g.mu.Lock()
	current := g.sessions[agentID] == session
	g.mu.Unlock()
	if !current {
		return fmt.Errorf("Agent 会话已替换")
	}
	switch msg.Type {
	case p.DatabaseReply, p.DatabaseProgress, p.DatabaseExpired:
		return g.databaseEvent(session, msg)
	case p.TerminalReply, p.TerminalOutput, p.TerminalExit:
		return g.nativeEvent(session, msg)
	case p.ShellUpdate:
		return g.shellUpdate(session, msg)
	case p.Resume:
		request, err := p.Decode[p.ResumeRequest](msg)
		if err != nil {
			return err
		}
		result := p.ResumeResponse{LastEventSequences: make(map[string]uint64)}
		for _, task := range request.ActiveTasks {
			if !task.TaskRef.Valid() {
				return fmt.Errorf("invalid resume task")
			}
			row, err := g.studio.db.Model("agent_remote_task").Where("task_id", task.TaskID).
				Where("agent_id", agentID).Where("attempt", task.Attempt).One()
			if err != nil {
				return err
			}
			if len(row) > 0 {
				result.LastEventSequences[task.Key()] = row["event_seq"].Uint64()
			}
		}
		if err := g.reconcileAgent(ctx, agentID, result.LastEventSequences); err != nil {
			return err
		}
		if err := agentwire.Send(ctx, session.conn, p.ResumeResult, msg.CorrelationID, result); err != nil {
			return err
		}
		g.mu.Lock()
		session.ready = true
		g.mu.Unlock()
		g.studio.changed()
	case p.Heartbeat, p.CapabilitiesReport, p.ToolReport:
		session.last.Store(time.Now().Unix())
		var policy *p.ShellPolicy
		var database *p.DatabasePolicy
		var health p.Health
		err := g.studio.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
			node, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", agentID), "record")
			if err != nil || node.Management != agentEnabled {
				return fmt.Errorf("Agent 节点未启用")
			}
			node.LastSeen = stamp()
			if msg.Type == p.Heartbeat {
				node.Health, err = p.Decode[p.Health](msg)
				health = node.Health
			} else {
				node.Capabilities, err = p.Decode[p.Capabilities](msg)
				policy = node.Capabilities.Shell
				database = node.Capabilities.Database
				if msg.Type == p.CapabilitiesReport {
					node.Health.Host = nil
				}
				node.Health.Resources = node.Capabilities.Resources
			}
			if err != nil {
				return err
			}
			return writeAgentNode(tx, node)
		})
		if err != nil {
			return err
		}
		g.mu.Lock()
		if msg.Type == p.Heartbeat {
			session.recordSample(health, time.Now())
		} else {
			session.setShellPolicy(policy)
			session.dbPolicy = database
		}
		g.mu.Unlock()
		g.studio.changed()
	case p.Pong:
		g.mu.Lock()
		if ch := session.probes[msg.CorrelationID]; ch != nil {
			close(ch)
			delete(session.probes, msg.CorrelationID)
		}
		g.mu.Unlock()
	case p.CommandAck, p.CommandResult, p.TaskQueryResult, p.ToolResult:
		return g.commandResponse(ctx, agentID, msg)
	case p.ToolProgress:
		progress, err := p.Decode[p.ToolInstallProgress](msg)
		if err != nil || !p.ValidID(msg.CorrelationID) || progress.Bytes < 0 || progress.Total < 0 {
			return fmt.Errorf("invalid toolchain progress")
		}
		switch progress.Stage {
		case p.ToolDownloading, p.ToolInstalling, p.ToolVerifying:
			return g.studio.updateToolProgress(ctx, agentID, msg.CorrelationID, progress, "SENT", "ACKNOWLEDGED")
		default:
			return fmt.Errorf("invalid toolchain stage")
		}
	case p.TaskResult:
		event, err := p.Decode[p.Event](msg)
		if err != nil {
			return err
		}
		key := event.Key()
		session.workMu.Lock()
		pending := session.results[key]
		if !pending {
			session.results[key] = true
		}
		session.workMu.Unlock()
		if pending {
			return nil
		}
		// Keep reading control frames and logs from other tasks during HTTP transfers.
		session.jobs.Go(func() {
			defer func() {
				session.workMu.Lock()
				delete(session.results, key)
				session.workMu.Unlock()
			}()
			err := g.fetchAgentArtifacts(ctx, session.client, agentID, event)
			if err == nil {
				var cursor p.Cursor
				cursor, err = g.persistEvents(ctx, agentID, msg.Type, []p.Event{event})
				if err == nil {
					err = agentwire.Send(ctx, session.conn, p.EventAck, msg.CorrelationID, cursor)
				}
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("Agent %s 保存执行结果: %v", agentID, err)
				session.cancel()
			}
		})
	case p.TaskState, p.TaskProgress, p.TaskLogBatch, p.TransferProgress, p.TransferComplete, p.TransferFailed:
		var events []p.Event
		if msg.Type == p.TaskLogBatch {
			batch, err := p.Decode[p.LogBatch](msg)
			if err != nil || len(batch.Records) == 0 {
				return fmt.Errorf("invalid log batch")
			}
			for i := range batch.Records {
				batch.Records[i].TaskRef = batch.TaskRef
			}
			events = batch.Records
		} else {
			event, err := p.Decode[p.Event](msg)
			if err != nil {
				return err
			}
			events = []p.Event{event}
		}
		cursor, err := g.persistEvents(ctx, agentID, msg.Type, events)
		if err != nil {
			return err
		}
		return agentwire.Send(ctx, session.conn, p.EventAck, msg.CorrelationID, cursor)
	case p.AgentError:
		return nil
	default:
		return fmt.Errorf("不支持的 Agent 消息 %q", msg.Type)
	}
	return nil
}

func (g *agentConnections) reconcileAgent(ctx context.Context, agentID string, reported map[string]uint64) error {
	g.events.Lock()
	defer g.events.Unlock()
	return g.studio.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		rows, err := tx.GetAll(`SELECT t.task_id, t.attempt, e.record FROM agent_remote_task t
			JOIN execution e ON e.id=t.task_id JOIN agent_command c ON c.task_id=t.task_id AND c.kind=?
			WHERE t.agent_id=? AND c.status='ACKNOWLEDGED' AND e.status IN ('QUEUED','PREPARING','RUNNING','CANCELLING')`, p.TaskAssign, agentID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			ref := p.TaskRef{TaskID: row["task_id"].String(), Attempt: row["attempt"].Int()}
			if _, ok := reported[ref.Key()]; ok {
				continue
			}
			var run Execution
			if err := json.Unmarshal(row["record"].Bytes(), &run); err != nil {
				return err
			}
			run.Status, run.FinishedAt, run.Error = Interrupted, stamp(), "Agent 未找到已确认任务的 Journal"
			for i := range run.Steps {
				switch run.Steps[i].Status {
				case Queued:
					run.Steps[i].Status = Skipped
				case Running:
					run.Steps[i].Status, run.Steps[i].FinishedAt = Interrupted, run.FinishedAt
				}
			}
			if err := writeExecutionRecord(tx, run); err != nil {
				return err
			}
			if _, err := tx.Model("agent_command").Where("task_id", run.ID).Where("kind", p.TaskAssign).
				Update(gdb.Map{"status": Interrupted}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (g *agentConnections) commandResponse(ctx context.Context, agentID string, msg p.Envelope) error {
	ack, err := p.Decode[p.Ack](msg)
	if err != nil {
		return err
	}
	if ack.CommandID == "" && msg.Type == p.TaskQueryResult {
		ack.CommandID = msg.CorrelationID
	}
	if !p.ValidID(ack.CommandID) || ack.CommandID != msg.CorrelationID {
		return fmt.Errorf("invalid command acknowledgement")
	}
	err = g.studio.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		query := tx.Model("agent_command").Where("id", ack.CommandID).Where("agent_id", agentID)
		row, err := query.One()
		if err != nil || len(row) == 0 {
			return err
		}
		if p.Terminal(row["status"].String()) {
			return nil
		}
		if msg.Type == p.CommandAck && ack.Status == "busy" && row["kind"].String() == p.TaskAssign {
			if row["status"].String() != "SENT" {
				return nil
			}
			run, err := readJSON[Execution](tx.Model("execution").Where("id", row["task_id"].String()), "record")
			if err != nil || !Active(run.Status) {
				return err
			}
			state := "PENDING"
			if run.Status == Cancelling {
				state = Cancelled
				run.Status, run.FinishedAt = Cancelled, stamp()
				for i := range run.Steps {
					if run.Steps[i].Status == Queued {
						run.Steps[i].Status = Skipped
					}
				}
				if err := writeExecutionRecord(tx, run); err != nil {
					return err
				}
			}
			_, err = query.Update(gdb.Map{"status": state, "result": string(msg.Payload)})
			return err
		}
		state := "SUCCEEDED"
		if ack.Status == "rejected" || ack.Status == Failed {
			state = "FAILED"
		} else if msg.Type == p.CommandAck {
			if ack.Status != "accepted" && ack.Status != "duplicate" {
				return fmt.Errorf("invalid acknowledgement status")
			}
			state = "ACKNOWLEDGED"
		}
		if _, err := query.Update(gdb.Map{"status": state, "result": string(msg.Payload)}); err != nil {
			return err
		}
		if state != "FAILED" || row["kind"].String() != p.TaskAssign {
			return nil
		}
		run, err := readJSON[Execution](tx.Model("execution").Where("id", row["task_id"].String()), "record")
		if err != nil || !Active(run.Status) {
			return err
		}
		run.Status, run.Error, run.FinishedAt = Failed, ack.Message, stamp()
		for i := range run.Steps {
			if run.Steps[i].Status == Queued {
				run.Steps[i].Status = Skipped
			}
		}
		return writeExecutionRecord(tx, run)
	})
	if err == nil {
		g.studio.changed()
	}
	return err
}

func (g *agentConnections) persistEvents(ctx context.Context, agentID, kind string, events []p.Event) (p.Cursor, error) {
	cursor := p.Cursor{TaskRef: events[0].TaskRef}
	if !cursor.TaskRef.Valid() {
		return cursor, fmt.Errorf("invalid event task")
	}
	s := g.studio
	g.events.Lock()
	defer g.events.Unlock()
	if kind == p.TaskResult {
		s.artifactMu.Lock()
		defer s.artifactMu.Unlock()
	}
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		query := tx.Model("agent_remote_task").Where("agent_id", agentID).Where("task_id", cursor.TaskID).Where("attempt", cursor.Attempt)
		row, err := query.One()
		if err != nil {
			return err
		}
		if len(row) == 0 {
			return fmt.Errorf("event does not belong to Agent")
		}
		cursor.ThroughSequence = row["event_seq"].Uint64()
		if events[len(events)-1].EventSeq <= cursor.ThroughSequence {
			return nil
		}
		run, err := readJSON[Execution](tx.Model("execution").Where("id", cursor.TaskID), "record")
		if err != nil {
			return err
		}
		logBytes := row["log_bytes"].Int64()
		var logs strings.Builder
		for _, event := range events {
			if event.EventSeq <= cursor.ThroughSequence {
				continue
			}
			if event.EventSeq != cursor.ThroughSequence+1 {
				return fmt.Errorf("Agent event sequence gap for task %s", cursor.TaskID)
			}
			cursor.ThroughSequence = event.EventSeq
			when := event.Timestamp.UTC().Format("2006-01-02T15:04:05.000000000Z")
			switch kind {
			case p.TaskLogBatch:
				logs.WriteString(event.Data)
			case p.TransferProgress:
				if Active(run.Status) && run.SourceTotal > 0 {
					run.Phase = "extracting"
				}
			case p.TaskState, p.TaskProgress:
				applyAgentState(&run, event, when)
			case p.TaskResult:
				if err := g.applyAgentResult(ctx, tx, &run, event, when); err != nil {
					return err
				}
			}
		}
		if logs.Len() > 0 {
			if err := s.appendAgentLog(run.ID, logBytes, logs.String()); err != nil {
				return err
			}
			logBytes += int64(logs.Len())
		}
		if err := writeExecutionRecord(tx, run); err != nil {
			return err
		}
		_, err = query.Update(gdb.Map{"event_seq": cursor.ThroughSequence, "log_bytes": logBytes})
		return err
	})
	if err == nil {
		s.changed()
	}
	return cursor, err
}

func applyAgentState(run *Execution, event p.Event, when string) {
	if !Active(run.Status) {
		return
	}
	if event.StepID == "" {
		switch event.State {
		case Preparing, Running, Cancelling:
			if event.State == Running {
				run.Phase = "building"
			}
			if run.Phase == "checkout" && gitObjectID.MatchString(event.Data) {
				run.SourceCommit = event.Data
			}
			if run.StartedAt == "" {
				run.StartedAt = when
			}
			if run.Status != Cancelling {
				run.Status = event.State
			}
		}
		return
	}
	i, err := strconv.Atoi(event.StepID)
	if err != nil || i < 1 || i > len(run.Steps) {
		return
	}
	step := &run.Steps[i-1]
	if step.Local {
		return
	}
	if event.State == Running {
		step.Status, step.StartedAt = Running, when
	} else if p.Terminal(event.State) || event.State == Skipped {
		step.Status, step.FinishedAt, step.ExitCode = event.State, when, event.ExitCode
	}
}

func (g *agentConnections) applyAgentResult(ctx context.Context, tx gdb.TX, run *Execution, event p.Event, when string) error {
	if !p.Terminal(event.State) {
		return fmt.Errorf("invalid Agent terminal state")
	}
	if !Active(run.Status) {
		return nil
	}
	run.Status, run.Error, run.FinishedAt = event.State, event.Error, when
	if run.StartedAt == "" {
		run.StartedAt = when
	}
	plan, err := readJSON[Plan](tx.Model("execution").Where("id", run.ID), "snapshot")
	if err != nil {
		return err
	}
	if err := g.publishAgentArtifacts(ctx, tx, *run, plan, event.Artifacts); err != nil {
		return err
	}
	if run.Status == Succeeded {
		for i, step := range plan.Steps {
			if step.PostFor > 0 && run.Steps[step.PostFor-1].StartedAt == "" {
				continue
			}
			if run.Steps[i].Status != Succeeded {
				run.Status, run.Error = Failed, "Agent 未确认必需步骤完成"
				break
			}
			if !step.Local && step.Component == archiveComponent {
				found := false
				for _, item := range event.Artifacts {
					found = found || item.StepID == strconv.Itoa(i+1)
				}
				if !found {
					run.Status, run.Error = Failed, "Agent 未回传必需制品"
					break
				}
			}
		}
	}
	for i := range run.Steps {
		switch run.Steps[i].Status {
		case Queued:
			run.Steps[i].Status = Skipped
		case Running:
			run.Steps[i].Status, run.Steps[i].FinishedAt = run.Status, when
		}
	}
	_, err = tx.Model("agent_command").Where("task_id", run.ID).Where("kind", p.TaskAssign).Update(gdb.Map{"status": run.Status})
	return err
}

func (g *agentConnections) publishAgentArtifacts(ctx context.Context, tx gdb.TX, run Execution, plan Plan, manifest []p.Artifact) error {
	base := g.studio.artifactDir(run.ProjectID, run.ID)
	byStep := make(map[int][]transferRecord)
	seen := make(map[string]bool)
	for _, item := range manifest {
		var record transferRecord
		if item.Token != "" {
			record = transferRecord{Transfer: p.Transfer{ID: item.TransferID, Direction: "upload", FileName: item.Name,
				Size: item.Size, SHA256: item.SHA256, ChunkSize: agentwire.ChunkSize, Token: item.Token,
				ExpiresAt: time.Now().UTC().Add(transferLifetime)}, agentID: run.AgentID, taskID: run.ID,
				stepID: item.StepID, relative: item.Path, status: "COMPLETE", direct: true}
			if err := insertTransfer(tx, record); err != nil {
				return err
			}
		} else {
			row, err := tx.Model("agent_transfer").Where("id", item.TransferID).Where("agent_id", run.AgentID).
				Where("task_id", run.ID).Where("direction", "upload").Where("status", "COMPLETE").One()
			if err != nil {
				return err
			}
			record = scanAgentTransfer(row)
		}
		index, err := strconv.Atoi(item.StepID)
		_, safe := agentwire.LocalPath(record.relative)
		if err != nil || index < 1 || index > len(plan.Steps) || plan.Steps[index-1].Local || plan.Steps[index-1].Component != archiveComponent ||
			!safe || record.ID == "" || seen[record.ID] || record.stepID != item.StepID || record.relative != item.Path ||
			record.FileName != item.Name || record.SHA256 != item.SHA256 || record.Size != item.Size {
			return fmt.Errorf("invalid or incomplete Agent artifact")
		}
		seen[record.ID] = true
		byStep[index] = append(byStep[index], record)
	}
	for i, items := range byStep {
		target := filepath.Join(base, fmt.Sprintf("%03d", i))
		if err := os.MkdirAll(base, 0700); err != nil {
			return err
		}
		if err := g.publishAgentStep(ctx, tx, run, plan, target, items); err != nil {
			return err
		}
	}
	return nil
}

func (g *agentConnections) publishAgentStep(ctx context.Context, tx gdb.TX, run Execution, plan Plan, target string, records []transferRecord) error {
	tmp, err := os.MkdirTemp(filepath.Dir(target), ".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	items := make([]Artifact, 0, len(records))
	for _, record := range records {
		relative, _ := agentwire.LocalPath(record.relative)
		dir := g.transferDir(record.ID)
		if record.direct {
			dir = g.artifactTransferDir(run.ID, record.ID)
		}
		f, err := os.Open(filepath.Join(dir, "content"))
		if err != nil {
			return err
		}
		size, hash, err := copyArtifact(ctx, f, filepath.Join(tmp, "files", relative), 0600)
		f.Close()
		if err != nil || size != record.Size || hash != record.SHA256 {
			return fmt.Errorf("制品完整性校验失败: %s", path.Base(record.relative))
		}
		item := Artifact{ID: record.ID, ExecutionID: run.ID, ProjectName: run.ProjectName, Tag: run.Tag,
			Name: record.FileName, Path: filepath.Join(target, "files", relative), Commit: plan.Project.Commit,
			Size: size, SHA256: hash, CreatedAt: stamp()}
		data, err := json.Marshal(item)
		if err != nil {
			return err
		}
		if _, err := tx.Model("artifact").Insert(gdb.Map{"id": item.ID, "execution_id": item.ExecutionID,
			"size": item.Size, "created_at": item.CreatedAt, "record": string(data)}); err != nil {
			return err
		}
		items = append(items, item)
	}
	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "manifest.json"), data, 0600); err != nil {
		return err
	}
	// A prior attempt can leave this directory after a crash before the SQLite commit.
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

func (s *Studio) appendAgentLog(id string, committed int64, data string) error {
	filename := s.logPath(id)
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(filename, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() < committed {
		return io.ErrUnexpectedEOF
	}
	if info.Size() > committed {
		if err := f.Truncate(committed); err != nil {
			return err
		}
	}
	if _, err := f.WriteAt([]byte(data), committed); err != nil {
		return err
	}
	return f.Sync()
}

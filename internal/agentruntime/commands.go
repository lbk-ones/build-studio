package agentruntime

import (
	"context"
	"fmt"
	"log"
	"os"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

func (r *Runtime) assign(parent, ctx context.Context, owner *controller, ws *websocket.Conn, msg p.Envelope, capacity int, retryWhenBusy bool) error {
	spec, err := p.Decode[p.TaskSpec](msg)
	if err != nil || spec.CommandID != msg.CorrelationID || !p.ValidID(spec.CommandID) {
		return fmt.Errorf("invalid task.assign command")
	}
	ack := p.Ack{CommandID: spec.CommandID, Status: "accepted"}
	if err := spec.Validate(); err != nil {
		ack.Status, ack.Message = "rejected", err.Error()
		return agentwire.Send(ctx, ws, p.CommandAck, msg.CorrelationID, ack)
	}
	r.mu.Lock()
	if previous := owner.tasks[spec.Key()]; previous != nil {
		ack.Status, ack.Message = "duplicate", previous.state
		if previous.SpecHash != spec.SpecHash {
			ack.Status, ack.Message = "rejected", "task attempt already has a different specification"
		}
		r.mu.Unlock()
		return agentwire.Send(ctx, ws, p.CommandAck, msg.CorrelationID, ack)
	}
	if len(owner.running) >= capacity || r.running >= r.config.MaxConcurrency {
		r.mu.Unlock()
		ack.Status, ack.Message = "rejected", "Agent 已达到并发上限"
		if retryWhenBusy {
			ack.Status = "busy"
		}
		return agentwire.Send(ctx, ws, p.CommandAck, msg.CorrelationID, ack)
	}
	task, err := createTaskJournal(owner.taskDir(), storedTask{
		TaskRef: spec.TaskRef, CommandID: spec.CommandID, SpecHash: spec.SpecHash,
	})
	if err != nil {
		r.mu.Unlock()
		return err
	}
	taskCtx, cancel := context.WithCancel(parent)
	owner.tasks[spec.Key()], owner.running[spec.Key()] = task, cancel
	r.running++
	for _, tool := range spec.Toolchains {
		r.inUse[tool]++
	}
	r.mu.Unlock()
	err = agentwire.Send(ctx, ws, p.CommandAck, msg.CorrelationID, ack)
	r.wg.Go(func() {
		defer cancel()
		defer func() {
			r.mu.Lock()
			delete(owner.running, spec.Key())
			r.running--
			for _, tool := range spec.Toolchains {
				r.inUse[tool]--
				if r.inUse[tool] == 0 {
					delete(r.inUse, tool)
				}
			}
			r.mu.Unlock()
		}()
		r.execute(taskCtx, owner, task, spec)
	})
	return err
}

func replyKind(kind string) string {
	switch kind {
	case p.ToolInstall, p.ToolUpdate, p.ToolRemove:
		return p.ToolResult
	case p.TaskQuery:
		return p.TaskQueryResult
	default:
		return p.CommandResult
	}
}

func (r *Runtime) command(parent, ctx context.Context, owner *controller, ws *websocket.Conn, msg p.Envelope, reportProgress bool) error {
	input, err := p.Decode[p.TaskCommand](msg)
	if err != nil || !p.ValidID(input.CommandID) || input.CommandID != msg.CorrelationID {
		return fmt.Errorf("invalid Agent command")
	}
	if (msg.Type == p.TaskCancel || msg.Type == p.TaskQuery) && !input.TaskRef.Valid() {
		return fmt.Errorf("invalid Agent task reference")
	}
	ack := p.Ack{CommandID: input.CommandID, Status: "accepted"}
	commandPath := owner.commandPath(input.CommandID)
	r.mu.Lock()
	var stored persistedCommand
	err = agentwire.ReadJSON(commandPath, &stored)
	if err == nil {
		if stored.Kind != msg.Type {
			r.mu.Unlock()
			return fmt.Errorf("command identifier already used")
		}
		progress, active := owner.operations[input.CommandID]
		r.mu.Unlock()
		ack.Status = "duplicate"
		if err := agentwire.Send(ctx, ws, p.CommandAck, msg.CorrelationID, ack); err != nil {
			return err
		}
		if len(stored.Reply) != 0 {
			if msg.Type == p.ToolInspect || replyKind(msg.Type) == p.ToolResult {
				if err := agentwire.Send(ctx, ws, p.ToolReport, msg.CorrelationID, r.capabilities()); err != nil {
					return err
				}
			}
			return agentwire.Send(ctx, ws, replyKind(msg.Type), msg.CorrelationID, stored.Reply)
		}
		if active {
			if reportProgress && progress.Stage != "" {
				return agentwire.Send(ctx, ws, p.ToolProgress, msg.CorrelationID, progress)
			}
			return nil
		}
		// Cancellation and inspection are safe to repeat. An install can have completed before a crash.
		if msg.Type == p.ToolInstall || msg.Type == p.ToolUpdate {
			interrupted := p.ToolOutcome{Ack: p.Ack{CommandID: input.CommandID, Status: p.Failed, Message: "安装结果未确认，请检测 Agent 工具链"}}
			if err := owner.commandResponse(input.CommandID, interrupted); err != nil {
				return err
			}
			return agentwire.Send(ctx, ws, p.ToolResult, msg.CorrelationID, interrupted)
		}
	} else {
		if os.IsNotExist(err) {
			err = agentwire.WriteJSON(commandPath, persistedCommand{Kind: msg.Type})
		}
		r.mu.Unlock()
		if err != nil {
			return err
		}
		if err := agentwire.Send(ctx, ws, p.CommandAck, msg.CorrelationID, ack); err != nil {
			return err
		}
	}
	result := p.Ack{CommandID: input.CommandID, Status: p.Succeeded}
	var reply any = result
	switch msg.Type {
	case p.TaskCancel:
		r.mu.Lock()
		task, cancel := owner.tasks[input.Key()], owner.running[input.Key()]
		if cancel != nil && !p.Terminal(task.state) {
			if err := task.append(p.TaskState, p.Event{State: p.Cancelling}); err != nil {
				r.mu.Unlock()
				return err
			}
			cancel()
		} else if task == nil {
			result.Status, result.Message = p.Failed, "Agent has no record of the task attempt"
		}
		r.mu.Unlock()
		reply = result
	case p.TaskQuery:
		r.mu.Lock()
		status := p.Status{TaskRef: input.TaskRef}
		if task := owner.tasks[input.Key()]; task != nil {
			status.State, status.LastEventSeq = task.state, task.seq
		}
		r.mu.Unlock()
		reply = struct {
			p.Ack
			p.Status
		}{result, status}
	case p.ToolInspect:
		if err := agentwire.Send(ctx, ws, p.ToolReport, msg.CorrelationID, r.capabilities()); err != nil {
			return err
		}
	case p.ToolRemove:
		spec, err := p.Decode[p.ToolRemoval](msg)
		if err != nil {
			return err
		}
		outcome := p.ToolOutcome{Ack: result, ID: spec.Name + "-" + spec.Version, Version: spec.Version}
		if err := r.removeTool(spec.ToolRef); err != nil {
			outcome.Status, outcome.Message = p.Failed, r.redact(err.Error())
		}
		reply = outcome
		if err := agentwire.Send(ctx, ws, p.ToolReport, msg.CorrelationID, r.capabilities()); err != nil {
			return err
		}
	case p.ToolInstall, p.ToolUpdate:
		spec, err := p.Decode[p.ToolSpec](msg)
		if err != nil {
			return err
		}
		r.mu.Lock()
		owner.operations[input.CommandID] = p.ToolInstallProgress{}
		r.mu.Unlock()
		r.wg.Go(func() {
			defer func() {
				r.mu.Lock()
				delete(owner.operations, input.CommandID)
				r.mu.Unlock()
			}()
			outcome := p.ToolOutcome{Ack: result, ID: spec.ID, Version: spec.Version}
			var report agentwire.ToolProgress
			if reportProgress {
				report = agentwire.ThrottleToolProgress(func(progress p.ToolInstallProgress) {
					r.mu.Lock()
					owner.operations[input.CommandID] = progress
					r.mu.Unlock()
					if ctx.Err() == nil {
						_ = agentwire.Send(ctx, ws, p.ToolProgress, msg.CorrelationID, progress)
					}
				})
			}
			path, installErr := r.installTool(parent, owner, spec, report)
			outcome.InstalledPath = path
			if installErr != nil {
				outcome.Status, outcome.Message = p.Failed, r.redact(installErr.Error())
			}
			if err := owner.commandResponse(input.CommandID, outcome); err != nil {
				log.Printf("Agent tool journal: %v", err)
				return
			}
			_ = agentwire.Send(ctx, ws, p.ToolReport, msg.CorrelationID, r.capabilities())
			_ = agentwire.Send(ctx, ws, p.ToolResult, msg.CorrelationID, outcome)
		})
		return nil
	}
	if err := owner.commandResponse(input.CommandID, reply); err != nil {
		return err
	}
	return agentwire.Send(ctx, ws, replyKind(msg.Type), msg.CorrelationID, reply)
}

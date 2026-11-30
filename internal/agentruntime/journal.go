package agentruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

type storedTask struct {
	p.TaskRef
	CommandID string `json:"commandId"`
	SpecHash  string `json:"specHash"`
}

type taskEvent struct {
	Kind  string  `json:"kind"`
	Event p.Event `json:"event"`
}

type taskJournal struct {
	storedTask
	dir   string
	state string
	seq   uint64
	acked uint64
}

type taskCheckpoint struct {
	Seq   uint64 `json:"seq"`
	State string `json:"state"`
}

func restoreTask(dir string) (*taskJournal, error) {
	t := &taskJournal{dir: dir, state: p.Queued}
	if err := agentwire.ReadJSON(filepath.Join(dir, "task.json"), &t.storedTask); err != nil {
		return nil, err
	}
	if !t.TaskRef.Valid() || filepath.Base(dir) != t.Key() {
		return nil, fmt.Errorf("invalid task journal")
	}
	var checkpoint taskCheckpoint
	err := agentwire.ReadJSON(filepath.Join(dir, "ack.json"), &checkpoint)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if checkpoint.Seq > 0 {
		t.acked, t.seq, t.state = checkpoint.Seq, checkpoint.Seq, checkpoint.State
		if p.Terminal(t.state) {
			_ = os.RemoveAll(filepath.Join(t.dir, "artifacts"))
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		seq, err := strconv.ParseUint(strings.TrimSuffix(entry.Name(), ".event"), 10, 64)
		if err != nil || !strings.HasSuffix(entry.Name(), ".event") {
			continue
		}
		if seq <= t.acked {
			_ = os.Remove(t.eventPath(seq))
			continue
		}
		if seq != t.seq+1 {
			return nil, fmt.Errorf("gap in task journal %s", t.Key())
		}
		event, err := t.read(seq)
		if err != nil {
			return nil, err
		}
		t.seq = seq
		t.apply(event)
	}
	return t, nil
}

func (t *taskJournal) eventPath(seq uint64) string {
	return filepath.Join(t.dir, fmt.Sprintf("%020d.event", seq))
}

func (t *taskJournal) read(seq uint64) (taskEvent, error) {
	var event taskEvent
	err := agentwire.ReadJSON(t.eventPath(seq), &event)
	return event, err
}

func (t *taskJournal) apply(entry taskEvent) {
	if (entry.Kind == p.TaskState || entry.Kind == p.TaskResult) && entry.Event.StepID == "" && entry.Event.State != "" {
		t.state = entry.Event.State
	}
}

func (t *taskJournal) append(kind string, event p.Event) error {
	event.TaskRef, event.EventSeq, event.Timestamp = t.TaskRef, t.seq+1, time.Now().UTC()
	record := taskEvent{Kind: kind, Event: event}
	if err := agentwire.WriteJSON(t.eventPath(event.EventSeq), record); err != nil {
		return err
	}
	t.seq = event.EventSeq
	t.apply(record)
	return nil
}

func (t *taskJournal) acknowledge(seq uint64) error {
	if seq <= t.acked {
		return nil
	}
	if seq > t.seq {
		return fmt.Errorf("invalid event acknowledgement for task %s", t.Key())
	}
	state := p.Queued
	var checkpoint taskCheckpoint
	if t.acked > 0 {
		if err := agentwire.ReadJSON(filepath.Join(t.dir, "ack.json"), &checkpoint); err != nil {
			return err
		}
		state = checkpoint.State
	}
	for current := t.acked + 1; current <= seq; current++ {
		event, err := t.read(current)
		if err != nil {
			return err
		}
		if (event.Kind == p.TaskState || event.Kind == p.TaskResult) && event.Event.StepID == "" && event.Event.State != "" {
			state = event.Event.State
		}
	}
	if err := agentwire.WriteJSON(filepath.Join(t.dir, "ack.json"), taskCheckpoint{Seq: seq, State: state}); err != nil {
		return err
	}
	for current := t.acked + 1; current <= seq; current++ {
		_ = os.Remove(t.eventPath(current))
	}
	t.acked = seq
	return nil
}

func (r *Runtime) recoverTasks() error {
	entries, err := os.ReadDir(filepath.Join(r.root, "journal", "tasks"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dir := filepath.Join(r.root, "journal", "tasks", entry.Name())
		task, err := restoreTask(dir)
		if err != nil {
			return err
		}
		if !p.Terminal(task.state) {
			if err := task.append(p.TaskResult, p.Event{State: p.Interrupted, Error: "Agent 重启，任务已中断"}); err != nil {
				return err
			}
		}
		r.tasks[task.Key()] = task
	}
	return nil
}

func (r *Runtime) taskStatuses(pendingOnly bool) []p.Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := []p.Status{}
	for _, task := range r.tasks {
		if pendingOnly && p.Terminal(task.state) && task.acked == task.seq {
			continue
		}
		result = append(result, p.Status{TaskRef: task.TaskRef, State: task.state, LastEventSeq: task.seq})
	}
	return result
}

type persistedCommand struct {
	Kind  string          `json:"kind"`
	Reply json.RawMessage `json:"reply,omitempty"`
}

func (r *Runtime) commandPath(commandID string) string {
	return filepath.Join(r.root, "journal", "commands", commandID+".json")
}

func (r *Runtime) commandResponse(commandID string, response any) error {
	path := r.commandPath(commandID)
	var record persistedCommand
	if err := agentwire.ReadJSON(path, &record); err != nil {
		return err
	}
	data, err := json.Marshal(response)
	if err != nil {
		return err
	}
	record.Reply = data
	return agentwire.WriteJSON(path, record)
}

func createTaskJournal(parent string, data storedTask) (*taskJournal, error) {
	dir, err := os.MkdirTemp(parent, ".task-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := agentwire.WriteJSON(filepath.Join(dir, "task.json"), data); err != nil {
		return nil, err
	}
	target := filepath.Join(parent, data.Key())
	if err := os.Rename(dir, target); err != nil {
		return nil, err
	}
	return &taskJournal{storedTask: data, dir: target, state: p.Queued}, nil
}

func (r *Runtime) record(task *taskJournal, kind string, event p.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if task.state == p.Cancelling && kind == p.TaskState && event.StepID == "" {
		return nil
	}
	return task.append(kind, event)
}

func (r *Runtime) pending(sent map[string]uint64) (string, any, string, uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, key := range slices.Sorted(maps.Keys(r.tasks)) {
		task := r.tasks[key]
		seq := max(sent[key], task.acked) + 1
		if seq > task.seq || seq > task.acked+128 {
			continue
		}
		item, err := task.read(seq)
		if err != nil {
			return "", nil, "", 0, err
		}
		if item.Kind != p.TaskLogBatch {
			return item.Kind, item.Event, key, seq, nil
		}
		batch := p.LogBatch{TaskRef: task.TaskRef, Records: []p.Event{item.Event}}
		size := len(item.Event.Data)
		for seq < task.seq && seq < task.acked+128 && size < 64<<10 {
			next, err := task.read(seq + 1)
			if err != nil {
				return "", nil, "", 0, err
			}
			if next.Kind != p.TaskLogBatch || size+len(next.Event.Data) > 64<<10 {
				break
			}
			seq++
			batch.Records = append(batch.Records, next.Event)
			size += len(next.Event.Data)
		}
		return item.Kind, batch, key, seq, nil
	}
	return "", nil, "", 0, nil
}

func (r *Runtime) acknowledge(cursor p.Cursor) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	task := r.tasks[cursor.Key()]
	if task == nil {
		return errors.New("unknown task event acknowledgement")
	}
	if err := task.acknowledge(cursor.ThroughSequence); err != nil {
		return err
	}
	if p.Terminal(task.state) && task.acked == task.seq {
		_ = os.RemoveAll(filepath.Join(task.dir, "artifacts"))
	}
	return nil
}

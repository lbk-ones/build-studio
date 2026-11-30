package agentruntime

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

type Config struct {
	SuperviseProcesses bool              `json:"-"`
	Listen             string            `json:"listen"`
	AgentID            string            `json:"agentId"`
	Password           string            `json:"password"`
	WorkDir            string            `json:"workDir"`
	MaxConcurrency     int               `json:"maxConcurrency"`
	Directories        map[string]string `json:"authorizedDirectories"`
	RedactEnv          []string          `json:"redactEnv"`
	SystemTools        []string          `json:"systemTools"`
}

type Runtime struct {
	config     Config
	root       string
	work       string
	version    string
	transferMu sync.Mutex
	secrets    []string
	mu         sync.Mutex
	wg         sync.WaitGroup
	tasks      map[string]*taskJournal
	running    map[string]context.CancelFunc
	operations map[string]bool
	inUse      map[p.ToolRef]int
	release    func()
	cpuTotal   uint64
	cpuIdle    uint64
	cpuUsage   float64
}

func Open(root, version string, config Config) (*Runtime, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if _, _, err := net.SplitHostPort(config.Listen); err != nil {
		return nil, fmt.Errorf("listen must be a host:port address")
	}
	if !p.ValidID(config.AgentID) || !agentwire.ValidPassword(config.Password) {
		return nil, fmt.Errorf("a valid agentId and connection password are required")
	}
	work := config.WorkDir
	if work == "" {
		work = filepath.Join(root, "workspaces")
	}
	if !filepath.IsAbs(work) {
		return nil, fmt.Errorf("workDir must be absolute")
	}
	if config.MaxConcurrency == 0 {
		config.MaxConcurrency = 1
	}
	if config.MaxConcurrency < 1 || config.MaxConcurrency > 64 {
		return nil, fmt.Errorf("maxConcurrency must be between 1 and 64")
	}
	for name, dir := range config.Directories {
		if !p.ValidLabel(name) || !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("invalid authorized directory %q", name)
		}
		for _, private := range []string{root, work} {
			relative, err := filepath.Rel(dir, private)
			reverse, reverseErr := filepath.Rel(private, dir)
			if err == nil && filepath.IsLocal(relative) || reverseErr == nil && filepath.IsLocal(reverse) {
				return nil, fmt.Errorf("authorized directory %q overlaps Agent data or workspaces", name)
			}
		}
	}
	for _, dir := range []string{root, work, filepath.Join(root, "journal", "tasks"),
		filepath.Join(root, "journal", "commands"), filepath.Join(root, "toolchains"), filepath.Join(root, "transfers", "incoming")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	locked, err := lockRoot(filepath.Join(root, "agent.lock"))
	if err != nil {
		return nil, err
	}
	r := &Runtime{
		config: config, root: root, work: work, version: version, secrets: []string{config.Password},
		tasks: make(map[string]*taskJournal), running: make(map[string]context.CancelFunc),
		operations: make(map[string]bool), inUse: make(map[p.ToolRef]int), release: locked,
	}
	for _, key := range config.RedactEnv {
		if value := os.Getenv(key); value != "" {
			r.secrets = append(r.secrets, value)
		}
	}
	slices.SortFunc(r.secrets, func(a, b string) int { return len(b) - len(a) })
	if err := r.recoverTasks(); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

func (r *Runtime) Close() {
	r.wg.Wait()
	r.release()
}

func (r *Runtime) platform() p.Platform {
	host, _ := os.Hostname()
	return p.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH, Hostname: host}
}

func (r *Runtime) session(parent context.Context, ws *websocket.Conn) error {
	connect, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	hello := p.Handshake{AgentID: r.config.AgentID, AgentVersion: r.version, Platform: r.platform(),
		ProtocolVersions: []int{p.Version}, ActiveTasks: r.taskStatuses(true), LastEventSequences: map[string]uint64{}}
	if err := agentwire.Send(connect, ws, p.Hello, "", hello); err != nil {
		return err
	}
	response, err := agentwire.Read(connect, ws)
	if err != nil {
		return err
	}
	welcome, err := p.Decode[p.SessionInfo](response)
	if err != nil || response.Type != p.Welcome || welcome.ProtocolVersion != p.Version ||
		welcome.HeartbeatInterval < 1 || welcome.HeartbeatInterval > 30 || welcome.MaxConcurrency < 1 {
		return serverError(response)
	}
	capacity := min(welcome.MaxConcurrency, r.config.MaxConcurrency)
	if err := agentwire.Send(connect, ws, p.CapabilitiesReport, "", r.capabilities()); err != nil {
		return err
	}
	if err := agentwire.Send(connect, ws, p.Resume, "", p.ResumeRequest{ActiveTasks: r.taskStatuses(true)}); err != nil {
		return err
	}
	response, err = agentwire.Read(connect, ws)
	if err != nil {
		return err
	}
	resume, err := p.Decode[p.ResumeResponse](response)
	if err != nil || response.Type != p.ResumeResult {
		return serverError(response)
	}
	for _, status := range r.taskStatuses(true) {
		if seq := resume.LastEventSequences[status.Key()]; seq > 0 {
			if err := r.acknowledge(p.Cursor{TaskRef: status.TaskRef, ThroughSequence: seq}); err != nil {
				return err
			}
		}
	}
	ctx, stop := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer stop()
		r.report(ctx, ws, time.Duration(welcome.HeartbeatInterval)*time.Second, capacity)
	}()
	defer func() { stop(); <-done }()
	var prepared struct {
		command string
		file    p.Transfer
	}
	for {
		msg, err := agentwire.Read(ctx, ws)
		if err != nil {
			return err
		}
		switch msg.Type {
		case p.Ping:
			err = agentwire.Send(ctx, ws, p.Pong, msg.CorrelationID, struct{}{})
		case p.EventAck:
			cursor, decodeErr := p.Decode[p.Cursor](msg)
			if decodeErr != nil {
				return decodeErr
			}
			err = r.acknowledge(cursor)
		case p.TransferPrepare:
			transfer, decodeErr := p.Decode[p.Transfer](msg)
			if decodeErr != nil || !agentwire.ValidTransfer(transfer, "download") || !p.ValidID(msg.CorrelationID) {
				return fmt.Errorf("invalid download preparation")
			}
			prepared.command, prepared.file = msg.CorrelationID, transfer
		case p.TaskAssign:
			spec, decodeErr := p.Decode[p.TaskSpec](msg)
			if decodeErr != nil || spec.Workspace.Bundle != nil &&
				(prepared.command != msg.CorrelationID || *spec.Workspace.Bundle != prepared.file) {
				return fmt.Errorf("missing or mismatched source transfer preparation")
			}
			prepared.command = ""
			err = r.assign(parent, ctx, ws, msg, capacity)
		case p.ToolInstall, p.ToolUpdate:
			spec, decodeErr := p.Decode[p.ToolSpec](msg)
			if decodeErr != nil || spec.Package != nil && (prepared.command != msg.CorrelationID || *spec.Package != prepared.file) {
				return fmt.Errorf("missing or mismatched tool transfer preparation")
			}
			prepared.command = ""
			err = r.command(parent, ctx, ws, msg)
		case p.TaskCancel, p.TaskQuery, p.ToolInspect, p.ToolRemove:
			err = r.command(parent, ctx, ws, msg)
		case p.AgentError:
			return serverError(msg)
		default:
			err = agentwire.Send(ctx, ws, p.AgentError, msg.CorrelationID, map[string]string{"message": "unsupported message"})
		}
		if err != nil {
			return err
		}
	}
}

func serverError(msg p.Envelope) error {
	value, _ := p.Decode[map[string]string](msg)
	if msg.Type == p.AgentError && value["message"] != "" {
		return fmt.Errorf("desktop: %s", value["message"])
	}
	return fmt.Errorf("unexpected desktop message %q", msg.Type)
}

func (r *Runtime) report(ctx context.Context, ws *websocket.Conn, interval time.Duration, capacity int) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	flush := time.NewTicker(100 * time.Millisecond)
	defer flush.Stop()
	nativePing := time.NewTicker(20 * time.Second)
	defer nativePing.Stop()
	sent := make(map[string]uint64)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			r.mu.Lock()
			running := len(r.running)
			r.mu.Unlock()
			if err := agentwire.Send(ctx, ws, p.Heartbeat, "", p.Health{
				Resources: r.resources(), RunningTasks: running, MaxConcurrency: capacity,
			}); err != nil {
				return
			}
		case <-nativePing.C:
			ping, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := ws.Ping(ping)
			cancel()
			if err != nil {
				return
			}
		case <-flush.C:
			for range 32 {
				kind, payload, key, seq, err := r.pending(sent)
				if err != nil {
					log.Printf("Agent journal: %v", err)
					return
				}
				if kind == "" {
					break
				}
				if err := agentwire.Send(ctx, ws, kind, "", payload); err != nil {
					return
				}
				sent[key] = seq
			}
		}
	}
}

func (r *Runtime) redact(value string) string {
	for _, secret := range r.secrets {
		value = strings.ReplaceAll(value, secret, "***")
	}
	return value
}

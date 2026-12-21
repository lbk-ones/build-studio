package agentruntime

import (
	"context"
	"crypto/tls"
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
	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

type Config struct {
	ConfigPath             string            `json:"-"`
	SuperviseProcesses     bool              `json:"-"`
	Listen                 string            `json:"listen"`
	TLSCertFile            string            `json:"tlsCertFile"`
	TLSKeyFile             string            `json:"tlsKeyFile"`
	Shell                  ShellConfig       `json:"shell"`
	Database               DatabaseConfig    `json:"database"`
	AgentID                string            `json:"agentId"`
	Password               string            `json:"password"`
	Controllers            map[string]string `json:"controllers"`
	ControllerCertificates map[string]string `json:"controllerCertificates"`
	PendingControllerIDs   []string          `json:"pendingControllerIds,omitempty"`
	WorkDir                string            `json:"workDir"`
	MaxConcurrency         int               `json:"maxConcurrency"`
	Directories            map[string]string `json:"authorizedDirectories"`
	RedactEnv              []string          `json:"redactEnv"`
	SystemTools            []string          `json:"systemTools"`
}

type Runtime struct {
	tlsConfig   *tls.Config
	config      Config
	root        string
	work        string
	version     string
	secrets     []string
	mu          sync.Mutex
	wg          sync.WaitGroup
	controllers map[string]*controller
	running     int
	inUse       map[p.ToolRef]int
	release     func()
	cpuUsage    float64
	monitor     hostMonitor
	drivers     *dbdrivers.Manager
	dbSlots     chan struct{}
	dbDownloads chan struct{}
}

func Open(root, version string, config Config) (*Runtime, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if _, _, err := net.SplitHostPort(config.Listen); err != nil {
		return nil, fmt.Errorf("listen must be a host:port address")
	}
	if err := config.validateShell(); err != nil {
		return nil, err
	}
	if err := config.ValidateDatabase(); err != nil {
		return nil, err
	}
	passwords, err := controllerPasswords(config)
	if err != nil {
		return nil, err
	}
	tlsConfig, err := config.serverTLS()
	if err != nil {
		return nil, err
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
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	locked, err := lockRoot(filepath.Join(root, "agent.lock"))
	if err != nil {
		return nil, err
	}
	r := &Runtime{
		config: config, tlsConfig: tlsConfig, root: root, work: work, version: version, controllers: make(map[string]*controller),
		inUse: make(map[p.ToolRef]int), release: locked,
	}
	if config.Database.Enabled {
		r.drivers, err = dbdrivers.New(root)
		if err != nil {
			r.Close()
			return nil, err
		}
		r.dbSlots = make(chan struct{}, config.Database.MaxSessions)
		r.dbDownloads = make(chan struct{}, 2)
	}
	if err := r.openControllers(passwords); err != nil {
		r.Close()
		return nil, err
	}
	for _, key := range config.RedactEnv {
		if value := os.Getenv(key); value != "" {
			r.secrets = append(r.secrets, value)
		}
	}
	slices.SortFunc(r.secrets, func(a, b string) int { return len(b) - len(a) })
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

// 任务检查和工具检测只读取最近一次心跳的 CPU 使用率，不重置采样周期。
func (r *Runtime) resources() p.Resources {
	r.mu.Lock()
	usage := r.cpuUsage
	r.mu.Unlock()
	return r.resourcesWithCPU(usage)
}

// 每个控制连接独立维护计数基准，避免同时上报心跳时相互缩短采样窗口。
type cpuSample struct{ total, idle uint64 }

func (s *cpuSample) update(total, idle uint64) (float64, bool) {
	if total == 0 || idle > total {
		return 0, false
	}
	old := *s
	*s = cpuSample{total, idle}
	if old.total == 0 || total <= old.total || idle < old.idle || idle-old.idle > total-old.total {
		return 0, false
	}
	elapsed := total - old.total
	return 100 * float64(elapsed-(idle-old.idle)) / float64(elapsed), true
}

func (r *Runtime) session(parent context.Context, owner *controller, ws *websocket.Conn, secure bool) error {
	connect, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	hello := p.Handshake{AgentID: owner.id, AgentVersion: r.version, Platform: r.platform(),
		ProtocolVersions: []int{p.Version}, ActiveTasks: r.taskStatuses(owner), LastEventSequences: map[string]uint64{}}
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
	if err := agentwire.Send(connect, ws, p.Resume, "", p.ResumeRequest{ActiveTasks: r.taskStatuses(owner)}); err != nil {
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
	for _, status := range r.taskStatuses(owner) {
		if seq := resume.LastEventSequences[status.Key()]; seq > 0 {
			if err := r.acknowledge(owner, p.Cursor{TaskRef: status.TaskRef, ThroughSequence: seq}); err != nil {
				return err
			}
		}
	}
	ctx, stop := context.WithCancel(parent)
	// 慢速系统性能计数器不应阻塞任务日志回传。
	var reporters sync.WaitGroup
	reporters.Go(func() {
		defer stop()
		r.heartbeat(ctx, owner, ws, time.Duration(welcome.HeartbeatInterval)*time.Second, capacity)
	})
	reporters.Go(func() {
		defer stop()
		r.report(ctx, owner, ws)
	})
	hub := newNativeHub(ctx, owner, ws, r.config.Shell, secure)
	db := r.newDatabaseHub(ctx, owner.id, ws, secure)
	defer func() {
		stop()
		db.jobs.Wait()
		hub.jobs.Wait()
		reporters.Wait()
	}()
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
		case p.DatabaseCall, p.DatabaseCancel:
			err = db.dispatch(msg)
		case p.TerminalCall:
			err = hub.dispatch(msg)
		case p.ShellRun, p.ShellCancel:
			err = r.shellCommand(ctx, owner, ws, msg, secure, capacity)
		case p.Ping:
			err = agentwire.Send(ctx, ws, p.Pong, msg.CorrelationID, struct{}{})
		case p.EventAck:
			cursor, decodeErr := p.Decode[p.Cursor](msg)
			if decodeErr != nil {
				return decodeErr
			}
			err = r.acknowledge(owner, cursor)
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
			err = r.assign(parent, ctx, owner, ws, msg, capacity, welcome.RetryWhenBusy)
		case p.ToolInstall, p.ToolUpdate:
			spec, decodeErr := p.Decode[p.ToolSpec](msg)
			if decodeErr != nil || spec.Package != nil && (prepared.command != msg.CorrelationID || *spec.Package != prepared.file) {
				return fmt.Errorf("missing or mismatched tool transfer preparation")
			}
			prepared.command = ""
			err = r.command(parent, ctx, owner, ws, msg, welcome.ToolProgress)
		case p.TaskCancel, p.TaskQuery, p.ToolInspect, p.ToolRemove:
			err = r.command(parent, ctx, owner, ws, msg, false)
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

func (r *Runtime) heartbeat(ctx context.Context, owner *controller, ws *websocket.Conn, interval time.Duration, capacity int) {
	previous := r.monitor.start()
	var cpu cpuSample
	cpu.update(cpuCounters())
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			current := r.monitor.start()
			usage, valid := cpu.update(cpuCounters())
			r.mu.Lock()
			running := len(owner.running)
			if valid {
				r.cpuUsage = usage
			} else {
				usage = r.cpuUsage
			}
			r.mu.Unlock()
			resources := r.resourcesWithCPU(usage)
			host := current.metrics(ctx, previous)
			previous = current
			if err := agentwire.Send(ctx, ws, p.Heartbeat, "", p.Health{
				Resources: resources, Host: host, RunningTasks: running, MaxConcurrency: capacity,
			}); err != nil {
				return
			}
		}
	}
}

func (r *Runtime) report(ctx context.Context, owner *controller, ws *websocket.Conn) {
	flush := time.NewTicker(100 * time.Millisecond)
	defer flush.Stop()
	nativePing := time.NewTicker(20 * time.Second)
	defer nativePing.Stop()
	sent := make(map[string]uint64)
	for {
		select {
		case <-ctx.Done():
			return
		case <-nativePing.C:
			ping, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := ws.Ping(ping)
			cancel()
			if err != nil {
				return
			}
		case <-flush.C:
			for range 32 {
				kind, payload, key, seq, err := r.pending(owner, sent)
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

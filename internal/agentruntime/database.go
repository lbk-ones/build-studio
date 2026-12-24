package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	"build-studio/internal/dbnative"
	"build-studio/internal/dbworker"
	"build-studio/internal/queryclock"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

// Only the remote transport depends on an authenticated Agent connection.
type databaseHub struct {
	*DatabaseExecutor
	ws      *websocket.Conn
	secure  bool
	pending map[string]context.CancelFunc
}

// DatabaseExecutor runs JDBC workers and built-in clients. A desktop
// executor needs neither an Agent runtime nor a network listener.
type DatabaseExecutor struct {
	ctx                  context.Context
	owner, root          string
	drivers              *dbdrivers.Manager
	dbSlots, dbDownloads chan struct{}
	java                 func() (string, func(), error)
	target               func(agentwire.DatabaseEndpoint) (string, error)
	policy               DatabaseConfig
	expired              func(string)
	jobs                 sync.WaitGroup
	mu                   sync.Mutex
	sessions             map[string]*databaseSession
}

func (r *Runtime) newDatabaseHub(ctx context.Context, owner string, ws *websocket.Conn, secure bool) *databaseHub {
	exec := &DatabaseExecutor{ctx: ctx, owner: owner, root: r.root, drivers: r.drivers, dbSlots: r.dbSlots, dbDownloads: r.dbDownloads,
		java: r.databaseJava, policy: r.config.Database, sessions: make(map[string]*databaseSession),
		target:  func(e agentwire.DatabaseEndpoint) (string, error) { return r.databaseTarget(owner, e) },
		expired: func(id string) { _ = agentwire.Send(ctx, ws, p.DatabaseExpired, id, struct{}{}) },
	}
	return &databaseHub{DatabaseExecutor: exec, ws: ws, secure: secure, pending: make(map[string]context.CancelFunc)}
}

func (h *DatabaseExecutor) Wait() { h.jobs.Wait() }

func (h *databaseHub) dispatch(msg p.Envelope) error {
	id := msg.CorrelationID
	if !p.ValidID(id) {
		return errors.New("invalid database correlation ID")
	}
	if msg.Type == p.DatabaseCancel {
		h.mu.Lock()
		cancel := h.pending[id]
		h.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil
	}
	if !h.secure || h.drivers == nil {
		return h.reply(id, agentwire.DatabaseResult{}, errors.New("数据库中转未启用或连接未使用 TLS"))
	}
	if len(msg.Payload) > p.DatabasePayloadLimit {
		return h.reply(id, agentwire.DatabaseResult{}, errors.New("数据库请求过大，请减少单批数据"))
	}
	req, err := p.Decode[agentwire.DatabaseRequest](msg)
	if err != nil {
		return h.reply(id, agentwire.DatabaseResult{}, errors.New("数据库请求无效"))
	}
	ctx, cancel := context.WithCancel(h.ctx)
	h.mu.Lock()
	if h.pending[id] != nil || len(h.pending) >= 2*cap(h.dbSlots)+6 {
		h.mu.Unlock()
		cancel()
		return h.reply(id, agentwire.DatabaseResult{}, errors.New("数据库操作过多，请稍后重试"))
	}
	h.pending[id] = cancel
	h.mu.Unlock()
	h.jobs.Go(func() {
		defer func() {
			cancel()
			h.mu.Lock()
			delete(h.pending, id)
			h.mu.Unlock()
		}()
		result, err := h.Execute(ctx, req, func(progress agentwire.DatabaseDownload) {
			if agentwire.Send(h.ctx, h.ws, p.DatabaseProgress, id, progress) != nil {
				cancel()
			}
		})
		// A cancelled request must not cancel a write on the shared socket.
		_ = h.reply(id, result, err)
	})
	return nil
}

func (h *databaseHub) reply(id string, result agentwire.DatabaseResult, err error) error {
	if err != nil {
		result.Response.Error = err.Error()
	}
	msg, err := p.Message(p.DatabaseReply, id, result)
	if err != nil {
		return err
	}
	if len(msg.Payload) > p.FrameLimit-1024 {
		result = agentwire.DatabaseResult{Response: p.DBResponse{Error: "结果超过单帧上限，请缩小分页或减少返回列", Truncated: true,
			SessionID: result.Response.SessionID, InTransaction: result.Response.InTransaction}}
		return agentwire.Send(h.ctx, h.ws, p.DatabaseReply, id, result)
	}
	return agentwire.Write(h.ctx, h.ws, msg)
}

func (h *DatabaseExecutor) Execute(ctx context.Context, req agentwire.DatabaseRequest, progress func(agentwire.DatabaseDownload)) (agentwire.DatabaseResult, error) {
	var result agentwire.DatabaseResult
	var err error
	switch req.Operation {
	case "drivers":
		result.Drivers = h.drivers.List()
		// Report the same runtime that would be reserved by open. Keep the
		// catalog available for installation even before Java is installed.
		if java, release, err := h.java(); err == nil {
			major := databaseJavaMajor(java, "")
			release()
			for i := range result.Drivers {
				result.Drivers[i].AgentJava = major
			}
		}
	case "install":
		err = h.install(ctx, req.DriverID, progress)
	case "open", "test":
		if !p.ValidID(req.SessionID) || req.Endpoint == nil {
			return result, errors.New("无效的连接参数")
		}
		result.Response, err = h.open(ctx, req.SessionID, *req.Endpoint, req.Operation == "test")
	case "run", "close":
		h.mu.Lock()
		s := h.sessions[req.SessionID]
		if s != nil {
			if req.Operation == "close" {
				delete(h.sessions, req.SessionID)
				s.stop()
			} else {
				s.jobs.Add(1)
			}
		}
		h.mu.Unlock()
		if req.Operation == "close" {
			if s != nil {
				<-s.released
			}
			return result, nil
		}
		if s == nil {
			return result, errors.New("数据库会话已结束，请重新连接")
		}
		defer s.jobs.Done()
		if req.Request == nil {
			return result, errors.New("缺少数据库请求")
		}
		start := queryclock.Now()
		result.Response, err = s.run(ctx, *req.Request)
		if result.Response.Timing == nil {
			result.Response.Timing = &p.DBTiming{}
		}
		result.Response.Timing.ExecutorUS = queryclock.Since(start).Microseconds()
		result.Response.ReadOnly = s.readOnly
		result.Response.SessionID = req.SessionID
		result.Response.Pooled = true
		if err != nil {
			result.Response.Error = err.Error()
		}
	default:
		err = errors.New("不支持的数据库请求")
	}
	return result, err
}

func (h *DatabaseExecutor) install(ctx context.Context, driverID string, progress func(agentwire.DatabaseDownload)) error {
	select {
	case h.dbDownloads <- struct{}{}:
		defer func() { <-h.dbDownloads }()
	default:
		return errors.New("有其他驱动正在下载，请稍后重试")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	var mu sync.Mutex
	var previous time.Time
	_, err := h.drivers.Install(ctx, driverID, func(done, total int64) {
		mu.Lock()
		defer mu.Unlock()
		if done != total && time.Since(previous) < 250*time.Millisecond {
			return
		}
		previous = time.Now()
		if progress != nil {
			progress(agentwire.DatabaseDownload{AgentID: h.owner, DriverID: driverID, Done: done, Total: total})
		}
	})
	return err
}

var errSlots = errors.New("数据库物理连接已达上限")

// All dials, including reactivation and pinned sessions, share the same
// physical budget. A competing request may claim a released slot first.
func (h *DatabaseExecutor) reserveSlot(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case h.dbSlots <- struct{}{}:
			return nil
		default:
		}
		if !h.reclaimSpare() && len(h.dbSlots) == cap(h.dbSlots) {
			return fmt.Errorf("%w（%d 个），暂无可回收的空闲连接，请关闭不用的结果页、独立连接或工作区", errSlots, cap(h.dbSlots))
		}
	}
}

// dial revalidates the endpoint, JARs, and local file policy on every new
// physical connection, including replacements after a worker exits.
func (h *DatabaseExecutor) dial(ctx context.Context, e agentwire.DatabaseEndpoint) (*physicalConnection, p.DBResponse, error) {
	var empty p.DBResponse
	if len(e.User) > 512 || len(e.Password) > 8192 || strings.ContainsRune(e.User, 0) || len(e.Database) > 1024 {
		return nil, empty, errors.New("数据库、账号或密码格式无效")
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	cert, err := agentwire.DatabaseCertificate(e.TrustedCertificate, e.SSL, e.Host)
	if err != nil {
		return nil, empty, err
	}
	// Apply the same Agent target policy before either client can dial.
	database, err := h.target(e)
	if err != nil {
		return nil, empty, err
	}
	// Reject denied targets before eviction. Take a slot before hashing
	// driver JARs so queued requests never repeat that work on every poll.
	if err := h.reserveSlot(ctx); err != nil {
		return nil, empty, err
	}
	retained := false
	defer func() {
		if !retained {
			<-h.dbSlots
		}
	}()
	driver, err := h.drivers.Resolve(ctx, e.DriverID)
	if err != nil {
		return nil, empty, err
	}
	if driver.Engine != e.Engine {
		return nil, empty, errors.New("驱动与数据库类型不匹配")
	}
	readOnly := h.policy.ReadOnly || e.ReadOnly
	if driver.Kind == "builtin" && dbdrivers.NativeEngine(e.Engine) {
		e.Database, e.ReadOnly, e.TrustedCertificate = database, readOnly, cert
		client, res, err := dbnative.Open(ctx, e, func(host string, port int) error {
			target := e
			target.Host, target.Port = host, port
			_, err := h.target(target)
			return err
		})
		if err != nil {
			return nil, empty, err
		}
		retained = true
		return newPhysical(client, res, func() { <-h.dbSlots }), res, nil
	}
	url, properties, err := dbdrivers.JDBCConnection(driver.Driver, e.Host, e.Port, database, e.SSL, e.Options)
	if err != nil {
		return nil, empty, err
	}
	java, releaseJava, err := h.java()
	if err != nil {
		return nil, empty, err
	}
	defer func() {
		if !retained {
			releaseJava()
		}
	}()
	fileOptions := databaseFileOptions(e.Engine, database, readOnly)
	if properties == nil {
		properties = fileOptions
	} else {
		maps.Copy(properties, fileOptions)
	}
	worker, res, err := dbworker.Open(ctx, dbworker.Config{
		Java: java, CacheDir: filepath.Join(h.root, "database", "worker"), Jars: driver.Jars,
		Engine: dbdrivers.WorkerEngine(e.Engine), URL: url, Database: e.Database, Class: driver.Class, User: e.User, Password: e.Password, ReadOnly: readOnly,
		TrustedCertificate: cert, Properties: properties, CancelGrace: time.Duration(e.Pool.CancelSeconds) * time.Second,
	})
	res.ReadOnly = readOnly
	if err != nil {
		if e.Engine == "mysql" && strings.Contains(err.Error(), "Public Key Retrieval is not allowed") {
			err = errors.New("MySQL 首次认证需要安全连接。请启用数据库 TLS，使用匹配的主机名并配置受信任的 CA 证书")
			res.Error = err.Error()
		}
		if e.Password != "" {
			res.Error = strings.ReplaceAll(res.Error, e.Password, "***")
			err = errors.New(strings.ReplaceAll(err.Error(), e.Password, "***"))
		}
		return nil, res, err
	}
	retained = true
	return newPhysical(worker, res, func() { releaseJava(); <-h.dbSlots }), res, nil
}

func newPhysical(worker databaseWorker, res p.DBResponse, release func()) *physicalConnection {
	now := time.Now()
	return &physicalConnection{worker: worker, id: p.ID(), serverID: res.ServerID, created: now, last: now, cursors: make(map[string]string),
		release: release}
}

func (h *DatabaseExecutor) open(ctx context.Context, id string, e agentwire.DatabaseEndpoint, test bool) (p.DBResponse, error) {
	if err := e.Pool.Validate(); err != nil {
		return p.DBResponse{}, err
	}
	e.Pool = e.Pool.Effective()
	e.Pool.MaxConnections = min(e.Pool.MaxConnections, cap(h.dbSlots))
	if dbdrivers.FileEngine(e.Engine) || dbdrivers.NativeEngine(e.Engine) {
		e.Pool.MaxConnections = 1
	}
	if !test {
		h.mu.Lock()
		full := len(h.sessions) >= maxDatabaseWorkspaces
		h.mu.Unlock()
		if full {
			return p.DBResponse{}, fmt.Errorf("已打开 %d 个数据库工作区，请先关闭不用的工作区", maxDatabaseWorkspaces)
		}
	}
	w, res, err := h.dial(ctx, e)
	if err != nil {
		return res, err
	}
	if test || ctx.Err() != nil {
		w.close()
		return res, ctx.Err()
	}
	res.Pooled = true
	res.MaxConnections = e.Pool.MaxConnections
	s := newDatabaseSession(h, e, w, res.ReadOnly)
	h.mu.Lock()
	if h.sessions[id] != nil || len(h.sessions) >= maxDatabaseWorkspaces || h.ctx.Err() != nil || ctx.Err() != nil {
		h.mu.Unlock()
		s.stop()
		w.close()
		return p.DBResponse{}, fmt.Errorf("数据库会话已关闭、重复或已达 %d 个工作区上限", maxDatabaseWorkspaces)
	}
	h.sessions[id] = s
	h.mu.Unlock()
	res.SessionID = id
	h.jobs.Go(func() { h.watch(id, s) })
	return res, nil
}

func (h *DatabaseExecutor) watch(id string, s *databaseSession) {
	defer close(s.released)
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
		case <-tick.C:
			if !s.sweep(time.Duration(h.policy.IdleMinutes) * time.Minute) {
				continue
			}
		}
		h.mu.Lock()
		notify := h.sessions[id] == s
		if notify {
			delete(h.sessions, id)
		}
		s.stop()
		h.mu.Unlock()
		s.shutdown()
		if notify && h.ctx.Err() == nil && h.expired != nil {
			h.expired(id)
		}
		return
	}
}

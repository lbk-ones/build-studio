package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	"build-studio/internal/dbworker"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

// A hub belongs to a single authenticated WebSocket. Its SQL requests, results,
// passwords and transaction handles have no durable representation.
type databaseHub struct {
	runtime  *Runtime
	ctx      context.Context
	owner    string
	ws       *websocket.Conn
	secure   bool
	jobs     sync.WaitGroup
	mu       sync.Mutex
	pending  map[string]context.CancelFunc
	sessions map[string]*databaseSession
}

type databaseSession struct {
	worker      *dbworker.Session
	released    chan struct{}
	readOnly    bool
	transaction bool
	busy        bool
	last        time.Time
}

func (r *Runtime) newDatabaseHub(ctx context.Context, owner string, ws *websocket.Conn, secure bool) *databaseHub {
	return &databaseHub{runtime: r, ctx: ctx, owner: owner, ws: ws, secure: secure,
		pending: make(map[string]context.CancelFunc), sessions: make(map[string]*databaseSession)}
}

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
	if !h.secure || h.runtime.drivers == nil {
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
	if h.pending[id] != nil || len(h.pending) >= 2*cap(h.runtime.dbSlots)+6 {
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
		result, err := h.execute(ctx, id, req)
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

func (h *databaseHub) execute(ctx context.Context, id string, req agentwire.DatabaseRequest) (agentwire.DatabaseResult, error) {
	var result agentwire.DatabaseResult
	var err error
	switch req.Operation {
	case "drivers":
		result.Drivers = h.runtime.drivers.List()
		// Report the same runtime that would be reserved by open. Keep the
		// catalog available for installation even before Java is installed.
		if java, release, err := h.runtime.databaseJava(); err == nil {
			major := databaseJavaMajor(java, "")
			release()
			for i := range result.Drivers {
				result.Drivers[i].AgentJava = major
			}
		}
	case "install":
		err = h.install(ctx, id, req.DriverID)
	case "open", "test":
		if !p.ValidID(req.SessionID) || req.Endpoint == nil {
			return result, errors.New("无效的连接参数")
		}
		result.Response, err = h.open(ctx, req.SessionID, *req.Endpoint, req.Operation == "test")
	case "run", "close":
		h.mu.Lock()
		s := h.sessions[req.SessionID]
		if s != nil {
			result.Response.InTransaction = s.transaction
			result.Response.ReadOnly = s.readOnly
			result.Response.SessionID = req.SessionID
		}
		switch {
		case s == nil:
			if req.Operation != "close" {
				err = errors.New("数据库会话已结束，请重新连接")
			}
		case req.Operation == "close":
			delete(h.sessions, req.SessionID)
		case req.Request == nil:
			err = errors.New("缺少数据库请求")
		case s.busy:
			err = errors.New("此连接正在执行其他操作")
		default:
			s.busy = true
		}
		h.mu.Unlock()
		if err != nil || s == nil {
			return result, err
		}
		if req.Operation == "close" {
			s.worker.Close()
			<-s.released
			return result, nil
		}
		result.Response, err = s.worker.Call(ctx, *req.Request)
		result.Response.ReadOnly = s.readOnly
		result.Response.SessionID = req.SessionID
		h.mu.Lock()
		if err != nil && result.Response.Error == "" {
			// Local validation and pipe failures have no JDBC transaction flag.
			// Preserve the last confirmed state until the session expires.
			result.Response.InTransaction = s.transaction
		} else {
			s.transaction = result.Response.InTransaction
		}
		s.last = time.Now()
		s.busy = false
		h.mu.Unlock()
	default:
		err = errors.New("不支持的数据库请求")
	}
	return result, err
}

func (h *databaseHub) install(ctx context.Context, id, driverID string) error {
	select {
	case h.runtime.dbDownloads <- struct{}{}:
		defer func() { <-h.runtime.dbDownloads }()
	default:
		return errors.New("Agent 有其他驱动正在下载，请稍后重试")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	var mu sync.Mutex
	var previous time.Time
	_, err := h.runtime.drivers.Install(ctx, driverID, func(done, total int64) {
		mu.Lock()
		defer mu.Unlock()
		if done != total && time.Since(previous) < 250*time.Millisecond {
			return
		}
		previous = time.Now()
		if agentwire.Send(h.ctx, h.ws, p.DatabaseProgress, id, agentwire.DatabaseDownload{
			AgentID: h.owner, DriverID: driverID, Done: done, Total: total,
		}) != nil {
			cancel()
		}
	})
	return err
}

func (h *databaseHub) open(ctx context.Context, id string, e agentwire.DatabaseEndpoint, test bool) (p.DBResponse, error) {
	var empty p.DBResponse
	r := h.runtime
	if len(e.User) > 512 || len(e.Password) > 8192 || strings.ContainsRune(e.User, 0) || len(e.Database) > 1024 {
		return empty, errors.New("数据库、账号或密码格式无效")
	}
	select {
	case r.dbSlots <- struct{}{}:
	default:
		return empty, fmt.Errorf("Agent 数据库连接达到 %d 个上限，请关闭空闲会话", cap(r.dbSlots))
	}
	retained := false
	defer func() {
		if !retained {
			<-r.dbSlots
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	driver, err := r.drivers.Resolve(ctx, e.DriverID)
	if err != nil {
		return empty, err
	}
	if driver.Engine != e.Engine {
		return empty, errors.New("驱动与数据库类型不匹配")
	}
	cert, err := agentwire.DatabaseCertificate(e.TrustedCertificate, e.SSL, e.Host)
	if err != nil {
		return empty, err
	}
	database, err := r.databaseTarget(h.owner, e)
	if err != nil {
		return empty, err
	}
	url, err := dbdrivers.JDBCURL(driver.Driver, e.Host, e.Port, database, e.SSL)
	if err != nil {
		return empty, err
	}
	java, releaseJava, err := r.databaseJava()
	if err != nil {
		return empty, err
	}
	defer func() {
		if !retained {
			releaseJava()
		}
	}()
	readOnly := r.config.Database.ReadOnly || e.ReadOnly
	worker, res, err := dbworker.Open(ctx, dbworker.Config{
		Java: java, CacheDir: filepath.Join(r.root, "database", "worker"), Jars: driver.Jars,
		Engine: e.Engine, URL: url, Database: e.Database, Class: driver.Class, User: e.User, Password: e.Password, ReadOnly: readOnly,
		TrustedCertificate: cert, Properties: databaseFileOptions(e.Engine, database, readOnly),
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
		return res, err
	}
	if test || ctx.Err() != nil {
		worker.Close()
		return res, ctx.Err()
	}
	s := &databaseSession{worker: worker, released: make(chan struct{}), last: time.Now(), readOnly: readOnly}
	h.mu.Lock()
	if err := ctx.Err(); err != nil {
		h.mu.Unlock()
		worker.Close()
		return empty, err
	}
	if h.sessions[id] != nil {
		h.mu.Unlock()
		worker.Close()
		return empty, errors.New("数据库会话已存在")
	}
	h.sessions[id] = s
	h.mu.Unlock()
	res.SessionID = id
	retained = true
	h.jobs.Go(func() {
		defer close(s.released)
		defer func() { <-r.dbSlots }()
		defer releaseJava()
		h.watch(id, s)
	})
	return res, nil
}

func (h *databaseHub) watch(id string, s *databaseSession) {
	idle := time.Duration(h.runtime.config.Database.IdleMinutes) * time.Minute
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		checkIdle := false
		select {
		case <-h.ctx.Done():
		case <-s.worker.Done():
		case <-tick.C:
			checkIdle = true
		}
		h.mu.Lock()
		if checkIdle && (s.busy || time.Since(s.last) < idle) {
			h.mu.Unlock()
			continue
		}
		notify := h.sessions[id] == s
		if notify {
			delete(h.sessions, id)
		}
		h.mu.Unlock()
		s.worker.Close()
		if notify && h.ctx.Err() == nil {
			_ = agentwire.Send(h.ctx, h.ws, p.DatabaseExpired, id, struct{}{})
		}
		return
	}
}

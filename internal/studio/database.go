package studio

import (
	"context"
	"errors"
	"fmt"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
)

// All fields are protected by agentConnections.mu. There is only one in-flight
// statement on each JDBC connection. Cancellation targets its correlation ID,
// never whichever operation happens to run next.
type databaseHandle struct {
	profileID string
	active    string
	engine    string
	transfer  *databaseTransfer
}

type databasePending struct {
	local    *agentruntime.DatabaseExecutor
	cancel   context.CancelFunc
	transfer *databaseTransfer
	response chan agentwire.DatabaseResult
	progress func(agentwire.DatabaseDownload)
}

func (s *Studio) SetDatabaseExpired(fn func(string)) {
	s.agents.mu.Lock()
	s.agents.onDatabaseExpired = fn
	s.agents.mu.Unlock()
}

func (link *agentSession) databaseBusy() bool {
	return len(link.databases) > 0 || len(link.dbPending) > 0
}

func (g *agentConnections) databaseBusy() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.localDB != nil && g.localDB.databaseBusy() {
		return true
	}
	for _, link := range g.sessions {
		if link.databaseBusy() {
			return true
		}
	}
	return false
}

func (g *agentConnections) databaseEvent(link *agentSession, msg p.Envelope) error {
	id := msg.CorrelationID
	if !p.ValidID(id) {
		return errors.New("invalid database event ID")
	}
	g.mu.Lock()
	work := link.dbPending[id]
	notify := g.onDatabaseExpired
	expired := msg.Type == p.DatabaseExpired && link.databases[id] != nil
	if expired {
		delete(link.databases, id)
	}
	g.mu.Unlock()
	if expired && notify != nil {
		notify(id)
	}
	if work == nil {
		return nil
	}
	switch msg.Type {
	case p.DatabaseProgress:
		value, err := p.Decode[agentwire.DatabaseDownload](msg)
		if err == nil && work.progress != nil && value.Done >= 0 && value.Total >= 0 {
			work.progress(value)
		}
	case p.DatabaseReply:
		value, err := p.Decode[agentwire.DatabaseResult](msg)
		if err != nil {
			return errors.New("invalid database response")
		}
		select {
		case work.response <- value:
		default:
		}
	}
	return nil
}

func (g *agentConnections) findDatabase(sessionID string) (string, *agentSession, *databaseHandle) {
	if g.localDB != nil {
		if session := g.localDB.databases[sessionID]; session != nil {
			return agentruntime.LocalDatabaseID, g.localDB, session
		}
	}
	for id, link := range g.sessions {
		if session := link.databases[sessionID]; session != nil {
			return id, link, session
		}
	}
	return "", nil, nil
}

func (s *Studio) localDatabaseJava() (string, error) {
	defaults, _, err := s.toolConfiguration()
	if err != nil {
		return "", err
	}
	path, err := resolveTool("java", "", nil, defaults)
	if err != nil {
		return "", errors.New("本机未找到 Java，请在工具链中配置 JDK 17 或更高版本")
	}
	return path, nil
}

func (g *agentConnections) localDatabaseExpired(id string) {
	g.mu.Lock()
	session := g.localDB.databases[id]
	delete(g.localDB.databases, id)
	notify := g.onDatabaseExpired
	g.mu.Unlock()
	if notify != nil && session != nil {
		notify(id)
	}
}

func (s *Studio) reserveDatabase(agentID, profileID, binding, id string, req agentwire.DatabaseRequest, work *databasePending) (*agentSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.restarting {
		return nil, errors.New("应用正在关闭或更新")
	}
	g := s.agents
	g.mu.Lock()
	defer g.mu.Unlock()
	link := g.sessions[agentID]
	var session *databaseHandle
	if req.Operation == "run" || req.Operation == "close" {
		agentID, link, session = g.findDatabase(req.SessionID)
		if session == nil {
			return nil, errDatabaseGone
		}
	}
	if agentID == agentruntime.LocalDatabaseID {
		if g.stopped {
			return nil, errDatabaseGone
		}
		if g.localDB == nil {
			executor, err := agentruntime.NewLocalDatabase(g.ctx, s.root, s.localDatabaseJava, g.localDatabaseExpired)
			if err != nil {
				return nil, err
			}
			g.localExecutor = executor
			g.localDB = &agentSession{ctx: g.ctx}
		}
		link = g.localDB
	} else {
		switch {
		case link == nil || !link.ready || link.ctx == nil || link.ctx.Err() != nil || time.Now().Unix()-link.last.Load() >= 45:
			return nil, errors.New("Agent 离线，请检查节点连接")
		case g.updating == agentID:
			return nil, errors.New("Agent 正在更新或重启")
		case link.client == nil || !link.client.Secure():
			return nil, errors.New("数据库中转要求 Agent 使用 HTTPS 和受信任的证书")
		case link.dbPolicy == nil:
			return nil, errors.New("此 Agent 版本不支持数据库中转，请先升级")
		case !link.dbPolicy.Enabled:
			return nil, errors.New("请在 Agent 配置中开启 database.enabled 并重启 Agent")
		case req.Endpoint != nil && len(req.Endpoint.Options) > 0 && !link.dbPolicy.JDBCOptions:
			return nil, errors.New("当前 Agent 不支持额外 JDBC 参数，请先升级 Agent 或移除这些参数")
		case binding != "" && link.dbBinding != binding:
			return nil, errors.New("Agent 连接已变更，请等待重连")
		}
	}
	switch {
	case session != nil && session.transfer != work.transfer:
		return nil, errors.New("数据库会话正在导入或导出，请先结束数据传输")
	case session != nil && session.active != "" && req.Operation != "close":
		return nil, errors.New("当前数据库连接正在执行其他操作")
	}
	if link.dbPending == nil {
		link.dbPending = make(map[string]*databasePending)
	}
	if link.databases == nil {
		link.databases = make(map[string]*databaseHandle)
	}
	if req.Operation == "open" {
		session = &databaseHandle{profileID: profileID, engine: req.Endpoint.Engine}
		link.databases[req.SessionID] = session
	}
	if session != nil {
		session.active = id
	}
	link.dbPending[id] = work
	if link == g.localDB {
		work.local = g.localExecutor
		g.wg.Add(1)
	}
	return link, nil
}

var errDatabaseGone = errors.New("数据库会话已失效，请重新连接")

func (s *Studio) databaseCall(ctx context.Context, agentID, profileID, binding string, req agentwire.DatabaseRequest, progress func(agentwire.DatabaseDownload)) (result agentwire.DatabaseResult, err error) {
	if err := ctx.Err(); err != nil {
		return result, err
	}
	id := p.ID()
	msg, err := p.Message(p.DatabaseCall, id, req)
	if err != nil {
		return result, err
	}
	if len(msg.Payload) > p.DatabasePayloadLimit {
		return result, errors.New("数据库请求过大，请缩短 SQL 或减少单批行数")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	work := &databasePending{response: make(chan agentwire.DatabaseResult, 1), progress: progress, cancel: cancel}
	work.transfer, _ = ctx.Value(databaseTransferKey{}).(*databaseTransfer)
	link, err := s.reserveDatabase(agentID, profileID, binding, id, req, work)
	if err != nil {
		return result, err
	}
	g := s.agents
	local := work.local != nil
	if local {
		defer g.wg.Done()
	}
	invalidate := false
	defer func() {
		g.mu.Lock()
		delete(link.dbPending, id)
		var expired func(string)
		if handle := link.databases[req.SessionID]; handle != nil && handle.active == id {
			handle.active = ""
			if invalidate || req.Operation == "close" || req.Operation == "open" && err != nil {
				delete(link.databases, req.SessionID)
				if invalidate {
					expired = g.onDatabaseExpired
				}
			}
		} else if req.Operation == "open" && err == nil {
			err = errDatabaseGone
		}
		g.mu.Unlock()
		if expired != nil {
			expired(req.SessionID)
		}
	}()
	if local {
		stop := context.AfterFunc(link.ctx, cancel)
		defer stop()
		return work.local.Execute(ctx, req, progress)
	}
	if err = agentwire.Write(link.ctx, link.conn, msg); err != nil {
		return result, err
	}
	timeout := 45 * time.Second
	switch req.Operation {
	case "open", "test":
		timeout = 90 * time.Second
	case "install":
		timeout = 16 * time.Minute
	case "run":
		seconds := req.Request.Timeout
		if seconds <= 0 {
			seconds = 30
		}
		timeout = time.Duration(min(seconds, 600)+15) * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	disconnected := errors.New("Agent 连接已断开，请在重连后核对操作结果")
	select {
	case result = <-work.response:
		if result.Response.Error != "" {
			return result, errors.New(result.Response.Error)
		}
		if req.Operation == "open" && result.Response.SessionID != req.SessionID {
			return result, errors.New("数据库会话标识不匹配")
		}
		return result, nil
	case <-link.ctx.Done():
		return result, disconnected
	case <-ctx.Done():
		err = ctx.Err()
	case <-timer.C:
		err = errors.New("等待 Agent 返回数据库结果超时，请核对实际执行状态")
	}
	_ = agentwire.Send(link.ctx, link.conn, p.DatabaseCancel, id, struct{}{})
	if req.Operation == "run" {
		// The JDBC worker may still be unwinding a cancelled statement. Keep
		// the session reserved until the acknowledgement so an immediate
		// ROLLBACK cannot race the previous statement. A successful reply can
		// win the cancellation race, including a completed BEGIN or COMMIT.
		timer.Reset(5 * time.Second)
		select {
		case result = <-work.response:
			if result.Response.Error != "" {
				return result, fmt.Errorf("%w: %s", err, result.Response.Error)
			}
			return result, nil
		case <-link.ctx.Done():
			return result, disconnected
		case <-timer.C:
			invalidate = true
			err = fmt.Errorf("%w，未确认停止结果，连接已失效，请核对数据库状态", err)
		}
	}
	if req.Operation == "open" || invalidate {
		_ = agentwire.Send(link.ctx, link.conn, p.DatabaseCall, p.ID(), agentwire.DatabaseRequest{Operation: "close", SessionID: req.SessionID})
	}
	return result, err
}

func (s *Studio) DatabaseDrivers(ctx context.Context, agentID string) ([]dbdrivers.Driver, error) {
	if agentID == "" {
		return dbdrivers.Builtins(), nil
	}
	result, err := s.databaseCall(ctx, agentID, "", "", agentwire.DatabaseRequest{Operation: "drivers"}, nil)
	return result.Drivers, err
}

func (s *Studio) DatabaseInstall(ctx context.Context, agentID, driverID string, progress func(agentwire.DatabaseDownload)) error {
	_, err := s.databaseCall(ctx, agentID, "", "", agentwire.DatabaseRequest{Operation: "install", DriverID: driverID}, func(value agentwire.DatabaseDownload) {
		if progress != nil && value.AgentID == agentID && value.DriverID == driverID {
			progress(value)
		}
	})
	return err
}

func (s *Studio) DatabaseRun(ctx context.Context, id string, req p.DBRequest) (p.DBResponse, error) {
	result, err := s.databaseCall(ctx, "", "", "", agentwire.DatabaseRequest{Operation: "run", SessionID: id, Request: &req}, nil)
	return result.Response, err
}

func (s *Studio) DatabaseClose(ctx context.Context, id string) error {
	_, err := s.databaseCall(ctx, "", "", "", agentwire.DatabaseRequest{Operation: "close", SessionID: id}, nil)
	if errors.Is(err, errDatabaseGone) {
		return nil
	}
	return err
}

func (s *Studio) DatabaseCancel(id string) error {
	g := s.agents
	g.mu.Lock()
	_, link, session := g.findDatabase(id)
	if session == nil || session.active == "" {
		g.mu.Unlock()
		return nil
	}
	job := session.active
	if link == g.localDB {
		work := link.dbPending[job]
		g.mu.Unlock()
		if work != nil {
			work.cancel()
		}
		return nil
	}
	g.mu.Unlock()
	if err := agentwire.Send(link.ctx, link.conn, p.DatabaseCancel, job, struct{}{}); err != nil {
		return fmt.Errorf("发送停止请求失败: %w", err)
	}
	return nil
}

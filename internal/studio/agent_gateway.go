package studio

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
	"github.com/gogf/gf/v2/database/gdb"
)

type AgentNode struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Tags           []string       `json:"tags"`
	MaxConcurrency int            `json:"maxConcurrency"`
	Management     string         `json:"management"`
	Connection     string         `json:"connection"`
	Version        string         `json:"version"`
	LastSeen       string         `json:"lastSeen"`
	Capabilities   p.Capabilities `json:"capabilities"`
	Health         p.Health       `json:"health"`
}

type AgentPairing struct {
	Gateway       string    `json:"gateway"`
	Code          string    `json:"code"`
	ExpiresAt     time.Time `json:"expiresAt"`
	CACertificate string    `json:"caCertificate"`
}

type AgentSettings struct {
	Gateway string `json:"gateway"`
}

const (
	agentPending  = "PENDING_APPROVAL"
	agentEnabled  = "ENABLED"
	agentDisabled = "DISABLED"
	agentRevoked  = "REVOKED"
)

type agentSession struct {
	conn   *websocket.Conn
	last   atomic.Int64
	cancel context.CancelFunc
	ready  bool
	probes map[string]chan struct{}
}

type agentGateway struct {
	studio    *Studio
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	events    sync.Mutex
	transfers sync.Mutex
	server    *http.Server
	wg        sync.WaitGroup
	stopped   bool
	url       string
	ca        agentCA
	sessions  map[string]*agentSession
}

func newAgentGateway(s *Studio) *agentGateway {
	ctx, cancel := context.WithCancel(context.Background())
	return &agentGateway{studio: s, ctx: ctx, cancel: cancel, sessions: make(map[string]*agentSession)}
}

var agentHostname = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)

func (s *Studio) StartAgentGateway(address, host string) error {
	g := s.agents
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.server != nil || g.stopped {
		return fmt.Errorf("Agent 网关已经启动或已停止")
	}
	if net.ParseIP(host) == nil && !agentHostname.MatchString(host) {
		return fmt.Errorf("Agent 网关需要可访问的主机名或 IP")
	}
	l, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	ca, err := loadAgentCA(filepath.Join(s.root, "agent-gateway"))
	if err != nil {
		l.Close()
		return err
	}
	tlsConfig, err := ca.serverTLS(host)
	if err != nil {
		l.Close()
		return err
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	g.url = "wss://" + net.JoinHostPort(host, port) + p.WebSocketPath
	g.ca = ca
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+p.WebSocketPath, g.connect)
	mux.HandleFunc(p.TransfersPath, g.transferHTTP)
	mux.HandleFunc(p.TransfersPath+"/", g.transferHTTP)
	g.server = &http.Server{
		TLSConfig: tlsConfig, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute,
		WriteTimeout: 2 * time.Minute, IdleTimeout: time.Minute,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			g.mu.Lock()
			if g.stopped {
				g.mu.Unlock()
				http.Error(w, "gateway stopped", http.StatusServiceUnavailable)
				return
			}
			g.wg.Add(1)
			g.mu.Unlock()
			defer g.wg.Done()
			mux.ServeHTTP(w, r)
		}),
	}
	go func() {
		if err := g.server.ServeTLS(l, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("Agent 网关: %v", err)
		}
	}()
	g.wg.Go(g.maintainTransfers)
	return nil
}

func (g *agentGateway) close() {
	g.mu.Lock()
	g.stopped = true
	g.cancel()
	if g.server != nil {
		_ = g.server.Close()
	}
	for _, session := range g.sessions {
		session.cancel()
	}
	g.mu.Unlock()
	g.wg.Wait()
}

func (s *Studio) AgentSettings() AgentSettings {
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	return AgentSettings{Gateway: s.agents.url}
}

func (s *Studio) Agents() ([]AgentNode, error) {
	nodes, err := listJSON[AgentNode](s.db.Model("agent_node").Where("json_extract(record, '$.management') <> ?", agentRevoked).Order("json_extract(record, '$.name'), id"), "record")
	if err != nil {
		return nil, err
	}
	for i := range nodes {
		nodes[i].Connection = "OFFLINE"
		if s.agents.online(nodes[i].ID) {
			nodes[i].Connection = "ONLINE"
		}
	}
	return nodes, nil
}

func (s *Studio) SaveAgent(nodeID, name string, tags []string, capacity int, enabled bool) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 || capacity < 1 || capacity > 64 || len(tags) > 32 {
		return fmt.Errorf("请输入节点名称、有效标签和 1 至 64 的并发数")
	}
	for _, tag := range tags {
		if !p.ValidLabel(tag) {
			return fmt.Errorf("无效的节点标签 %q", tag)
		}
	}
	creating := nodeID == ""
	if creating {
		nodeID = p.ID()
	} else if !p.ValidID(nodeID) {
		return fmt.Errorf("无效的 Agent 标识")
	}
	err := s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		node, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", nodeID), "record")
		if creating && errors.Is(err, errRecordMissing) {
			node = AgentNode{ID: nodeID, Management: agentPending}
		} else if err != nil {
			return err
		}
		if node.Management == agentRevoked {
			return fmt.Errorf("节点已撤销")
		}
		if node.Management != agentPending {
			if enabled {
				node.Management = agentEnabled
			} else {
				node.Management = agentDisabled
			}
		}
		node.Name, node.Tags, node.MaxConcurrency = name, tags, capacity
		return writeAgentNode(tx, node)
	})
	if err == nil {
		s.agents.disconnect(nodeID)
		s.changed()
	}
	return err
}

func writeAgentNode(db modeler, node AgentNode) error {
	data, err := json.Marshal(node)
	if err != nil {
		return err
	}
	_, err = db.Model("agent_node").Data(gdb.Map{"id": node.ID, "record": string(data)}).Save()
	return err
}

func (s *Studio) DeleteAgent(agentID string) error {
	err := s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		node, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", agentID), "record")
		if err != nil {
			return err
		}
		count, err := tx.Model("agent_remote_task t").InnerJoin("execution e", "e.id=t.task_id").Where("t.agent_id", agentID).
			WhereIn("e.status", []string{Queued, Preparing, Running, Cancelling}).Count()
		if err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("节点仍有未结束的任务")
		}
		node.Management = agentRevoked
		if _, err := tx.Model("agent_pair").Where("agent_id", agentID).Delete(); err != nil {
			return err
		}
		return writeAgentNode(tx, node)
	})
	if err == nil {
		s.agents.disconnect(agentID)
		s.changed()
	}
	return err
}

func secretHash(value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

func (s *Studio) PairAgent(agentID string) (AgentPairing, error) {
	g := s.agents
	g.mu.Lock()
	gateway, ca := g.url, string(g.ca.pem)
	g.mu.Unlock()
	if gateway == "" {
		return AgentPairing{}, fmt.Errorf("请先启动 Agent 网关")
	}
	code, expires := p.ID(), time.Now().UTC().Add(10*time.Minute)
	err := s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		node, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", agentID), "record")
		if err != nil {
			return err
		}
		if node.Management != agentPending {
			return fmt.Errorf("仅待配对节点可创建配对码")
		}
		if _, err := tx.Model("agent_pair").Where("agent_id", agentID).Delete(); err != nil {
			return err
		}
		_, err = tx.Model("agent_pair").Insert(gdb.Map{"token_hash": secretHash(code), "agent_id": agentID, "expires_at": expires.Unix()})
		return err
	})
	return AgentPairing{Gateway: gateway, Code: code, ExpiresAt: expires, CACertificate: ca}, err
}

func (g *agentGateway) register(ctx context.Context, request p.Registration) (p.Identity, error) {
	var result p.Identity
	if !p.ValidID(request.PairCode) || len(request.PublicKey) != ed25519.PublicKeySize {
		return result, fmt.Errorf("配对凭据无效")
	}
	err := g.studio.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		query := tx.Model("agent_pair").Where("token_hash", secretHash(request.PairCode)).Where("expires_at > ?", time.Now().Unix())
		row, err := query.One()
		if err != nil {
			return err
		}
		if len(row) == 0 {
			return fmt.Errorf("配对码无效或已过期")
		}
		agentID := row["agent_id"].String()
		node, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", agentID), "record")
		if err != nil {
			return err
		}
		if node.Management == agentEnabled && ed25519.PublicKey(request.PublicKey).Equal(ed25519.PublicKey(row["public_key"].Bytes())) {
			return json.Unmarshal(row["response"].Bytes(), &result)
		}
		if node.Management != agentPending {
			return fmt.Errorf("配对码已使用")
		}
		cert, expiry, err := g.ca.issueClient(agentID, request.PublicKey)
		if err != nil {
			return err
		}
		result = p.Identity{AgentID: agentID, Certificate: cert, ExpiresAt: expiry}
		response, err := json.Marshal(result)
		if err != nil {
			return err
		}
		node.Management, node.Version = agentEnabled, request.AgentVersion
		node.Capabilities.Platform = request.Platform
		if err := writeAgentNode(tx, node); err != nil {
			return err
		}
		_, err = query.Update(gdb.Map{"public_key": request.PublicKey, "response": string(response)})
		return err
	})
	return result, err
}

func certificateAgent(r *http.Request) string {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
		return ""
	}
	id := r.TLS.VerifiedChains[0][0].Subject.CommonName
	if !p.ValidID(id) {
		return ""
	}
	return id
}

func (g *agentGateway) connect(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(p.FrameLimit)
	first, cancel := context.WithTimeout(g.ctx, 15*time.Second)
	msg, err := agentwire.Read(first, ws)
	cancel()
	if err != nil {
		return
	}
	agentID := certificateAgent(r)
	if agentID == "" && msg.Type == p.Register {
		request, err := p.Decode[p.Registration](msg)
		if err == nil {
			var identity p.Identity
			identity, err = g.register(g.ctx, request)
			if err == nil {
				_ = agentwire.Send(g.ctx, ws, p.Registered, msg.CorrelationID, identity)
				g.studio.changed()
				return
			}
		}
		g.reportError(ws, msg, err)
		return
	}
	hello, err := p.Decode[p.Handshake](msg)
	if err != nil || msg.Type != p.Hello || agentID == "" || hello.AgentID != agentID || !slices.Contains(hello.ProtocolVersions, p.Version) {
		g.reportError(ws, msg, fmt.Errorf("Agent 证书或协议版本无效"))
		return
	}
	var node AgentNode
	err = g.studio.db.Transaction(g.ctx, func(_ context.Context, tx gdb.TX) error {
		var err error
		node, err = readJSON[AgentNode](tx.Model("agent_node").Where("id", agentID), "record")
		if err != nil || node.Management != agentEnabled {
			return fmt.Errorf("Agent 节点未启用")
		}
		node.Version = hello.AgentVersion
		return writeAgentNode(tx, node)
	})
	if err != nil {
		g.reportError(ws, msg, fmt.Errorf("Agent 节点未启用"))
		return
	}
	ctx, stop := context.WithCancel(g.ctx)
	defer stop()
	session := &agentSession{conn: ws, cancel: stop, probes: make(map[string]chan struct{})}
	session.last.Store(time.Now().Unix())
	g.mu.Lock()
	if old := g.sessions[agentID]; old != nil {
		old.cancel()
	}
	g.sessions[agentID] = session
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		if g.sessions[agentID] == session {
			delete(g.sessions, agentID)
		}
		g.mu.Unlock()
		g.studio.changed()
	}()
	info := p.SessionInfo{SessionID: p.ID(), ProtocolVersion: p.Version, HeartbeatInterval: 15,
		ServerTime: time.Now().UTC(), MaxConcurrency: node.MaxConcurrency}
	if err := agentwire.Send(ctx, ws, p.Welcome, msg.CorrelationID, info); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer stop()
		g.dispatch(ctx, agentID, session)
	}()
	defer func() { stop(); <-done }()
	for {
		msg, err := agentwire.Read(ctx, ws)
		if err != nil {
			return
		}
		if err := g.handle(ctx, agentID, session, msg); err != nil {
			g.reportError(ws, msg, err)
			return
		}
	}
}

func (g *agentGateway) reportError(ws *websocket.Conn, msg p.Envelope, err error) {
	_ = agentwire.Send(g.ctx, ws, p.AgentError, msg.CorrelationID, map[string]string{"message": err.Error()})
}

func (g *agentGateway) disconnect(agentID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if session := g.sessions[agentID]; session != nil {
		session.ready = false
		session.cancel()
	}
}

func (g *agentGateway) online(agentID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	session := g.sessions[agentID]
	return session != nil && session.ready && time.Now().Unix()-session.last.Load() < 45
}

func (s *Studio) TestAgent(ctx context.Context, agentID string) error {
	g := s.agents
	g.mu.Lock()
	session := g.sessions[agentID]
	if session == nil || !session.ready {
		g.mu.Unlock()
		return fmt.Errorf("节点未连接")
	}
	correlation := p.ID()
	done := make(chan struct{})
	session.probes[correlation] = done
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(session.probes, correlation)
		g.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := agentwire.Send(ctx, session.conn, p.Ping, correlation, struct{}{}); err != nil {
		return err
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("节点连接测试超时")
	}
}

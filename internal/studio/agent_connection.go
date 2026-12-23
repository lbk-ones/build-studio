package studio

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
	"github.com/gogf/gf/v2/database/gdb"
)

type AgentNode struct {
	TLSCertificate  *AgentCertificate `json:"tlsCertificate,omitempty"`
	SSHCredentialID string            `json:"sshCredentialId,omitempty"`
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Tags            []string          `json:"tags"`
	MaxConcurrency  int               `json:"maxConcurrency"`
	Management      string            `json:"management"`
	Connection      string            `json:"connection"`
	Address         string            `json:"address"`
	ConnectionError string            `json:"connectionError,omitempty"`
	Version         string            `json:"version"`
	BundledVersion  string            `json:"bundledVersion,omitempty"`
	VersionStatus   string            `json:"versionStatus,omitempty"`
	LastSeen        string            `json:"lastSeen"`
	Capabilities    p.Capabilities    `json:"capabilities"`
	Health          p.Health          `json:"health"`
}

type AgentNodeRequest struct {
	TLSCertificate *string  `json:"tlsCertificate,omitempty"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Tags           []string `json:"tags"`
	MaxConcurrency int      `json:"maxConcurrency"`
	Enabled        bool     `json:"enabled"`
	Address        string   `json:"address"`
	Password       string   `json:"password"`
}

const (
	agentPending  = "PENDING_APPROVAL"
	agentEnabled  = "ENABLED"
	agentDisabled = "DISABLED"
	agentRevoked  = "REVOKED"
)

type agentSession struct {
	conn         *websocket.Conn
	client       *agentwire.Client
	last         atomic.Int64
	cancel       context.CancelFunc
	ready        bool
	probes       map[string]chan struct{}
	shellPolicy  *p.ShellPolicy
	dbPolicy     *p.DatabasePolicy
	dbBinding    string
	databases    map[string]*databaseHandle
	dbPending    map[string]*databasePending
	ctx          context.Context
	terminals    map[string]*nativeSession
	shell        *agentShellRun
	jobs         sync.WaitGroup
	workMu       sync.Mutex
	stageCommand string
	stageCancel  context.CancelFunc
	staged       string
	results      map[string]bool
	samples      []AgentSample
}

// AgentSample 只保留趋势图需要的数值。时间取控制端收到心跳的 Unix 毫秒。
type AgentSample struct {
	At        int64         `json:"at"`
	Resources p.Resources   `json:"resources"`
	Network   *p.Throughput `json:"network,omitempty"`
	DiskIO    *p.Throughput `json:"diskIO,omitempty"`
}

// 调用方持有 agentConnections.mu。每个连接最多保存半小时的心跳。
func (session *agentSession) recordSample(health p.Health, now time.Time) {
	point := AgentSample{At: now.UnixMilli(), Resources: health.Resources}
	if health.Host != nil {
		point.Network, point.DiskIO = health.Host.Network, health.Host.DiskIO
	}
	for len(session.samples) > 0 && (len(session.samples) >= 121 || session.samples[0].At < now.Add(-30*time.Minute).UnixMilli()) {
		session.samples = session.samples[1:]
	}
	session.samples = append(session.samples, point)
}

func (s *Studio) AgentMonitorHistory(id string) []AgentSample {
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	if session := s.agents.sessions[id]; session != nil && session.ready {
		return slices.Clone(session.samples)
	}
	return nil
}

type agentLink struct {
	cancel  context.CancelFunc
	problem string
}

type agentConnections struct {
	studio            *Studio
	ctx               context.Context
	cancel            context.CancelFunc
	mu                sync.Mutex
	events            sync.Mutex
	transfers         sync.Mutex
	wg                sync.WaitGroup
	stopped           bool
	updating          string // 正在更新或重启的节点，暂停派发，仍接收心跳和连接测试。
	links             map[string]*agentLink
	sessions          map[string]*agentSession
	localDB           *agentSession // 本机的数据库会话单独管理，不注册为远端节点。
	localExecutor     *agentruntime.DatabaseExecutor
	onDatabaseExpired func(string)
}

func newAgentConnections(s *Studio) *agentConnections {
	ctx, cancel := context.WithCancel(context.Background())
	return &agentConnections{studio: s, ctx: ctx, cancel: cancel,
		links: make(map[string]*agentLink), sessions: make(map[string]*agentSession)}
}

func (g *agentConnections) start() error {
	nodes, err := listJSON[AgentNode](g.studio.db.Model("agent_node").Where("json_extract(record, '$.management') = ?", agentEnabled), "record")
	if err != nil {
		return err
	}
	for _, node := range nodes {
		g.reload(node.ID)
	}
	g.wg.Go(g.maintainTransfers)
	return nil
}

func (g *agentConnections) close() {
	g.mu.Lock()
	g.stopped = true
	g.cancel()
	g.mu.Unlock()
	g.wg.Wait()
	if g.localExecutor != nil {
		g.localExecutor.Wait()
	}
}

func (s *Studio) Agents() ([]AgentNode, error) {
	nodes, err := listJSON[AgentNode](s.db.Model("agent_node").Where("json_extract(record, '$.management') <> ?", agentRevoked).Order("json_extract(record, '$.name'), id"), "record")
	if err != nil {
		return nil, err
	}
	g := s.agents
	g.mu.Lock()
	defer g.mu.Unlock()
	for i := range nodes {
		node := &nodes[i]
		node.Connection = "OFFLINE"
		if session := g.sessions[node.ID]; session != nil && session.ready && time.Now().Unix()-session.last.Load() < 45 {
			node.Connection = "ONLINE"
		}
		if link := g.links[node.ID]; link != nil {
			node.ConnectionError = link.problem
		}
	}
	return nodes, nil
}

func (s *Studio) GenerateAgentPassword() string {
	return rand.Text()
}

func (s *Studio) CreateAgentConfig() (string, error) {
	config, err := s.defaultAgentConfig(p.ID(), s.GenerateAgentPassword())
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(config, "", "  ")
	return string(data), err
}

func (s *Studio) defaultAgentConfig(id, password string) (agentruntime.Config, error) {
	cert, err := s.AgentControllerCertificate(id)
	if err != nil {
		return agentruntime.Config{}, err
	}
	return agentruntime.Config{
		Listen:                 "0.0.0.0:18765",
		TLSCertFile:            "server.crt",
		TLSKeyFile:             "server.key",
		ControllerCertificates: map[string]string{id: cert},
		Shell:                  agentruntime.ShellConfig{Allowlist: map[string][]string{}},
		Database:               agentruntime.DatabaseConfig{MaxSessions: agentruntime.DefaultDatabaseConnections, IdleMinutes: 30, AllowedHosts: []string{}},
		AgentID:                id,
		Password:               password,
		Controllers:            map[string]string{},
		MaxConcurrency:         10,
		Directories:            map[string]string{},
		RedactEnv:              []string{},
		SystemTools:            []string{},
	}, nil
}

func (s *Studio) AddAgent(request AgentNodeRequest) (AgentNode, error) {
	return s.saveAgent(request, true, "", nil)
}

func (s *Studio) SaveAgent(request AgentNodeRequest) (AgentNode, error) {
	return s.saveAgent(request, false, "", nil)
}

func (request *AgentNodeRequest) normalize(adding bool) error {
	request.Name = strings.TrimSpace(request.Name)
	request.ID = strings.TrimSpace(request.ID)
	request.Address = strings.TrimSpace(request.Address)
	if request.Name == "" || len(request.Name) > 100 || request.MaxConcurrency < 1 || request.MaxConcurrency > 64 || len(request.Tags) > 32 {
		return fmt.Errorf("请输入节点名称、有效标签和 1 至 64 的并发数")
	}
	for _, tag := range request.Tags {
		if !p.ValidLabel(tag) {
			return fmt.Errorf("无效的节点标签 %q", tag)
		}
	}
	if request.Address != "" {
		var err error
		request.Address, err = agentwire.NormalizeAddress(request.Address)
		if err != nil {
			return err
		}
	}
	if !p.ValidID(request.ID) {
		return fmt.Errorf("请输入 Agent 配置中的节点 ID（32 位小写十六进制字符）")
	}
	if adding && (request.Address == "" || request.Password == "") {
		return fmt.Errorf("请填写 Agent 地址和连接口令")
	}
	if request.Password != "" && !agentwire.ValidPassword(request.Password) {
		return fmt.Errorf("连接口令格式无效")
	}
	return nil
}

func (s *Studio) saveAgent(request AgentNodeRequest, adding bool, sshCredentialID string, replaced *AgentNode) (AgentNode, error) {
	var node AgentNode
	if err := request.normalize(adding); err != nil {
		return node, err
	}
	nodeID, address := request.ID, request.Address
	if s.agents.isUpdating(nodeID) {
		return node, errors.New("Agent 正在更新或重启，请稍后编辑节点")
	}
	var sealed string
	if request.Password != "" {
		ciphertext, err := s.sealSecret(nodeID, []byte(request.Password))
		if err != nil {
			return node, err
		}
		sealed = base64.StdEncoding.EncodeToString(ciphertext)
	}
	err := s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		current, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", nodeID), "record")
		switch {
		case adding && errors.Is(err, errRecordMissing):
			current = AgentNode{ID: nodeID}
		case err != nil:
			return err
		case adding && current.Management != agentRevoked:
			return fmt.Errorf("此节点 ID 已登记，请编辑已有节点")
		case !adding && current.Management == agentRevoked:
			return fmt.Errorf("节点已移除")
		}
		if address != "" && sealed == "" {
			row, err := tx.Model("agent_connection").Where("agent_id", nodeID).One()
			if err != nil {
				return err
			}
			if row.IsEmpty() {
				return fmt.Errorf("请填写 Agent 连接口令")
			}
		}
		// 省略时保留原绑定。明确传空字符串时恢复系统信任，重新登记已移除的节点不沿用旧证书。
		if adding || request.TLSCertificate != nil {
			current.TLSCertificate = nil
		}
		if request.TLSCertificate != nil && *request.TLSCertificate != "" {
			current.TLSCertificate = &AgentCertificate{PEM: *request.TLSCertificate}
		}
		certificate, err := current.TLSCertificate.forEndpoint(address)
		if err != nil {
			return err
		}
		if certificate != nil {
			current.TLSCertificate = agentCertificateInfo(certificate)
		}
		if adding || current.Address != address {
			current.SSHCredentialID = sshCredentialID
		}
		current.Name, current.Tags, current.MaxConcurrency, current.Address = request.Name, request.Tags, request.MaxConcurrency, address
		current.Management = agentPending
		if !request.Enabled {
			current.Management = agentDisabled
		} else if address != "" {
			current.Management = agentEnabled
		}
		if replaced != nil {
			if err := revokeAgent(tx, replaced.ID, replaced.Address); err != nil {
				return err
			}
		}
		if err := writeAgentNode(tx, current); err != nil {
			return err
		}
		if sealed != "" {
			if _, err := tx.Model("agent_connection").Data(gdb.Map{"agent_id": nodeID, "secret": sealed}).Save(); err != nil {
				return err
			}
		}
		node = current
		return nil
	})
	if err == nil {
		if replaced != nil {
			s.agents.reload(replaced.ID)
		}
		s.agents.reload(nodeID)
		s.changed()
	}
	return node, err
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
	if s.agents.isUpdating(agentID) {
		return errors.New("Agent 正在更新或重启，请稍后移除节点")
	}
	err := s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		return revokeAgent(tx, agentID, "")
	})
	if err == nil {
		s.agents.reload(agentID)
		s.changed()
	}
	return err
}

// 仅撤销旧身份和连接凭据，历史构建记录仍关联原节点 ID。
func revokeAgent(tx gdb.TX, agentID, expectedAddress string) error {
	node, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", agentID), "record")
	if err != nil {
		return err
	}
	if expectedAddress != "" && (node.Address != expectedAddress || node.Management == agentRevoked) {
		return errors.New("原节点登记信息已改变，请刷新后重试")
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
	node.TLSCertificate = nil
	node.SSHCredentialID = ""
	if _, err := tx.Model("agent_connection").Where("agent_id", agentID).Delete(); err != nil {
		return err
	}
	if _, err := tx.Model("agent_controller_identity").Where("agent_id", agentID).Delete(); err != nil {
		return err
	}
	// Keep the user's connections and SQL favorites available for reassignment.
	// A re-registered node must never inherit the original database passwords.
	if _, err := tx.Exec("UPDATE agent_database_profile SET secret='', record=json_set(record,'$.hasPassword',json('false')) WHERE agent_id=?", agentID); err != nil {
		return err
	}
	return writeAgentNode(tx, node)
}

func secretHash(value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

func (g *agentConnections) reload(agentID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}
	if previous := g.links[agentID]; previous != nil {
		previous.cancel()
		delete(g.links, agentID)
	}
	if session := g.sessions[agentID]; session != nil {
		session.ready = false
		session.cancel()
	}
	node, err := readJSON[AgentNode](g.studio.db.Model("agent_node").Where("id", agentID), "record")
	if err != nil || node.Management != agentEnabled || node.Address == "" {
		return
	}
	ctx, cancel := context.WithCancel(g.ctx)
	link := &agentLink{cancel: cancel}
	g.links[agentID] = link
	g.wg.Go(func() { g.connect(ctx, node, link) })
}

func (g *agentConnections) reportConnection(nodeID string, link *agentLink, problem string) {
	g.mu.Lock()
	changed := g.links[nodeID] == link && link.problem != problem
	if changed {
		link.problem = problem
	}
	g.mu.Unlock()
	if changed {
		g.studio.changed()
	}
}

func (s *Studio) agentPassword(id string) ([]byte, error) {
	row, err := s.db.Model("agent_connection").Where("agent_id", id).One()
	if err != nil || row.IsEmpty() {
		return nil, errors.New("请设置 Agent 连接口令")
	}
	sealed, err := base64.StdEncoding.DecodeString(row["secret"].String())
	if err == nil {
		if secret, err := s.openSecret(id, sealed); err == nil {
			return secret, nil
		}
	}
	return nil, errors.New("无法读取 Agent 口令，请重新设置")
}

func (g *agentConnections) connect(ctx context.Context, node AgentNode, link *agentLink) {
	// 旧数据库可能保留 HTTP 地址，不能在自动重连时发送口令。
	if _, err := agentwire.NormalizeAddress(node.Address); err != nil {
		g.reportConnection(node.ID, link, err.Error())
		return
	}
	certificate, err := node.TLSCertificate.endpointPin(node.Address, true)
	if err != nil {
		g.reportConnection(node.ID, link, err.Error())
		return
	}
	_, identity, err := g.studio.loadControllerIdentity(node.ID, false, true)
	if err != nil {
		g.reportConnection(node.ID, link, err.Error())
		return
	}
	secret, err := g.studio.agentPassword(node.ID)
	if err != nil {
		g.reportConnection(node.ID, link, err.Error())
		return
	}
	client := agentwire.NewClient(node.Address, node.ID, string(secret), certificate, identity)
	clear(secret)
	defer client.Close()
	delay := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		g.recoverRenewal(ctx, node.ID, client)
		if time.Now().After(client.Identity().Leaf.NotAfter) {
			g.reportConnection(node.ID, link, "客户端证书已过期，请通过 SSH 一键更新中的「仅登记本机证书」恢复原身份")
		} else if err := g.session(ctx, node.ID, link, client); err != nil && ctx.Err() == nil {
			g.reportConnection(node.ID, link, err.Error())
		}
		if time.Since(started) > time.Minute {
			delay = time.Second
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(delay*2, 30*time.Second)
	}
}

func (g *agentConnections) session(parent context.Context, agentID string, link *agentLink, client *agentwire.Client) error {
	connect, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	ws, err := client.Dial(connect)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	msg, err := agentwire.Read(connect, ws)
	if err != nil {
		return err
	}
	hello, err := p.Decode[p.Handshake](msg)
	if err != nil || msg.Type != p.Hello || hello.AgentID != agentID || !slices.Contains(hello.ProtocolVersions, p.Version) {
		return fmt.Errorf("Agent 节点 ID 或协议版本无效")
	}
	var node AgentNode
	err = g.studio.db.Transaction(connect, func(_ context.Context, tx gdb.TX) error {
		var err error
		node, err = readJSON[AgentNode](tx.Model("agent_node").Where("id", agentID), "record")
		if err != nil || node.Management != agentEnabled {
			return fmt.Errorf("Agent 节点未启用")
		}
		node.Version = hello.AgentVersion
		return writeAgentNode(tx, node)
	})
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(parent)
	defer stop()
	session := &agentSession{ctx: ctx, conn: ws, client: client, cancel: stop, probes: make(map[string]chan struct{}), results: make(map[string]bool)}
	session.dbBinding = databaseBinding(node)
	session.last.Store(time.Now().Unix())
	g.mu.Lock()
	if g.links[agentID] != link || ctx.Err() != nil {
		g.mu.Unlock()
		return context.Canceled
	}
	g.sessions[agentID] = session
	g.mu.Unlock()
	defer func() {
		stop()
		g.mu.Lock()
		if g.sessions[agentID] == session {
			delete(g.sessions, agentID)
		}
		if session.shell != nil {
			session.shell.signal()
		}
		expired, notify := session.databases, g.onDatabaseExpired
		session.databases = nil
		g.mu.Unlock()
		if notify != nil {
			for id := range expired {
				notify(id)
			}
		}
		g.studio.changed()
		session.jobs.Wait()
	}()
	info := p.SessionInfo{SessionID: p.ID(), ProtocolVersion: p.Version, HeartbeatInterval: 15,
		ServerTime: time.Now().UTC(), MaxConcurrency: node.MaxConcurrency, RetryWhenBusy: true, ToolProgress: true}
	if err := agentwire.Send(connect, ws, p.Welcome, msg.CorrelationID, info); err != nil {
		return err
	}
	session.jobs.Go(func() { g.maintainCertificates(ctx, node, session) })
	session.jobs.Go(func() {
		defer stop()
		g.dispatch(ctx, agentID, session)
	})
	for {
		msg, err := agentwire.Read(ctx, ws)
		if err != nil {
			return err
		}
		if err := g.handle(ctx, agentID, session, msg); err != nil {
			_ = agentwire.Send(ctx, ws, p.AgentError, msg.CorrelationID, map[string]string{"message": err.Error()})
			return err
		}
		if msg.Type == p.Resume {
			g.reportConnection(agentID, link, "")
		}
	}
}

func (g *agentConnections) disconnect(agentID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if session := g.sessions[agentID]; session != nil {
		session.ready = false
		session.cancel()
	}
}

func (g *agentConnections) online(agentID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	session := g.sessions[agentID]
	return session != nil && session.ready && time.Now().Unix()-session.last.Load() < 45
}

func (s *Studio) TestAgent(ctx context.Context, agentID string) error {
	g := s.agents
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	correlation := p.ID()
	done := make(chan struct{})
	var session *agentSession
	for session == nil {
		g.mu.Lock()
		link := g.links[agentID]
		candidate := g.sessions[agentID]
		problem := ""
		if link != nil {
			problem = link.problem
		}
		if candidate != nil && candidate.ready {
			session = candidate
			session.probes[correlation] = done
		}
		g.mu.Unlock()
		if session != nil {
			break
		}
		if link == nil {
			return fmt.Errorf("请启用节点并配置 Agent 地址和口令")
		}
		select {
		case <-ctx.Done():
			if problem != "" {
				return errors.New(problem)
			}
			return fmt.Errorf("节点连接测试超时")
		case <-tick.C:
		}
	}
	defer func() {
		g.mu.Lock()
		delete(session.probes, correlation)
		g.mu.Unlock()
	}()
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

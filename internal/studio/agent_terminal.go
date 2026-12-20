package studio

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

// The socket belongs to the Agent connection. Only the terminal ID and its
// outstanding requests are local to a tab. Reconnection never replays input.
type nativeSession struct {
	id      string
	home    string // Empty for Agents that still root files at the initial directory.
	link    *agentSession
	h       *sshSession
	exited  chan struct{}
	mu      sync.Mutex
	pending map[string]chan p.TerminalResponse
}

// Called with agentConnections.mu held. Older nodes never grant native access.
func (link *agentSession) setShellPolicy(policy *p.ShellPolicy) {
	link.shellPolicy = policy
	if !link.allowNative() {
		for _, n := range link.terminals {
			n.h.cancel()
		}
	}
}

func (link *agentSession) allowNative() bool {
	policy := link.shellPolicy
	return policy != nil && policy.Enabled && policy.Native && policy.AllowlistEnabled != nil &&
		!*policy.AllowlistEnabled && link.client.Secure()
}

func (s *Studio) AgentTerminalOpen(ctx context.Context, agentID string, cols, rows int, filesOnly bool) (SSHConnection, error) {
	if !filesOnly && !validSSHSize(cols, rows) {
		return SSHConnection{}, errors.New("无效的终端尺寸")
	}
	n, err := s.reserveTerminal(agentID, filesOnly)
	if err != nil {
		return SSHConnection{}, err
	}
	opened, err := n.call(ctx, p.TerminalRequest{Action: p.TermOpen, Cols: cols, Rows: rows, FilesOnly: filesOnly, HostFiles: true})
	if err == nil && opened.File != nil {
		n.home = opened.File.Home
		if !validRemotePath(n.home) || len(n.home) > 4096 {
			err = errors.New("Agent 返回了无效的初始目录")
		}
	}
	if err != nil || ctx.Err() != nil || n.h.ctx.Err() != nil {
		n.h.cancel()
		s.releaseTerminal(n)
		if err == nil {
			err = errors.New("原生会话已取消")
		}
		return SSHConnection{}, err
	}
	n.h.lastRead.Store(time.Now().Unix())
	s.mu.Lock()
	n.h.ready = true
	s.mu.Unlock()
	go s.watchTerminal(n)
	return SSHConnection{ID: n.id}, nil
}

func (s *Studio) reserveTerminal(agentID string, filesOnly bool) (*nativeSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.restarting || len(s.sshSessions) >= 16 {
		return nil, errors.New("暂时无法创建终端，最多同时连接 16 个会话")
	}
	g := s.agents
	g.mu.Lock()
	defer g.mu.Unlock()
	link := g.sessions[agentID]
	if link == nil || !link.ready || time.Now().Unix()-link.last.Load() >= 45 {
		return nil, errors.New("Agent 已离线，请检查节点连接")
	}
	if g.updating == agentID {
		return nil, errors.New("Agent 正在更新或重启")
	}
	if !link.allowNative() || link.ctx == nil || link.ctx.Err() != nil {
		return nil, errors.New("请确认 Agent 已升级并使用 HTTPS，开启 Shell 且关闭命令白名单后重启 Agent")
	}
	h := &sshSession{}
	h.ctx, h.cancel = context.WithCancel(link.ctx)
	if !filesOnly {
		h.output = make(chan []byte, p.TerminalWindow)
	}
	n := &nativeSession{id: p.ID(), link: link, h: h, exited: make(chan struct{}), pending: make(map[string]chan p.TerminalResponse)}
	h.native = n
	if link.terminals == nil {
		link.terminals = make(map[string]*nativeSession)
	}
	link.terminals[n.id] = n
	s.sshSessions[n.id] = h
	s.wg.Add(1)
	return n, nil
}

func (s *Studio) watchTerminal(n *nativeSession) {
	defer s.releaseTerminal(n)
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-n.h.ctx.Done():
			return
		case <-tick.C:
			if time.Now().Unix()-n.h.lastRead.Load() > 120 {
				return
			}
		case <-n.exited:
			// Allow the UI to drain the final bytes and exit status.
			select {
			case <-n.h.ctx.Done():
			case <-time.After(30 * time.Second):
			}
			return
		}
	}
}

func (s *Studio) releaseTerminal(n *nativeSession) {
	defer s.wg.Done()
	s.SSHClose(n.id)
	s.agents.mu.Lock()
	delete(n.link.terminals, n.id)
	s.agents.mu.Unlock()
	if n.link.ctx.Err() == nil {
		_ = n.send(p.ID(), p.TerminalRequest{Action: p.TermClose})
	}
}

func (n *nativeSession) send(id string, req p.TerminalRequest) error {
	req.SessionID = n.id
	return agentwire.Send(n.link.ctx, n.link.conn, p.TerminalCall, id, req)
}

func (n *nativeSession) call(ctx context.Context, req p.TerminalRequest) (p.TerminalResponse, error) {
	var result p.TerminalResponse
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if n.h.ctx.Err() != nil {
		return result, errors.New("原生会话已关闭")
	}
	id := p.ID()
	response := make(chan p.TerminalResponse, 1)
	n.mu.Lock()
	n.pending[id] = response
	n.mu.Unlock()
	defer func() { n.mu.Lock(); delete(n.pending, id); n.mu.Unlock() }()
	if err := n.send(id, req); err != nil {
		return result, err
	}
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case result = <-response:
		if result.Error != "" {
			return result, errors.New(result.Error)
		}
		return result, nil
	case <-ctx.Done():
		return result, ctx.Err()
	case <-n.h.ctx.Done():
		return result, errors.New("Agent 连接已断开")
	case <-n.exited:
		return result, errors.New("终端已退出")
	case <-timer.C:
		n.h.cancel()
		return result, errors.New("等待 Agent 响应超时，会话已关闭")
	}
}

func (n *nativeSession) input(data string) error {
	_, err := n.call(n.h.ctx, p.TerminalRequest{Action: p.TermInput, Data: []byte(data)})
	return err
}

func (n *nativeSession) resize(cols, rows int) error {
	_, err := n.call(n.h.ctx, p.TerminalRequest{Action: p.TermResize, Cols: cols, Rows: rows})
	return err
}

func (n *nativeSession) ack(count int) {
	if err := n.send(p.ID(), p.TerminalRequest{Action: p.TermAck, Credits: count}); err != nil {
		n.h.cancel()
	}
}

func (n *nativeSession) file(ctx context.Context, req p.FileRequest) (p.FileReply, error) {
	resp, err := n.call(ctx, p.TerminalRequest{Action: p.TermFile, File: &req})
	if err != nil {
		return p.FileReply{}, err
	}
	if resp.File == nil {
		return p.FileReply{}, errors.New("Agent 文件响应无效")
	}
	return *resp.File, nil
}

// Only the live connection's reader delivers replies and closes output.
// A slow consumer must never stall heartbeat or task events for other tabs.
func (g *agentConnections) nativeEvent(link *agentSession, msg p.Envelope) error {
	resp, err := p.Decode[p.TerminalResponse](msg)
	if err != nil || !p.ValidID(resp.SessionID) {
		return fmt.Errorf("无效的原生会话响应")
	}
	g.mu.Lock()
	n := link.terminals[resp.SessionID]
	g.mu.Unlock()
	if n == nil || n.h.ctx.Err() != nil {
		return nil
	}
	select {
	case <-n.exited:
		return nil
	default:
	}
	switch msg.Type {
	case p.TerminalReply:
		n.mu.Lock()
		if pending := n.pending[msg.CorrelationID]; pending != nil {
			delete(n.pending, msg.CorrelationID)
			pending <- resp
		}
		n.mu.Unlock()
	case p.TerminalOutput:
		if msg.CorrelationID != n.id || len(resp.Data) == 0 || len(resp.Data) > p.TerminalChunk {
			n.h.cancel()
			return nil
		}
		select {
		case n.h.output <- resp.Data:
		default:
			n.h.cancel()
		}
	case p.TerminalExit:
		if msg.CorrelationID != n.id {
			return nil
		}
		n.h.exitError = resp.Error
		if n.h.output != nil {
			close(n.h.output)
		}
		close(n.exited)
	}
	return nil
}

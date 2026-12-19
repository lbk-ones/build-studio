package studio

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

// SSH 主机匹配仅供部署与更新 Agent 使用。
type agentSSHScope struct{ host string }

func (scope *agentSSHScope) matches(item Credential) bool {
	if item.Kind != "ssh" {
		return false
	}
	host, _, err := splitEndpoint(item.Host)
	if err != nil {
		return false
	}
	if addr, err := netip.ParseAddr(scope.host); err == nil {
		other, err := netip.ParseAddr(host)
		return err == nil && addr == other
	}
	return strings.EqualFold(scope.host, host)
}

func (s *Studio) matchingSSHCredentials(scope *agentSSHScope) ([]Credential, error) {
	items, err := s.Credentials()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(items, func(item Credential) bool { return !scope.matches(item) }), nil
}

// 由 agentConnections.mu 保护。每个节点保留一个命令窗口；不入库、不跨连接重试。
type agentShellRun struct {
	id      string
	notify  chan struct{}
	expires time.Time
	update  p.ShellEvent
	data    strings.Builder
	total   int
}

func (run *agentShellRun) signal() {
	select {
	case run.notify <- struct{}{}:
	default:
	}
}

func (g *agentConnections) shellBusy() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, session := range g.sessions {
		if run := session.shell; run != nil && run.update.State == p.Running && time.Now().Before(run.expires) {
			return true
		}
	}
	return false
}

func (s *Studio) StartAgentShell(ctx context.Context, id, name string) (string, error) {
	g := s.agents
	s.mu.Lock()
	if s.closed || s.restarting {
		s.mu.Unlock()
		return "", fmt.Errorf("应用正在关闭或更新")
	}
	g.mu.Lock()
	s.mu.Unlock()
	session := g.sessions[id]
	switch {
	case g.updating == id:
		g.mu.Unlock()
		return "", fmt.Errorf("Agent 正在更新或重启，请稍后再执行命令")
	case session == nil || !session.ready || time.Now().Unix()-session.last.Load() >= 45:
		g.mu.Unlock()
		return "", fmt.Errorf("Agent 已离线，请检查节点连接")
	case !session.client.Secure():
		g.mu.Unlock()
		return "", fmt.Errorf("请将节点配置为 HTTPS 后使用 Agent Shell")
	case session.shellPolicy == nil || !session.shellPolicy.Enabled:
		g.mu.Unlock()
		return "", fmt.Errorf("节点未开启 Agent Shell")
	case session.shellPolicy.AllowlistEnabled != nil && !*session.shellPolicy.AllowlistEnabled:
		g.mu.Unlock()
		return "", fmt.Errorf("该节点未启用命令白名单")
	case !p.ValidLabel(name) || !slices.Contains(session.shellPolicy.Commands, name):
		g.mu.Unlock()
		return "", fmt.Errorf("命令不在节点白名单内")
	case session.shell != nil && session.shell.update.State == p.Running && time.Now().Before(session.shell.expires):
		g.mu.Unlock()
		return "", fmt.Errorf("此节点已有命令正在执行")
	}
	run := &agentShellRun{id: p.ID(), notify: make(chan struct{}, 1), expires: time.Now().Add(150 * time.Second),
		update: p.ShellEvent{State: p.Running}}
	session.shell = run
	g.mu.Unlock()

	if err := agentwire.Send(ctx, session.conn, p.ShellRun, run.id, p.ShellRequest{Name: name}); err != nil {
		g.mu.Lock()
		if session.shell == run {
			session.shell = nil
		}
		g.mu.Unlock()
		return "", err
	}
	return run.id, nil
}

func (g *agentConnections) shellUpdate(session *agentSession, msg p.Envelope) error {
	event, err := p.Decode[p.ShellEvent](msg)
	if err != nil || event.State != p.Running && !p.Terminal(event.State) || len(event.Error) > 16<<10 {
		return fmt.Errorf("无效的 Agent Shell 消息")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	run := session.shell
	if run == nil || run.id != msg.CorrelationID || run.update.State != p.Running {
		return nil
	}
	run.total += len(event.Data)
	if run.total > p.ShellOutputLimit {
		return fmt.Errorf("Agent Shell 输出超过上限")
	}
	run.data.WriteString(event.Data)
	event.Data = ""
	run.update = event
	run.signal()
	return nil
}

// ReadAgentShell 等待新输出，空闲时每 10 秒返回一次。客户端无需定时轮询。
func (s *Studio) ReadAgentShell(ctx context.Context, id, runID string) (p.ShellEvent, error) {
	g := s.agents
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		g.mu.Lock()
		session := g.sessions[id]
		if session == nil || !session.ready || session.shell == nil || session.shell.id != runID {
			g.mu.Unlock()
			return p.ShellEvent{}, fmt.Errorf("Agent Shell 会话已断开")
		}
		run := session.shell
		if run.update.State == p.Running && time.Now().After(run.expires) {
			run.update = p.ShellEvent{State: p.Interrupted, Error: "等待节点返回结果超时"}
		}
		if run.data.Len() > 0 || run.update.State != p.Running {
			event := run.update
			event.Data = run.data.String()
			run.data.Reset()
			if event.State != p.Running {
				session.shell = nil
			}
			g.mu.Unlock()
			return event, nil
		}
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return p.ShellEvent{}, ctx.Err()
		case <-timer.C:
			return p.ShellEvent{State: p.Running}, nil
		case <-run.notify:
		}
	}
}

func (s *Studio) StopAgentShell(ctx context.Context, id, runID string) error {
	g := s.agents
	g.mu.Lock()
	session := g.sessions[id]
	running := session != nil && session.ready && session.shell != nil &&
		session.shell.id == runID && session.shell.update.State == p.Running
	g.mu.Unlock()
	if !running {
		return nil
	}
	return agentwire.Send(ctx, session.conn, p.ShellCancel, runID, struct{}{})
}

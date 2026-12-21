package studio

import (
	"testing"
	"time"

	p "build-studio/pkg/agentprotocol"
)

func TestAgentMonitorHistory(t *testing.T) {
	s := &Studio{}
	s.agents = newAgentConnections(s)
	defer s.agents.close()
	id := p.ID()
	session := &agentSession{ready: true}
	s.agents.sessions[id] = session
	start := time.Now()
	for i := range 150 {
		session.recordSample(p.Health{
			Resources: p.Resources{MemoryAvailable: uint64(i)},
			Host:      &p.HostMetrics{Network: &p.Throughput{Out: float64(i)}},
		}, start.Add(time.Duration(i)*15*time.Second))
	}
	points := s.AgentMonitorHistory(id)
	if len(points) != 121 || points[0].Resources.MemoryAvailable != 29 || points[120].Network.Out != 149 {
		t.Fatalf("unexpected history window: %v", points)
	}
	session.recordSample(p.Health{}, start.Add(2*time.Hour))
	if fresh := s.AgentMonitorHistory(id); len(fresh) != 1 || fresh[0].Network != nil {
		t.Fatalf("legacy heartbeat or expiry failed: %+v", fresh)
	}
	s.agents.sessions[id] = &agentSession{ready: true}
	if len(s.AgentMonitorHistory(id)) != 0 || len(s.AgentMonitorHistory(p.ID())) != 0 {
		t.Fatal("history leaked into another connection")
	}
}

func TestMonitorHeartbeat(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	node, err := s.AddAgent(AgentNodeRequest{ID: p.ID(), Name: "monitor", MaxConcurrency: 2, Enabled: true,
		Address: "https://127.0.0.1:1", Password: s.GenerateAgentPassword()})
	if err != nil {
		t.Fatal(err)
	}
	g := s.agents
	session := &agentSession{ready: true}
	g.mu.Lock()
	g.sessions[node.ID] = session
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.sessions, node.ID)
		g.mu.Unlock()
	}()
	send := func(kind string, payload any) {
		t.Helper()
		msg, err := p.Message(kind, "", payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := g.handle(t.Context(), node.ID, session, msg); err != nil {
			t.Fatal(err)
		}
	}
	res := p.Resources{CPUCount: 4, MemoryTotal: 1024, DiskTotal: 4096}
	send(p.Heartbeat, p.Health{Resources: res, Host: &p.HostMetrics{DiskIO: &p.Throughput{In: 24}, Processes: 12}})
	send(p.ToolReport, p.Capabilities{Resources: res})
	nodes, err := s.Agents()
	if err != nil || len(nodes) != 1 || nodes[0].Health.Host == nil || nodes[0].Health.Host.Processes != 12 {
		t.Fatalf("missing snapshot: %+v, %v", nodes, err)
	}
	if points := s.AgentMonitorHistory(node.ID); len(points) != 1 || points[0].DiskIO.In != 24 {
		t.Fatalf("expected exactly one heartbeat: %+v", points)
	}
	send(p.Heartbeat, p.Health{Resources: res})
	nodes, err = s.Agents()
	if err != nil || nodes[0].Health.Host != nil {
		t.Fatalf("stale snapshot: %+v, %v", nodes, err)
	}
}

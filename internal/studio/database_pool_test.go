package studio

import (
	"context"
	"crypto/tls"
	"testing"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func TestDatabaseOperationCancellation(t *testing.T) {
	ctx, sid := t.Context(), p.ID()
	h := &databaseHandle{pooled: true, active: make(map[string]*databasePending)}
	link := &agentSession{ctx: ctx, databases: map[string]*databaseHandle{sid: h}}
	s := &Studio{agents: &agentConnections{localDB: link}}
	start := func(q p.DBRequest) context.Context {
		t.Helper()
		child, cancel := context.WithCancel(ctx)
		t.Cleanup(cancel)
		work := &databasePending{cancel: cancel}
		if err := h.reserveRun(&q, work); err != nil {
			t.Fatal(err)
		}
		h.active[p.ID()] = work
		return child
	}

	first := p.DBRequest{Action: "query", Lane: "read:1", OperationID: p.ID()}
	second := p.DBRequest{Action: "query", Lane: "pin:2", OperationID: p.ID()}
	a, b := start(first), start(second)
	shared := start(p.DBRequest{Action: "query"})
	if err := h.reserveRun(&first, &databasePending{}); err == nil {
		t.Error("duplicate operation ID accepted")
	}
	control := start(p.DBRequest{Action: "forceOperation", OperationID: first.OperationID})
	if _, _, err := s.beginDatabaseTransfer(ctx, sid, nil); err == nil {
		t.Fatal("file transfer raced active queries")
	}
	if err := s.DatabaseCancel(sid); err == nil {
		t.Fatal("ambiguous cancellation accepted")
	}
	stop := func(id string) {
		t.Helper()
		if _, err := s.DatabaseRun(ctx, sid, p.DBRequest{Action: "cancelOperation", OperationID: id}); err != nil {
			t.Fatal(err)
		}
	}
	stop(p.ID())
	if a.Err() != nil || b.Err() != nil || shared.Err() != nil || control.Err() != nil {
		t.Fatal("a stale cancellation reached a new operation")
	}
	stop(first.OperationID)
	if a.Err() == nil || b.Err() != nil || shared.Err() != nil || control.Err() != nil {
		t.Fatal("cancellation must target exactly one operation")
	}
	clear(h.active)
	_, transfer, err := s.beginDatabaseTransfer(ctx, sid, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer transfer.finish()
	if _, err := s.DatabaseRun(ctx, sid, second); err == nil {
		t.Fatal("query raced file transfer")
	}
}

func TestDatabaseLegacyAgentRouting(t *testing.T) {
	agentID, sid := p.ID(), p.ID()
	client := agentwire.NewClient("https://localhost", agentID, "", nil, tls.Certificate{})
	defer client.Close()
	link := &agentSession{ctx: t.Context(), ready: true, client: client, dbPolicy: &p.DatabasePolicy{Enabled: true}}
	link.last.Store(time.Now().Unix())
	s := &Studio{agents: &agentConnections{sessions: map[string]*agentSession{agentID: link}}}
	endpoint := &agentwire.DatabaseEndpoint{Engine: "postgresql", Pool: p.DBPoolSettings{MaxConnections: 3}}
	open := agentwire.DatabaseRequest{Operation: "open", SessionID: sid, Endpoint: endpoint}
	if _, err := s.reserveDatabase(agentID, "", "", p.ID(), open, &databasePending{}); err != nil {
		t.Fatal(err)
	}
	if endpoint.Pool != (p.DBPoolSettings{}) {
		t.Error("older Agent received unsupported settings")
	}
	h := link.databases[sid]
	clear(h.active)
	for _, req := range []p.DBRequest{{Action: "connections"}, {Action: "query", Lane: "pin:1"}} {
		if err := h.reserveRun(&req, &databasePending{}); err == nil {
			t.Error("silently routed a pooled operation to the legacy connection")
		}
	}
	op := p.ID()
	q := p.DBRequest{Action: "query", Label: "tab 1", OperationID: op}
	work := &databasePending{}
	if err := h.reserveRun(&q, work); err != nil || q.OperationID != "" || q.Label != "" || work.operationID != op {
		t.Fatal("legacy wire request lost its controller cancellation target", err)
	}
	h.active[p.ID()] = work
	if err := h.reserveRun(&q, &databasePending{}); err == nil {
		t.Fatal("legacy Agent accepted concurrent calls")
	}
}

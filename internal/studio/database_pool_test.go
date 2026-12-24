package studio

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

// Exercise both transports without a JDK or external service. A cursor keeps
// its worker while the remaining workspaces rotate through the node budget.
func TestDatabaseWorkspacePressure(t *testing.T) {
	var queries atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			io.WriteString(w, `{"version":{"number":"8.17.3"},"cluster_name":"probe"}`)
		case "/_search":
			queries.Add(1)
			io.WriteString(w, `{"hits":{"hits":[{"v":1},{"v":2}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	address := server.Listener.Addr().(*net.TCPAddr)
	s, node, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, MaxSessions: 2})
	for _, target := range []string{agentruntime.LocalDatabaseID, node} {
		t.Run(target, func(t *testing.T) {
			queries.Store(0)
			limit := 2
			if target == agentruntime.LocalDatabaseID {
				limit = agentruntime.DefaultDatabaseConnections
			}
			run := func(id string, q p.DBRequest) p.DBResponse {
				t.Helper()
				res, err := s.DatabaseRun(t.Context(), id, q)
				if err != nil {
					t.Fatalf("operation %s: %v", q.Action, err)
				}
				return res
			}
			var ids []string
			var cursor p.DBResponse
			for i := range limit + 2 {
				profile, err := s.DatabaseSave(t.Context(), DatabaseSettings{Profile: DatabaseProfile{
					AgentID: target, Name: fmt.Sprintf("pool %d", i), Engine: "elasticsearch", DriverID: "elasticsearch@builtin",
					Host: address.IP.String(), Port: address.Port,
				}})
				if err != nil {
					t.Fatal(err)
				}
				opened, err := s.DatabaseOpen(t.Context(), profile.ID)
				if err != nil {
					t.Fatal(err)
				}
				id := opened.SessionID
				defer s.DatabaseClose(t.Context(), id)
				ids = append(ids, id)
				if i == 0 {
					cursor = run(id, p.DBRequest{Action: "nativeRead", SQL: "GET /_search", Limit: 1})
					m := cursor.Timing
					if m == nil || m.JDBC != nil || m.WorkerUS <= 0 || m.ExecutorUS < m.WorkerUS ||
						(m.RemoteUS > 0) != (target == node) {
						t.Fatalf("unexpected native timing: %+v", m)
					}
					if cursor.Cursor == "" {
						t.Fatal("missing cursor")
					}
				}
			}
			count := 0
			var idle string
			for _, id := range ids {
				conns := run(id, p.DBRequest{Action: "connections"}).Connections
				count += len(conns)
				if len(conns) == 0 {
					idle = id
				}
			}
			if count != limit || idle == "" || idle == ids[0] {
				t.Fatalf("physical connections = %d, expected %d with the original cursor retained", count, limit)
			}
			fresh := run(idle, p.DBRequest{Action: "nativeRead", SQL: "GET /_search"})
			if len(fresh.Rows) != 2 || fresh.WorkerID == cursor.WorkerID {
				t.Fatal("cold workspace failed to resume independently")
			}
			next := run(ids[0], p.DBRequest{Action: "fetch", Cursor: cursor.Cursor})
			if next.WorkerID != cursor.WorkerID || len(next.Rows) != 1 || queries.Load() != 2 {
				t.Fatal("pagination lost or replayed an existing query")
			}
		})
	}
}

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

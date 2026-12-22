package studio

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/dbfile"
	p "build-studio/pkg/agentprotocol"
)

// Set BUILD_STUDIO_DATABASE_TEST to a PostgreSQL or SQL Server fixture.
// No persistent objects: transaction checks use a session-private temp table.
func TestDatabasePoolServer(t *testing.T) {
	cfg := databaseServerFixture(t, "")
	if cfg.ReadOnly || cfg.Probe != "" || (cfg.Engine != "postgresql" && cfg.Engine != "sqlserver") {
		t.Skip("requires writable PostgreSQL or SQL Server")
	}
	for _, kind := range []string{"local", "agent"} {
		t.Run(kind, func(t *testing.T) {
			var s *Studio
			agentID := agentruntime.LocalDatabaseID
			if kind == "agent" {
				s, agentID, _ = databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, MaxSessions: 5})
			} else {
				s, _ = localJDBCStudio(t)
			}
			_, session := connectTestDatabase(t, s, agentID, cfg)
			if !session.Pooled || session.MaxConnections != 5 {
				t.Fatalf("unexpected capabilities: pooled %v, max %d", session.Pooled, session.MaxConnections)
			}
			testLivePool(t, s, session.SessionID, cfg.Engine)
		})
	}
}

func testLivePool(t *testing.T, s *Studio, id, engine string) {
	t.Helper()
	ctx := t.Context()
	sleep := "SELECT pg_sleep(20)"
	temp := "bs_pool_" + p.ID()[:10]
	create := "CREATE TEMP TABLE " + temp + "(id INT)"
	if engine == "sqlserver" {
		sleep = "WAITFOR DELAY '00:00:20'"
		temp = "#" + temp
		create = "CREATE TABLE " + temp + "(id INT)"
	}
	run := func(q p.DBRequest) p.DBResponse {
		t.Helper()
		if q.OperationID == "" {
			q.OperationID = p.ID()
		}
		res, err := s.DatabaseRun(ctx, id, q)
		if err != nil {
			t.Fatalf("%s %s: %v", q.Lane, q.Action, err)
		}
		return res
	}
	call := func(lane, action, sql string) p.DBResponse {
		t.Helper()
		return run(p.DBRequest{Lane: lane, Action: action, SQL: sql, Limit: 2})
	}
	check := func(res p.DBResponse, n int) {
		t.Helper()
		if len(res.Rows) == 0 || res.Rows[0][0] == nil || *res.Rows[0][0] != strconv.Itoa(n) {
			t.Fatalf("wanted %d at start of page: %+v", n, res)
		}
	}
	list := func() []p.DBConnectionInfo { return run(p.DBRequest{Action: "connections"}).Connections }
	connection := func(lane string) p.DBConnectionInfo {
		t.Helper()
		for _, c := range list() {
			if c.Lane == lane {
				return c
			}
		}
		t.Fatalf("missing lane %s", lane)
		return p.DBConnectionInfo{}
	}
	main := connection("")
	if main.ServerID == "" {
		t.Fatal("missing server session ID")
	}
	call("", "query", create)
	call("", "begin", "")
	call("", "query", "INSERT INTO "+temp+" VALUES (1)")
	check(call("", "query", "SELECT COUNT(*) FROM "+temp), 1)
	query := "SELECT 1 AS n UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4 UNION ALL SELECT 5 ORDER BY n"
	a := call("read:A", "query", query)
	b := call("", "query", query)
	if a.InTransaction || !b.InTransaction || a.Cursor == "" || b.Cursor == "" || a.Cursor == b.Cursor {
		t.Fatal("unbound cursor or crossed transaction")
	}
	call("", "rollback", "")
	check(call("", "query", "SELECT COUNT(*) FROM "+temp), 0)
	if _, err := s.DatabaseRun(ctx, id, p.DBRequest{Action: "fetch", Cursor: b.Cursor}); err == nil {
		t.Fatal("rolled back cursor survived")
	}
	// Even with a different lane in the request, only the original worker can page.
	page := run(p.DBRequest{Action: "fetch", Lane: "pin:other", Cursor: a.Cursor, Limit: 2})
	check(page, 3)
	if page.Lane != "read:A" || page.Cursor != a.Cursor {
		t.Fatal("cursor changed owners")
	}
	call("", "begin", "")
	call("", "query", "INSERT INTO "+temp+" VALUES (2)")
	call("", "commit", "")
	check(call("", "query", "SELECT COUNT(*) FROM "+temp), 1)
	t.Log("commit, rollback, session affinity and independent cursor ownership passed")
	type outcome struct {
		res p.DBResponse
		err error
	}
	slow := func(lane string) (string, <-chan outcome) {
		t.Helper()
		op := p.ID()
		done := make(chan outcome, 1)
		go func() {
			res, err := s.DatabaseRun(ctx, id, p.DBRequest{Lane: lane, Action: "query", SQL: sleep, OperationID: op})
			done <- outcome{res, err}
		}()
		wait, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		waitAgent(t, wait, func() bool {
			select {
			case out := <-done:
				t.Fatalf("slow statement finished early: %v", out.err)
			default:
			}
			return slices.ContainsFunc(list(), func(c p.DBConnectionInfo) bool { return c.OperationID == op && c.ElapsedMS >= 150 })
		})
		return op, done
	}
	stop := func(op string, done <-chan outcome, action string) p.DBResponse {
		t.Helper()
		run(p.DBRequest{Action: action, OperationID: op})
		select {
		case out := <-done:
			if out.err == nil {
				t.Fatal("operation not interrupted")
			}
			return out.res
		case <-time.After(14 * time.Second):
			t.Fatal("stop timed out")
		}
		return p.DBResponse{}
	}
	op, done := slow("pin:B")
	pinned := connection("pin:B")
	if pinned.ServerID == main.ServerID {
		t.Fatal("pinned connection shares main")
	}
	check(call("", "query", "SELECT 33"), 33)
	call("meta", "schemas", "")
	browse := p.DBRequest{Action: "browse", Lane: "read:table", Limit: 2, Schema: "pg_catalog", Table: "pg_class",
		SQL: "SELECT \"oid\" FROM \"pg_catalog\".\"pg_class\"\nORDER BY \"oid\""}
	if engine == "sqlserver" {
		browse.Schema, browse.Table = "sys", "all_objects"
		browse.SQL = "SELECT [object_id] FROM [sys].[all_objects]\nORDER BY [object_id]"
	}
	first := run(browse)
	second := run(p.DBRequest{Action: "fetch", Cursor: first.Cursor, Limit: 3})
	if len(first.Rows) != 2 || len(second.Rows) != 3 || *first.Rows[1][0] == *second.Rows[0][0] || first.WorkerID != second.WorkerID {
		t.Fatal("table page size or worker changed unexpectedly")
	}
	run(p.DBRequest{Action: "release", Cursor: second.Cursor})
	last := run(p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 2})
	check(last, 5)
	if last.More || last.Cursor != "" {
		t.Fatal("cursor leak")
	}
	if stop(op, done, "cancelOperation").Lost || connection("pin:B").ServerID != pinned.ServerID {
		t.Fatal("soft cancellation dropped connection")
	}
	check(call("pin:B", "query", "SELECT 66"), 66)
	t.Log("concurrent metadata, main query, final page and precise cancellation passed")
	call("", "begin", "")
	op, done = slow("")
	if res := stop(op, done, "cancelOperation"); res.Lost || !res.InTransaction {
		t.Fatalf("cancellation lost active transaction: %+v", res)
	}
	call("", "rollback", "")
	check(call("", "query", "SELECT COUNT(*) FROM "+temp), 1)
	other := call("read:A", "query", query)
	call("pin:B", "begin", "")
	call("pin:B", "query", create)
	call("pin:B", "query", "INSERT INTO "+temp+" VALUES(3),(4)")
	export := DatabaseExport{SessionID: id, SQL: "SELECT id FROM " + temp, Lane: "pin:B", WorkerID: pinned.WorkerID, Options: dbfile.Options{Format: "csv", Header: true}}
	if result, err := s.DatabaseExport(ctx, filepath.Join(t.TempDir(), "private.csv"), export, nil); err != nil || result.Rows != 2 || !result.InTransaction {
		t.Fatalf("private transaction export: %+v %v", result, err)
	}
	op, done = slow("pin:B")
	if res := stop(op, done, "forceOperation"); !res.Lost || !res.TransactionLost {
		t.Fatalf("missing transaction loss: %+v", res)
	}
	if res, err := s.DatabaseRun(ctx, id, p.DBRequest{Action: "query", Lane: "pin:B", SQL: "SELECT 1"}); err == nil || !res.TransactionLost {
		t.Fatal("lost transaction was silently replaced")
	}
	call("pin:B", "resetLane", "")
	check(call("pin:B", "query", "SELECT 22"), 22)
	if _, err := s.DatabaseExport(ctx, filepath.Join(t.TempDir(), "expired.csv"), export, nil); err == nil {
		t.Fatal("export crossed physical connections")
	}
	call("pin:B", "releaseLane", "")
	check(run(p.DBRequest{Action: "fetch", Cursor: other.Cursor, Limit: 1}), 3)
	run(p.DBRequest{Action: "release", Cursor: other.Cursor})
	if connection("").WorkerID != main.WorkerID {
		t.Fatal("unrelated main connection recycled")
	}
	op, done = slow("")
	if res := stop(op, done, "forceOperation"); !res.Lost || res.TransactionLost {
		t.Fatal("expected isolated main connection loss")
	}
	check(call("", "query", "SELECT 99"), 99)
	if connection("").WorkerID == main.WorkerID {
		t.Fatal("dead process reused")
	}
	run(p.DBRequest{Action: "query", SQL: create, Sticky: true})
	op, done = slow("")
	if res := stop(op, done, "forceOperation"); !res.ResetRequired {
		t.Fatal("lost session context was silently replaced")
	}
	if res, err := s.DatabaseRun(ctx, id, p.DBRequest{Action: "query", SQL: "SELECT 1"}); err == nil || !res.ResetRequired {
		t.Fatal("sticky session did not block")
	}
	call("", "resetLane", "")
	check(call("", "query", "SELECT 100"), 100)
	t.Log("force-stop, lost transaction block, cursor isolation and on-demand reconnect passed")
}

// Regression for a driver that finishes cancellation after the old 1.5s
// deadline. A blocking Java function ignores Statement.cancel until it returns.
func TestDatabasePoolCancellationGrace(t *testing.T) {
	s, _ := localJDBCStudio(t)
	ctx := t.Context()
	_, session := connectTestDatabase(t, s, agentruntime.LocalDatabaseID, databaseServerSpec{
		Engine: "h2", Database: ":memory:", User: "sa", Password: p.ID(),
	})
	run := func(sql string) p.DBResponse {
		t.Helper()
		res, err := s.DatabaseRun(ctx, session.SessionID, p.DBRequest{Action: "query", SQL: sql})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	before := run("CREATE ALIAS PAUSE_MS FOR \"java.lang.Thread.sleep(long)\"")
	cancelCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	res, err := s.DatabaseRun(cancelCtx, session.SessionID, p.DBRequest{Action: "query", SQL: "CALL PAUSE_MS(2400)"})
	if err == nil || res.Lost || run("SELECT 1").WorkerID != before.WorkerID {
		t.Fatalf("delayed cancellation lost connection: %+v %v", res, err)
	}
}

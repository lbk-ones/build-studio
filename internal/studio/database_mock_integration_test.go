package studio

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	p "build-studio/pkg/agentprotocol"
)

// Opt in separately from ordinary JDBC smoke tests. Both paths use fresh
// per-test H2 files and real JVMs. No server profile or external table is used.
func TestDatabaseMockH2(t *testing.T) {
	if os.Getenv("BUILD_STUDIO_DATABASE_MOCK_E2E") != "1" {
		t.Skip("set BUILD_STUDIO_DATABASE_MOCK_E2E=1 for the million-row H2 tests")
	}
	t.Setenv("BUILD_STUDIO_DATABASE_E2E", "1")
	t.Run("local", func(t *testing.T) {
		s, _ := localJDBCStudio(t)
		testDatabaseMock(t, s, agentruntime.LocalDatabaseID, 2_000_000)
	})
	t.Run("agent", func(t *testing.T) {
		s, id, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, FileAccess: true})
		testDatabaseMock(t, s, id, 1_000_000)
	})
}

func testDatabaseMock(t *testing.T, s *Studio, route string, total int) {
	ctx := t.Context()
	profile, conn := connectTestDatabase(t, s, route, databaseServerSpec{
		Engine: "h2", Database: "mock-test", User: "sa", Password: p.ID(),
	})
	sid := conn.SessionID
	run := func(action, sql string) p.DBResponse {
		t.Helper()
		out, err := s.DatabaseRun(ctx, sid, p.DBRequest{Action: action, SQL: sql})
		if err != nil {
			t.Fatal(action, err)
		}
		return out
	}
	run("query", "CREATE TABLE MOCK_DATA (ID BIGINT PRIMARY KEY, LABEL VARCHAR(30) NOT NULL, PRICE DECIMAL(10,2), AUTO_ID BIGINT GENERATED ALWAYS AS IDENTITY)")
	run("query", `CREATE TABLE MOCK_TYPES (
		K UUID PRIMARY KEY, FULL_NAME VARCHAR(10), EMAIL VARCHAR(40), PHONE VARCHAR(11),
		FLAG BOOLEAN, D DATE, T TIME, CREATED TIMESTAMP, ZONED TIMESTAMP WITH TIME ZONE,
		FIXED VARCHAR(60), OPT INTEGER, QTY INT, N INT DEFAULT 3 NOT NULL)`)
	const literal = "x'); DELETE FROM MOCK_TYPES; --"
	typed := DatabaseMock{
		SessionID: sid, Table: p.DBObject{Schema: "PUBLIC", Name: "MOCK_TYPES", Type: "TABLE"},
		Confirmed: true, Rows: 5, Mode: "atomic",
		Columns: []DatabaseMockColumn{
			{"K", "uuid", ""}, {"FULL_NAME", "name", ""}, {"EMAIL", "email", ""}, {"PHONE", "phone", ""},
			{"FLAG", "boolean", ""}, {"D", "date", ""}, {"T", "time", ""}, {"CREATED", "datetime", ""}, {"ZONED", "datetime", ""},
			{"FIXED", "constant", literal}, {"OPT", "null", ""}, {"QTY", "integer", "10,20"},
		},
	}
	if progress, err := s.DatabaseMock(ctx, typed, nil); err != nil || progress.Rows != 5 || progress.Outcome != "committed" {
		t.Fatal("typed insert", progress, err)
	}
	typedResult := run("query", "SELECT FIXED, N FROM MOCK_TYPES WHERE OPT IS NULL AND QTY BETWEEN 10 AND 20")
	if len(typedResult.Rows) != 5 || cellAt(typedResult, 0, 0) != literal || cellAt(typedResult, 0, 1) != "3" {
		t.Fatal("typed values, SQL NULL or default changed")
	}
	req := DatabaseMock{
		SessionID: sid, Table: p.DBObject{Schema: "PUBLIC", Name: "MOCK_DATA", Type: "TABLE"},
		Rows: total, Mode: "batch", Seed: 123456,
		Columns: []DatabaseMockColumn{{"ID", "sequence", ""}, {"LABEL", "text", "名称-"}, {"PRICE", "decimal", "-10,20"}},
	}
	count := func(n int) {
		t.Helper()
		if got := cellAt(run("query", "SELECT COUNT(*) FROM MOCK_DATA"), 0, 0); got != strconv.Itoa(n) {
			t.Fatalf("expected %d rows, found %s", n, got)
		}
	}
	preview, err := s.DatabaseMockPreview(ctx, req)
	if err != nil || len(preview.Rows) != 5 || *preview.Rows[0][1] != "名称-1" {
		t.Fatal(preview, err)
	}
	if result, err := s.DatabaseMock(ctx, req, nil); err == nil || result.Status != "failed" || result.Outcome != "none" {
		t.Fatal("accepted unconfirmed insert", result, err)
	}
	count(0)
	req.Confirmed = true
	bad := req
	bad.Columns = []DatabaseMockColumn{{"AUTO_ID", "sequence", ""}}
	if _, err = s.DatabaseMock(ctx, bad, nil); err == nil {
		t.Fatal("accepted identity column")
	}
	run("begin", "")
	if _, err = s.DatabaseMock(ctx, req, nil); err == nil {
		t.Fatal("overwrote existing transaction")
	}
	current := req
	current.Rows, current.Mode = 3, "current"
	if progress, err := s.DatabaseMock(ctx, current, nil); err != nil || !progress.InTransaction || progress.Outcome != "pending" {
		t.Fatal("transaction ownership", progress, err)
	}
	count(3)
	run("rollback", "")
	count(0)
	for _, mode := range []string{"atomic", "batch"} {
		short := req
		short.Mode, short.BatchSize = mode, 10
		var last DatabaseFileProgress
		progress, err := s.DatabaseMock(ctx, short, func(p DatabaseFileProgress) {
			last = p
			if p.Status == "running" && p.Rows > 0 {
				s.DatabaseStopTransfer(sid)
			}
		})
		if !errors.Is(err, context.Canceled) || progress.Rows != 10 || progress.Status != "cancelled" || progress != last {
			t.Fatal("wrong cancellation result", progress, last, err)
		}
		if mode == "atomic" {
			if progress.InTransaction || progress.Outcome != "rolledBack" {
				t.Fatal("atomic cancel", progress)
			}
			count(0)
		} else {
			if progress.Outcome != "partial" {
				t.Fatal("committed rows hidden", progress)
			}
			count(10)
		}
	}
	// A late duplicate key must be a failure, not a cancellation.
	conflict := req
	conflict.Mode, conflict.Rows, conflict.BatchSize = "atomic", 6, 3
	conflict.Columns = append([]DatabaseMockColumn(nil), req.Columns...)
	conflict.Columns[0].Value = "-2"
	progress, err := s.DatabaseMock(ctx, conflict, nil)
	if err == nil || progress.Status != "failed" || progress.Outcome != "rolledBack" || progress.Rows != 3 || !strings.Contains(progress.Message, "4 至 6") {
		t.Fatal("late failure", progress, err)
	}
	count(10)
	run("query", "TRUNCATE TABLE MOCK_DATA")
	start := time.Now()
	updates := 0
	var last DatabaseFileProgress
	progress, err = s.DatabaseMock(ctx, req, func(p DatabaseFileProgress) {
		if p.Rows < last.Rows || p.SessionID != sid {
			t.Fatalf("invalid progress %+v", p)
		}
		updates++
		last = p
	})
	if err != nil || progress.Status != "completed" || progress.Outcome != "committed" || progress.Rows != int64(total) || progress != last || updates < 2 {
		t.Fatal("bulk mock", progress, updates, err)
	}
	t.Logf("inserted %d rows in %s, %d progress events", total, time.Since(start).Round(time.Millisecond), updates)
	count(total)
	first := run("query", "SELECT ID, LABEL, PRICE FROM MOCK_DATA WHERE ID <= 5 ORDER BY ID")
	for i, row := range preview.Rows {
		for j, value := range row {
			if cellAt(first, i, j) != *value {
				t.Fatalf("preview mismatch at %d,%d: %s vs %s", i, j, cellAt(first, i, j), *value)
			}
		}
	}
	if lastLabel := cellAt(run("query", "SELECT LABEL FROM MOCK_DATA ORDER BY ID DESC LIMIT 1"), 0, 0); lastLabel != "名称-"+strconv.Itoa(total) {
		t.Fatal("wrong final row", lastLabel)
	}
	if err := s.DatabaseClose(ctx, sid); err != nil {
		t.Fatal(err)
	}
	profile.ReadOnly = true
	if _, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: profile}); err != nil {
		t.Fatal(err)
	}
	ro, err := s.DatabaseOpen(ctx, profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DatabaseClose(ctx, ro.SessionID)
	req.SessionID, req.Rows = ro.SessionID, 1
	if result, err := s.DatabaseMock(ctx, req, nil); err == nil || result.Outcome != "none" || !strings.Contains(result.Message, "只读") {
		t.Fatal("read-only request", result, err)
	}
}

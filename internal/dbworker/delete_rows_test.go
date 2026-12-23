package dbworker

import (
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

func testDeleteRows(t *testing.T, s *Session) {
	query := func(sql string) p.DBResponse {
		t.Helper()
		return run(t, s, p.DBRequest{Action: "query", SQL: sql})
	}
	query(`CREATE TABLE "grid_rows" ("id" INT PRIMARY KEY, "label" VARCHAR(30))`)
	query(`INSERT INTO "grid_rows" VALUES (1,NULL),(2,'keep'),(3,'remove')`)
	check := func(ids string) {
		t.Helper()
		rows := query(`SELECT "id" FROM "grid_rows" ORDER BY "id"`).Rows
		var actual string
		for _, row := range rows {
			actual += *row[0]
		}
		if actual != ids {
			t.Fatalf("expected rows %s, got %s", ids, actual)
		}
	}
	req := p.DBRequest{
		Action: "deleteRows", Table: "grid_rows",
		SQL:        `DELETE FROM "grid_rows" WHERE "id" = ? AND ("label" = ? OR ("label" IS NULL AND ? = 1))`,
		ParamTypes: []string{"INTEGER", "VARCHAR", "INTEGER"},
		Batch:      [][]*string{{val("1"), nil, val("1")}, {val("3"), val("remove"), val("0")}},
	}
	if s.engine == "sqlite" {
		req.SQL = strings.ReplaceAll(req.SQL, `"`, "`")
	}
	conflict := func(tx bool) {
		t.Helper()
		bad := req
		bad.Batch = [][]*string{req.Batch[0], {val("3"), val("stale"), val("0")}}
		r, err := s.Call(t.Context(), bad)
		if err == nil || r.SQLState != "40001" || r.InTransaction != tx {
			t.Fatalf("expected a conflict with transaction=%v: %v %+v", tx, err, r)
		}
	}
	apply := func(tx bool) {
		t.Helper()
		if r := run(t, s, req); r.Affected != 2 || r.InTransaction != tx {
			t.Fatalf("unexpected delete result: %+v", r)
		}
	}
	// The update count is verified even if a stale definition no longer
	// uniquely identifies records. Do not commit any such match.
	ambiguous := req
	ambiguous.SQL = strings.Split(req.SQL, " WHERE ")[0] + " WHERE 1 = ?"
	ambiguous.ParamTypes = []string{"INTEGER"}
	ambiguous.Batch = [][]*string{{val("1")}, {val("1")}}
	if got, err := s.Call(t.Context(), ambiguous); err == nil || got.SQLState != "40001" {
		t.Fatalf("multi-match delete accepted: %v %+v", err, got)
	}
	check("123")
	mismatch := req
	mismatch.Table = "another_table"
	if _, err := s.Call(t.Context(), mismatch); err == nil {
		t.Fatal("delete statement did not match the expected table")
	}
	check("123")
	conflict(false)
	check("123")
	run(t, s, p.DBRequest{Action: "begin"})
	query(`INSERT INTO "grid_rows" VALUES (4,'pending')`)
	conflict(true)
	check("1234") // Only the failed operation was rolled back.
	apply(true)
	check("24")
	run(t, s, p.DBRequest{Action: "rollback"})
	check("123")
	apply(false)
	check("2")
}

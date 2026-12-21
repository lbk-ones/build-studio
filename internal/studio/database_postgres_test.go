package studio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"build-studio/internal/dbfile"
	p "build-studio/pkg/agentprotocol"
)

// The worker tests check catalog reconstruction and cursor behavior in detail.
// Exercise the additional file, wire, per-session and TLS behavior here.
func TestDatabasePostgreSQLNative(t *testing.T) {
	d, cfg := openNativeDatabase(t, "postgresql")
	if cfg.SSL {
		d.check("SELECT ssl::text FROM pg_catalog.pg_stat_ssl WHERE pid=pg_backend_pid()", "true")
		bad, err := GenerateAgentCertificate(cfg.Host, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		profiles, err := d.s.DatabaseProfiles()
		if err != nil || len(profiles) != 2 {
			t.Fatal("test profiles", err)
		}
		profile := profiles[0]
		profile.ID = ""
		profile.TrustedCertificate = bad.PEM
		if _, err := d.s.DatabaseTest(t.Context(), DatabaseSettings{Profile: profile, Password: cfg.Password}); err == nil {
			t.Fatal("trusted an unrelated TLS certificate")
		}
		t.Log("pg_stat_ssl confirms TLS and an unrelated PEM was rejected")
	}
	d.check("SHOW transaction_read_only", "on")
	schema := "bs_pg_" + p.ID()[:10]
	d.create("CREATE SCHEMA "+schema, "DROP SCHEMA "+schema)
	r := d.exec("SET search_path TO " + schema + ", public")
	if r.Schema != schema {
		t.Fatalf("current schema = %q", r.Schema)
	}
	table := schema + `."订单_Items"`
	d.create("CREATE TABLE "+table+` (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  trace uuid UNIQUE NOT NULL, payload jsonb, labels text[], balance numeric(30,10),
  raw_data bytea, placed_at timestamptz,
  region text GENERATED ALWAYS AS (payload->>'region') STORED
)`, "DROP TABLE "+table)
	d.exec("CREATE INDEX idx_items ON " + table + " USING gin (payload)")
	d.exec("COMMENT ON COLUMN " + table + ".region IS '区域;自动生成'")
	d.exec("DO $block$ BEGIN PERFORM 'a;b'; PERFORM 1; END; $block$;")
	objects := d.call(d.reader.SessionID, p.DBRequest{Action: "tables", Catalog: d.reader.Catalog, Schema: schema, Search: "_items"})
	if len(objects.Objects) != 1 || objects.Objects[0].Name != "订单_Items" {
		t.Fatalf("table lookup: %+v", objects.Objects)
	}
	obj := objects.Objects[0]
	for _, kind := range []string{"TABLE", "VIEW", "INDEX", "SEQUENCE", "FUNCTION", "PROCEDURE", "TRIGGER"} {
		action := "objects"
		if kind == "TABLE" || kind == "VIEW" {
			action = "tables"
		}
		folder := d.call(d.reader.SessionID, p.DBRequest{Action: action, Schema: schema, ObjectType: kind})
		if kind == "TABLE" && len(folder.Objects) != 1 || kind == "VIEW" && len(folder.Objects) != 0 ||
			kind == "INDEX" && len(folder.Objects) == 0 {
			t.Fatalf("unexpected %s folder: %+v", kind, folder.Objects)
		}
	}
	q := p.DBRequest{Action: "describe", Table: obj.Name, Catalog: obj.Catalog, Schema: obj.Schema, ObjectType: obj.Type}
	meta := d.call(d.reader.SessionID, q)
	if len(meta.Columns) != 8 || !meta.Columns[0].Generated || !meta.Columns[7].Generated || meta.Columns[7].Comment != "区域;自动生成" {
		t.Fatalf("identity or generated columns: %+v", meta.Columns)
	}
	q.Action = "ddl"
	result := d.call(d.reader.SessionID, q)
	if result.NativeDDL || !strings.Contains(result.DDL, "USING gin") || !strings.Contains(result.DDL, "GENERATED ALWAYS AS IDENTITY") ||
		!strings.Contains(result.DDL, "区域;自动生成") {
		t.Fatal("unexpected table DDL", result.DDL)
	}
	d.denied("WITH changed AS (DELETE FROM " + table + " RETURNING id) SELECT * FROM changed")
	d.denied("INSERT INTO " + table + " DEFAULT VALUES")
	path := filepath.Join(t.TempDir(), "data.json")
	opt := dbfile.Options{Format: "json"}
	if err := os.WriteFile(path, []byte(`[{"trace":"12345678-1234-5678-abcd-0123456789ab","payload":"{\"region\": \"华北\", \"n\": 9223372036854775808}","labels":"{\"a,b\",客户}","balance":"12345678901234567890.1234567891","raw_data":"0x00ff42","placed_at":"2026-12-20 10:23:45.123456+08"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	src, preview, err := PreviewDatabaseFile(path, opt)
	if err != nil {
		t.Fatal(err)
	}
	progress, err := d.s.DatabaseImport(t.Context(), src, DatabaseImport{SessionID: d.writable.SessionID, Table: obj, Mode: "atomic", Mapping: preview.Columns}, nil)
	if err != nil || progress.Rows != 1 {
		t.Fatal("typed import", progress, err)
	}
	d.check(`SELECT concat_ws('|',id,trace,payload->>'n',region,labels[1],labels[2],balance,encode(raw_data,'hex'),placed_at AT TIME ZONE 'UTC') FROM `+table,
		"1|12345678-1234-5678-abcd-0123456789ab|9223372036854775808|华北|a,b|客户|12345678901234567890.1234567891|00ff42|2026-12-20 02:23:45.123456")
	changed := d.exec("UPDATE " + table + ` SET payload=jsonb_set(payload,'{region}','"华南"') WHERE id=1 RETURNING region`)
	if cellAt(changed, 0, 0) != "华南" {
		t.Fatal("missing UPDATE RETURNING data")
	}
	t.Log("schema selection, dollar-quoted block, identity, generated column, GIN, JSONB, UUID, array, decimal, BYTEA, TIMESTAMPTZ and RETURNING passed")

	// Use the same real table for both exports and for a double-click in the
	// object browser. Its unbounded result exceeds pgJDBC's auto-commit budget.
	name, large := postgresBrowseRequest(d, schema, "Browse_数据", "TABLE", 200)
	d.create("CREATE TABLE "+name+" (n int PRIMARY KEY, label text NOT NULL)", "DROP TABLE "+name)
	d.exec("INSERT INTO " + name + " SELECT n,repeat('a',1024) FROM generate_series(1,36000) AS n")
	source := large.SQL + " ORDER BY n"
	d.call(d.reader.SessionID, p.DBRequest{Action: "begin"})
	out := filepath.Join(t.TempDir(), "large.csv")
	export, err := d.s.DatabaseExport(t.Context(), out, DatabaseExport{SessionID: d.reader.SessionID,
		SQL: source, Options: dbfile.Options{Format: "csv", Header: true}}, nil)
	d.call(d.reader.SessionID, p.DBRequest{Action: "rollback"})
	if err != nil || export.Rows != 36000 || !export.InTransaction {
		t.Fatal("cursor export", export, err)
	}
	fi, err := os.Stat(out)
	if err != nil || fi.Size() < 36000*1024 {
		t.Fatal("incomplete data file", err)
	}
	t.Logf("streamed %d rows / %d bytes in %d ms in a read-only transaction", export.Rows, fi.Size(), export.ElapsedMS)
	verifyPostgresAutoExport(t, d, out, source, fi.Size())
	verifyPostgresBrowse(t, d, large, name)
}

// Match the qualified, quoted SQL sent by the table tab. In particular the
// first page has neither a SQL LIMIT nor client-generated ordering.
func postgresBrowseRequest(d *nativeDatabase, schema, name, kind string, limit int) (string, p.DBRequest) {
	quoted := `"` + schema + `"."` + strings.ReplaceAll(name, `"`, `""`) + `"`
	return quoted, p.DBRequest{Action: "browse", Catalog: d.reader.Catalog, Schema: schema,
		Table: name, ObjectType: kind, SQL: "SELECT * FROM " + quoted, Limit: limit}
}

func verifyPostgresBrowse(t *testing.T, d *nativeDatabase, q p.DBRequest, name string) {
	t.Helper()
	rw, ro := d.writable.SessionID, d.reader.SessionID
	fetch := func(id, cursor string, limit int) p.DBResponse {
		t.Helper()
		return d.call(id, p.DBRequest{Action: "fetch", Cursor: cursor, Limit: limit})
	}
	reject := func(id string, req p.DBRequest, inTransaction bool) p.DBResponse {
		t.Helper()
		r, err := d.s.DatabaseRun(t.Context(), id, req)
		if err == nil || r.InTransaction != inTransaction {
			t.Fatalf("expected %s to fail, transaction=%v, got %v (%v)", req.Action, inTransaction, r.InTransaction, err)
		}
		return r
	}
	pid, err := strconv.Atoi(cellAt(d.exec("SELECT pg_backend_pid()"), 0, 0))
	if err != nil {
		t.Fatal("missing PostgreSQL session", err)
	}
	// Observe from a different connection before issuing any follow-up request
	// that could conceal a leaked private read-only transaction.
	idle := func() {
		t.Helper()
		d.check("SELECT (xact_start IS NULL)::text FROM pg_catalog.pg_stat_activity WHERE pid="+strconv.Itoa(pid), "true")
	}
	saved := d.call(rw, p.DBRequest{Action: "query", SQL: "SELECT n FROM generate_series(1,5) n", Limit: 2})
	first := d.call(rw, q)
	if first.SessionID != rw || first.ReadOnly || first.InTransaction || !first.More || first.Cursor == "" ||
		len(first.Rows) != q.Limit || len(first.Columns) != 2 || cellAt(first, 0, 0) != "1" ||
		cellAt(first, 199, 0) != "200" || len(cellAt(first, 0, 1)) != 1024 {
		t.Fatalf("unexpected first browse page: rows=%d, more=%t, message=%q", len(first.Rows), first.More, first.Message)
	}
	idle()
	reject(ro, p.DBRequest{Action: "fetch", Cursor: first.Cursor}, false)
	if next := fetch(rw, saved.Cursor, 10); next.More || len(next.Rows) != 3 || cellAt(next, 0, 0) != "3" {
		t.Fatal("browse disturbed an existing editor cursor")
	}
	d.exec("UPDATE " + name + " SET label='new value' WHERE n=201")
	d.check("SELECT label FROM "+name+" WHERE n=201", "new value")
	next := fetch(rw, first.Cursor, 7)
	if next.InTransaction || !next.More || len(next.Rows) != 7 || cellAt(next, 0, 0) != "201" ||
		cellAt(next, 0, 1) != "new value" || cellAt(next, 6, 0) != "207" {
		t.Fatal("next page failed to resume from the last displayed key or returned a stale snapshot")
	}
	idle()
	d.call(rw, p.DBRequest{Action: "release", Cursor: next.Cursor})
	reject(rw, p.DBRequest{Action: "fetch", Cursor: next.Cursor}, false)

	// The wire's byte cap can stop a page before the requested row count.
	// A lookahead row must not become the continuation key.
	d.exec("UPDATE " + name + " SET label=repeat('x',60000) WHERE n<=60")
	wide := d.call(ro, q)
	n := len(wide.Rows)
	if n == 0 || n >= 60 || !wide.ReadOnly || wide.InTransaction || wide.Truncated || !wide.More ||
		wide.Cursor == "" || cellAt(wide, n-1, 0) != strconv.Itoa(n) {
		t.Fatalf("expected a byte-limited read-only page, got %d rows", n)
	}
	resumed := fetch(ro, wide.Cursor, 2)
	if !resumed.ReadOnly || !resumed.More || len(resumed.Rows) != 2 || cellAt(resumed, 0, 0) != strconv.Itoa(n+1) {
		t.Fatal("byte-limited page skipped or repeated a row")
	}
	t.Logf("36,000-row table: automatic paging, concurrent editor, writes and a byte-limited page of %d rows passed", n)

	// A narrow first network fetch must not trick adaptive fetching into
	// preloading a large group of very wide rows before the UI gets a page.
	d.exec("UPDATE " + name + " SET label=CASE WHEN n<=16 THEN 'short' ELSE repeat('y',393216) END WHERE n<=180")
	mixed := d.call(rw, q)
	if !mixed.Truncated || !mixed.More || len(mixed.Rows) <= 16 || len(mixed.Rows) >= 180 {
		t.Fatalf("expected a partial page with visibly truncated large cells, got %d rows", len(mixed.Rows))
	}
	later := fetch(rw, mixed.Cursor, 5)
	if !later.Truncated || cellAt(later, 0, 0) != strconv.Itoa(len(mixed.Rows)+1) {
		t.Fatal("resuming after large cells dropped a key")
	}
	d.call(rw, p.DBRequest{Action: "release", Cursor: later.Cursor})
	idle()

	// Keyless objects continue by offset, with a warning about unstable order.
	for _, kind := range []string{"TABLE", "VIEW"} {
		quoted, preview := postgresBrowseRequest(d, q.Schema, "preview_"+kind, kind, 2)
		if kind == "VIEW" {
			d.create("CREATE VIEW "+quoted+" AS SELECT n,current_setting('transaction_read_only') FROM "+name,
				"DROP VIEW "+quoted)
		} else {
			d.create("CREATE TABLE "+quoted+" AS SELECT n FROM "+name+" WHERE n<=3", "DROP TABLE "+quoted)
		}
		page := d.call(rw, preview)
		if len(page.Rows) != 2 || page.InTransaction || !page.More || page.Cursor == "" || strings.TrimSpace(page.Message) == "" {
			t.Fatalf("missing bounded preview for %s: %d rows, more=%t, message=%q", kind, len(page.Rows), page.More, page.Message)
		}
		if kind == "VIEW" && cellAt(page, 0, 1) != "on" {
			t.Fatal("writable session browsed a view outside a read-only transaction")
		}
		next := fetch(rw, page.Cursor, 2)
		if len(next.Rows) == 0 || next.InTransaction || (kind == "TABLE" && (len(next.Rows) != 1 || next.More)) {
			t.Fatalf("unexpected continuation for %s", kind)
		}
		if next.More {
			d.call(rw, p.DBRequest{Action: "release", Cursor: next.Cursor})
		}
	}

	filtered := q
	filtered.Limit = 2
	filtered.SQL += "\nWHERE n <= 6 AND jsonb_build_object('n', n) ? 'n'\nORDER BY n % 2 DESC"
	page := d.call(rw, filtered)
	for i, keys := range [][2]string{{"1", "3"}, {"5", "2"}, {"4", "6"}} {
		if i != 0 {
			page = fetch(rw, page.Cursor, 2)
		}
		if len(page.Rows) != 2 || page.More != (i < 2) || cellAt(page, 0, 0) != keys[0] || cellAt(page, 1, 0) != keys[1] {
			t.Fatalf("wrong order for tied values on filtered page %d: %q, %q", i+1, cellAt(page, 0, 0), cellAt(page, 1, 0))
		}
	}

	failed := q
	other := q
	other.Catalog += "_other"
	reject(rw, other, false)
	other = q
	other.Schema = ""
	other.SQL = `SELECT * FROM "Browse_数据"`
	reject(rw, other, false)
	failed.SQL += "\nWHERE 1/0=1"
	if r := reject(rw, failed, false); r.SQLState != "22012" {
		t.Fatalf("server error lost: %q %s", r.SQLState, r.Error)
	}
	idle()
	for _, sql := range []string{"DELETE FROM " + name + " WHERE false", q.SQL + "; SELECT 2", q.SQL + " FOR UPDATE"} {
		failed.SQL = sql
		reject(rw, failed, false)
	}
	if cellAt(d.exec("SHOW transaction_read_only"), 0, 0) != "off" {
		t.Fatal("failed browse left session read-only")
	}
	verifyPostgresCompositeBrowse(t, d, q.Schema)
	// Switching transaction mode invalidates a saved browse continuation.
	func() {
		d.call(ro, p.DBRequest{Action: "begin"})
		defer d.call(ro, p.DBRequest{Action: "rollback"})
		reject(ro, p.DBRequest{Action: "fetch", Cursor: resumed.Cursor}, true)
		reject(ro, q, true)
		tx := d.call(ro, p.DBRequest{Action: "query", SQL: q.SQL + " ORDER BY n", Limit: 2})
		if !tx.InTransaction || !tx.More || len(tx.Rows) != 2 {
			t.Fatal("browse rejection prevented ordinary transactional query")
		}
	}()
	d.check("SHOW transaction_read_only", "on")
	t.Log("PostgreSQL read-only previews, ordered filters, error recovery and explicit transactions passed")
}

func verifyPostgresCompositeBrowse(t *testing.T, d *nativeDatabase, schema string) {
	t.Helper()
	// The physical column order is deliberately opposite to the PK order.
	// Adjacent 64-bit keys may not be rounded through a JavaScript number.
	name, q := postgresBrowseRequest(d, schema, `Order"_复合`, "TABLE", 2)
	d.create("CREATE TABLE "+name+` (part int, "客户""Id" bigint, CONSTRAINT original_pk PRIMARY KEY ("客户""Id",part))`, "DROP TABLE "+name)
	const a, b = "9007199254740992", "9007199254740993"
	d.exec("INSERT INTO " + name + ` VALUES
		(3,9007199254740993),(2,9007199254740992),(1,9007199254740993),
		(1,9007199254740992),(2,9007199254740993),(3,9007199254740992)`)
	read := func(req p.DBRequest, more bool, expected ...string) p.DBRequest {
		t.Helper()
		res := d.call(d.reader.SessionID, req)
		if res.More != more || (res.Cursor != "") != more || !res.ReadOnly || res.InTransaction || len(res.Rows) != len(expected) {
			t.Fatalf("incorrect composite page state: rows=%d, more=%t, message=%q", len(res.Rows), res.More, res.Message)
		}
		for i, want := range expected {
			if got := cellAt(res, i, 1) + "/" + cellAt(res, i, 0); got != want {
				t.Fatalf("composite key %d: got %q want %q", i, got, want)
			}
		}
		return p.DBRequest{Action: "fetch", Cursor: res.Cursor, Limit: q.Limit}
	}
	next := read(q, true, a+"/1", a+"/2")
	// Insertion before the initial page would make an OFFSET reader repeat
	// the last key. Deleting both the new row and the next anchor then causes
	// an OFFSET reader to skip a key and a lookup-by-anchor reader to stall.
	d.exec("INSERT INTO " + name + " VALUES(0," + a + ")")
	next = read(next, true, a+"/3", b+"/1")
	d.exec("DELETE FROM " + name + ` WHERE part=0 OR (part=1 AND "客户""Id"=` + b + ")")
	read(next, false, b+"/2", b+"/3")
	if _, err := d.s.DatabaseRun(t.Context(), d.reader.SessionID, next); err == nil {
		t.Fatal("an exhausted browse cursor was still usable")
	}
	// A continuation generated for the original key must not be reused after
	// another session replaces it, even if the same columns are still present.
	stale := read(q, true, a+"/1", a+"/2")
	d.exec("ALTER TABLE " + name + ` DROP CONSTRAINT original_pk, ADD PRIMARY KEY(part,"客户""Id")`)
	if r, err := d.s.DatabaseRun(t.Context(), d.reader.SessionID, stale); err == nil || r.InTransaction {
		t.Fatal("stale cursor survived a primary key change")
	}
	// Unlike partitioning, plain inheritance permits a duplicate parent PK.
	child := schema + ".inherited"
	d.create("CREATE TABLE "+child+" () INHERITS ("+name+")", "DROP TABLE "+child)
	d.exec("INSERT INTO " + child + " VALUES(1," + a + ")")
	r := d.call(d.reader.SessionID, q)
	if !r.More || r.Cursor == "" || len(r.Rows) != 2 || !strings.Contains(r.Message, "唯一排序") {
		t.Fatal("parent key was treated as unique across inherited tables")
	}
	d.call(d.reader.SessionID, p.DBRequest{Action: "release", Cursor: r.Cursor})
	t.Log("composite PK order, quoted names, bigint precision, earlier insert, deleted anchor, key change and inheritance passed")
}

func verifyPostgresAutoExport(t *testing.T, d *nativeDatabase, out, source string, size int64) {
	t.Helper()
	ctx, id := t.Context(), d.writable.SessionID
	saved := d.call(id, p.DBRequest{Action: "query", SQL: "SELECT n FROM generate_series(1,20) n", Limit: 2})
	if !saved.More || saved.InTransaction {
		t.Fatal("expected a buffered editor cursor in auto-commit")
	}
	download := DatabaseExport{SessionID: id, SQL: source,
		Options: dbfile.Options{Format: "csv", Header: true}}
	result, err := d.s.DatabaseExport(ctx, out, download, nil)
	if err != nil || result.InTransaction || result.Rows != 36000 {
		t.Fatalf("automatic export: %+v %v", result, err)
	}
	if file, err := os.Stat(out); err != nil || file.Size() != size {
		t.Fatal("auto-commit and explicit exports differ in size", err)
	}
	t.Logf("streamed %d rows / %d bytes in %d ms from auto-commit", result.Rows, size, result.ElapsedMS)

	// Abort a multipart transfer and exercise server errors and a single page.
	// A private, read-only transaction may never escape any of these paths.
	_, err = d.s.DatabaseExport(ctx, out, download, func(DatabaseFileProgress) { d.s.DatabaseStopTransfer(id) })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancelled export, got %v", err)
	}
	if file, err := os.Stat(out); err != nil || file.Size() != size {
		t.Fatal("cancelled transfer replaced existing file", err)
	}
	if _, err := d.s.DatabaseRun(ctx, id, p.DBRequest{Action: "export", SQL: "SELECT 1/0"}); err == nil {
		t.Fatal("expected SQL error")
	}
	if v := cellAt(d.call(id, p.DBRequest{Action: "export", SQL: "SELECT current_setting('transaction_read_only')"}), 0, 0); v != "on" {
		t.Fatal("export was not read-only", v)
	}
	if v := cellAt(d.exec("SHOW transaction_read_only"), 0, 0); v != "off" {
		t.Fatal("writable session left read-only", v)
	}
	next := d.call(id, p.DBRequest{Action: "fetch", Cursor: saved.Cursor, Limit: 20})
	if next.InTransaction || next.More || len(next.Rows) != 18 || cellAt(next, 0, 0) != "3" {
		t.Fatal("export disturbed another editor result")
	}
	for _, query := range []string{"DELETE FROM t", "SELECT 1 INTO x", "SELECT 1; SELECT 2"} {
		if _, err := d.s.DatabaseRun(ctx, id, p.DBRequest{Action: "export", SQL: query}); err == nil {
			t.Fatalf("export accepted %q", query)
		}
	}
}

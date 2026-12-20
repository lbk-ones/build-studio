package studio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

	// This data set exceeds the pgJDBC memory budget in auto-commit. A
	// cursor in an explicit transaction must still deliver every row.
	d.call(d.reader.SessionID, p.DBRequest{Action: "begin"})
	out := filepath.Join(t.TempDir(), "large.csv")
	export, err := d.s.DatabaseExport(t.Context(), out, DatabaseExport{SessionID: d.reader.SessionID,
		SQL: "SELECT n,repeat('a',1024) AS label FROM generate_series(1,36000) AS n", Options: dbfile.Options{Format: "csv", Header: true}}, nil)
	if err != nil || export.Rows != 36000 || !export.InTransaction {
		t.Fatal("cursor export", export, err)
	}
	d.call(d.reader.SessionID, p.DBRequest{Action: "rollback"})
	fi, err := os.Stat(out)
	if err != nil || fi.Size() < 36000*1024 {
		t.Fatal("incomplete data file", err)
	}
	t.Logf("streamed %d rows / %d bytes in %d ms in a read-only transaction", export.Rows, fi.Size(), export.ElapsedMS)
	verifyPostgresAutoExport(t, d, out, fi.Size())
}

func verifyPostgresAutoExport(t *testing.T, d *nativeDatabase, out string, size int64) {
	t.Helper()
	ctx, id := t.Context(), d.writable.SessionID
	saved := d.call(id, p.DBRequest{Action: "query", SQL: "SELECT n FROM generate_series(1,20) n", Limit: 2})
	if !saved.More || saved.InTransaction {
		t.Fatal("expected a buffered editor cursor in auto-commit")
	}
	download := DatabaseExport{SessionID: id, SQL: "SELECT n,repeat('a',1024) AS label FROM generate_series(1,36000) AS n",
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

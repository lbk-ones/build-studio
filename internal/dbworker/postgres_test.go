package dbworker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
)

// TestPostgres only connects to explicitly supplied disposable instances.
// Each subtest owns fresh, randomly named schemas and never targets public.
func TestPostgres(t *testing.T) {
	raw := os.Getenv("DBWORKER_POSTGRES_TEST")
	if raw == "" {
		t.Skip("set DBWORKER_POSTGRES_TEST to a JSON array of disposable PostgreSQL connections")
	}
	var specs []struct {
		DriverID, Host, User, Password, Database string
		Port                                     int
	}
	if err := json.Unmarshal([]byte(raw), &specs); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	drivers, err := dbdrivers.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range specs {
		t.Run(spec.DriverID, func(t *testing.T) {
			driver, err := drivers.Install(t.Context(), spec.DriverID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if driver.Engine != "postgresql" {
				t.Fatal("expected a PostgreSQL driver")
			}
			url, err := dbdrivers.JDBCURL(driver.Driver, spec.Host, spec.Port, spec.Database, false)
			if err != nil {
				t.Fatal(err)
			}
			cfg := Config{CacheDir: dir, Engine: driver.Engine, Class: driver.Class, Jars: driver.Jars, URL: url, Database: spec.Database, User: spec.User, Password: spec.Password}
			s, opened, err := Open(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			t.Log(opened.Product, opened.Version, "catalog", opened.Catalog, "schema", opened.Schema)
			if opened.Catalog != spec.Database || opened.Schema == "" {
				t.Fatalf("connection context: %+v", opened)
			}
			for _, tc := range []struct {
				name string
				fn   func(*testing.T, *Session, p.DBResponse)
			}{
				{"catalog-ddl", testPostgresDDL},
				{"object-metadata", testPostgresObjectMetadata},
				{"types", testPostgresTypes},
				{"partitions", testPostgresPartitions},
				{"stream", testPostgresStream},
			} {
				t.Run(tc.name, func(t *testing.T) {
					run(t, s, p.DBRequest{Action: "begin"})
					defer run(t, s, p.DBRequest{Action: "rollback"})
					tc.fn(t, s, opened)
				})
			}
			t.Run("read-only", func(t *testing.T) { testPostgresReadOnly(t, s, cfg) })
			t.Run("autocommit-limit", func(t *testing.T) {
				small := cfg
				small.Properties = map[string]string{"maxResultBuffer": "2M"}
				limited, _, err := Open(t.Context(), small)
				if err != nil {
					t.Fatal(err)
				}
				defer limited.Close()
				res, err := limited.Call(t.Context(), p.DBRequest{Action: "query", SQL: "SELECT repeat('x',1024) FROM generate_series(1,3000)", Limit: 10})
				if err == nil {
					t.Fatal("unbounded pgJDBC autocommit fetch")
				}
				if res.SQLState != "08S01" || !strings.Contains(err.Error(), "maxResultBuffer") || !strings.Contains(err.Error(), "开启事务") {
					t.Fatalf("missing buffer limit diagnostics: %v (%s)", err, res.SQLState)
				}
				select {
				case <-limited.Done():
				case <-time.After(3 * time.Second):
					t.Fatal("disconnected session retained after fatal overflow")
				}
			})
			t.Run("cancel", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
				defer cancel()
				if _, err := s.Call(ctx, p.DBRequest{Action: "query", SQL: "SELECT pg_sleep(20)"}); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("pg_sleep cancellation: %v", err)
				}
				pgQuery(t, s, "SELECT 1")
			})
		})
	}
}

func pgQuote(name string) string { return "\"" + strings.ReplaceAll(name, "\"", "\"\"") + "\"" }
func pgQuery(t *testing.T, s *Session, sql string) p.DBResponse {
	t.Helper()
	return run(t, s, p.DBRequest{Action: "query", SQL: sql})
}

func testPostgresDDL(t *testing.T, s *Session, opened p.DBResponse) {
	query := func(sql string) p.DBResponse { t.Helper(); return pgQuery(t, s, sql) }
	key := "bs_pg_" + p.ID()[:10]
	schema, other, table := key+"_%A\"B", key+"_parent", "Work_%"
	name, parent := pgQuote(schema)+"."+pgQuote(table), other+".parent"
	query("CREATE SCHEMA " + pgQuote(schema))
	query("CREATE SCHEMA " + other)
	query("CREATE TABLE " + parent + " (tenant int, customer int, PRIMARY KEY (customer,tenant))")
	query("CREATE TABLE " + name + " (" +
		"id bigint GENERATED ALWAYS AS IDENTITY (START WITH 19 INCREMENT BY 3 CACHE 2), " +
		"counter serial, tenant integer, customer integer, amount numeric(20,6) DEFAULT 3.141593, qty integer NOT NULL DEFAULT 2, " +
		"subtotal numeric(30,6) GENERATED ALWAYS AS (qty * amount) STORED, label varchar(200) COLLATE \"C\" DEFAULT 'a; ''标签', " +
		"CONSTRAINT work_pk PRIMARY KEY(id), CONSTRAINT work_unique UNIQUE(counter,tenant), " +
		"CONSTRAINT work_check CHECK(qty > 0), CONSTRAINT work_fk FOREIGN KEY(customer,tenant) REFERENCES " + parent + "(customer,tenant) ON UPDATE CASCADE ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED" +
		") WITH (fillfactor=80)")
	query("CREATE INDEX ix_lower ON " + name + "(lower(label) DESC) INCLUDE (qty) WHERE qty > 1")
	query("COMMENT ON TABLE " + name + " IS '主表 ''引号'''")
	query("COMMENT ON COLUMN " + name + ".amount IS '精确金额'")
	query("COMMENT ON CONSTRAINT work_fk ON " + name + " IS '复合外键'")
	query("COMMENT ON INDEX " + pgQuote(schema) + ".ix_lower IS '表达式索引'")
	// A similar name would also match an unescaped JDBC search pattern.
	query("CREATE TABLE " + pgQuote(schema) + ".\"Work_x\" (unrelated int)")
	query("CREATE SEQUENCE " + pgQuote(schema) + ".\"Work_seq\"")
	schemas := run(t, s, p.DBRequest{Action: "schemas", Search: key})
	if len(schemas.Objects) != 2 {
		t.Fatalf("schema filter: %+v", schemas.Objects)
	}
	list := p.DBRequest{Action: "tables", Catalog: opened.Catalog, Schema: schema, Search: "WORK_", Limit: 1}
	one := run(t, s, list)
	list.Offset = 1
	two := run(t, s, list)
	if !one.More || two.More || len(one.Objects) != 1 || len(two.Objects) != 1 || one.Objects[0].Name == two.Objects[0].Name {
		t.Fatalf("table pages: %+v %+v", one, two)
	}
	list.Search = "%"
	list.Offset = 0
	match := run(t, s, list)
	if len(match.Objects) != 1 || match.Objects[0].Name != table || match.Objects[0].Comment != "主表 '引号'" || match.More {
		t.Errorf("exact wildcard search: %+v", match)
	}
	req := p.DBRequest{Action: "describe", Catalog: opened.Catalog, Schema: schema, Table: table}
	desc := run(t, s, req)
	if len(desc.Columns) != 8 || !desc.Columns[0].Generated || !desc.Columns[0].AutoIncrement || !desc.Columns[0].PrimaryKey ||
		!desc.Columns[1].AutoIncrement || desc.Columns[1].Generated || !desc.Columns[6].Generated || desc.Columns[6].Default != "" ||
		desc.Columns[4].Comment != "精确金额" || len(desc.Indexes) != 3 {
		t.Errorf("columns/indexes: %+v %+v", desc.Columns, desc.Indexes)
	}
	if len(desc.ForeignKeys) != 1 || desc.ForeignKeys[0].Schema != other || desc.ForeignKeys[0].OnDelete != "SET NULL" || desc.ForeignKeys[0].OnUpdate != "CASCADE" ||
		strings.Join(desc.ForeignKeys[0].Columns, ",") != "customer,tenant" || strings.Join(desc.ForeignKeys[0].ReferencedColumns, ",") != "customer,tenant" {
		t.Errorf("foreign keys: %+v", desc.ForeignKeys)
	}
	req.Action = "ddl"
	ddl := run(t, s, req)
	if ddl.NativeDDL || !ddl.InTransaction || !strings.Contains(ddl.Message, "系统目录") {
		t.Fatalf("wrong DDL source: %+v", ddl)
	}
	for _, want := range []string{"CREATE SEQUENCE", "AS IDENTITY", "START WITH 19 INCREMENT BY 3", "OWNED BY", "GENERATED ALWAYS AS (", "STORED", "COLLATE", "DEFAULT", "PRIMARY KEY", "UNIQUE", "CHECK", "CREATE INDEX", "INCLUDE", "FOREIGN KEY", other + ".parent", "DEFERRABLE INITIALLY DEFERRED", "fillfactor=80", "精确金额", "复合外键", "表达式索引"} {
		if !strings.Contains(ddl.DDL, want) {
			t.Errorf("missing %q in %s", want, ddl.DDL)
		}
	}
	query("DROP TABLE " + name)
	replayPostgres(t, s, ddl.DDL)
	rebuilt := run(t, s, req)
	if rebuilt.DDL != ddl.DDL {
		t.Errorf("DDL changed on replay\n%s\n%s", ddl.DDL, rebuilt.DDL)
	}
	inserted := query("INSERT INTO " + name + " DEFAULT VALUES RETURNING id,counter,subtotal,label")
	if len(inserted.Rows) != 1 || *inserted.Rows[0][0] != "19" || *inserted.Rows[0][1] != "1" || *inserted.Rows[0][2] != "6.283186" || *inserted.Rows[0][3] != "a; '标签" {
		t.Error("identity, sequence, generated or default field changed")
	}
	for _, typ := range []string{"VIEW", "MATERIALIZED VIEW"} {
		req.Table = "view_name"
		req.ObjectType = typ
		obj := pgQuote(schema) + ".view_name"
		query("CREATE " + typ + " " + obj + " AS SELECT id,label FROM " + name + " WHERE qty>0")
		query("COMMENT ON " + typ + " " + obj + " IS '视图备注'")
		if typ == "MATERIALIZED VIEW" {
			query("CREATE UNIQUE INDEX ix_view_id ON " + obj + " (id)")
		}
		view := run(t, s, req)
		if !view.NativeDDL || !strings.Contains(view.Message, "pg_get_viewdef") || !strings.Contains(view.DDL, "CREATE "+typ) || !strings.Contains(view.DDL, "视图备注") {
			t.Errorf("view: %+v", view)
		}
		query("DROP " + typ + " " + obj)
		replayPostgres(t, s, view.DDL)
		if got := query("SELECT id FROM " + obj); len(got.Rows) != 1 || *got.Rows[0][0] != "19" {
			t.Fatal("view definition changed")
		}
		query("DROP " + typ + " " + obj)
	}
	req.Catalog = "different_database"
	if _, err := s.Call(t.Context(), req); err == nil {
		t.Error("cross-database DDL silently returned a local object")
	}
	query("SELECT 1")
}

// Each statement in these fixtures ends with a semicolon and a newline.
// Literal semicolons in the fixtures are deliberately not followed by LF.
func replayPostgres(t *testing.T, s *Session, script string) {
	t.Helper()
	for _, piece := range strings.Split(script, ";\n") {
		if strings.TrimSpace(piece) != "" {
			pgQuery(t, s, piece)
		}
	}
}

func testPostgresTypes(t *testing.T, s *Session, opened p.DBResponse) {
	query := func(sql string) p.DBResponse { t.Helper(); return pgQuery(t, s, sql) }
	schema := "bs_types_" + p.ID()[:10]
	name := schema + ".typed"
	query("CREATE SCHEMA " + schema)
	query("CREATE TYPE " + schema + ".state AS ENUM ('draft','已发布')")
	query("CREATE TYPE " + schema + ".pair AS (k int, v text)")
	query("CREATE TABLE " + name + " (id bigint PRIMARY KEY, label text, amount numeric(36,12), rate real, data bytea, details jsonb, key uuid, created timestamp(6), changed timestamptz, happened timetz, tags text[], nums integer[], state " + schema + ".state, address inet, flags bit(5), value " + schema + ".pair, period int4range, options json, expires date, enabled boolean)")
	desc := run(t, s, p.DBRequest{Action: "describe", Catalog: opened.Catalog, Schema: schema, Table: "typed"})
	values := []string{"9007199254740999", "中文'引号", "123456789012345678901234.123456789012", "0.1", "0x00ff01", "{\"x\":\"值\"}", "af1a5026-f13f-46cb-a99b-ebcb3f7add4a", "2025-01-01 05:06:07.123456", "2025-01-01 05:06:07.654321+08:00", "05:06:07.789012+09:30", "{\"a,b\",\"中文\"}", "{1,2,NULL,3}", "已发布", "192.0.2.5/28", "01011", "(12,ok)", "[2,8)", "{\"name\":\"原文\"}", "infinity", "true"}
	if len(desc.Columns) != len(values) {
		t.Fatalf("type count: %+v", desc.Columns)
	}
	var row, empty []*string
	var types, predicates, insertTypes []string
	for i, col := range desc.Columns {
		row = append(row, val(values[i]))
		empty = append(empty, nil)
		types = append(types, col.Type)
		insertTypes = append(insertTypes, col.Type)
		// JSON lacks equality, and bare record = ? cannot infer a named
		// composite. Compare their original canonical text as the UI does.
		if col.Type == "json" || col.JDBCType == 2002 {
			predicates = append(predicates, col.Name+"::text=?")
			types[i] = "VARCHAR"
		} else {
			predicates = append(predicates, col.Name+"=?")
		}
	}
	empty[0] = val("2")
	t.Logf("type names %v, BIT JDBC type %d, composite %d, enum %d", types, desc.Columns[14].JDBCType, desc.Columns[15].JDBCType, desc.Columns[12].JDBCType)
	marks := strings.TrimSuffix(strings.Repeat("?,", len(row)), ",")
	batch := p.DBRequest{Action: "batch", SQL: "INSERT INTO " + name + " VALUES (" + marks + ")", ParamTypes: insertTypes, Batch: [][]*string{row, empty}}
	if got := run(t, s, batch); got.Affected != 2 {
		t.Errorf("batch affected: %d", got.Affected)
	}
	data := query("SELECT * FROM " + name + " ORDER BY id DESC")
	if len(data.Rows) != 2 {
		t.Fatal("typed batch rows missing")
	}
	for i, v := range data.Rows[0] {
		if v == nil {
			t.Fatalf("%s unexpectedly null", desc.Columns[i].Name)
		}
		if i > 0 && data.Rows[1][i] != nil {
			t.Errorf("%s null changed to a value", desc.Columns[i].Name)
		}
		switch i {
		case 5:
			if !strings.Contains(*v, "值") {
				t.Errorf("JSONB object: %q", *v)
			}
		case 8:
			if !strings.Contains(*v, ".654321") {
				t.Errorf("timestamptz precision: %q", *v)
			}
		case 10:
			if !strings.Contains(*v, "\"a,b\"") || !strings.Contains(*v, "中文") {
				t.Errorf("array: %q", *v)
			}
		case 19:
			if *v != "t" && *v != "true" {
				t.Errorf("bool: %q", *v)
			}
		default:
			if *v != values[i] {
				t.Errorf("%s expected %q, got %q", desc.Columns[i].Name, values[i], *v)
			}
		}
	}
	edit := p.DBRequest{Action: "query", SQL: "UPDATE " + name + " SET label=? WHERE " + strings.Join(predicates, " AND "), ParamTypes: append([]string{"VARCHAR"}, types...), Params: append([]*string{val("已修改")}, data.Rows[0]...)}
	if got := run(t, s, edit); got.Affected != 1 {
		t.Errorf("edit matched %d rows", got.Affected)
	}
	if got := run(t, s, edit); got.Affected != 0 {
		t.Error("stale edit replaced newer value")
	}
	if got := run(t, s, p.DBRequest{Action: "explain", SQL: "SELECT * FROM " + name + " WHERE id=?", Params: []*string{row[0]}, ParamTypes: []string{"int8"}}); len(got.Rows) == 0 {
		t.Error("missing EXPLAIN")
	}
	if got := query("SET LOCAL search_path TO " + schema + ",public"); got.Schema != schema {
		t.Errorf("search path not updated: %q", got.Schema)
	}
	local := run(t, s, p.DBRequest{Action: "describe", Table: "typed"})
	if len(local.Columns) != len(values) {
		t.Error("active schema not reflected by metadata")
	}
	query("SET LOCAL search_path TO no_such_schema")
	if _, err := s.Call(t.Context(), p.DBRequest{Action: "describe", Table: "typed"}); err == nil {
		t.Error("empty search_path searched unrelated schemas")
	}
	run(t, s, p.DBRequest{Action: "describe", Schema: schema, Table: "typed"})
}

func testPostgresPartitions(t *testing.T, s *Session, opened p.DBResponse) {
	query := func(sql string) p.DBResponse { t.Helper(); return pgQuery(t, s, sql) }
	schema := "bs_parts_" + p.ID()[:10]
	query("CREATE SCHEMA " + schema)
	parent := schema + ".events"
	child := schema + ".events_1"
	query("CREATE TABLE " + parent + " (id integer PRIMARY KEY, value text) PARTITION BY RANGE(id)")
	query("CREATE TABLE " + child + " PARTITION OF " + parent + " FOR VALUES FROM (0) TO (10)")
	read := func(table string) p.DBResponse {
		return run(t, s, p.DBRequest{Action: "ddl", Catalog: opened.Catalog, Schema: schema, Table: table})
	}
	rootDDL := read("events").DDL
	childDDL := read("events_1").DDL
	if !strings.Contains(rootDDL, "PARTITION BY RANGE") || !strings.Contains(childDDL, "FOR VALUES FROM (0) TO (10)") || !strings.Contains(childDDL, "PARTITION OF "+parent) {
		t.Fatalf("partition metadata lost: %s / %s", rootDDL, childDDL)
	}
	query("DROP TABLE " + parent)
	replayPostgres(t, s, rootDDL)
	replayPostgres(t, s, childDDL)
	query("INSERT INTO " + parent + " VALUES (5,'ok')")
	if rows := query("SELECT value FROM " + child).Rows; len(rows) != 1 || *rows[0][0] != "ok" {
		t.Error("partition route changed")
	}
}

func testPostgresStream(t *testing.T, s *Session, opened p.DBResponse) {
	schema := "bs_stream_" + p.ID()[:10]
	pgQuery(t, s, "CREATE SCHEMA "+schema)
	seq := schema + ".pos"
	pgQuery(t, s, "CREATE SEQUENCE "+seq)
	// A sequence counts rows actually evaluated at the server. A client
	// buffering the entire result would immediately advance it to 50,000.
	sql := "SELECT nextval('" + seq + "'), repeat('x',800) FROM generate_series(1,50000)"
	item := run(t, s, p.DBRequest{Action: "query", SQL: sql, Limit: 125})
	if !item.More || len(item.Rows) != 125 || !item.InTransaction {
		t.Fatal("first stream page missing")
	}
	n, err := strconv.Atoi(*pgQuery(t, s, "SELECT currval('"+seq+"')").Rows[0][0])
	if err != nil || n < 125 || n > 512 {
		t.Fatalf("unexpected initial number of server rows: %d (%v)", n, err)
	}
	t.Logf("initial server rows %d of 50,000, first page %d", n, len(item.Rows))
	total := 0
	for {
		for _, row := range item.Rows {
			total++
			if *row[0] != strconv.Itoa(total) || len(*row[1]) != 800 {
				t.Fatalf("gap, duplicate or truncation at row %d", total)
			}
		}
		if !item.More {
			break
		}
		item = run(t, s, p.DBRequest{Action: "fetch", Cursor: item.Cursor, Limit: 1000})
	}
	if total != 50000 {
		t.Fatalf("rows read %d", total)
	}
}

func testPostgresReadOnly(t *testing.T, s *Session, cfg Config) {
	schema := "bs_ro_" + p.ID()[:10]
	pgQuery(t, s, "CREATE SCHEMA "+schema)
	defer pgQuery(t, s, "DROP SCHEMA "+schema+" CASCADE")
	pgQuery(t, s, "CREATE TABLE "+schema+".target (id int)")
	pgQuery(t, s, "CREATE FUNCTION "+schema+".flag() RETURNS int LANGUAGE SQL AS $$ INSERT INTO "+schema+".target VALUES(1) RETURNING id $$")
	cfg.ReadOnly = true
	ro, _, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	for _, transaction := range []bool{false, true} {
		if transaction {
			run(t, ro, p.DBRequest{Action: "begin"})
		}
		got := pgQuery(t, ro, "SHOW transaction_read_only")
		if len(got.Rows) != 1 || *got.Rows[0][0] != "on" {
			t.Fatal("server-side read-only mode is off")
		}
		reply, err := ro.Call(t.Context(), p.DBRequest{Action: "query", SQL: "SELECT " + schema + ".flag()"})
		if err == nil || reply.SQLState != "25006" {
			t.Fatalf("expected server to reject side effect: %v (%s)", err, reply.SQLState)
		}
		if transaction {
			run(t, ro, p.DBRequest{Action: "rollback"})
		}
	}
	if got := pgQuery(t, s, "SELECT count(*) FROM "+schema+".target"); *got.Rows[0][0] != "0" {
		t.Error("function modified read-only target")
	}
}

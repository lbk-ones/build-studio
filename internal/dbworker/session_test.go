package dbworker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
)

// These integration tests never fetch jars or touch a running database.
// Set DBWORKER_H2_JAR / DBWORKER_SQLITE_JAR to test additional releases.
func TestJDBC(t *testing.T) {
	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("JDK 17+ not installed")
	}
	cache := t.TempDir()
	java, classes, err := prepare(t.Context(), "java", cache)
	if err != nil {
		t.Fatal(err)
	}
	checkJava := func(t *testing.T, name string, engines ...string) {
		t.Helper()
		out := t.TempDir()
		cmd := exec.CommandContext(t.Context(), "javac", "--release", "17", "-proc:none", "-cp", classes, "-d", out, filepath.Join("testdata", name+".java"))
		cmd.Env = append(os.Environ(), javaEnv...)
		if log, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compile %s: %v %s", name, err, log)
		}
		args := append([]string{"-cp", classes + string(os.PathListSeparator) + out, name}, engines...)
		cmd = exec.CommandContext(t.Context(), java, args...)
		cmd.Env = append(os.Environ(), javaEnv...)
		if log, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", name, err, log)
		}
	}
	t.Run("dialect-parser", func(t *testing.T) {
		var engines []string
		for _, d := range dbdrivers.Builtins() {
			if dbdrivers.NativeEngine(d.Engine) {
				continue
			}
			engines = append(engines, d.Engine)
		}
		checkJava(t, "SqlTextChecks", engines...)
	})
	t.Run("metadata-capabilities", func(t *testing.T) { checkJava(t, "MetadataChecks") })
	t.Run("doris-streaming", func(t *testing.T) { checkJava(t, "DorisStreamChecks") })
	t.Run("catalog-database", func(t *testing.T) { testCatalogDatabase(t, cache) })
	home, _ := os.UserHomeDir()
	for _, item := range []struct{ engine, driver, url, jar string }{
		{"h2", "org.h2.Driver", "jdbc:h2:mem:test", "com/h2database/h2/2.3.232/h2-2.3.232.jar"},
		{"sqlite", "org.sqlite.JDBC", "jdbc:sqlite::memory:", "org/xerial/sqlite-jdbc/3.53.4.0/sqlite-jdbc-3.53.4.0.jar"},
	} {
		t.Run(item.engine, func(t *testing.T) {
			jar := os.Getenv("DBWORKER_" + strings.ToUpper(item.engine) + "_JAR")
			if jar == "" {
				jar = filepath.Join(home, ".m2", "repository", item.jar)
				if _, err := os.Stat(jar); err != nil {
					t.Skip("offline JDBC jar not present")
				}
			}
			cfg := Config{Java: "java", CacheDir: cache, Engine: item.engine, Class: item.driver, URL: item.url, Jars: filepath.SplitList(jar)}
			ctx, cancel := context.WithCancel(t.Context())
			s, info, err := Open(ctx, cfg)
			cancel() // Open is independent of the lifetime of this connection.
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if info.Product == "" || info.Version == "" {
				t.Fatalf("missing connection metadata: %+v", info)
			}
			t.Log(info.Product, info.Version)
			t.Run("metadata", func(t *testing.T) { testMetadata(t, s, info) })
			t.Run("object-metadata", func(t *testing.T) { testObjectMetadata(t, s, info, item.engine) })
			t.Run("browse", func(t *testing.T) { testBrowse(t, s, info, item.engine) })
			t.Run("foreign-keys", func(t *testing.T) { testForeignKeys(t, s, info, item.engine) })
			t.Run("typed-edit", func(t *testing.T) { testTypedEdit(t, s, info, item.engine, "bst_typed") })
			if item.engine == "h2" {
				t.Run("large-column-comments", func(t *testing.T) {
					run(t, s, p.DBRequest{Action: "query", SQL: "CREATE TABLE WIDE_DOC (ID BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY, LABEL VARCHAR(12) DEFAULT 'x' NOT NULL, SCORE INT)"})
					for _, name := range []string{"ID", "LABEL", "SCORE"} {
						run(t, s, p.DBRequest{Action: "query", SQL: "COMMENT ON COLUMN WIDE_DOC." + name + " IS REPEAT('界', 310000)"})
					}
					desc := run(t, s, p.DBRequest{Action: "describe", Schema: info.Schema, Table: "WIDE_DOC", ObjectType: "TABLE"})
					if desc.Truncated || len(desc.Columns) != 3 || !desc.Columns[0].PrimaryKey || !desc.Columns[0].AutoIncrement ||
						desc.Columns[1].Nullable || desc.Columns[1].Default == "" || !strings.Contains(desc.Message, "已省略全部字段注释") {
						t.Fatalf("missing column attributes or warning: %d columns, %q", len(desc.Columns), desc.Message)
					}
					for _, column := range desc.Columns {
						if column.Comment != "" {
							t.Fatalf("inconsistent comment omission for %s", column.Name)
						}
					}
				})
				t.Run("column-scale", func(t *testing.T) {
					run(t, s, p.DBRequest{Action: "query", SQL: "CREATE TABLE SCALES (n DECIMAL(18,2), stamp TIMESTAMP(0), txt VARCHAR(10))"})
					for _, req := range []p.DBRequest{
						{Action: "describe", Schema: info.Schema, Table: "SCALES"},
						{Action: "query", SQL: "SELECT * FROM SCALES"},
					} {
						cols := run(t, s, req).Columns
						if len(cols) != 3 || cols[0].Scale == nil || *cols[0].Scale != 2 ||
							cols[1].Scale == nil || *cols[1].Scale != 0 || cols[2].Scale != nil {
							t.Fatalf("%s: column scale missing or unexpected: %+v", req.Action, cols)
						}
					}
				})
				t.Run("unsupported-keys", func(t *testing.T) { testUnsupportedKeys(t, cfg, classes) })
				t.Run("catalog-ddl", func(t *testing.T) { testCatalogDefinition(t, cfg, classes) })
			}
			if item.engine == "sqlite" {
				t.Run("rowid", func(t *testing.T) {
					for _, tc := range []struct {
						table, definition string
						auto              bool
					}{
						{"alias_key", "(id INTEGER PRIMARY KEY)", true},
						{"integer_pk", "(id INTEGER PRIMARY KEY) WITHOUT ROWID", false},
						{"desc_pk", "(id INTEGER PRIMARY KEY DESC)", false},
						{"int_pk", "(id INT PRIMARY KEY)", false},
					} {
						run(t, s, p.DBRequest{Action: "query", SQL: "CREATE TABLE " + tc.table + " " + tc.definition})
						d := run(t, s, p.DBRequest{Action: "describe", Table: tc.table})
						if len(d.Columns) != 1 || !d.Columns[0].PrimaryKey || d.Columns[0].AutoIncrement != tc.auto {
							t.Errorf("%s: %+v", tc.table, d.Columns)
						}
					}
				})
				t.Run("trigger", func(t *testing.T) {
					run(t, s, p.DBRequest{Action: "query", SQL: "CREATE TABLE source (id INTEGER)"})
					run(t, s, p.DBRequest{Action: "query", SQL: "CREATE TABLE history (v INTEGER)"})
					run(t, s, p.DBRequest{Action: "query", SQL: "CREATE TRIGGER audit AFTER INSERT ON source BEGIN INSERT INTO history VALUES(NEW.id); INSERT INTO history VALUES(CASE WHEN NEW.id>0 THEN 2 ELSE 3 END); END;"})
					run(t, s, p.DBRequest{Action: "query", SQL: "INSERT INTO source VALUES(1)"})
					if got := run(t, s, p.DBRequest{Action: "query", SQL: "SELECT v FROM history ORDER BY v"}); len(got.Rows) != 2 || *got.Rows[1][0] != "2" {
						t.Fatal("trigger did not run")
					}
				})
			}
			t.Run("transactions", func(t *testing.T) { testTransactions(t, s) })
			t.Run("delete-rows", func(t *testing.T) { testDeleteRows(t, s) })
			t.Run("cursors", func(t *testing.T) { testCursors(t, s, item.engine) })
			if item.engine == "h2" {
				t.Run("large-pages", func(t *testing.T) { testLargePages(t, s) })
			}
			t.Run("cancel", func(t *testing.T) { testCancel(t, s, item.engine) })
			t.Run("concurrency", func(t *testing.T) { testConcurrency(t, s) })
			var closing sync.WaitGroup
			for range 4 {
				closing.Go(s.Close)
			}
			closing.Wait()
			select {
			case <-s.Done():
			default:
				t.Fatal("session not closed")
			}
			if dirs, _ := filepath.Glob(filepath.Join(cache, "session-*")); len(dirs) != 0 {
				t.Fatalf("leaked session directory: %v", dirs)
			}
			cfg.ReadOnly = true
			ro, _, err := Open(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer ro.Close()
			if got, err := ro.Call(t.Context(), p.DBRequest{Action: "deleteRows"}); err == nil || got.SQLState != "25006" {
				t.Errorf("read-only guard did not reject grid delete: %v %s", err, got.SQLState)
			}
			for _, sql := range []string{
				"/* lead */ INSERT INTO t VALUES (1)",
				"SELECT 1; DELETE FROM t",
				"SELECT 1 INTO other",
				"WITH t AS (DELETE FROM x) SELECT * FROM t",
				"SET AUTOCOMMIT=FALSE",
				"CALL FILE_WRITE('x', 'a')",
				"SELECT 1 /*! FOR UPDATE */",
				"REPLACE INTO t VALUES(1)",
				"WITH x AS (SELECT 1) REPLACE t SELECT * FROM x",
			} {
				if _, err := ro.Call(t.Context(), p.DBRequest{Action: "query", SQL: sql}); err == nil {
					t.Errorf("read only accepted %s", sql)
				}
			}
			run(t, ro, p.DBRequest{Action: "query", SQL: "SELECT 'DROP; UPDATE' AS label; -- trailing comment"})
			const replace = "SELECT REPLACE /* scalar function */ ('aBc','B','b')"
			got := run(t, ro, p.DBRequest{Action: "query", SQL: replace})
			if len(got.Rows) != 1 || *got.Rows[0][0] != "abc" {
				t.Fatal("read-only REPLACE function")
			}
			run(t, ro, p.DBRequest{Action: "explain", SQL: replace})
		})
	}
}

func run(t *testing.T, s *Session, r p.DBRequest) p.DBResponse {
	t.Helper()
	reply, err := s.Call(t.Context(), r)
	if err != nil {
		t.Fatalf("%s %s: %v (%s %d)", r.Action, r.SQL, err, reply.SQLState, reply.ErrorCode)
	}
	return reply
}

func testMetadata(t *testing.T, s *Session, info p.DBResponse) {
	run(t, s, p.DBRequest{Action: "query", SQL: "CREATE TABLE \"demo_%x\" (\"id\" BIGINT PRIMARY KEY, \"label\" VARCHAR(128), \"data\" BLOB)"})
	run(t, s, p.DBRequest{Action: "query", SQL: "CREATE UNIQUE INDEX \"demo_idx\" ON \"demo_%x\" (\"label\")"})
	run(t, s, p.DBRequest{Action: "query", SQL: "CREATE TABLE \"demo_otherx\" (other INTEGER)"})
	run(t, s, p.DBRequest{Action: "query", SQL: "CREATE VIEW \"demo_view\" AS SELECT \"id\" FROM \"demo_%x\""})
	catalogs := run(t, s, p.DBRequest{Action: "catalogs"})
	if len(catalogs.Objects) == 0 {
		t.Fatal("missing catalog")
	}
	run(t, s, p.DBRequest{Action: "schemas"})
	req := p.DBRequest{Action: "tables", Catalog: info.Catalog, Schema: info.Schema, Search: "DEMO_", Limit: 2}
	tables := run(t, s, req)
	if !tables.More || len(tables.Objects) != 2 {
		t.Fatalf("table page 1: %+v", tables)
	}
	req.Offset = 2
	tables = run(t, s, req)
	if tables.More || len(tables.Objects) != 1 {
		t.Fatalf("table page 2: %+v", tables)
	}
	req = p.DBRequest{Action: "describe", Catalog: info.Catalog, Schema: info.Schema, Table: "demo_%x"}
	cols := run(t, s, req)
	if len(cols.Columns) != 3 || !cols.Columns[0].PrimaryKey || len(cols.Indexes) == 0 {
		t.Fatalf("description: %+v", cols)
	}
	req.Action = "ddl"
	ddl := run(t, s, req)
	if !ddl.NativeDDL || !strings.Contains(ddl.DDL, "demo_idx") || strings.Contains(ddl.DDL, "CREATE USER") || strings.Contains(ddl.DDL, "demo_otherx") {
		t.Fatalf("DDL: %+v", ddl)
	}
	req.ObjectType = "VIEW"
	req.Table = "demo_view"
	ddl = run(t, s, req)
	if !ddl.NativeDDL || !strings.Contains(ddl.DDL, "demo_view") {
		t.Fatalf("view DDL: %+v", ddl)
	}
	run(t, s, p.DBRequest{Action: "query", SQL: "CREATE TABLE \"derived\" (source_value INTEGER, result_value INTEGER GENERATED ALWAYS AS (source_value+1))"})
	cols = run(t, s, p.DBRequest{Action: "describe", Catalog: info.Catalog, Schema: info.Schema, Table: "derived"})
	if len(cols.Columns) != 2 || cols.Columns[0].Generated || !cols.Columns[1].Generated {
		t.Fatalf("generated column flags: %+v", cols.Columns)
	}
}

func val(s string) *string { return &s }

func testBrowse(t *testing.T, s *Session, info p.DBResponse, engine string) {
	exec := func(sql string) { run(t, s, p.DBRequest{Action: "query", SQL: sql}) }
	exec(`CREATE TABLE "paged" (n INTEGER PRIMARY KEY, "a, b" INT DEFAULT 7, extra INT DEFAULT 9)`)
	exec(`INSERT INTO "paged" (n) VALUES (1),(2),(3),(4),(5)`)
	exec(`CREATE VIEW "paged_view" AS SELECT n, "a, b", extra FROM "paged"`)
	req := p.DBRequest{Action: "tables", ObjectType: "VIEW", Search: "paged", Limit: 1}
	if page := run(t, s, req); len(page.Objects) != 1 || page.Objects[0].Name != "paged_view" || page.More {
		t.Fatalf("view folder: %+v", page)
	}
	req.Action, req.ObjectType, req.Search = "objects", "INDEX", "demo_idx"
	if result := run(t, s, req); len(result.Objects) != 1 || result.Objects[0].Type != "INDEX" {
		t.Fatalf("index folder: %+v", result)
	}
	if engine == "sqlite" {
		exec(`CREATE TRIGGER paged_audit AFTER INSERT ON "paged" BEGIN SELECT 1; END`)
		req.ObjectType, req.Search = "TRIGGER", "paged_audit"
	} else {
		exec("CREATE SEQUENCE audit")
		req.ObjectType, req.Search = "SEQUENCE", "audit"
	}
	if result := run(t, s, req); len(result.Objects) != 1 || result.Objects[0].Type != req.ObjectType {
		t.Fatalf("object folder: %+v", result)
	}
	for _, table := range []string{"paged", "paged_view"} {
		quoted := `"` + info.Schema + `"."` + table + `"`
		if engine == "sqlite" {
			quoted = "`main`.`" + table + "`"
		}
		req = p.DBRequest{Action: "browse", Catalog: info.Catalog, Schema: info.Schema, Table: table,
			SQL: "SELECT * FROM " + quoted + "\nWHERE n > 0\nORDER BY n -- comment", Limit: 2}
		page := run(t, s, req)
		for i := 0; i < 3; i++ {
			if i > 0 {
				page = run(t, s, p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 2})
			}
			if len(page.Rows) != min(2, 5-i*2) || *page.Rows[0][0] != strconv.Itoa(i*2+1) || page.More != (i < 2) {
				t.Fatalf("page %d: %+v", i, page)
			}
		}
		req.SQL += "\n; DELETE FROM " + quoted
		if _, err := s.Call(t.Context(), req); err == nil {
			t.Fatal("accepted multiple statements")
		}
		field, secondary := `"N"`, `"a, b"`
		if engine == "sqlite" {
			field, secondary = "`n`", "`a, b`"
		}
		req.SQL = "SELECT " + field + ", " + secondary + " FROM " + quoted + "\nORDER BY " + field + " DESC, " + secondary + " ASC"
		page = run(t, s, req)
		if len(page.Columns) != 2 || len(page.Rows) != 2 || *page.Rows[0][0] != "5" || *page.Rows[0][1] != "7" || !page.More {
			t.Fatalf("projected table page: %+v", page)
		}
		page = run(t, s, p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 3})
		if len(page.Rows) != 3 || *page.Rows[0][0] != "3" || page.More {
			t.Fatalf("projected continuation: %+v", page)
		}
		for _, projection := range []string{"count(*)", field + ", 1", field + " AS a", "(SELECT 1)"} {
			req.SQL = "SELECT " + projection + " FROM " + quoted
			if _, err := s.Call(t.Context(), req); err == nil {
				t.Fatalf("accepted unexpected projection %q", projection)
			}
		}
	}
}

func testTransactions(t *testing.T, s *Session) {
	batch := p.DBRequest{Action: "batch", SQL: "INSERT INTO \"demo_%x\" VALUES (?, ?, ?)",
		ParamTypes: []string{"BIGINT", "VARCHAR", "BLOB"},
		Batch: [][]*string{
			{val("1"), val("a'汉\n字☀️"), val("0x0001fe")},
			{val("2"), nil, nil}, {val("3"), val(""), val("0x")},
			{val("9007199254740999"), val("four"), val("0xFF")},
		},
	}
	res := run(t, s, batch)
	if res.Affected != 4 || res.InTransaction {
		t.Fatalf("batch: %+v", res)
	}
	begin := run(t, s, p.DBRequest{Action: "begin"})
	if !begin.InTransaction {
		t.Fatal("missing transaction state")
	}
	deleted := run(t, s, p.DBRequest{Action: "query", SQL: "DELETE FROM \"demo_%x\" WHERE \"id\" = ?", Params: []*string{val("2")}, ParamTypes: []string{"BIGINT"}})
	if deleted.Affected != 1 || !deleted.InTransaction {
		t.Fatalf("delete: %+v", deleted)
	}
	// Inspecting DDL in a transaction must not commit an editor's pending changes.
	run(t, s, p.DBRequest{Action: "ddl", Table: "demo_%x"})
	if run(t, s, p.DBRequest{Action: "rollback"}).InTransaction {
		t.Fatal("rollback failed")
	}
	batch.Batch = [][]*string{{val("5"), val("five"), nil}, {val("1"), val("conflict"), nil}}
	failure, err := s.Call(t.Context(), batch)
	if err == nil || failure.Error == "" || failure.InTransaction {
		t.Fatalf("batch rollback: %+v %v", failure, err)
	}
	res = run(t, s, p.DBRequest{Action: "query", SQL: "SELECT * FROM \"demo_%x\" ORDER BY \"id\";"})
	if len(res.Rows) != 4 || *res.Rows[0][1] != "a'汉\n字☀️" || *res.Rows[0][2] != "0x0001fe" ||
		res.Rows[1][1] != nil || res.Rows[1][2] != nil || *res.Rows[2][1] != "" || *res.Rows[2][2] != "0x" || *res.Rows[3][0] != "9007199254740999" {
		t.Fatalf("lossy row transfer: %+v", res)
	}
	run(t, s, p.DBRequest{Action: "begin"})
	run(t, s, p.DBRequest{Action: "commit"})
	plan := run(t, s, p.DBRequest{Action: "explain", SQL: "SELECT * FROM \"demo_%x\""})
	if len(plan.Rows) == 0 {
		t.Fatal("missing plan")
	}
}

func testCursors(t *testing.T, s *Session, engine string) {
	ask := p.DBRequest{Action: "query", SQL: "SELECT \"id\" FROM \"demo_%x\" ORDER BY \"id\"", Limit: 2}
	a, b := run(t, s, ask), run(t, s, ask)
	if !a.More || a.Cursor == "" || b.Cursor == a.Cursor || len(a.Rows) != 2 {
		t.Fatal("cursors not retained")
	}
	run(t, s, p.DBRequest{Action: "release", Cursor: b.Cursor})
	if _, err := s.Call(t.Context(), p.DBRequest{Action: "fetch", Cursor: b.Cursor}); err == nil {
		t.Fatal("released cursor usable")
	}
	end := run(t, s, p.DBRequest{Action: "fetch", Cursor: a.Cursor, Limit: 2})
	if end.More || end.Cursor != "" || len(end.Rows) != 2 || *end.Rows[0][0] != "3" || len(end.Columns) != 1 {
		t.Fatal("page boundary incorrect")
	}
	sql := "SELECT REPEAT('汉',30000)"
	if engine == "sqlite" {
		sql = "SELECT hex(zeroblob(40000))"
	}
	large := run(t, s, p.DBRequest{Action: "query", SQL: sql})
	if !large.Truncated || !strings.HasSuffix(*large.Rows[0][0], "…[已截断]") {
		t.Fatal("missing truncation marker")
	}
	var held []string
	for range 8 {
		page := run(t, s, ask)
		held = append(held, page.Cursor)
	}
	if _, err := s.Call(t.Context(), ask); err == nil {
		t.Fatal("unbounded cursor count")
	}
	for _, id := range held {
		run(t, s, p.DBRequest{Action: "release", Cursor: id})
	}
	if engine == "h2" {
		page := run(t, s, p.DBRequest{Action: "query", SQL: "SELECT X, REPEAT('&',50000) FROM SYSTEM_RANGE(1,32)"})
		if !page.More || page.Truncated {
			t.Fatal("page byte budget was not honored")
		}
		count := len(page.Rows)
		for page.More {
			page = run(t, s, p.DBRequest{Action: "fetch", Cursor: page.Cursor})
			count += len(page.Rows)
		}
		if count != 32 {
			t.Errorf("lost rows at page boundary, got %d", count)
		}
	}
}

func testLargePages(t *testing.T, s *Session) {
	// Fill the 8 KiB encoding buffer exactly, then alternate NULL, empty,
	// oversized UTF-8 and small values across a batch boundary.
	mixed := run(t, s, p.DBRequest{Action: "query", SQL: "SELECT REPEAT('x',8188), NULL, '', REPEAT('界',3000), '尾' FROM SYSTEM_RANGE(1,2)"})
	if len(mixed.Rows) != 2 || mixed.Timing == nil || mixed.Timing.JDBC == nil {
		t.Fatal("missing mixed rows or timing")
	}
	for _, row := range mixed.Rows {
		if len(row) != 5 || *row[0] != strings.Repeat("x", 8188) || row[1] != nil || *row[2] != "" ||
			*row[3] != strings.Repeat("界", 3000) || *row[4] != "尾" {
			t.Fatal("incorrect value across a batch boundary")
		}
	}
	// A single query exceeds both one frame and the UI row limit many times.
	// Fetch all pages without retaining the previous page's data.
	started := time.Now()
	page := run(t, s, p.DBRequest{Action: "query", SQL: "SELECT X, REPEAT('a', 128) FROM SYSTEM_RANGE(1,50000)", Limit: 10000})
	count, pages := 0, 0
	for {
		pages++
		if len(page.Rows) == 0 || len(page.Rows) > p.DatabasePageLimit || page.Truncated {
			t.Fatal("invalid result page")
		}
		for _, row := range page.Rows {
			count++
			if *row[0] != strconv.Itoa(count) || len(*row[1]) != 128 {
				t.Fatalf("gap or duplicate at row %d", count)
			}
		}
		if !page.More {
			break
		}
		page = run(t, s, p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 1000})
	}
	if count != 50000 || pages != 50 {
		t.Fatalf("read %d rows in %d pages", count, pages)
	}
	t.Logf("read %d rows in %d pages in %s", count, pages, time.Since(started))

	wide := run(t, s, p.DBRequest{Action: "query", SQL: "SELECT " + strings.Repeat("X,", 299) + "X FROM SYSTEM_RANGE(1, 1000)", Limit: 1000})
	if !wide.More || len(wide.Rows) != maxCells/300 {
		t.Fatal("wide rows exceeded page cell budget")
	}
	run(t, s, p.DBRequest{Action: "release", Cursor: wide.Cursor})
	lob := run(t, s, p.DBRequest{Action: "query", SQL: "SELECT CAST(REPEAT('汉', 500000) AS CLOB),CAST(REPEAT('a', 500000) AS BLOB)"})
	if !lob.Truncated || !strings.HasSuffix(*lob.Rows[0][0], "…[已截断]") || !strings.HasSuffix(*lob.Rows[0][1], "…[已截断]") {
		t.Fatal("unbounded LOB read")
	}
}

func testCancel(t *testing.T, s *Session, engine string) {
	sql := "SELECT SUM(SIN(X)) FROM SYSTEM_RANGE(1,1000000000)"
	if engine == "sqlite" {
		sql = "WITH RECURSIVE cnt(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM cnt WHERE x<1000000000) SELECT SUM(x) FROM cnt"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	_, err := s.Call(ctx, p.DBRequest{Action: "query", SQL: sql})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
	run(t, s, p.DBRequest{Action: "query", SQL: "SELECT 1"})
}

func testConcurrency(t *testing.T, s *Session) {
	query := p.DBRequest{Action: "query", SQL: "SELECT ?", Params: []*string{val("value")}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Call(ctx, query); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled query: %v", err)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			page, err := s.Call(t.Context(), query)
			if err != nil || len(page.Rows) != 1 || *page.Rows[0][0] != "value" {
				t.Errorf("concurrent call: %+v %v", page, err)
			}
		})
	}
	wg.Wait()
}

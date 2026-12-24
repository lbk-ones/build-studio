package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	"build-studio/internal/dbfile"
	p "build-studio/pkg/agentprotocol"
)

func databaseTestAgent(t *testing.T, cfg agentruntime.DatabaseConfig) (*Studio, string, string) {
	t.Helper()
	root := t.TempDir()
	if cache := os.Getenv("BUILD_STUDIO_DATABASE_TEST_CACHE"); cfg.Enabled && cache != "" {
		seedDatabaseTestDrivers(t, cache, root)
	}
	return databaseTestAgentAt(t, cfg, root)
}

// A locally authorized JDBC extension must already exist when the Agent starts.
func databaseTestAgentAt(t *testing.T, cfg agentruntime.DatabaseConfig, root string) (*Studio, string, string) {
	t.Helper()
	// The Agent must outlive cleanup calls that explicitly disconnect JDBC.
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	cert, err := GenerateAgentCertificate("127.0.0.1", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	agentCfg := agentruntime.Config{AgentID: p.ID(), Password: "database-test-only", Listen: listener.Addr().String(), TLSCertFile: cert.CertificatePath, TLSKeyFile: cert.KeyPath, Database: cfg}
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	agentCfg.ControllerCertificates = map[string]string{agentCfg.AgentID: testClientCertificate(t, s, agentCfg.AgentID)}
	agent, err := agentruntime.Open(root, "test", agentCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(agent.Close)
	done := make(chan error, 1)
	go func() { done <- agent.Serve(ctx, listener) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(s.Close)
	node, err := s.AddAgent(AgentNodeRequest{ID: agentCfg.AgentID, Name: "Test Database", MaxConcurrency: 1, Address: "https://" + agentCfg.Listen, Password: agentCfg.Password, TLSCertificate: &cert.PEM, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	waitAgent(t, wait, func() bool { return s.agents.online(node.ID) })
	return s, node.ID, root
}

// Repeated server suites can reuse pinned JARs without hitting the public
// repositories for every temporary Agent. Do not copy credentials, local.json
// or custom drivers. The Agent still checks each length and digest on open.
func seedDatabaseTestDrivers(t *testing.T, cache, root string) {
	t.Helper()
	source, err := os.OpenRoot(cache)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	target := filepath.Join(root, "database", "drivers")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	dest, err := os.OpenRoot(target)
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	files, err := fs.ReadDir(source.FS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	jar := regexp.MustCompile(`^[a-f0-9]{64}\.jar$`)
	for _, f := range files {
		if !jar.MatchString(f.Name()) || !f.Type().IsRegular() {
			continue
		}
		if err := copyFileEntry(t.Context(), source, f.Name(), dest, f.Name()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSeedDatabaseTestDrivers(t *testing.T) {
	cache, root := t.TempDir(), t.TempDir()
	name := strings.Repeat("a", 64) + ".jar"
	for _, entry := range []string{name, "local.json", "vendor.jar", "server.key"} {
		if err := os.WriteFile(filepath.Join(cache, entry), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	seedDatabaseTestDrivers(t, cache, root)
	files, err := os.ReadDir(filepath.Join(root, "database", "drivers"))
	if err != nil || len(files) != 1 || files[0].Name() != name {
		t.Fatal("unexpected test cache contents", files, err)
	}
}

type databaseServerSpec struct {
	Options                                                                  map[string]string
	SentinelPassword                                                         string
	AllowedHosts                                                             []string
	Engine, Host, Database, User, Password, Schema, Catalog, DriverID, Probe string
	TrustedCertificate                                                       string
	Port                                                                     int
	SSL, ReadOnly                                                            bool
}

func databaseServerFixture(t *testing.T, engine string) databaseServerSpec {
	t.Helper()
	raw := os.Getenv("BUILD_STUDIO_DATABASE_TEST")
	if raw == "" {
		t.Skip("set BUILD_STUDIO_DATABASE_TEST to a JSON connection for a disposable test instance")
	}
	var cfg databaseServerSpec
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	if engine != "" && (cfg.Engine != engine || cfg.Probe != "" || cfg.ReadOnly) {
		t.Skipf("requires a disposable, writable %s test database", engine)
	}
	return cfg
}

// TestDatabaseServer runs only against an explicitly supplied disposable
// instance. Probe restricts it to a supplied smoke query. Otherwise it creates
// randomly named test tables, checks them through WSS and drops only those tables.
func TestDatabaseServer(t *testing.T) {
	cfg := databaseServerFixture(t, "")
	s, agentID, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, FileAccess: true})
	testDatabaseServer(t, s, agentID, cfg)
}

func connectTestDatabase(t *testing.T, s *Studio, agentID string, cfg databaseServerSpec) (DatabaseProfile, p.DBResponse) {
	t.Helper()
	ctx := t.Context()
	drivers, err := s.DatabaseDrivers(ctx, agentID)
	if err != nil {
		t.Fatal(err)
	}
	engine := dbdrivers.ProfileEngine(cfg.Engine, cfg.DriverID)
	index := slices.IndexFunc(drivers, func(drv dbdrivers.Driver) bool {
		return drv.Engine == engine && (cfg.DriverID == "" || drv.ID == cfg.DriverID)
	})
	if index < 0 {
		t.Fatalf("no driver for %s", cfg.Engine)
	}
	driver := drivers[index]
	if !driver.Installed {
		var received int64
		err = s.DatabaseInstall(ctx, agentID, driver.ID, func(value agentwire.DatabaseDownload) { received = value.Done })
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("installed %s, progress %d bytes", driver.ID, received)
	}
	settings := DatabaseSettings{Profile: DatabaseProfile{Name: "Test " + cfg.Engine, AgentID: agentID, Engine: cfg.Engine, DriverID: driver.ID, Host: cfg.Host, Port: cfg.Port, Database: cfg.Database, User: cfg.User, SSL: cfg.SSL}, Password: cfg.Password}
	settings.Profile.TrustedCertificate = cfg.TrustedCertificate
	settings.Profile.Options = cfg.Options
	settings.SentinelPassword = cfg.SentinelPassword
	settings.Profile.ReadOnly = cfg.ReadOnly
	profile, err := s.DatabaseSave(ctx, settings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DatabaseTest(ctx, DatabaseSettings{Profile: profile}); err != nil {
		t.Fatalf("test connection: %v", err)
	}
	start := time.Now()
	session, err := s.DatabaseOpen(ctx, profile.ID)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Logf("connected %s %s via %s in %s, catalog=%q schema=%q", session.Product, session.Version, driver.ID, time.Since(start).Round(time.Millisecond), session.Catalog, session.Schema)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.DatabaseClose(ctx, session.SessionID); err != nil {
			t.Error(err)
		}
	})
	return profile, session
}

func databaseTestTable(engine, name string) (string, bool) {
	prefix := "CREATE TABLE " + name
	switch engine {
	case "starrocks", "doris":
		return prefix + ` (id INT NOT NULL, label VARCHAR(100)) DUPLICATE KEY(id) DISTRIBUTED BY HASH(id) BUCKETS 1 PROPERTIES("replication_num"="1")`, true
	case "clickhouse":
		return prefix + " (id Int32, label Nullable(String)) ENGINE=MergeTree ORDER BY id", true
	case "hive":
		return prefix + " (id INT, label STRING) STORED AS ORC", true
	case "trino":
		return prefix + " (id INTEGER, label VARCHAR(100))", true
	default:
		return prefix + " (id INTEGER NOT NULL PRIMARY KEY, label VARCHAR(100))", false
	}
}

func testDatabaseServer(t *testing.T, s *Studio, agentID string, cfg databaseServerSpec) {
	t.Helper()
	_, opened := connectTestDatabase(t, s, agentID, cfg)
	sid := opened.SessionID
	run := func(req p.DBRequest) p.DBResponse {
		t.Helper()
		res, err := s.DatabaseRun(t.Context(), sid, req)
		if err != nil {
			t.Fatalf("%s %s: %v (state=%s code=%d)", req.Action, req.SQL, err, res.SQLState, res.ErrorCode)
		}
		return res
	}
	query := func(sql string) p.DBResponse {
		t.Helper()
		return run(p.DBRequest{Action: "query", SQL: sql})
	}
	if cfg.Probe != "" {
		got := query(cfg.Probe)
		t.Logf("probe completed in %dms (%d rows)", got.ElapsedMS, len(got.Rows))
		return
	}
	name := "bs_" + p.ID()[:8]
	create, analytical := databaseTestTable(cfg.Engine, name)
	query(create)
	defer func() {
		if _, err := s.DatabaseRun(t.Context(), sid, p.DBRequest{Action: "query", SQL: "DROP TABLE " + name}); err != nil {
			t.Errorf("drop %s: %v", name, err)
		}
	}()
	if cfg.Catalog == "" {
		cfg.Catalog = opened.Catalog
	}
	if cfg.Schema == "" {
		cfg.Schema = opened.Schema
	}
	tables := run(p.DBRequest{Action: "tables", Search: name, Catalog: cfg.Catalog, Schema: cfg.Schema})
	index := slices.IndexFunc(tables.Objects, func(o p.DBObject) bool { return strings.EqualFold(o.Name, name) })
	if index < 0 {
		t.Fatalf("table %s missing in search (%d results)", name, len(tables.Objects))
	}
	obj := tables.Objects[index]
	meta := p.DBRequest{Action: "describe", Catalog: obj.Catalog, Schema: obj.Schema, Table: obj.Name, ObjectType: obj.Type}
	described := run(meta)
	if len(described.Columns) != 2 {
		t.Fatalf("describe returned %d columns", len(described.Columns))
	}
	meta.Action = "ddl"
	ddl := run(meta)
	if !strings.Contains(strings.ToLower(ddl.DDL), name) {
		t.Fatalf("missing DDL for %s: %s", name, ddl.DDL)
	}
	t.Logf("metadata %d columns, %d indexes, primary=%v, native DDL=%v (%d bytes)", len(described.Columns), len(described.Indexes), described.Columns[0].PrimaryKey, ddl.NativeDDL, len(ddl.DDL))
	if slices.Contains([]string{"sqlite", "h2", "duckdb", "trino", "opengauss", "doris", "starrocks", "clickhouse", "mysql", "mariadb", "tidb", "hive"}, cfg.Engine) && !ddl.NativeDDL {
		t.Error("expected native DDL")
	}
	if !analytical {
		if !described.Columns[0].PrimaryKey {
			t.Error("missing primary key")
		}
		child := name + "_fk"
		onDelete := " ON DELETE CASCADE"
		if cfg.Engine == "duckdb" {
			onDelete = "" // DuckDB does not implement cascading foreign keys.
		}
		query("CREATE TABLE " + child + " (parent_id INTEGER, FOREIGN KEY (parent_id) REFERENCES " + name + " (id)" + onDelete + ")")
		defer func() {
			if _, err := s.DatabaseRun(t.Context(), sid, p.DBRequest{Action: "query", SQL: "DROP TABLE " + child}); err != nil {
				t.Errorf("drop %s: %v", child, err)
			}
		}()
		childName := child
		if obj.Name == strings.ToUpper(name) {
			childName = strings.ToUpper(child)
		}
		ref := run(p.DBRequest{Action: "describe", Catalog: obj.Catalog, Schema: obj.Schema, Table: childName, ObjectType: obj.Type})
		if len(ref.ForeignKeys) != 1 {
			t.Errorf("expected one foreign key on %s, got %d", child, len(ref.ForeignKeys))
		} else if key := ref.ForeignKeys[0]; !strings.EqualFold(key.Table, name) || len(key.Columns) != 1 ||
			!strings.EqualFold(key.Columns[0], "parent_id") || len(key.ReferencedColumns) != 1 ||
			!strings.EqualFold(key.ReferencedColumns[0], "id") || onDelete != "" && !strings.EqualFold(key.OnDelete, "cascade") {
			t.Errorf("incorrect foreign key metadata: %+v", key)
		} else {
			t.Log("foreign key columns, target and delete rule passed")
		}
	}
	insert := "INSERT INTO " + name + " (id,label) VALUES (?,?)"
	if analytical {
		query("INSERT INTO " + name + " (id,label) VALUES (1,'one'),(2,'two'),(3,'three'),(4,'four'),(5,'five')")
	} else {
		batch := [][]*string{}
		for i := 1; i <= 5; i++ {
			id, label := fmt.Sprint(i), fmt.Sprintf("value '%d'", i)
			batch = append(batch, []*string{&id, &label})
		}
		batch[2][1] = nil
		run(p.DBRequest{Action: "batch", SQL: insert, ParamTypes: []string{described.Columns[0].Type, described.Columns[1].Type}, Batch: batch})
		if !run(p.DBRequest{Action: "begin"}).InTransaction {
			t.Fatal("begin did not set transaction flag")
		}
		query("DELETE FROM " + name + " WHERE id=1")
		if run(p.DBRequest{Action: "rollback"}).InTransaction {
			t.Fatal("rollback did not clear transaction flag")
		}
	}
	page := run(p.DBRequest{Action: "query", SQL: "SELECT id,label FROM " + name + " ORDER BY id", Limit: 2})
	first := page.ElapsedMS
	var rows [][]*string
	pages := 0
	for {
		pages++
		rows = append(rows, page.Rows...)
		if !page.More {
			break
		}
		if page.Cursor == "" || pages > 5 {
			t.Fatal("missing or unbounded cursor")
		}
		page = run(p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 2})
	}
	if len(rows) != 5 || pages != 3 || rows[0][0] == nil || *rows[0][0] != "1" || !analytical && rows[2][1] != nil {
		t.Fatalf("invalid page result: %d rows / %d pages", len(rows), pages)
	}
	t.Logf("paged 5 rows over 3 pages, first page %dms, transaction tested=%v", first, !analytical)
	for i, format := range []string{"csv", "json"} {
		path := filepath.Join(t.TempDir(), "data."+format)
		options := dbfile.Options{Format: format, Header: true}
		sql := "SELECT label,id+" + fmt.Sprint(100*(i+1)) + " AS added FROM " + name + " WHERE id<=5 ORDER BY id"
		summary, err := s.DatabaseExport(t.Context(), path, DatabaseExport{SessionID: sid, SQL: sql, Options: options}, nil)
		if err != nil || summary.Rows != 5 {
			t.Fatalf("export %s: %v %+v", format, err, summary)
		}
		src, view, err := PreviewDatabaseFile(path, options)
		if err != nil || len(view.Rows) != 5 || !analytical && view.Rows[2][0] != nil {
			t.Fatalf("preview %s: %v", format, err)
		}
		mode := "atomic"
		if analytical {
			mode = "direct"
		}
		imported, err := s.DatabaseImport(t.Context(), src, DatabaseImport{SessionID: sid, Table: obj, Mode: mode, BatchSize: 2, Mapping: []string{described.Columns[1].Name, described.Columns[0].Name}}, nil)
		if err != nil || imported.Rows != 5 || imported.InTransaction {
			t.Fatalf("import %s: %v %+v", format, err, imported)
		}
	}
	all := query("SELECT id,label FROM " + name + " ORDER BY id")
	if len(all.Rows) != 15 || all.Rows[14][0] == nil || *all.Rows[14][0] != "205" || !analytical && all.Rows[12][1] != nil {
		t.Fatalf("round trip produced %d rows", len(all.Rows))
	}
	t.Log("CSV + JSON stream export, preview, reversed-column import in 3 batches each and 15-row readback passed")
	if slices.Contains([]string{"mysql", "mariadb", "tidb", "oceanbase"}, cfg.Engine) {
		verifyMySQLFamilyEdits(t, s, sid, obj, run)
	}
}

// Use the same metadata type names and optimistic comparison as the table
// editor. In particular BIGINT UNSIGNED must never be narrowed to int64.
func verifyMySQLFamilyEdits(t *testing.T, s *Studio, sid string, obj p.DBObject, run func(p.DBRequest) p.DBResponse) {
	t.Helper()
	obj.Name += "_types"
	table := obj.Name
	run(p.DBRequest{Action: "query", SQL: "CREATE TABLE " + table + " (id BIGINT UNSIGNED PRIMARY KEY, label VARCHAR(64), amount DECIMAL(30,10), stamp DATETIME(6), rawbytes VARBINARY(16))"})
	defer func() {
		if _, err := s.DatabaseRun(t.Context(), sid, p.DBRequest{Action: "query", SQL: "DROP TABLE " + table}); err != nil {
			t.Error(err)
		}
	}()
	values := []string{"9223372036854775810", "客户 '原始'\r\n第二行", "12345678901234567890.1234567891", "2025-01-02 03:04:05.123456", "0x00ffaabb"}
	names := []string{"id", "label", "amount", "stamp", "rawbytes"}
	data := make(map[string]string, len(names))
	for i, name := range names {
		data[name] = values[i]
	}
	raw, err := json.Marshal([]map[string]string{data})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "typed.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	src, preview, err := PreviewDatabaseFile(path, dbfile.Options{Format: "json"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.DatabaseImport(t.Context(), src, DatabaseImport{SessionID: sid, Table: obj, Mode: "atomic", Mapping: preview.Columns}, nil)
	if err != nil {
		t.Fatal("typed JSON import", err)
	}
	got := run(p.DBRequest{Action: "query", SQL: "SELECT id,label,amount,stamp,rawbytes FROM " + table})
	if len(got.Rows) != 1 || len(got.Rows[0]) != len(values) {
		t.Fatal("typed data missing")
	}
	for i, cell := range got.Rows[0] {
		if cell == nil {
			t.Fatalf("unexpected NULL %s", names[i])
		}
		if *cell != values[i] && !(i == 4 && strings.EqualFold(*cell, values[i])) {
			t.Errorf("%s got %q, want %q", names[i], *cell, values[i])
		}
	}
	updated := "已变更"
	edit := p.DBRequest{Action: "query", ParamTypes: []string{"VARCHAR", "BIGINT UNSIGNED", "VARCHAR", "DECIMAL", "DATETIME", "BINARY"},
		SQL:    "UPDATE " + table + " SET label=? WHERE id=? AND CAST(label AS BINARY)=CAST(? AS BINARY) AND amount=? AND stamp=? AND rawbytes=?",
		Params: append([]*string{&updated}, got.Rows[0]...)}
	if changed := run(edit).Affected; changed != 1 {
		t.Fatalf("optimistic update matched %d rows", changed)
	}
	if changed := run(edit).Affected; changed != 0 {
		t.Fatalf("stale update touched %d rows", changed)
	}
	t.Log("unsigned BIGINT, decimal, Unicode CRLF, datetime, binary and stale row detection passed")
}

package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	"build-studio/internal/dbfile"
	p "build-studio/pkg/agentprotocol"
)

func TestDatabaseCertificateFile(t *testing.T) {
	cert, err := GenerateAgentCertificate("127.0.0.1", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "\n", "\x00", "\x00\r\n"} {
		got, err := agentwire.DatabaseCertificate(cert.PEM+suffix, true, cert.Host)
		if err != nil || got != cert.PEM {
			t.Fatalf("certificate suffix %q: %v", suffix, err)
		}
	}
	for _, extra := range []string{"\x00\x00", "\x00other", "\x00" + cert.PEM, "\n-----BEGIN PRIVATE KEY-----"} {
		if _, err := agentwire.DatabaseCertificate(cert.PEM+extra, true, cert.Host); err == nil {
			t.Error("accepted additional data after PEM certificate")
		}
	}
}

func TestDatabaseColdStartDuringAgentReconnect(t *testing.T) {
	db, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	pool, err := db.Master()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Keep both models cold: the first profile read can race the initial
	// connection lookup when reopening the desktop with saved connections.
	profile := DatabaseProfile{ID: p.ID(), Name: "demo", AgentID: p.ID(), Engine: "h2", DriverID: "h2@2.5.252", Database: ":memory:"}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO agent_node (id, record) VALUES (?, '{}')", profile.AgentID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO agent_database_profile (id, agent_id, record, secret) VALUES (?, ?, ?, '')", profile.ID, profile.AgentID, string(data)); err != nil {
		t.Fatal(err)
	}
	waits := pool.Stats().WaitCount
	reconnected := make(chan error, 1)
	go func() {
		_, err := db.Model("agent_connection").Ctx(ctx).Where("agent_id", profile.AgentID).One()
		reconnected <- err
	}()
	waitAgent(t, ctx, func() bool { return pool.Stats().WaitCount > waits })
	s := &Studio{db: db}
	got, _, _, err := s.databaseSettings(tx, DatabaseSettings{Profile: DatabaseProfile{ID: profile.ID}}, true)
	if err != nil || !reflect.DeepEqual(got, profile) {
		t.Fatalf("read saved profile during reconnect: %+v, %v", got, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-reconnected; err != nil {
		t.Fatalf("resume Agent reconnect: %v", err)
	}
}

func TestRedisSentinelProfileSecrets(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	input := DatabaseSettings{Profile: DatabaseProfile{AgentID: agentruntime.LocalDatabaseID, Engine: "redis", DriverID: "redis@builtin",
		Name: "Sentinel", Host: "localhost", Port: 26379, Database: "0", Options: map[string]string{
			"redisMode": "sentinel", "redisMaster": "primary", "sentinelAuth": "true", "sentinelUser": "sentinel-user",
		}}, Password: "node-password", SentinelPassword: "sentinel-password"}
	profile, err := s.DatabaseSave(t.Context(), input)
	if err != nil || !profile.HasPassword {
		t.Fatal(err)
	}
	record, err := s.db.Model(databaseProfiles).Where("id", profile.ID).One()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{input.Password, input.SentinelPassword} {
		if strings.Contains(record["record"].String()+record["secret"].String(), secret) {
			t.Fatal("stored plaintext Redis credential")
		}
	}
	profile.Name = "renamed"
	if _, err := s.DatabaseSave(t.Context(), DatabaseSettings{Profile: profile}); err != nil {
		t.Fatal(err)
	}
	profile.Options["redisNodes"] = "other:26379"
	if _, err := s.DatabaseSave(t.Context(), DatabaseSettings{Profile: profile}); err == nil {
		t.Fatal("reused credentials after topology change")
	}
}

func TestDatabaseProfileVaultAndAgentIdentity(t *testing.T) {
	ctx := t.Context()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	node := AgentNodeRequest{ID: p.ID(), Name: "offline", Address: "https://localhost:443", Password: "vault-test-only", MaxConcurrency: 1}
	if _, err = s.AddAgent(node); err != nil {
		t.Fatal(err)
	}
	password := "database-secret-" + p.ID()
	profile, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: DatabaseProfile{Name: "  demo  ", Engine: "mysql", DriverID: "mysql@8.4.0",
		AgentID: node.ID, Host: "localhost", User: "alice", Port: 3306, Database: "demo", SSL: true}, Password: password})
	if err != nil || profile.Name != "demo" || !profile.HasPassword {
		t.Fatal(profile, err)
	}
	note := "SELECT 'sql-favorite-" + p.ID() + "'"
	if err = s.DatabaseSaveNotes(ctx, profile.ID, note); err != nil {
		t.Fatal(err)
	}
	record, err := s.db.Model(databaseProfiles).Where("id", profile.ID).One()
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range record {
		if strings.Contains(value.String(), password) || strings.Contains(value.String(), note) {
			t.Errorf("secret in %s", key)
		}
	}
	for _, field := range []string{"agent", "engine", "driver", "host", "port", "database", "user", "tls", "options"} {
		v := profile
		switch field {
		case "agent":
			v.AgentID = p.ID()
		case "engine":
			v.Engine = "mariadb"
		case "driver":
			v.DriverID = "mysql@9.7.0"
		case "host":
			v.Host = "elsewhere"
		case "port":
			v.Port = 1234
		case "database":
			v.Database = "different"
		case "user":
			v.User = "other"
		case "tls":
			v.SSL = false
		case "options":
			v.Options = map[string]string{"serverTimezone": "Asia/Shanghai"}
		}
		if _, err = s.DatabaseSave(ctx, DatabaseSettings{Profile: v}); err == nil {
			t.Errorf("reused saved password after %s change", field)
		}
	}
	profile.Name, profile.Group, profile.ReadOnly = "renamed", "prod", true
	if profile, err = s.DatabaseSave(ctx, DatabaseSettings{Profile: profile}); err != nil || !profile.HasPassword {
		t.Fatal("lost password on rename", err)
	}
	profile.Options = map[string]string{"password": "not-a-preference"}
	if _, err = s.DatabaseSave(ctx, DatabaseSettings{Profile: profile, Password: password}); err == nil {
		t.Fatal("saved credentials as JDBC options")
	}
	profile.Options = map[string]string{"serverTimezone": "Asia/Shanghai", "useUnicode": "true"}
	if profile, err = s.DatabaseSave(ctx, DatabaseSettings{Profile: profile, Password: password}); err != nil {
		t.Fatal(err)
	}
	profiles, err := s.DatabaseProfiles()
	if err != nil || len(profiles) != 1 || !reflect.DeepEqual(profiles[0].Options, profile.Options) {
		t.Fatal("saved JDBC options lost", err)
	}
	if _, err = s.DatabaseSave(ctx, DatabaseSettings{Profile: profiles[0]}); err != nil {
		t.Fatal("cannot reuse password bound to options", err)
	}
	if value, err := s.DatabaseNotes(profile.ID); err != nil || value != note {
		t.Fatal("lost notes", err)
	}
	if s.DatabaseSaveNotes(ctx, profile.ID, strings.Repeat("z", 256<<10+1)) == nil {
		t.Fatal("notes limit")
	}
	node.Address = "https://127.0.0.1:9443"
	if _, err = s.SaveAgent(node); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DatabaseSave(ctx, DatabaseSettings{Profile: profile}); err == nil {
		t.Fatal("password followed new Agent address")
	}
	profile, err = s.DatabaseSave(ctx, DatabaseSettings{Profile: profile, ClearPassword: true})
	if err != nil || profile.HasPassword {
		t.Fatalf("clear: %v", err)
	}
	if _, err = s.DatabaseSave(ctx, DatabaseSettings{Profile: profile, Password: password}); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteAgent(node.ID); err != nil {
		t.Fatal(err)
	}
	list, err := s.DatabaseProfiles()
	if err != nil || len(list) != 1 || list[0].HasPassword {
		t.Errorf("revoked Agent still has password %v %v", list, err)
	}
	if err = s.DatabaseRemove(profile.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DatabaseNotes(profile.ID); err == nil {
		t.Error("did not remove notes")
	}
}

func TestDatabaseCapabilityDisabled(t *testing.T) {
	s, id, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{})
	drivers, err := s.DatabaseDrivers(t.Context(), "")
	builtin := dbdrivers.Builtins()
	if err != nil || len(drivers) == 0 || len(drivers) != len(builtin) {
		t.Fatal("missing offline driver catalog", err)
	}
	for i, driver := range drivers {
		installed := dbdrivers.NativeEngine(driver.Engine)
		if driver.ID != builtin[i].ID || driver.Installed != installed {
			t.Errorf("offline driver %d: got %s (installed=%v), want %s (installed=%v)", i, driver.ID, driver.Installed, builtin[i].ID, installed)
		}
	}
	if _, err = s.DatabaseDrivers(t.Context(), id); err == nil || !strings.Contains(err.Error(), "database.enabled") {
		t.Fatal(err)
	}
	if err = s.DatabaseInstall(t.Context(), id, drivers[0].ID, nil); err == nil {
		t.Fatal("disabled Agent accepted driver install")
	}
	if s.Busy() {
		t.Error("failed operations left engine busy")
	}
	if err = s.TestAgent(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}

func TestDMImportTimePrecision(t *testing.T) {
	for _, tc := range []struct {
		jdbc  int
		scale *int
		text  string
		valid bool
	}{
		{92, new(0), "10:15:00.0", true},
		{92, new(0), "10:15:00.1", false},
		{2013, new(6), "10:15:00.123456000 +05:45", true},
		{2013, new(6), "10:15:00.123456789 +05:45", false},
		{93, new(3), "2025-12-31 23:59:59.9999", false},
		{93, nil, "2025-12-31 23:59:59.9999", true},
		{2014, new(9), "2026-01-02T03:04:05.123456789Z", true},
		{3, new(2), "1.234", true},
	} {
		if err := validateDatabaseImportScale(p.DBColumn{JDBCType: tc.jdbc, Scale: tc.scale}, tc.text); (err == nil) != tc.valid {
			t.Errorf("type %d %q: %v", tc.jdbc, tc.text, err)
		}
	}
}

func TestDatabaseCatalogInsert(t *testing.T) {
	for _, engine := range []string{"doris", "starrocks"} {
		table := p.DBObject{Schema: "lake`x", Catalog: "sales", Name: "o`rders", Type: "TABLE"}
		req := DatabaseImport{Table: table, Mapping: []string{"id"}}
		got, _, err := databaseInsert(engine, "", req, []p.DBColumn{{Name: "id", Type: "INTEGER"}})
		if err != nil || got.SQL != "INSERT INTO `lake``x`.`sales`.`o``rders` (`id`) VALUES (?)" {
			t.Errorf("%s: insert targeted the wrong catalog: %q (%v)", engine, got.SQL, err)
		}
		table.Schema = "" // Older agents send only the JDBC database.
		if target, _ := databaseTargetName(engine, "", table); target != "`sales`.`o``rders`" {
			t.Errorf("%s: unexpected legacy target %q", engine, target)
		}
	}
}

func TestDatabasePreviewAndMapping(t *testing.T) {
	file := filepath.Join(t.TempDir(), "qa.csv")
	if err := os.WriteFile(file, []byte("id,value\n1,"+strings.Repeat("中", 300)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	src, view, err := PreviewDatabaseFile(file, dbfile.Options{Format: "csv", Header: true})
	if err != nil || len(view.Rows) != 1 || !strings.HasSuffix(*view.Rows[0][1], "…") {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, []byte("id,value\n2,changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	req := DatabaseImport{Table: p.DBObject{Catalog: "sales", Schema: "us]er", Name: "d]ata", Type: "TABLE"}, Mapping: []string{"name", "id"}}
	if _, err = (&Studio{}).DatabaseImport(t.Context(), src, req, nil); err == nil || !strings.Contains(err.Error(), "更改") {
		t.Fatal("expected stale file rejection", err)
	}
	columns := []p.DBColumn{{Name: "id", Type: "INTEGER"}, {Name: "name", Type: "VARCHAR"}, {Name: "generated", Generated: true}}
	got, indexes, err := databaseInsert("sqlserver", "", req, columns)
	if err != nil || got.SQL != "INSERT INTO [sales].[us]]er].[d]]ata] ([name], [id]) VALUES (?, ?)" ||
		len(indexes) != 2 || got.ParamTypes[0] != "VARCHAR" {
		t.Fatal(got, indexes, err)
	}
	for _, mode := range []string{"A", "B", "PG"} {
		for _, engine := range []string{"opengauss", "gaussdb"} {
			got, _, err = databaseInsert(engine, mode, req, columns)
			want := `INSERT INTO "us]er"."d]ata" ("name", "id") VALUES (?, ?)`
			if mode == "B" {
				want = strings.ReplaceAll(want, `"`, "`")
			}
			if err != nil || got.SQL != want {
				t.Errorf("%s %s: got %q, want %q (%v)", engine, mode, got.SQL, want, err)
			}
		}
	}
	for _, mapping := range [][]string{{"name", "name"}, {"generated"}, {"unknown"}, {""}} {
		req.Mapping = mapping
		if _, _, err = databaseInsert("mysql", "", req, columns); err == nil {
			t.Fatal("invalid mapping accepted", mapping)
		}
	}
	req.Mapping = []string{"id", "name"}
	columns[0].AutoIncrement = true
	for _, engine := range []string{"dm", "iris", "mysql"} {
		_, _, err = databaseInsert(engine, "", req, columns)
		if (err == nil) != (engine == "mysql") {
			t.Errorf("%s: unexpected identity mapping result: %v", engine, err)
		}
	}
}

// This optional suite uses the Agent download manager, a real JVM and TLS.
// Normal go test runs never need public network connectivity or a JDK.
func TestDatabaseRelayLifecycle(t *testing.T) {
	if os.Getenv("BUILD_STUDIO_DATABASE_E2E") != "1" {
		t.Skip("set BUILD_STUDIO_DATABASE_E2E=1 to run the Agent/JDBC integration suite")
	}
	ctx := t.Context()
	s, id, agentRoot := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, FileAccess: true, MaxSessions: 2, AllowedHosts: []string{"127.0.0.1:3306"}})
	profile, conn := connectTestDatabase(t, s, id, databaseServerSpec{Engine: "h2", Database: "qa-data", User: "sa", Password: "AgentQA-" + p.ID()})
	sid := conn.SessionID
	run := func(req p.DBRequest) p.DBResponse {
		t.Helper()
		r, err := s.DatabaseRun(ctx, sid, req)
		if err != nil {
			t.Fatalf("%s: %v", req.Action, err)
		}
		return r
	}
	query := func(sql string) p.DBResponse { t.Helper(); return run(p.DBRequest{Action: "query", SQL: sql}) }
	if !s.Busy() || s.RestartWhenIdle(func() error { return nil }) == nil {
		t.Fatal("update allowed with live session")
	}
	if release, err := s.reserveMaintenance(id); err == nil {
		release()
		t.Fatal("allowed agent maintenance")
	}
	if err := s.DatabaseRemove(profile.ID); err == nil {
		t.Fatal("removed active profile")
	}
	if _, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: profile}); err == nil {
		t.Fatal("changed active profile")
	}
	if _, err := s.DatabaseRun(ctx, p.ID(), p.DBRequest{Action: "query", SQL: "SELECT 1"}); !errors.Is(err, errDatabaseGone) {
		t.Fatal(err)
	}
	if _, err := s.DatabaseRun(ctx, sid, p.DBRequest{Action: "query", SQL: strings.Repeat("x", p.DatabasePayloadLimit)}); err == nil {
		t.Fatal("oversize query sent")
	}
	// Keep the documented H2 walkthrough executable, including the default
	// page size, Unicode, exact decimal formatting and early cursor release.
	query("CREATE TABLE orders (id BIGINT PRIMARY KEY, customer VARCHAR(80) NOT NULL, amount DECIMAL(18, 2), memo VARCHAR(100))")
	query("INSERT INTO orders SELECT x, '客户 ' || x, x * 0.01, NULL FROM SYSTEM_RANGE(1, 2500)")
	page := query("SELECT id, customer, amount, memo FROM orders ORDER BY id")
	checkQueryTiming(t, page, true)
	if len(page.Rows) != 200 || !page.More || page.Cursor == "" {
		t.Fatal("wrong default page size", len(page.Rows))
	}
	next := run(p.DBRequest{Action: "fetch", Cursor: page.Cursor})
	checkQueryTiming(t, next, true)
	if len(next.Rows) != 200 || *next.Rows[0][0] != "201" || *next.Rows[0][1] != "客户 201" || *next.Rows[0][2] != "2.01" || next.Rows[0][3] != nil {
		t.Fatal("incorrect second page")
	}
	run(p.DBRequest{Action: "release", Cursor: next.Cursor})
	if _, err := s.DatabaseRun(ctx, sid, p.DBRequest{Action: "fetch", Cursor: next.Cursor}); err == nil {
		t.Fatal("released cursor could still fetch")
	}
	query("CREATE TABLE sample (id INT PRIMARY KEY, label VARCHAR(128))")
	marker := "marker_" + p.ID()
	query("INSERT INTO sample VALUES(0,'" + marker + "')")
	verifyFileRoundTrip(t, s, sid)
	check := query("SELECT count(*) FROM sample")
	if *check.Rows[0][0] != "1" {
		t.Fatal("cancel or duplicate left data committed")
	}
	second, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: DatabaseProfile{Name: "second", AgentID: id, Engine: "h2", Database: ":memory:", User: "sa", DriverID: profile.DriverID, ReadOnly: true, Options: map[string]string{"MODE": "MySQL"}}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.DatabaseOpen(ctx, second.ID)
	if err != nil || !other.ReadOnly {
		t.Fatal("read only", err)
	}
	mode, err := s.DatabaseRun(ctx, other.SessionID, p.DBRequest{Action: "query", SQL: "SELECT SETTING_VALUE FROM INFORMATION_SCHEMA.SETTINGS WHERE SETTING_NAME='MODE'"})
	if err != nil || cellAt(mode, 0, 0) != "MySQL" {
		t.Fatal("Agent JDBC options did not reach the driver", err)
	}
	if _, err := s.DatabaseOpen(ctx, second.ID); err == nil {
		t.Fatal("Agent session limit ignored")
	}
	if _, err := s.DatabaseRun(ctx, other.SessionID, p.DBRequest{Action: "query", SQL: "CREATE TABLE denied(id integer)"}); err == nil {
		t.Fatal("read-only mutation accepted")
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.DatabaseRun(ctx, sid, p.DBRequest{Action: "query", SQL: "SELECT SUM(SIN(X)) FROM SYSTEM_RANGE(1,1000000000)"})
		done <- err
	}()
	deadline, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	waitAgent(t, deadline, func() bool {
		s.agents.mu.Lock()
		defer s.agents.mu.Unlock()
		_, _, h := s.agents.findDatabase(sid)
		return h != nil && len(h.active) != 0
	})
	if _, err := s.DatabaseRun(ctx, sid, p.DBRequest{Action: "query", SQL: "SELECT 1"}); err == nil {
		t.Fatal("concurrent calls to same session allowed")
	}
	if value, err := s.DatabaseRun(ctx, other.SessionID, p.DBRequest{Action: "query", SQL: "SELECT 42"}); err != nil || *value.Rows[0][0] != "42" {
		t.Fatal("parallel query failed", err)
	}
	if err = s.DatabaseCancel(sid); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancel failed")
		}
	case <-deadline.Done():
		t.Fatal("cancel timed out")
	}
	if err = s.DatabaseClose(ctx, other.SessionID); err != nil {
		t.Fatal(err)
	}
	if err = s.TestAgent(ctx, id); err != nil {
		t.Fatal("cancel dropped the Agent", err)
	}
	for range 3 {
		run(p.DBRequest{Action: "begin"})
		status, err := s.DatabaseRun(ctx, sid, p.DBRequest{Action: "tables", Offset: -1})
		if err == nil || !status.InTransaction {
			t.Fatalf("invalid offset hid open transaction: %+v %v", status, err)
		}
		timed, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		_, err = s.DatabaseRun(timed, sid, p.DBRequest{Action: "query", SQL: "SELECT SUM(SIN(X)) FROM SYSTEM_RANGE(1,1000000000)"})
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("expected query deadline", err)
		}
		if run(p.DBRequest{Action: "rollback"}).InTransaction {
			t.Fatal("rollback immediately after cancellation failed")
		}
	}
	run(p.DBRequest{Action: "begin"})
	query("INSERT INTO sample VALUES(42,'pending')")
	expired := make(chan string, 3)
	s.SetDatabaseExpired(func(id string) { expired <- id })
	s.agents.disconnect(id)
	select {
	case lost := <-expired:
		if lost != sid {
			t.Error("wrong expired id")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing disconnect notice")
	}
	waitAgent(t, deadline, func() bool { return s.agents.online(id) })
	if _, err = s.DatabaseRun(ctx, sid, p.DBRequest{Action: "commit"}); err == nil {
		t.Fatal("reconnected session inherited a transaction")
	}
	reopened, err := s.DatabaseOpen(ctx, profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	sid = reopened.SessionID
	if n := *query("SELECT count(*) FROM sample").Rows[0][0]; n != "1" {
		t.Fatal("pending statement replayed or committed", n)
	}
	if err = s.DatabaseClose(ctx, sid); err != nil {
		t.Fatal(err)
	}
	if s.Busy() {
		t.Error("database session leaked")
	}
	count, err := s.db.Model("agent_command").Where("agent_id", id).Count()
	if err != nil || count != 0 {
		t.Fatal("database messages in Agent command queue", count, err)
	}
	_ = filepath.WalkDir(agentRoot, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && (strings.HasSuffix(path, ".json") || strings.HasSuffix(path, ".log")) {
			data, _ := os.ReadFile(path)
			if bytes.Contains(data, []byte(marker)) {
				t.Errorf("SQL persisted at %s", path)
			}
		}
		return nil
	})
}

func TestDatabaseReadOnlyFiles(t *testing.T) {
	if os.Getenv("BUILD_STUDIO_DATABASE_E2E") != "1" {
		t.Skip("set BUILD_STUDIO_DATABASE_E2E=1 to run the Agent/JDBC integration suite")
	}
	ctx := t.Context()
	s, id, root := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, FileAccess: true})
	for _, engine := range []string{"h2", "sqlite", "duckdb"} {
		t.Run(engine, func(t *testing.T) {
			spec := databaseServerSpec{Engine: engine, Database: "只读 文件-" + engine}
			if engine == "h2" {
				spec.User = "sa"
			}
			profile, session := connectTestDatabase(t, s, id, spec)
			if _, err := s.DatabaseRun(ctx, session.SessionID, p.DBRequest{Action: "query", SQL: "CREATE TABLE sample (id INTEGER)"}); err != nil {
				t.Fatal(err)
			}
			if err := s.DatabaseClose(ctx, session.SessionID); err != nil {
				t.Fatal(err)
			}
			name := spec.Database
			if engine == "h2" {
				name += ".mv.db"
			}
			if files, err := filepath.Glob(filepath.Join(root, "database", "files", "*", name)); err != nil || len(files) != 1 {
				t.Fatalf("missing database file %q: %v %v", name, files, err)
			}
			profile.ReadOnly = true
			missing := profile
			missing.Database = "should-not-exist"
			if _, err := s.DatabaseTest(ctx, DatabaseSettings{Profile: missing}); err == nil {
				t.Fatal("read-only test created a new file")
			}
			if files, _ := filepath.Glob(filepath.Join(root, "database", "files", "*", "should-not-exist*")); len(files) != 0 {
				t.Fatal("read-only file leak", files)
			}
			if _, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: profile}); err != nil {
				t.Fatal(err)
			}
			read, err := s.DatabaseOpen(ctx, profile.ID)
			if err != nil || !read.ReadOnly {
				t.Fatalf("read-only open failed: %v", err)
			}
			defer s.DatabaseClose(ctx, read.SessionID)
			if _, err = s.DatabaseRun(ctx, read.SessionID, p.DBRequest{Action: "query", SQL: "SELECT id FROM sample"}); err != nil {
				t.Fatal(err)
			}
			if _, err = s.DatabaseRun(ctx, read.SessionID, p.DBRequest{Action: "query", SQL: "INSERT INTO sample VALUES (1)"}); err == nil {
				t.Fatal("write in read-only mode")
			}
		})
	}
}

func verifyFileRoundTrip(t *testing.T, s *Studio, sid string) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "large.csv")
	opt := dbfile.Options{Format: "csv", Header: true}
	req := DatabaseExport{SessionID: sid, Options: opt, SQL: "SELECT\n\tX AS ID,REPEAT('abc', 24) AS LABEL FROM SYSTEM_RANGE(1,50000)"}
	start := time.Now()
	result, err := s.DatabaseExport(ctx, path, req, nil)
	if err != nil || result.Rows != 50000 {
		t.Fatal("full export", err, result)
	}
	elapsed := time.Since(start)
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("streamed %d rows (%d bytes) in %s", result.Rows, stat.Size(), elapsed.Round(time.Millisecond))
	source, preview, err := PreviewDatabaseFile(path, opt)
	if err != nil || len(preview.Rows) != 8 || *preview.Rows[0][0] != "1" {
		t.Fatal("preview", err)
	}
	importReq := DatabaseImport{SessionID: sid, Mode: "atomic", BatchSize: 50, Mapping: []string{"ID", "LABEL"}, Table: p.DBObject{Name: "SAMPLE", Schema: "PUBLIC", Type: "TABLE"}}
	cancelled := false
	_, err = s.DatabaseImport(ctx, source, importReq, func(value DatabaseFileProgress) {
		if !cancelled {
			s.DatabaseStopTransfer(sid)
			cancelled = true
		}
	})
	if !cancelled || err == nil || !strings.Contains(err.Error(), "已回滚") {
		t.Fatalf("cancelled import: %v", err)
	}
	importReq.BatchSize = 200
	start = time.Now()
	result, err = s.DatabaseImport(ctx, source, importReq, nil)
	if err != nil || result.Rows != 50000 || result.InTransaction {
		t.Fatalf("full import: %+v %v", result, err)
	}
	t.Logf("imported %d rows in %s", result.Rows, time.Since(start).Round(time.Millisecond))
	check, err := s.DatabaseRun(ctx, sid, p.DBRequest{Action: "query", SQL: "SELECT COUNT(*),MIN(id),MAX(id),SUM(LENGTH(label)) FROM sample WHERE id>0"})
	if err != nil || len(check.Rows) != 1 || *check.Rows[0][0] != "50000" || *check.Rows[0][1] != "1" ||
		*check.Rows[0][2] != "50000" || *check.Rows[0][3] != "3600000" {
		t.Fatalf("large file verification: %v", err)
	}
	if _, err = s.DatabaseRun(ctx, sid, p.DBRequest{Action: "query", SQL: "DELETE FROM sample WHERE id>0"}); err != nil {
		t.Fatal(err)
	}
	// A late parse/constraint failure must not leave the first batch committed.
	if err = os.WriteFile(path, []byte("id,label\n1,one\n2,two\n0,conflict\n"), 0600); err != nil {
		t.Fatal(err)
	}
	source, _, err = PreviewDatabaseFile(path, opt)
	if err != nil {
		t.Fatal(err)
	}
	importReq.BatchSize = 2
	_, err = s.DatabaseImport(ctx, source, importReq, nil)
	if err == nil || !strings.Contains(err.Error(), "已回滚") || !strings.Contains(err.Error(), "3 至 3") {
		t.Fatalf("expected failure at row 3: %v", err)
	}
	failedSQL := "SELECT REPEAT('x', 70000) AS long_col"
	for _, sql := range []string{failedSQL, req.SQL} {
		req.SQL = sql
		_, err = s.DatabaseExport(ctx, path, req, func(progress DatabaseFileProgress) { s.DatabaseStopTransfer(sid) })
		if err == nil {
			t.Error("truncated or cancelled export succeeded")
		}
		if data, e := os.ReadFile(path); e != nil || !strings.Contains(string(data), "conflict") {
			t.Error("damaged previous file")
		}
	}
	if files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".database-export-*")); len(files) != 0 {
		t.Errorf("temporary file leaked: %v", files)
	}
	if err = os.WriteFile(path, []byte("id,label\n1,test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	src, _, err := PreviewDatabaseFile(path, opt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DatabaseRun(ctx, sid, p.DBRequest{Action: "begin"}); err != nil {
		t.Fatal(err)
	}
	importReq.Mode = "current"
	result, err = s.DatabaseImport(ctx, src, importReq, nil)
	if err != nil || !result.InTransaction {
		t.Fatalf("import owns a caller's transaction: %v", err)
	}
	if _, err = s.DatabaseRun(ctx, sid, p.DBRequest{Action: "rollback"}); err != nil {
		t.Fatal(err)
	}
	importReq.Mode = "atomic"
	for _, damaged := range []string{`{"ID":`, "{\"ID\":10,\"LABEL\":\"bad\xff\"}]"} {
		raw := "["
		for i := 1; i <= 9; i++ {
			raw += `{"ID":` + strconv.Itoa(i) + `,"LABEL":"ok"},`
		}
		if err = os.WriteFile(path, []byte(raw+damaged), 0600); err != nil {
			t.Fatal(err)
		}
		src, preview, err := PreviewDatabaseFile(path, dbfile.Options{Format: "json"})
		if err != nil || len(preview.Rows) != 8 {
			t.Fatal(err)
		}
		if _, err = s.DatabaseImport(ctx, src, importReq, nil); err == nil || !strings.Contains(err.Error(), "已回滚") || !strings.Contains(err.Error(), "10") {
			t.Fatalf("damaged JSON row 10: %v", err)
		}
	}
}

func TestDatabasePolicyIsolation(t *testing.T) {
	s, id, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, MaxSessions: 2})
	existing, err := s.DatabaseDrivers(t.Context(), id)
	if err != nil || len(existing) == 0 {
		t.Fatal("no catalog", err)
	}
	if err = s.DatabaseInstall(t.Context(), id, "https://invalid.example/driver.jar", nil); err == nil {
		t.Fatal("unknown driver accepted")
	}
	if err = s.TestAgent(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	g := s.agents
	g.mu.Lock()
	link := g.sessions[id]
	policy := *link.dbPolicy
	policy.JDBCOptions = false
	link.dbPolicy = &policy
	g.mu.Unlock()
	_, err = s.DatabaseTest(t.Context(), DatabaseSettings{Profile: DatabaseProfile{
		AgentID: id, Name: "options", Engine: "sqlserver", Host: "localhost", Port: 1433,
		DriverID: "sqlserver@13.6.3.jre11", Options: map[string]string{"applicationName": "Build Studio"},
	}})
	if err == nil || !strings.Contains(err.Error(), "升级 Agent") {
		t.Fatal("Agent without support for JDBC options must reject the connection", err)
	}
	g.mu.Lock()
	link.dbPolicy = nil
	g.mu.Unlock()
	if _, err = s.DatabaseDrivers(t.Context(), id); err == nil {
		t.Fatal("old Agent authorized")
	}
	if _, err = s.DatabaseOpen(t.Context(), p.ID()); err == nil {
		t.Error("unknown profile accepted")
	}
}
func TestDatabaseIdleExpiry(t *testing.T) {
	if os.Getenv("BUILD_STUDIO_DATABASE_IDLE") != "1" {
		t.Skip("set BUILD_STUDIO_DATABASE_IDLE=1 for the 1 minute Agent idle/rollback test")
	}
	ctx := t.Context()
	s, id, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, FileAccess: true, MaxSessions: 1, IdleMinutes: 1})
	profile, session := connectTestDatabase(t, s, id, databaseServerSpec{Engine: "h2", Database: "idle", User: "sa"})
	expired := make(chan string, 2)
	s.SetDatabaseExpired(func(id string) { expired <- id })
	for _, req := range []p.DBRequest{
		{Action: "query", SQL: "CREATE TABLE sample(id INTEGER)"},
		{Action: "begin"},
		{Action: "query", SQL: "INSERT INTO sample VALUES (1)"},
	} {
		if _, err := s.DatabaseRun(ctx, session.SessionID, req); err != nil {
			t.Fatal(err)
		}
	}
	last := time.Now()
	select {
	case lost := <-expired:
		if lost != session.SessionID || time.Since(last) < 59*time.Second || s.Busy() {
			t.Fatalf("unexpected expiry after %s: %s", time.Since(last), lost)
		}
		t.Logf("expired idle transaction after %s", time.Since(last).Round(time.Second))
	case <-time.After(90 * time.Second):
		t.Fatal("idle session was not expired")
	}
	for range 3 {
		next, err := s.DatabaseOpen(ctx, profile.ID)
		if err != nil {
			t.Fatal("idle or closed session still occupies the only slot", err)
		}
		value, err := s.DatabaseRun(ctx, next.SessionID, p.DBRequest{Action: "query", SQL: "SELECT COUNT(*) FROM sample"})
		if err != nil || len(value.Rows) != 1 || *value.Rows[0][0] != "0" {
			t.Fatal("idle transaction not rolled back", err)
		}
		if err = s.DatabaseClose(ctx, next.SessionID); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case lost := <-expired:
		t.Fatal("extra expiry after explicit close", lost)
	default:
	}
}

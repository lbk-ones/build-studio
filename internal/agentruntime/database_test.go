package agentruntime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
)

func TestDatabaseConfiguration(t *testing.T) {
	cfg := Config{Database: DatabaseConfig{Enabled: true}}
	if cfg.ValidateDatabase() == nil {
		t.Fatal("missing TLS accepted")
	}
	cfg.TLSCertFile, cfg.TLSKeyFile = "cert", "key"
	if err := cfg.ValidateDatabase(); err != nil || cfg.Database.IdleMinutes != 30 || cfg.Database.MaxSessions != 12 {
		t.Fatal(cfg.Database, err)
	}
	for _, db := range []DatabaseConfig{
		{MaxSessions: -1}, {MaxSessions: 33}, {IdleMinutes: 1441}, {IdleMinutes: -1},
		{Java: "java"}, {AllowedHosts: []string{"db"}}, {AllowedHosts: []string{"*:3306"}},
		{AllowedHosts: []string{"db:0"}}, {AllowedHosts: []string{"db:65536"}}, {AllowedHosts: []string{"https://db:443"}},
	} {
		db.Enabled = true
		cfg.Database = db
		if cfg.ValidateDatabase() == nil {
			t.Errorf("accepted %+v", db)
		}
	}
	cfg.Database = DatabaseConfig{Enabled: true, AllowedHosts: []string{"db.example:3306", "[::1]:8123"}}
	if err := cfg.ValidateDatabase(); err != nil {
		t.Fatal(err)
	}
	r := &Runtime{config: cfg}
	for _, input := range []struct {
		host string
		port int
		ok   bool
	}{
		{"DB.EXAMPLE", 3306, true}, {"::1", 8123, true}, {"localhost", 3306, false}, {"db.example", 3307, false}, {"db.example.test", 3306, false},
	} {
		_, err := r.databaseTarget(p.ID(), agentwire.DatabaseEndpoint{Engine: "mysql", Host: input.host, Port: input.port, Database: "test"})
		if (err == nil) != input.ok {
			t.Errorf("allowlist for %s:%d: %v", input.host, input.port, err)
		}
	}
}

func TestNativeDatabaseTargetPolicy(t *testing.T) {
	root := t.TempDir()
	drivers, err := dbdrivers.New(root)
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{root: root, drivers: drivers, dbSlots: make(chan struct{}, 1)}
	r.config.Database = DatabaseConfig{Enabled: true, AllowedHosts: []string{"db.example:8086"}}
	hub := r.newDatabaseHub(t.Context(), p.ID(), nil, true)
	for _, engine := range []string{"redis", "mongodb", "elasticsearch", "influxdb"} {
		e := agentwire.DatabaseEndpoint{Engine: engine, DriverID: engine + "@builtin", Host: "127.0.0.1", Port: 8086}
		if _, _, err := hub.dial(t.Context(), e); err == nil || !strings.Contains(err.Error(), "database.allowedHosts") {
			t.Errorf("%s: target policy not enforced: %v", engine, err)
		}
		if len(r.dbSlots) != 0 {
			t.Fatalf("%s: denied request retained a connection slot", engine)
		}
	}
}

func TestDatabaseFileTargets(t *testing.T) {
	r := &Runtime{root: t.TempDir()}
	id := p.ID()
	target := func(engine, file string) (string, error) {
		return r.databaseTarget(id, agentwire.DatabaseEndpoint{Engine: engine, Database: file})
	}
	for _, engine := range []string{"sqlite", "h2", "duckdb"} {
		if _, err := target(engine, ":memory:"); err == nil {
			t.Fatal("embedded database requires explicit file access")
		}
	}
	r.config.Database.FileAccess = true
	for _, engine := range []string{"sqlite", "h2", "duckdb"} {
		if name, err := target(engine, ":memory:"); err != nil || name != ":memory:" {
			t.Fatal(name, err)
		}
		for _, name := range []string{"", "/outside", "..", "x\\y", "../secret", "file:name", "file?opt", "a;INIT=bad", ".hidden", "a\t\n", "name.", "name "} {
			if _, err := target(engine, name); err == nil {
				t.Errorf("bad %s path %q", engine, name)
			}
		}
	}
	name, err := target("h2", "订单.MV.DB.mv.db")
	expected := filepath.Join(r.root, "database", "files", id, "订单")
	if err != nil || name != expected {
		t.Fatal(name, expected, err)
	}
	other, err := r.databaseTarget(p.ID(), agentwire.DatabaseEndpoint{Engine: "h2", Database: "订单"})
	if err != nil || other == expected {
		t.Fatal("missing controller isolation", err)
	}
	if err = os.Mkdir(name+".mv.db", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := target("h2", "订单"); err == nil {
		t.Fatal("directory accepted as file")
	}
	if err := os.Mkdir(name+".wal", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := target("duckdb", "订单"); err == nil {
		t.Fatal("directory accepted as DuckDB WAL")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(filepath.Dir(name), "link")); err == nil {
		if _, err := target("sqlite", "link"); err == nil {
			t.Fatal("link accepted")
		}
	}
}

func TestDatabaseLocalFileTargets(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(t.TempDir(), "report.db")
	local := func(name string, readOnly bool) (string, error) {
		return localDatabaseTarget(root, agentwire.DatabaseEndpoint{Engine: "sqlite", Database: name, ReadOnly: readOnly})
	}
	for _, invalid := range []string{"../other", "reports/db", file + "?mode=rw", file + ";other", root} {
		if _, err := local(invalid, false); err == nil {
			t.Errorf("invalid local path accepted: %q", invalid)
		}
	}
	if _, err := local(file, true); err == nil {
		t.Fatal("missing file accepted for read-only connection")
	}
	if target, err := local(file, false); err != nil || target != file {
		t.Fatal(target, err)
	}
	r := &Runtime{root: root}
	r.config.Database.FileAccess = true
	if _, err := r.databaseTarget(p.ID(), agentwire.DatabaseEndpoint{Engine: "sqlite", Database: file}); err == nil {
		t.Fatal("Agent gained access to absolute paths")
	}
}

func TestDatabaseManagedJavaReservation(t *testing.T) {
	r := &Runtime{root: t.TempDir(), inUse: make(map[p.ToolRef]int)}
	add := func(version, release string) (p.ToolRef, string) {
		t.Helper()
		ref := p.ToolRef{Name: "java", Version: version}
		dir := filepath.Join(r.root, "toolchains", "java", version)
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "release"), []byte("JAVA_VERSION=\""+release+"\"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, tool := range []string{"java", "javac"} {
			if err := os.WriteFile(filepath.Join(dir, "bin", tool), nil, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := agentwire.WriteJSON(filepath.Join(dir, ".buildstudio-tool.json"), installedTool{ToolRef: ref, Executable: "bin/java"}); err != nil {
			t.Fatal(err)
		}
		return ref, filepath.Join(dir, "bin", "java")
	}
	old, _ := add("8u512-b09", "1.8.0_512")
	current, path := add("17-custom", "17.0.12")
	drivers, err := dbdrivers.New(r.root)
	if err != nil {
		t.Fatal(err)
	}
	r.drivers = drivers
	hub := r.newDatabaseHub(t.Context(), p.ID(), nil, true)
	got, err := hub.Execute(t.Context(), agentwire.DatabaseRequest{Operation: "drivers"}, nil)
	if err != nil || len(got.Drivers) == 0 || len(r.inUse) != 0 {
		t.Fatalf("list drivers: %v, held tools: %v", err, r.inUse)
	}
	for _, d := range got.Drivers {
		if d.AgentJava != 17 || (d.RequiredJava > d.AgentJava) != (d.ID == "hive@4.2.1") {
			t.Errorf("unexpected Java version for %s: required %d, detected %d", d.ID, d.RequiredJava, d.AgentJava)
		}
	}
	if r.drivers.List()[0].AgentJava != 0 {
		t.Fatal("runtime version leaked into the driver catalog")
	}
	a, releaseA, err := r.databaseJava()
	if err != nil || a != path {
		t.Fatal(a, path, err)
	}
	r.config.Database.Java = path
	b, releaseB, err := r.databaseJava()
	if err != nil || b != path {
		t.Fatal(b, path, err)
	}
	if err := r.removeTool(old); err != nil {
		t.Error("unused JDK locked", err)
	}
	releaseA()
	if err := r.removeTool(current); err == nil {
		t.Fatal("removed JDK used by second worker")
	}
	releaseB()
	if err := r.removeTool(current); err != nil {
		t.Fatal(err)
	}
}

func TestDatabaseJavaVersion(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(bin, "java")
	if err := os.WriteFile(file, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if databaseJavaMajor(file, "jdk-17-custom") != 17 || databaseJavaMajor(file, "") != 0 {
		t.Fatal("unexpected toolchain label handling")
	}
	for version, want := range map[string]int{"1.8.0_362": 8, "21.0.13+2": 21, "25-ea": 25} {
		if err := os.WriteFile(filepath.Join(dir, "release"), []byte("JAVA_VERSION=\""+version+"\"\r\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := databaseJavaMajor(file, "jdk-17"); got != want {
			t.Errorf("%s: %d, want %d", version, got, want)
		}
	}
	link := filepath.Join(t.TempDir(), "java")
	if err := os.Symlink(file, link); err == nil && databaseJavaMajor(link, "") != databaseJavaMajor(file, "") {
		t.Fatal("lost Java version through a symlink")
	}
}

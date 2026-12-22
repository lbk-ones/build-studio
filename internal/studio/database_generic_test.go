package studio

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"build-studio/internal/agentruntime"
	"build-studio/internal/dbdrivers"
	"build-studio/internal/dbworker"
	p "build-studio/pkg/agentprotocol"
)

const genericTestH2 = "h2@2.3.232"

// Build a genuine third-party driver JAR and supply its dependency separately.
// Both hosts verify these local files through the normal driver manager.
func genericTestDrivers(t *testing.T) func(*testing.T) string {
	t.Helper()
	build := t.TempDir()
	for _, args := range [][]string{
		{"javac", "--release", "17", "-proc:none", "-d", build, filepath.Join("..", "dbworker", "testdata", "DemoDriver.java")},
		{"jar", "--create", "--file", filepath.Join(build, "demo.jar"), "-C", build, "fixtures"},
	} {
		cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
		cmd.Env = append(os.Environ(), dbworker.JDBCEnvironment()...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", args[0], err, output)
		}
	}
	demo, err := os.ReadFile(filepath.Join(build, "demo.jar"))
	if err != nil {
		t.Fatal(err)
	}
	if cache := os.Getenv("BUILD_STUDIO_DATABASE_TEST_CACHE"); cache != "" {
		seedDatabaseTestDrivers(t, cache, build)
	}
	drivers, err := dbdrivers.New(build)
	if err != nil {
		t.Fatal(err)
	}
	// Reuse the same local Maven cache as the worker tests when available.
	// Install still validates the exact version, file size and SHA-256.
	if home, err := os.UserHomeDir(); err == nil {
		path := filepath.Join(home, ".m2", "repository", "com", "h2database", "h2", "2.3.232", "h2-2.3.232.jar")
		if data, err := os.ReadFile(path); err == nil {
			name := fmt.Sprintf("%x.jar", sha256.Sum256(data))
			if err := os.WriteFile(filepath.Join(build, "database", "drivers", name), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	h2, err := drivers.Install(t.Context(), genericTestH2, nil)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := os.ReadFile(h2.Jars[0])
	if err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`[{"extends":"generic","version":"test","class":"fixtures.DemoDriver",
        "urlPrefix":"jdbc:demo://","port":5432,"jars":[{"file":"demo.jar","sha256":"%x"},
        {"file":"dep.jar","sha256":"%x"}]}]`, sha256.Sum256(demo), sha256.Sum256(dep))
	return func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		dir := filepath.Join(root, "database", "drivers")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for file, data := range map[string][]byte{
			"demo.jar": demo, "dep.jar": dep, filepath.Base(h2.Jars[0]): dep, "local.json": []byte(manifest),
		} {
			if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		return root
	}
}

func TestDatabaseGenericJDBC(t *testing.T) {
	if os.Getenv("BUILD_STUDIO_DATABASE_E2E") != "1" {
		t.Skip("set BUILD_STUDIO_DATABASE_E2E=1 to test custom and built-in JDBC drivers")
	}
	newRoot := genericTestDrivers(t)
	t.Run("local", func(t *testing.T) {
		s, err := Open(newRoot(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		checkGenericJDBC(t, s, agentruntime.LocalDatabaseID)
	})
	t.Run("agent", func(t *testing.T) {
		s, id, _ := databaseTestAgentAt(t, agentruntime.DatabaseConfig{
			Enabled: true, FileAccess: true, AllowedHosts: []string{"127.0.0.1:5432"},
		}, newRoot(t))
		checkGenericJDBC(t, s, id)
	})
	t.Run("restricted-agent", func(t *testing.T) {
		s, id, _ := databaseTestAgentAt(t, agentruntime.DatabaseConfig{
			Enabled: true, AllowedHosts: []string{"127.0.0.1:9876"},
		}, newRoot(t))
		for _, tc := range []struct{ driver, db, policy string }{
			{genericTestH2, ":memory:", "fileAccess"}, {"generic@test", "books", "allowedHosts"},
		} {
			settings := DatabaseSettings{Profile: DatabaseProfile{Name: "policy", AgentID: id, Engine: "generic",
				DriverID: tc.driver, Host: "127.0.0.1", Port: 5432, Database: tc.db, User: "sa"}, Password: p.ID()}
			if _, err := s.DatabaseTest(t.Context(), settings); err == nil || !strings.Contains(err.Error(), tc.policy) {
				t.Fatalf("%s: expected %s restriction, got %v", tc.driver, tc.policy, err)
			}
		}
	})
}

func checkGenericJDBC(t *testing.T, s *Studio, id string) {
	t.Helper()
	ctx := t.Context()
	drivers, err := s.DatabaseDrivers(ctx, id)
	if err != nil || !slices.ContainsFunc(drivers, func(d dbdrivers.Driver) bool {
		return d.ID == "generic@test" && d.URLPrefix == "jdbc:demo://" && d.Installed
	}) {
		t.Fatal("missing local JDBC extension", err)
	}
	open := func(cfg databaseServerSpec) *nativeDatabase {
		t.Helper()
		cfg.Engine, cfg.User, cfg.Password = "generic", "sa", p.ID()
		saved, conn := connectTestDatabase(t, s, id, cfg)
		if saved.Engine != "generic" || saved.DriverID != cfg.DriverID || conn.ReadOnly != cfg.ReadOnly {
			t.Fatal("lost generic profile settings for", cfg.DriverID)
		}
		return &nativeDatabase{t, s, conn, conn}
	}
	custom := databaseServerSpec{DriverID: "generic@test", Host: "127.0.0.1", Port: 5432, Database: "books"}
	d := open(custom)
	sid := d.reader.SessionID
	// The underscore is a wildcard in JDBC metadata patterns. Exercise mixed
	// case and non-default schemas with otherwise matching table names.
	const schema = "Demo_Set"
	d.exec(`CREATE SCHEMA "Demo_Set"`)
	d.exec(`CREATE SCHEMA "DemoXSet"`)
	d.exec(`CREATE TABLE "DemoXSet"."Demo_Books" (incorrect INT)`)
	d.exec(`CREATE TABLE "Demo_Set"."Demo_Books" ("id" INT PRIMARY KEY, "title" VARCHAR(20))`)
	d.exec(`COMMENT ON TABLE "Demo_Set"."Demo_Books" IS '图书资料'`)
	d.exec(`COMMENT ON COLUMN "Demo_Set"."Demo_Books"."title" IS '书名'`)
	d.exec(`INSERT INTO "Demo_Set"."Demo_Books" VALUES (1,'one'),(2,'two'),(3,'three')`)
	d.exec(`CREATE VIEW "Demo_Set"."Demo_View" AS SELECT * FROM "Demo_Set"."Demo_Books"`)
	d.call(sid, p.DBRequest{Action: "begin"})
	d.exec(`DELETE FROM "Demo_Set"."Demo_Books"`)
	d.call(sid, p.DBRequest{Action: "rollback"})
	schemas := d.call(sid, p.DBRequest{Action: "schemas", Catalog: d.reader.Catalog, Search: schema})
	if len(schemas.Objects) != 1 || schemas.Objects[0].Name != schema {
		t.Fatalf("schemas: %+v", schemas.Objects)
	}
	for _, kind := range []string{"FUNCTION", "PROCEDURE"} {
		d.call(sid, p.DBRequest{Action: "objects", Schema: schema, ObjectType: kind})
	}
	for kind, name := range map[string]string{"TABLE": "Demo_Books", "VIEW": "Demo_View"} {
		req := p.DBRequest{Action: "tables", ObjectType: kind, Schema: schema, Catalog: d.reader.Catalog, Search: "Demo_"}
		tables := d.call(sid, req)
		if len(tables.Objects) != 1 || tables.Objects[0].Name != name || tables.Objects[0].Schema != schema {
			t.Fatalf("%s folder: %+v", kind, tables.Objects)
		}
		req.Action, req.Table = "describe", name
		cols := d.call(sid, req).Columns
		if len(cols) != 2 || cols[1].Name != "title" {
			t.Fatalf("%s columns: %+v", kind, cols)
		}
		if kind == "TABLE" {
			if !cols[0].PrimaryKey || cols[1].Comment != "书名" || tables.Objects[0].Comment != "图书资料" {
				t.Fatalf("table metadata: %+v %+v", tables.Objects, cols)
			}
			req.Action = "ddl"
			if ddl := d.call(sid, req); ddl.NativeDDL || !strings.Contains(ddl.DDL, `"Demo_Set"."Demo_Books"`) {
				t.Fatalf("expected reconstructed JDBC definition: %s", ddl.DDL)
			}
		}
		req.Action, req.SQL, req.Limit = "browse", "SELECT * FROM \"Demo_Set\".\""+name+"\"\nORDER BY \"id\"", 2
		first := d.call(sid, req)
		second := d.call(sid, p.DBRequest{Action: "fetch", Cursor: first.Cursor, Limit: 2})
		if !first.More || len(first.Rows) != 2 || second.More || len(second.Rows) != 1 || cellAt(second, 0, 1) != "three" {
			t.Fatalf("incorrect generic paging for %s", kind)
		}
	}
	custom.ReadOnly = true
	ro := open(custom)
	ro.denied("CREATE TABLE forbidden (id INT)")
	ro.check("SELECT 1", "1")
	// Choosing an existing driver must retain its file policy and native DDL implementation.
	h2 := open(databaseServerSpec{DriverID: genericTestH2, Database: ":memory:"})
	h2.exec("CREATE TABLE BOOKS (ID INT PRIMARY KEY)")
	if ddl := h2.call(h2.reader.SessionID, p.DBRequest{Action: "ddl", Schema: "PUBLIC", Table: "BOOKS"}); !ddl.NativeDDL {
		t.Fatal("lost H2 dialect on a generic profile")
	}
}

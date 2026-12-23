package studio

import (
	"slices"
	"strings"
	"testing"

	"build-studio/internal/agentruntime"
	p "build-studio/pkg/agentprotocol"
)

// A dedicated DuckDB file or a Trino server with a writable catalog/schema
// (e.g. the memory/default connector). Exercise both execution routes.
func TestDatabaseCatalogJDBC(t *testing.T) {
	cfg := databaseServerFixture(t, "")
	if cfg.ReadOnly || cfg.Probe != "" || cfg.Engine != "duckdb" && cfg.Engine != "trino" {
		t.Skip("requires a disposable DuckDB or Trino instance")
	}
	for _, route := range []string{"local", "agent"} {
		t.Run(route, func(t *testing.T) {
			var s *Studio
			id := agentruntime.LocalDatabaseID
			if route == "local" {
				s, _ = localJDBCStudio(t)
			} else {
				s, id, _ = databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, FileAccess: true})
			}
			_, conn := connectTestDatabase(t, s, id, cfg)
			if conn.Metadata == nil || len(conn.Metadata.Namespaces) != 2 || conn.Catalog == "" || conn.Schema == "" {
				t.Fatalf("expected catalog + schema, got %s %s %+v", conn.Catalog, conn.Schema, conn.Metadata)
			}
			db := &nativeDatabase{t, s, conn, conn}
			call := func(r p.DBRequest) p.DBResponse {
				t.Helper()
				r.Catalog, r.Schema = conn.Catalog, conn.Schema
				return db.call(conn.SessionID, r)
			}
			for action, want := range map[string]string{"catalogs": conn.Catalog, "schemas": conn.Schema} {
				names := call(p.DBRequest{Action: action, Search: want})
				if !slices.ContainsFunc(names.Objects, func(o p.DBObject) bool { return o.Name == want }) {
					t.Fatalf("%s missing %s: %+v", action, want, names.Objects)
				}
			}
			name := "cat_" + p.ID()[:8]
			create, _ := databaseTestTable(cfg.Engine, name)
			db.create(create, "DROP TABLE "+name)
			db.exec("INSERT INTO " + name + " VALUES (1,'hello'),(2,'你好'),(3,'abc')")
			db.create("CREATE VIEW "+name+"_v AS SELECT id FROM "+name, "DROP VIEW "+name+"_v")
			checkObject := func(action, kind, suffix string) {
				t.Helper()
				item := name + suffix
				objects := call(p.DBRequest{Action: action, ObjectType: kind, Search: item}).Objects
				if len(objects) != 1 || objects[0].Name != item || objects[0].Catalog != conn.Catalog || objects[0].Schema != conn.Schema {
					t.Fatalf("%s: %+v", kind, objects)
				}
				obj := objects[0]
				sql := call(p.DBRequest{Action: "ddl", ObjectType: kind, Table: item, OwnerTable: obj.OwnerTable, SpecificName: obj.SpecificName})
				if sql.NativeDDL != (kind != "FUNCTION") || !strings.Contains(sql.DDL, item) {
					t.Errorf("%s DDL: %s", kind, sql.DDL)
				}
				if kind == "FUNCTION" {
					db.exec(sql.DDL)
					db.check("SELECT "+item+"(10)", "11")
				}
			}
			checkObject("tables", "TABLE", "")
			checkObject("tables", "VIEW", "_v")
			otherCatalog, otherSchema, otherTable := "system", "jdbc", "tables"
			if cfg.Engine == "duckdb" {
				db.exec("CREATE INDEX " + name + "_ix ON " + name + "(label)")
				db.create("CREATE SEQUENCE "+name+"_seq", "DROP SEQUENCE "+name+"_seq")
				db.create("CREATE MACRO "+name+"_fn(x) AS x + 1", "DROP MACRO "+name+"_fn")
				checkObject("objects", "INDEX", "_ix")
				checkObject("objects", "SEQUENCE", "_seq")
				checkObject("objects", "FUNCTION", "_fn")
				otherCatalog, otherSchema, otherTable = "attached", "main", name
				db.exec("ATTACH ':memory:' AS attached")
				db.exec("CREATE TABLE attached.main." + name + " (other_column INTEGER)")
			}
			other := db.call(conn.SessionID, p.DBRequest{Action: "tables", Catalog: otherCatalog, Schema: otherSchema, Table: otherTable})
			if len(other.Objects) != 1 || other.Objects[0].Catalog != otherCatalog || other.Objects[0].Schema != otherSchema ||
				other.Catalog != conn.Catalog || other.Schema != conn.Schema {
				t.Fatalf("catalog isolation: %+v, active %s/%s", other.Objects, other.Catalog, other.Schema)
			}
			cross := db.call(conn.SessionID, p.DBRequest{Action: "describe", Catalog: otherCatalog, Schema: otherSchema, Table: otherTable, ObjectType: "TABLE"})
			if len(cross.Columns) == 0 || cfg.Engine == "duckdb" && (len(cross.Columns) != 1 || cross.Columns[0].Name != "other_column") {
				t.Fatalf("columns from wrong catalog: %+v", cross.Columns)
			}
			info := call(p.DBRequest{Action: "describe", Table: name, ObjectType: "TABLE"})
			if len(info.Columns) != 2 || cfg.Engine == "duckdb" && (!info.Columns[0].PrimaryKey || len(info.Indexes) != 1 || !slices.Equal(info.Indexes[0].Columns, []string{"label"})) {
				t.Fatalf("columns=%+v indexes=%+v", info.Columns, info.Indexes)
			}
			sql := "SELECT * FROM \"" + conn.Catalog + "\".\"" + conn.Schema + "\".\"" + name + "\"\nORDER BY id"
			first := call(p.DBRequest{Action: "browse", Table: name, ObjectType: "TABLE", SQL: sql, Limit: 2})
			if !first.More || cellAt(first, 1, 1) != "你好" {
				t.Fatalf("first page: %+v", first.Rows)
			}
			last := call(p.DBRequest{Action: "fetch", Cursor: first.Cursor, Limit: 2})
			if last.More || cellAt(last, 0, 1) != "abc" {
				t.Fatalf("last page: %+v", last.Rows)
			}
			if len(call(p.DBRequest{Action: "explain", SQL: "SELECT * FROM " + name}).Rows) == 0 {
				t.Fatal("empty plan")
			}
		})
	}
}

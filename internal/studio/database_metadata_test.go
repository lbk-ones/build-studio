package studio

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"build-studio/internal/agentruntime"
	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
)

// Run only on disposable instances with permission to create namespaces.
// The same wildcard-bearing identifier must survive listing, description
// and data access in each namespace, without falling back to the default.
func TestDatabaseNamespaceIdentity(t *testing.T) {
	cfg := databaseServerFixture(t, "")
	if cfg.ReadOnly || cfg.Probe != "" || !slices.Contains([]string{"h2", "sqlite", "postgresql", "duckdb", "mysql", "mariadb"}, cfg.Engine) {
		t.Skip("requires a disposable namespace fixture")
	}
	s, agent, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, FileAccess: true})
	_, session := connectTestDatabase(t, s, agent, cfg)
	d := &nativeDatabase{t, s, session, session}
	namespace, quote := dbdrivers.Identifiers(cfg.Engine, session.Compatibility)
	mysql := cfg.Engine == "mysql" || cfg.Engine == "mariadb"
	quoted := func(name string) string { return quote + strings.ReplaceAll(name, quote, quote+quote) + quote }
	name := "图_表% ." + quote + "x"
	prefix := "bs_" + p.ID()[:8] + "_"
	var targets []p.DBRequest
	for i := 1; i <= 2; i++ {
		owner := fmt.Sprintf("%s%d", prefix, i)
		q := p.DBRequest{Catalog: session.Catalog, Schema: session.Schema, Table: name, ObjectType: "TABLE"}
		switch {
		case mysql:
			d.create("CREATE DATABASE "+quoted(owner), "DROP DATABASE "+quoted(owner))
			q.Catalog = owner
		case cfg.Engine == "sqlite":
			d.exec("ATTACH DATABASE ':memory:' AS " + quoted(owner))
			q.Catalog = owner
		default:
			d.create("CREATE SCHEMA "+quoted(owner), "DROP SCHEMA "+quoted(owner))
			q.Schema = owner
		}
		full := quoted(owner) + "." + quoted(name)
		d.create(fmt.Sprintf("CREATE TABLE %s (col%d INTEGER)", full, i), "DROP TABLE "+full)
		d.exec(fmt.Sprintf("INSERT INTO %s VALUES (%d)", full, i))
		targets = append(targets, q)
	}
	for i, q := range targets {
		q.Action = "tables"
		r := d.call(session.SessionID, q)
		if len(r.Objects) != 1 || r.Objects[0].Name != name || r.Objects[0].Catalog != q.Catalog || r.Objects[0].Schema != q.Schema {
			t.Fatalf("wrong namespace for %s/%s: %+v", q.Catalog, q.Schema, r.Objects)
		}
		q.Action = "describe"
		r = d.call(session.SessionID, q)
		if len(r.Columns) != 1 || !strings.EqualFold(r.Columns[0].Name, fmt.Sprintf("col%d", i+1)) {
			t.Fatalf("wrong columns: %+v", r.Columns)
		}
		q.Action = "browse"
		target := quoted(fmt.Sprintf("%s%d", prefix, i+1)) + "." + quoted(name)
		if namespace == "both" {
			target = quoted(q.Catalog) + "." + target
		}
		q.SQL = "SELECT * FROM " + target
		if got := cellAt(d.call(session.SessionID, q), 0, 0); got != fmt.Sprint(i+1) {
			t.Fatalf("wrong value for %s/%s: %q", q.Catalog, q.Schema, got)
		}
	}
}

// Exercise the same discovery, filtered lists and member requests as the
// navigator. A successful unfiltered JDBC getTables call is not sufficient.
func TestDatabaseMetadata(t *testing.T) {
	cfg := databaseServerFixture(t, "")
	if cfg.ReadOnly || cfg.Probe != "" {
		t.Skip("requires disposable writable objects")
	}
	s, agent, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, FileAccess: true})
	_, session := connectTestDatabase(t, s, agent, cfg)
	md := session.Metadata
	if md == nil || !slices.Contains(md.Kinds, "TABLE") || !slices.Contains(md.Kinds, "VIEW") {
		t.Fatalf("missing relation capabilities: %+v", md)
	}
	t.Logf("namespaces=%+v kinds=%v globals=%v", md.Namespaces, md.Kinds, md.Globals)
	d := &nativeDatabase{t, s, session, session}
	// The top-level catalog must not replace the database passed to JDBC.
	var catalogSQL string
	switch cfg.Engine {
	case "doris":
		catalogSQL = "SELECT CURRENT_CATALOG()"
	case "starrocks":
		catalogSQL = "SELECT CATALOG()"
	}
	if catalogSQL != "" {
		r, err := s.DatabaseRun(t.Context(), session.SessionID, p.DBRequest{Action: "query", SQL: catalogSQL})
		if current := cellAt(r, 0, 0); err == nil && current != "" {
			if len(md.Namespaces) != 2 || md.Namespaces[0].Kind != "CATALOG" || md.Namespaces[0].Field != "schema" ||
				!md.Namespaces[0].Selectable || session.Schema != current || !md.Namespaces[1].Selectable ||
				md.Namespaces[1].Kind != "DATABASE" || md.Namespaces[1].Field != "catalog" {
				t.Fatalf("expected catalog %q above database %q, got %+v", current, session.Catalog, md.Namespaces)
			}
		}
	}
	catalog, schema := session.Catalog, session.Schema
	if cfg.Catalog != "" {
		catalog = cfg.Catalog
	}
	if cfg.Schema != "" {
		schema = cfg.Schema
	}
	for _, ns := range md.Namespaces {
		if !ns.Selectable {
			continue
		}
		current := catalog
		if ns.Field == "schema" {
			current = schema
		}
		r := d.call(session.SessionID, p.DBRequest{Action: ns.Field + "s", Catalog: catalog, Schema: schema, Search: current})
		if current != "" && !slices.ContainsFunc(r.Objects, func(o p.DBObject) bool { return strings.EqualFold(o.Name, current) }) {
			t.Errorf("%s picker missing %q", ns.Kind, current)
		}
	}
	for _, kind := range md.Kinds {
		t.Run(kind, func(t *testing.T) {
			q := p.DBRequest{Action: "objects", Catalog: catalog, Schema: schema, Limit: 2, ObjectType: kind}
			if md.Globals[kind] != "" {
				q.Schema = ""
				if md.Globals[kind] != "database" {
					q.Catalog = ""
				}
			}
			if slices.Contains([]string{"TABLE", "VIEW", "MATERIALIZED VIEW", "FOREIGN TABLE"}, kind) {
				q.Action = "tables"
			}
			r, err := s.DatabaseRun(t.Context(), session.SessionID, q)
			if err != nil {
				t.Fatalf("advertised %s: %v (%s)", kind, err, r.SQLState)
			}
			if len(r.Objects) > q.Limit {
				t.Errorf("page exceeded limit: %d", len(r.Objects))
			}
			for _, o := range r.Objects {
				if md.Globals[kind] == "database" {
					if o.Catalog != catalog || o.Schema != "" {
						t.Errorf("unexpected database owner: %+v", o)
					}
				} else if md.Globals[kind] != "" && (o.Catalog != "" || o.Schema != "") {
					t.Errorf("global object in local namespace: %+v", o)
				}
			}
		})
	}
	bad, err := s.DatabaseRun(t.Context(), session.SessionID, p.DBRequest{Action: "objects", ObjectType: "TABLE"})
	if err == nil || bad.SQLState != "0A000" {
		t.Errorf("relation accepted by non-relation endpoint: %v (%s)", err, bad.SQLState)
	}

	name := "bsm_" + p.ID()[:8]
	table, view := name+"_t", name+"_v"
	create, _ := databaseTestTable(cfg.Engine, table)
	d.create(create, "DROP TABLE "+table)
	d.create("CREATE VIEW "+view+" AS SELECT id FROM "+table, "DROP VIEW "+view)
	page := p.DBRequest{Action: "tables", Catalog: catalog, Schema: schema, Search: name, Limit: 1}
	first := d.call(session.SessionID, page)
	page.Offset = 1
	second := d.call(session.SessionID, page)
	if !first.More || second.More || len(first.Objects) != 1 || len(second.Objects) != 1 || first.Objects[0].Name == second.Objects[0].Name {
		t.Errorf("unexpected relation pages: %+v %+v", first.Objects, second.Objects)
	}
	find := func(action, kind, want string) p.DBObject {
		t.Helper()
		search := want
		if action == "tables" {
			search = name // both names match, so only the type filter separates them
		}
		r := d.call(session.SessionID, p.DBRequest{Action: action, Catalog: catalog, Schema: schema, ObjectType: kind, Search: search})
		if len(r.Objects) != 1 || !strings.EqualFold(r.Objects[0].Name, want) {
			t.Fatalf("%s filter expected %q, got %+v", kind, want, r.Objects)
		}
		return r.Objects[0]
	}
	base := find("tables", "TABLE", table)
	v := find("tables", "VIEW", view)
	if catalogSQL != "" && (base.Schema != schema || v.Schema != schema || base.Catalog != catalog || v.Catalog != catalog) {
		t.Errorf("wrong catalog or database on returned objects: %+v %+v", base, v)
	}
	info := d.call(session.SessionID, p.DBRequest{Action: "describe", Catalog: v.Catalog, Schema: v.Schema, Table: v.Name, ObjectType: v.Type})
	if len(info.Columns) != 1 || !strings.EqualFold(info.Columns[0].Name, "id") {
		t.Fatalf("unexpected view columns: %+v", info.Columns)
	}
	if cfg.Engine == "postgresql" && (len(info.Dependencies) != 1 || info.Dependencies[0].Name != base.Name || info.Dependencies[0].Schema != base.Schema) {
		t.Errorf("view dependencies: %+v", info.Dependencies)
	}
	if slices.Contains(md.Kinds, "INDEX") {
		index := name + "_ix"
		d.exec("CREATE INDEX " + index + " ON " + table + " (label)")
		if o := find("objects", "INDEX", index); o.OwnerTable != base.Name {
			t.Errorf("index parent: %+v", o)
		}
	}
	trigger := name + "_tr"
	var body string
	switch cfg.Engine {
	case "mysql", "mariadb":
		body = " BEFORE INSERT ON " + table + " FOR EACH ROW SET NEW.id = NEW.id"
	case "oracle", "dm":
		body = " BEFORE INSERT ON " + table + " BEGIN NULL; END;"
	case "sqlserver":
		body = " ON " + table + " AFTER INSERT AS BEGIN SET NOCOUNT ON END"
	case "db2":
		body = " NO CASCADE BEFORE INSERT ON " + table + " REFERENCING NEW AS n FOR EACH ROW SET n.id = n.id"
	case "sqlite":
		body = " BEFORE INSERT ON " + table + " BEGIN SELECT 1; END"
	case "postgresql":
		if slices.Contains(md.Kinds, "TYPE") {
			typeName := name + "_color"
			d.create("CREATE TYPE "+typeName+" AS ENUM ('red','blue')", "DROP TYPE "+typeName)
			if o := find("objects", "TYPE", typeName); o.Schema != schema || o.Catalog != catalog {
				t.Errorf("type namespace: %+v", o)
			}
		}
		fn := name + "_fn"
		d.create("CREATE FUNCTION "+fn+"() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$", "DROP FUNCTION "+fn+"()")
		if f := find("objects", "FUNCTION", fn); f.SpecificName == "" {
			t.Error("routine lost its specific name")
		}
		body = " BEFORE INSERT ON " + table + " FOR EACH ROW EXECUTE FUNCTION " + fn + "()"
	}
	if body != "" {
		create := "CREATE TRIGGER " + trigger + body
		if cfg.Engine == "postgresql" {
			d.create(create, "DROP TRIGGER "+trigger+" ON "+table)
		} else {
			d.exec(create)
		}
		if o := find("objects", "TRIGGER", trigger); o.OwnerTable != base.Name {
			t.Errorf("trigger parent: %+v", o)
		}
	}
}

package dbworker

import (
	"slices"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

func checkDiscovery(t *testing.T, info p.DBResponse, path []string, kinds ...string) {
	t.Helper()
	if info.Metadata == nil {
		t.Fatal("missing metadata capabilities on open")
	}
	var got []string
	for _, level := range info.Metadata.Namespaces {
		got = append(got, level.Kind)
	}
	if !slices.Equal(got, path) {
		t.Fatalf("namespace path %v, want %v", got, path)
	}
	for _, kind := range kinds {
		if !slices.Contains(info.Metadata.Kinds, kind) {
			t.Fatalf("%s missing from supported kinds %v", kind, info.Metadata.Kinds)
		}
	}
	for kind := range info.Metadata.Globals {
		if !slices.Contains(info.Metadata.Kinds, kind) {
			t.Fatalf("global object %s advertised without provider", kind)
		}
	}
}

func testObjectMetadata(t *testing.T, s *Session, info p.DBResponse, engine string) {
	query := func(sql string) { t.Helper(); run(t, s, p.DBRequest{Action: "query", SQL: sql}) }
	if engine == "sqlite" {
		checkDiscovery(t, info, []string{"DATABASE"}, "TABLE", "VIEW", "INDEX", "TRIGGER", "COLLATION")
		if info.Metadata.Globals["COLLATION"] != "server" {
			t.Fatal("missing server scope for collations")
		}
		// Collations belong to the connection, even with an unrelated database selected.
		collations := p.DBRequest{Action: "objects", ObjectType: "COLLATION", Catalog: "other", Limit: 1}
		first := run(t, s, collations)
		collations.Offset = 1
		next := run(t, s, collations)
		if !first.More || len(first.Objects) != 1 || len(next.Objects) != 1 || first.Objects[0].Name == next.Objects[0].Name {
			t.Fatal("collation page did not advance")
		}
		collations.Search, collations.Offset = "nocase", 0
		if page := run(t, s, collations); page.More || !slices.Equal(page.Objects, []p.DBObject{{Name: "NOCASE", Type: "COLLATION"}}) {
			t.Fatalf("expected unqualified NOCASE collation: %+v", page.Objects)
		}
	} else {
		checkDiscovery(t, info, []string{"CATALOG", "SCHEMA"}, "TABLE", "VIEW", "INDEX", "ROLE", "FUNCTION")
		if info.Metadata.Globals["ROLE"] != "server" {
			t.Fatal("missing server scope for roles")
		}
	}
	if slices.Contains(info.Metadata.Kinds, "TABLESPACE") {
		t.Fatal("unexpected tablespace capability")
	}
	for _, req := range []p.DBRequest{
		{Action: "objects", ObjectType: "TABLESPACE"},
		{Action: "objects", ObjectType: "TABLE"},
		{Action: "tables", ObjectType: "INDEX"},
	} {
		if reply, err := s.Call(t.Context(), req); err == nil || reply.SQLState != "0A000" || reply.Lost {
			t.Fatalf("invalid %s / %s should be rejected without losing the session: %v (%s)", req.Action, req.ObjectType, err, reply.SQLState)
		}
	}

	// A dot inside an identifier must not split the owner into path components.
	query(`CREATE TABLE "nav_parent" ("id" INT PRIMARY KEY)`)
	query(`CREATE TABLE "nav.child" ("parent_id" INT REFERENCES "nav_parent"("id"), "code" INT)`)
	query(`CREATE INDEX "nav_idx_a" ON "nav.child" ("code")`)
	query(`CREATE INDEX "nav_idx_b" ON "nav.child" ("parent_id")`)
	req := p.DBRequest{Action: "objects", Catalog: info.Catalog, Schema: info.Schema, ObjectType: "INDEX", Search: "NAV_IDX_", Limit: 1}
	for offset, name := range []string{"nav_idx_a", "nav_idx_b"} {
		req.Offset = offset
		page := run(t, s, req)
		if page.More != (offset == 0) || len(page.Objects) != 1 || page.Objects[0].Name != name ||
			page.Objects[0].OwnerTable != "nav.child" || page.Objects[0].Catalog != info.Catalog || page.Objects[0].Schema != info.Schema {
			t.Fatalf("index page at %d: %+v", offset, page.Objects)
		}
	}
	desc := run(t, s, p.DBRequest{Action: "describe", Catalog: info.Catalog, Schema: info.Schema, Table: "nav.child", ObjectType: "TABLE"})
	if len(desc.Columns) != 2 || !slices.ContainsFunc(desc.Indexes, func(index p.DBIndex) bool {
		return index.Name == "nav_idx_a" && slices.Equal(index.Columns, []string{"code"})
	}) || len(desc.ForeignKeys) != 1 || desc.ForeignKeys[0].Table != "nav_parent" ||
		!slices.Equal(desc.ForeignKeys[0].Columns, []string{"parent_id"}) || !slices.Equal(desc.ForeignKeys[0].ReferencedColumns, []string{"id"}) {
		t.Fatalf("members and foreign target: %+v", desc)
	}
	if engine == "sqlite" {
		query(`CREATE TRIGGER nav_trigger AFTER INSERT ON "nav.child" BEGIN SELECT 1; END`)
		rows := run(t, s, p.DBRequest{Action: "objects", ObjectType: "TRIGGER", Search: "nav_trigger"}).Objects
		if len(rows) != 1 || rows[0].OwnerTable != "nav.child" || rows[0].Name != "nav_trigger" {
			t.Fatalf("trigger ownership: %+v", rows)
		}
		ddl := p.DBRequest{Action: "ddl", Table: rows[0].Name, ObjectType: "TRIGGER", OwnerTable: rows[0].OwnerTable}
		source := run(t, s, ddl)
		if !source.NativeDDL || source.DDL != "CREATE TRIGGER nav_trigger AFTER INSERT ON \"nav.child\" BEGIN SELECT 1; END" {
			t.Errorf("trigger DDL: %q", source.DDL)
		}
		ddl.OwnerTable = "nav_parent"
		if _, err := s.Call(t.Context(), ddl); err == nil {
			t.Fatal("loaded trigger for a different owner")
		}
		return
	}

	query(`CREATE ROLE NAV_ROLE`)
	roles := run(t, s, p.DBRequest{Action: "objects", Schema: info.Schema, Catalog: info.Catalog, ObjectType: "ROLE", Search: "nav_role"}).Objects
	if len(roles) != 1 || roles[0].Name != "NAV_ROLE" || roles[0].Schema != "" || roles[0].Catalog != "" || roles[0].OwnerTable != "" {
		t.Fatalf("global role assigned to current namespace: %+v", roles)
	}
	// Integer.toString exposes two signatures with the same alias.
	query(`CREATE ALIAS "nav_function" FOR 'java.lang.Integer.toString'`)
	fns := run(t, s, p.DBRequest{Action: "objects", ObjectType: "FUNCTION", Search: "nav_function"}).Objects
	if len(fns) != 2 || fns[0].Name != fns[1].Name || fns[0].SpecificName == "" || fns[1].SpecificName == "" ||
		fns[0].SpecificName == fns[1].SpecificName {
		t.Fatalf("ambiguous overloaded functions: %+v", fns)
	}
}

func testPostgresObjectMetadata(t *testing.T, s *Session, info p.DBResponse) {
	checkDiscovery(t, info, []string{"DATABASE", "SCHEMA"}, "ROLE", "TABLESPACE", "FOREIGN TABLE", "MATERIALIZED VIEW")
	// The enclosing test rolls back both schemas. Keep the source tables'
	// names identical to catch deduplication by name instead of object ID.
	prefix := "bs_dependencies_" + p.ID()[:10]
	a, b := prefix+"_a", prefix+"_b"
	for _, schema := range []string{a, b} {
		pgQuery(t, s, "CREATE SCHEMA "+schema)
		pgQuery(t, s, "CREATE TABLE "+schema+".records (id INT, label TEXT)")
	}
	pgQuery(t, s, "CREATE VIEW "+a+".joined AS SELECT x.id,x.label,y.label AS other FROM "+
		b+".records y JOIN "+a+".records x ON x.id=y.id")
	pgQuery(t, s, "CREATE MATERIALIZED VIEW "+b+".cached AS SELECT id,label FROM "+a+".joined")
	pgQuery(t, s, "CREATE VIEW "+b+".summary AS SELECT * FROM "+b+".cached")

	check := func(schema, name, kind string, targets ...p.DBObject) {
		t.Helper()
		desc := run(t, s, p.DBRequest{Action: "describe", Catalog: info.Catalog, Schema: schema, Table: name, ObjectType: kind})
		if len(desc.Columns) == 0 || !slices.Equal(desc.Dependencies, targets) {
			t.Fatalf("%s.%s direct dependencies: got %+v, want %+v", schema, name, desc.Dependencies, targets)
		}
	}
	check(a, "records", "TABLE")
	check(a, "joined", "VIEW",
		p.DBObject{Catalog: info.Catalog, Schema: a, Name: "records", Type: "TABLE"},
		p.DBObject{Catalog: info.Catalog, Schema: b, Name: "records", Type: "TABLE"})
	check(b, "cached", "MATERIALIZED VIEW", p.DBObject{Catalog: info.Catalog, Schema: a, Name: "joined", Type: "VIEW"})
	check(b, "summary", "VIEW", p.DBObject{Catalog: info.Catalog, Schema: b, Name: "cached", Type: "MATERIALIZED VIEW"})

	// Server objects should still be available without a usable search path.
	pgQuery(t, s, "SET LOCAL search_path TO no_such_schema")
	for _, kind := range []string{"ROLE", "TABLESPACE"} {
		req := p.DBRequest{Action: "objects", ObjectType: kind, Limit: 1}
		page := run(t, s, req)
		if len(page.Objects) != 1 || page.Objects[0].Name == "" || page.Objects[0].Type != kind ||
			page.Objects[0].Schema != "" || page.Objects[0].Catalog != "" || page.Objects[0].OwnerTable != "" {
			t.Fatalf("invalid global %s metadata", kind)
		}
		// pg_default and pg_global are present even on a fresh cluster.
		if kind == "TABLESPACE" {
			req.Offset = 1
			next := run(t, s, req)
			if !page.More || len(next.Objects) != 1 || next.Objects[0].Name == page.Objects[0].Name {
				t.Fatal("tablespace page did not advance")
			}
		}
	}
}

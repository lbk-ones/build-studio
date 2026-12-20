package dbworker

import (
	"reflect"
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

// Exercise this subtest against each compatibility database with
// DBWORKER_DIALECT_TEST. The transaction owns both randomly named schemas.
func testOpenGaussForeignKeys(t *testing.T, s *Session, opened p.DBResponse) {
	query := func(sql string) p.DBResponse {
		t.Helper()
		return run(t, s, p.DBRequest{Action: "query", SQL: sql})
	}
	run(t, s, p.DBRequest{Action: "begin"})
	defer run(t, s, p.DBRequest{Action: "rollback"})
	mode := query("SHOW sql_compatibility")
	if len(mode.Rows) != 1 || len(mode.Rows[0]) != 1 || mode.Rows[0][0] == nil || *mode.Rows[0][0] != opened.Compatibility {
		t.Fatalf("reported openGauss compatibility %q does not match the server", opened.Compatibility)
	}
	t.Logf("openGauss %s compatibility", opened.Compatibility)
	prefix := "bs_fk_" + p.ID()[:9]
	local, remote := prefix+"_child", prefix+"_parent"
	query("CREATE SCHEMA " + local)
	query("CREATE SCHEMA " + remote)
	// Identical names in separate schemas must not mix imported and
	// exported relationships. The physical column order differs from both
	// composite key orders, and two constraints reference the same table.
	table := "items"
	parent := remote + "." + table
	query("CREATE TABLE " + parent + " (tenant INTEGER NOT NULL, id INTEGER NOT NULL, PRIMARY KEY (id,tenant))")
	query("CREATE TABLE " + local + "." + table + " (" +
		"tenant INTEGER, local_id INTEGER UNIQUE, alternate INTEGER, next_id INTEGER, " +
		"CONSTRAINT fk_first FOREIGN KEY (local_id,tenant) REFERENCES " + parent + "(id,tenant) ON UPDATE CASCADE ON DELETE SET NULL, " +
		"CONSTRAINT fk_second FOREIGN KEY (alternate,tenant) REFERENCES " + parent + "(id,tenant) ON UPDATE RESTRICT ON DELETE CASCADE, " +
		"CONSTRAINT fk_self FOREIGN KEY (next_id) REFERENCES " + local + "." + table + "(local_id) ON DELETE SET DEFAULT)")
	req := p.DBRequest{Action: "describe", Catalog: opened.Catalog, Schema: local, Table: table, ObjectType: "TABLE"}
	desc := run(t, s, req)
	expected := map[string]p.DBForeignKey{
		"fk_first":  {Name: "fk_first", Catalog: opened.Catalog, Schema: remote, Table: table, Columns: []string{"local_id", "tenant"}, ReferencedColumns: []string{"id", "tenant"}, OnUpdate: "CASCADE", OnDelete: "SET NULL"},
		"fk_second": {Name: "fk_second", Catalog: opened.Catalog, Schema: remote, Table: table, Columns: []string{"alternate", "tenant"}, ReferencedColumns: []string{"id", "tenant"}, OnUpdate: "RESTRICT", OnDelete: "CASCADE"},
		"fk_self":   {Name: "fk_self", Catalog: opened.Catalog, Schema: local, Table: table, Columns: []string{"next_id"}, ReferencedColumns: []string{"local_id"}, OnUpdate: "NO ACTION", OnDelete: "SET DEFAULT"},
	}
	if len(desc.ForeignKeys) != len(expected) {
		t.Fatalf("expected %d imported keys, got %+v (%s)", len(expected), desc.ForeignKeys, desc.Message)
	}
	for _, fk := range desc.ForeignKeys {
		want, exists := expected[fk.Name]
		if !exists || !reflect.DeepEqual(fk, want) {
			t.Errorf("unexpected key %+v, want %+v", fk, want)
		}
		delete(expected, fk.Name)
	}
	req.Schema = remote
	if other := run(t, s, req); len(other.ForeignKeys) != 0 || other.Message != "" {
		t.Errorf("unrelated schema: %+v (%s)", other.ForeignKeys, other.Message)
	}
	query("SELECT 1")
}

func testDolphinGenerated(t *testing.T, s *Session, opened p.DBResponse, name string) {
	query := func(sql string) p.DBResponse { t.Helper(); return run(t, s, p.DBRequest{Action: "query", SQL: sql}) }
	query("CREATE TABLE " + name + " (id BIGINT AUTO_INCREMENT PRIMARY KEY, qty INTEGER DEFAULT 7, " +
		"doubled INTEGER GENERATED ALWAYS AS (qty * 2) STORED, label VARCHAR(32) DEFAULT 'AUTO_INCREMENT')")
	defer query("DROP TABLE " + name)
	desc := run(t, s, p.DBRequest{Action: "describe", Catalog: opened.Catalog, Schema: opened.Schema, Table: name, ObjectType: "TABLE"})
	c := desc.Columns
	if len(c) != 4 || !c[0].PrimaryKey || !c[0].AutoIncrement || c[0].Generated || c[0].Default != "" ||
		c[1].Default != "7" || c[1].AutoIncrement || c[1].Generated ||
		!c[2].Generated || c[2].AutoIncrement || c[2].Default != "" ||
		c[3].Generated || c[3].AutoIncrement || !strings.Contains(c[3].Default, "'AUTO_INCREMENT'") {
		t.Errorf("Dolphin auto_increment or generated metadata: %+v", c)
	}
	query("INSERT INTO " + name + " (qty) VALUES (8),(9)")
	got := query("SELECT id,doubled,label FROM " + name + " ORDER BY id")
	expected := [][]*string{{val("1"), val("16"), val("AUTO_INCREMENT")}, {val("2"), val("18"), val("AUTO_INCREMENT")}}
	if !reflect.DeepEqual(got.Rows, expected) {
		t.Fatal("unexpected auto_increment, generated or literal default values")
	}
}

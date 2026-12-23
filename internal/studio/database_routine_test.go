package studio

import (
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

// Round-trip native definitions, including two otherwise indistinguishable
// PostgreSQL functions and a MySQL SHOW CREATE header with a DEFINER.
func TestDatabaseRoutineDefinitions(t *testing.T) {
	cfg := databaseServerFixture(t, "")
	if cfg.ReadOnly || cfg.Probe != "" || cfg.Engine != "postgresql" && cfg.Engine != "mysql" && cfg.Engine != "mariadb" {
		t.Skip("requires writable MySQL, MariaDB or PostgreSQL")
	}
	d, _ := openNativeDatabase(t, cfg.Engine)
	table := "bs_ddl_" + p.ID()[:8]
	d.create("CREATE TABLE "+table+" (v INTEGER)", "DROP TABLE "+table)
	fn, proc, trg := table+"_f", table+"_p", table+"_tr"
	pg := cfg.Engine == "postgresql"
	if pg {
		d.create("CREATE FUNCTION "+fn+"(v INTEGER) RETURNS INTEGER LANGUAGE plpgsql AS $f$ BEGIN IF v=0 THEN RETURN 10; END IF; RETURN v+1; END; $f$", "DROP FUNCTION "+fn+"(integer)")
		d.create("CREATE FUNCTION "+fn+"(v TEXT) RETURNS TEXT LANGUAGE sql AS $$ SELECT v || ';ok' $$", "DROP FUNCTION "+fn+"(text)")
		d.create("CREATE PROCEDURE "+proc+"() LANGUAGE plpgsql AS $proc$ BEGIN INSERT INTO "+table+" VALUES (1); PERFORM 'a;b'; END; $proc$", "DROP PROCEDURE "+proc+"()")
		d.create("CREATE FUNCTION "+trg+"_fn() RETURNS TRIGGER LANGUAGE plpgsql AS $$ BEGIN NEW.v:=NEW.v+1; RETURN NEW; END; $$", "DROP FUNCTION "+trg+"_fn()")
		d.create("CREATE TRIGGER "+trg+" BEFORE INSERT ON "+table+" FOR EACH ROW EXECUTE FUNCTION "+trg+"_fn()", "DROP TRIGGER "+trg+" ON "+table)
	} else {
		d.create("CREATE FUNCTION "+fn+"(v INTEGER) RETURNS INTEGER DETERMINISTIC BEGIN IF v=0 THEN RETURN 10; END IF; RETURN v+1; END", "DROP FUNCTION "+fn)
		d.create("CREATE PROCEDURE "+proc+"() BEGIN DECLARE a VARCHAR(8) DEFAULT 'a;b'; INSERT INTO "+table+" VALUES (1); END", "DROP PROCEDURE "+proc)
		d.create("CREATE TRIGGER "+trg+" BEFORE INSERT ON "+table+" FOR EACH ROW BEGIN SET NEW.v = NEW.v+1; END", "DROP TRIGGER "+trg)
	}
	for kind, name := range map[string]string{"FUNCTION": fn, "PROCEDURE": proc, "TRIGGER": trg} {
		req := p.DBRequest{Action: "objects", Catalog: d.reader.Catalog, Schema: d.reader.Schema, Search: name, ObjectType: kind}
		objects := d.call(d.reader.SessionID, req).Objects
		if len(objects) == 0 || pg && kind == "FUNCTION" && len(objects) != 2 {
			t.Fatalf("bad %s list: %+v", kind, objects)
		}
		req.Action, req.Table, req.Search = "ddl", name, ""
		if pg && kind == "FUNCTION" {
			if _, err := d.s.DatabaseRun(t.Context(), d.reader.SessionID, req); err == nil {
				t.Fatal("ambiguous function resolved without a signature")
			}
		}
		for _, o := range objects {
			req.SpecificName, req.OwnerTable = o.SpecificName, o.OwnerTable
			source := d.call(d.reader.SessionID, req)
			if !source.NativeDDL || !strings.Contains(source.DDL, name) {
				t.Fatalf("wrong %s: %q", kind, source.DDL)
			}
			if !pg {
				d.exec("DROP " + kind + " " + name)
			} else if kind == "TRIGGER" {
				d.exec("DROP TRIGGER " + name + " ON " + table)
			}
			d.exec(strings.Replace(source.DDL, "RETURN v+1", "RETURN v+3", 1))
		}
	}
	d.exec("CALL " + proc + "()")
	d.check("SELECT v FROM "+table, "2")
	d.check("SELECT "+fn+"(2)", "5")
	if pg {
		d.check("SELECT "+fn+"('x'::text)", "x;ok")
		for suffix, decl := range map[string]string{"_enum": "AS ENUM ('a','it''s')", "_row": "AS (s text,n integer)"} {
			name := table + suffix
			d.create("CREATE TYPE "+name+" "+decl, "DROP TYPE "+name)
			source := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Schema: d.reader.Schema, Table: name, ObjectType: "TYPE"})
			if source.NativeDDL || !strings.Contains(source.DDL, name) {
				t.Fatalf("missing type definition %q", source.DDL)
			}
			d.exec("DROP TYPE " + name)
			d.exec(source.DDL)
		}
	}
	index := table + "_ix"
	d.exec("CREATE UNIQUE INDEX " + index + " ON " + table + " (v DESC)")
	indexDDL := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Catalog: d.reader.Catalog, Schema: d.reader.Schema, Table: index, ObjectType: "INDEX", OwnerTable: table})
	if indexDDL.NativeDDL != pg || !strings.Contains(indexDDL.DDL, index) {
		t.Fatalf("wrong index source: %s", indexDDL.DDL)
	}
	if pg {
		d.exec("DROP INDEX " + index)
	} else {
		d.exec("DROP INDEX " + index + " ON " + table)
	}
	d.exec(indexDDL.DDL)
}

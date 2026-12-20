package studio

import (
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

// Run only against a supplied disposable instance. A download, socket probe
// or protocol-compatible server never counts as a pass for these cases.
func vendorFixture(t *testing.T, engine, versionSQL string) (*nativeDatabase, string) {
	t.Helper()
	d, _ := openNativeDatabase(t, engine)
	if strings.TrimSpace(cellAt(d.read(versionSQL), 0, 0)) == "" {
		t.Fatalf("no version returned for %s", engine)
	}
	name := "bs_" + p.ID()[:10]
	d.create("CREATE TABLE "+name+" (id INTEGER NOT NULL PRIMARY KEY, label VARCHAR(60) DEFAULT 'plain')", "DROP TABLE "+name)
	d.exec("INSERT INTO " + name + " (id,label) VALUES (1,'中文;数据')")
	d.exec("INSERT INTO " + name + " (id) VALUES (2)")
	d.check("SELECT label FROM "+name+" ORDER BY id", "中文;数据", "plain")
	d.denied("UPDATE " + name + " SET label='rejected'")
	return d, name
}

func vendorDDL(t *testing.T, d *nativeDatabase, name string, native bool) string {
	t.Helper()
	list := d.call(d.reader.SessionID, p.DBRequest{Action: "tables", Schema: d.reader.Schema, Catalog: d.reader.Catalog, Search: name})
	for _, obj := range list.Objects {
		if !strings.EqualFold(obj.Name, name) {
			continue
		}
		q := p.DBRequest{Action: "ddl", Catalog: obj.Catalog, Schema: obj.Schema, Table: obj.Name, ObjectType: obj.Type}
		r := d.call(d.reader.SessionID, q)
		if !strings.Contains(strings.ToLower(r.DDL), name) || native && !r.NativeDDL || !r.NativeDDL && r.Message == "" {
			t.Fatalf("incomplete %s definition for %s, native=%v", obj.Type, name, r.NativeDDL)
		}
		return r.DDL
	}
	t.Fatalf("missing object %s", name)
	return ""
}

func TestDatabaseDMNative(t *testing.T) {
	d, name := vendorFixture(t, "dm", "SELECT * FROM V$VERSION")
	d.check("SELECT DECODE(id,1,NVL(label,'?'),'next') FROM "+name+" ORDER BY id", "中文;数据", "next")
	d.check("SELECT LEVEL FROM DUAL CONNECT BY LEVEL<=3", "1", "2", "3")
	d.exec("DECLARE n INT; BEGIN n := 3; INSERT INTO " + name + " (id,label) VALUES (n,'DM;8'); END;\n/")
	d.exec("MERGE INTO " + name + " t USING (SELECT 3 id FROM DUAL) s ON (t.id=s.id) WHEN MATCHED THEN UPDATE SET label='merged'")
	d.check("SELECT label FROM "+name+" WHERE id=3", "merged")
	vendorDDL(t, d, name, true)
}

func TestDatabaseGaussDBNative(t *testing.T) {
	d, name := vendorFixture(t, "gaussdb", "SELECT version()")
	if mode := cellAt(d.read("SHOW sql_compatibility"), 0, 0); mode == "" || mode != d.reader.Compatibility {
		t.Fatalf("GaussDB mode %q, session %q", mode, d.reader.Compatibility)
	}
	d.exec("MERGE INTO " + name + " t USING (SELECT 1 AS id) s ON (s.id=t.id) WHEN MATCHED THEN UPDATE SET label='gauss'")
	d.check("SELECT label FROM "+name+" WHERE id=1", "gauss")
	parts := name + "_pt"
	d.create("CREATE TABLE "+parts+" (id INTEGER) PARTITION BY RANGE (id) (PARTITION p1 VALUES LESS THAN (10), PARTITION p2 VALUES LESS THAN (100))", "DROP TABLE "+parts)
	d.exec("INSERT INTO " + parts + " VALUES (13)")
	d.check("SELECT id FROM "+parts+" PARTITION(p2)", "13")
	if !strings.Contains(strings.ToUpper(vendorDDL(t, d, parts, true)), "PARTITION BY RANGE") {
		t.Fatal("GaussDB native partition information missing")
	}
}

func TestDatabaseKingbaseNative(t *testing.T) {
	d, name := vendorFixture(t, "kingbase", "SELECT version()")
	d.check("SELECT count(*) FROM sys_catalog.sys_class c JOIN sys_catalog.sys_namespace n ON c.relnamespace=n.oid "+
		"WHERE n.nspname=current_schema() AND lower(c.relname)='"+name+"'", "1")
	vendorDDL(t, d, name, false)
	verifyVendorView(t, d, name)
}

func TestDatabaseGBaseNative(t *testing.T) {
	d, name := vendorFixture(t, "gbase", "SELECT FIRST 1 DBINFO('version_gbase','full') FROM systables")
	d.check("SELECT FIRST 1 label FROM "+name+" ORDER BY id DESC", "plain")
	d.check("SELECT SKIP 1 FIRST 1 label FROM "+name+" ORDER BY id", "plain")
	vendorDDL(t, d, name, false)
	verifyVendorView(t, d, name)
}

func verifyVendorView(t *testing.T, d *nativeDatabase, name string) {
	t.Helper()
	view := "bs_v_" + p.ID()[:10]
	d.create("CREATE VIEW "+view+" AS SELECT id,label FROM "+name+" WHERE id=1", "DROP VIEW "+view)
	d.check("SELECT label FROM "+view, "中文;数据")
	if !strings.Contains(strings.ToLower(vendorDDL(t, d, view, true)), name) {
		t.Fatal("native view has no source table")
	}
}

func TestDatabaseShenzhouNative(t *testing.T) {
	d, name := vendorFixture(t, "shenzhou", "SELECT version()")
	vendorDDL(t, d, name, false)
	verifyVendorView(t, d, name)
	d.check("SELECT count(*) FROM V_SYS_VIEWS WHERE lower(definition) LIKE '%"+name+"%'", "1")
}

func TestDatabaseVastbaseNative(t *testing.T) {
	d, name := vendorFixture(t, "vastbase", "SELECT version()")
	d.check("SELECT current_schema()::text", d.reader.Schema)
	d.check("SELECT $tag$Vastbase;测试$tag$ FROM "+name+" WHERE id=1", "Vastbase;测试")
	vendorDDL(t, d, name, false)
	verifyVendorView(t, d, name)
}

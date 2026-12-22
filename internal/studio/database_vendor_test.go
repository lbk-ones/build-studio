package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"build-studio/internal/dbfile"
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
		if !r.NativeDDL && strings.HasPrefix(r.Message, "达梦只读会话不允许 GET_DDL") {
			if !strings.Contains(strings.ToLower(r.DDL), name) {
				t.Fatal("missing read-only DM definition", r.DDL)
			}
			t.Logf("verified DM read-only fallback for %s", obj.Type)
			// Still require native definitions and identity details on the
			// writable connection, even on versions with a mutating GET_DDL.
			r = d.call(d.writable.SessionID, q)
		}
		if !strings.Contains(strings.ToLower(r.DDL), name) || native && !r.NativeDDL || !r.NativeDDL && r.Message == "" {
			t.Fatalf("incomplete %s definition for %s, native=%v", obj.Type, name, r.NativeDDL)
		}
		return r.DDL
	}
	t.Fatalf("missing object %s", name)
	return ""
}

func TestDatabaseDMNative(t *testing.T) {
	d, name := vendorFixture(t, "dm", "SELECT ID_CODE() FROM DUAL")
	if build := strings.TrimLeft(strings.TrimSpace(cellAt(d.read("SELECT ID_CODE() FROM DUAL"), 0, 0)), "-"); !strings.Contains(d.reader.Version, build) {
		t.Errorf("DM version %q missing build %q", d.reader.Version, build)
	}
	d.check("SELECT SF_GET_SCHEMA_NAME_BY_ID(CURRENT_SCHID()) FROM DUAL", d.reader.Schema)
	d.check("SELECT DECODE(id,1,NVL(label,'?'),'next') FROM "+name+" ORDER BY id", "中文;数据", "next")
	d.check("SELECT LEVEL FROM DUAL CONNECT BY LEVEL<=3", "1", "2", "3")
	d.exec("DECLARE n INT; BEGIN n := 3; INSERT INTO " + name + " (id,label) VALUES (n,'DM;8'); END;\n/")
	d.exec("MERGE INTO " + name + " t USING (SELECT 3 id FROM DUAL) s ON (t.id=s.id) WHEN MATCHED THEN UPDATE SET label='merged'")
	d.check("SELECT label FROM "+name+" WHERE id=3", "merged")
	vendorDDL(t, d, name, true)
	verifyVendorView(t, d, name)
	plan := d.call(d.reader.SessionID, p.DBRequest{Action: "explain", SQL: "SELECT * FROM " + name + " WHERE id=3"})
	if len(plan.Rows) < 2 || len(plan.Columns) != 1 || !strings.Contains(cellAt(plan, 0, 0), "#") {
		t.Errorf("empty DM EXPLAIN result: %s", plan.Message)
	}
	raw := d.call(d.writable.SessionID, p.DBRequest{Action: "query", SQL: "/* plan */ EXPLAIN SELECT * FROM " + name + " WHERE id=3", Limit: 1})
	if !raw.More || raw.Cursor == "" || cellAt(raw, 0, 0) != cellAt(plan, 0, 0) {
		t.Fatal("raw DM EXPLAIN did not produce a paginated text plan")
	}
	rest := d.call(d.writable.SessionID, p.DBRequest{Action: "fetch", Cursor: raw.Cursor})
	if rest.More || cellAt(rest, 0, 0) != cellAt(plan, 1, 0) {
		t.Fatal("lost DM plan text while paging")
	}
	d.denied("EXPLAIN FOR SELECT * FROM " + name + " WHERE id=3")
	d.denied("EXPLAIN AS " + name + " FOR SELECT * FROM " + name)
	structured := d.exec("EXPLAIN FOR SELECT * FROM " + name + " WHERE id=3")
	if len(structured.Rows) == 0 || len(structured.Columns) < 2 {
		t.Fatal("structured DM EXPLAIN FOR result missing")
	}
	named := d.exec("EXPLAIN AS " + name + " FOR SELECT * FROM " + name)
	if !strings.EqualFold(cellAt(named, 0, 1), name) {
		t.Fatal("named DM EXPLAIN AS ... FOR result missing")
	}
	verifyDMTypes(t, d, name+"_types")
	verifyDMGrid(t, d, name+"_grid")
	// DDL_AUTO_COMMIT affects the ALTER itself. In both modes prior DML
	// commits before the DDL even though JDBC autocommit stays disabled.
	rw := d.writable.SessionID
	d.call(rw, p.DBRequest{Action: "begin"})
	d.exec("INSERT INTO " + name + " (id) VALUES (4)")
	ddl := d.exec("ALTER TABLE " + name + " ADD memo VARCHAR(32)")
	d.call(rw, p.DBRequest{Action: "rollback"})
	rows := cellAt(d.read("SELECT COUNT(*) FROM "+name+" WHERE id=4"), 0, 0)
	ncols := len(d.read("SELECT * FROM " + name + " WHERE 1=0").Columns)
	t.Logf("DM DDL: rows after INSERT, ALTER and rollback = %s, columns = %d, JDBC transaction flag = %t", rows, ncols, ddl.InTransaction)
	if !ddl.InTransaction || !strings.Contains(ddl.Message, "隐式提交") || rows != "1" || (ncols != 2 && ncols != 3) {
		t.Fatalf("missing DM DDL warning or unexpected row count: %q, %q", ddl.Message, rows)
	}
}

func verifyDMTypes(t *testing.T, d *nativeDatabase, name string) {
	t.Helper()
	d.create("CREATE TABLE "+name+" (id INTEGER IDENTITY(5,2) PRIMARY KEY, d DATE, ts TIMESTAMP(6), txt CLOB)", "DROP TABLE "+name)
	d.exec("INSERT INTO " + name + " (d,ts,txt) VALUES (TO_DATE('2026-03-30 05:26:12','YYYY-MM-DD HH24:MI:SS')," +
		"TIMESTAMP '2026-01-01 15:13:44.333333','中文;文本')")
	ddl := vendorDDL(t, d, name, true)
	if !strings.Contains(strings.ToUpper(ddl), "IDENTITY") {
		t.Errorf("identity missing from native DDL: %q", ddl)
	}
	desc := d.call(d.reader.SessionID, p.DBRequest{Action: "describe", Schema: d.reader.Schema, Table: strings.ToUpper(name), ObjectType: "TABLE"})
	if len(desc.Columns) != 4 || !desc.Columns[0].AutoIncrement || !desc.Columns[0].PrimaryKey {
		t.Errorf("unexpected identity metadata: %+v", desc.Columns)
	}
	v := d.read("SELECT id,d,ts,txt,TO_CHAR(d,'YYYY-MM-DD HH24:MI:SS') FROM " + name)
	if len(v.Rows) != 1 || len(v.Columns) != 5 || cellAt(v, 0, 0) != "5" || cellAt(v, 0, 3) != "中文;文本" ||
		cellAt(v, 0, 2) != "2026-01-01 15:13:44.333333" {
		t.Fatalf("DM IDENTITY, TIMESTAMP(6) or CLOB read failed, got %d columns, time %q", len(v.Columns), cellAt(v, 0, 2))
	}
	reported, actual := cellAt(v, 0, 1), cellAt(v, 0, 4)
	t.Logf("DM DATE as %s (JDBC %d): %q, stored %q", v.Columns[1].Type, v.Columns[1].JDBCType, reported, actual)
	if actual == "" || !strings.HasPrefix(reported, strings.TrimSuffix(actual, " 00:00:00")) {
		t.Errorf("DM DATE lost the time part")
	}
}

func verifyDMGrid(t *testing.T, d *nativeDatabase, name string) {
	t.Helper()
	table := p.DBObject{Schema: d.reader.Schema, Name: name, Type: "TABLE"}
	target, _ := databaseTargetName("dm", "", table)
	d.create("CREATE TABLE "+target+` ("id" BIGINT IDENTITY(1,1) PRIMARY KEY, "stamp" DATETIME(9),
		"event" TIMESTAMP(9) WITH TIME ZONE, "alarm" TIME(6) WITH TIME ZONE, "day" DATE,
		"body" CLOB, "raw_data" BLOB, "flag" BIT DEFAULT 1)`, "DROP TABLE "+target)
	desc := d.call(d.reader.SessionID, p.DBRequest{Action: "describe", Schema: table.Schema, Table: name, ObjectType: table.Type})
	if len(desc.Columns) != 8 || desc.Columns[0].Name != "id" || !desc.Columns[0].AutoIncrement ||
		desc.Columns[2].JDBCType != 2014 || desc.Columns[3].JDBCType != 2013 ||
		desc.Columns[2].Scale == nil || *desc.Columns[2].Scale != 9 ||
		desc.Columns[3].Scale == nil || *desc.Columns[3].Scale != 6 {
		t.Fatalf("unexpected quoted DM columns: %+v", desc.Columns)
	}
	mapping := []string{"stamp", "event", "alarm", "day", "body", "raw_data"}
	insert, _, err := databaseInsert("dm", "", DatabaseImport{Table: table, Mapping: mapping}, desc.Columns)
	if err != nil {
		t.Fatal(err)
	}
	day := "2026-03-30"
	if desc.Columns[4].JDBCType == 93 {
		day += " 05:26:12" // COMPATIBLE_MODE=2
	}
	values := []string{"2026-01-01 15:13:44.333333444", "2026-01-02 03:04:05.123456789 +05:45", "03:04:05.123456 +05:45", day, "中文;文本", "0x0001ff"}
	row := make([]*string, len(values))
	for i := range values {
		row[i] = &values[i]
	}
	insert.Batch = [][]*string{row}
	d.call(d.writable.SessionID, insert)
	r := d.read(`SELECT "stamp","event","alarm","day","body","raw_data","flag" FROM ` + target)
	for i, want := range append(values, "1") {
		if got := cellAt(r, 0, i); got != want {
			t.Errorf("DM typed insert column %d: got %q, want %q", i, got, want)
		}
	}
	utc := d.call(d.reader.SessionID, p.DBRequest{Action: "query",
		SQL:        "SELECT CAST(? AS TIMESTAMP(6) WITH TIME ZONE), CAST(? AS TIME(6) WITH TIME ZONE) FROM DUAL",
		ParamTypes: []string{"TIMESTAMP WITH TIME ZONE", "TIME WITH TIME ZONE"},
		Params:     []*string{new("2026-01-02 03:04:05.123456 Z"), new("03:04:05.123456 -00:30")}})
	if cellAt(utc, 0, 0) != "2026-01-02 03:04:05.123456 +00:00" || cellAt(utc, 0, 1) != "03:04:05.123456 -00:30" {
		t.Fatal("DM offset binding lost UTC or a negative partial hour")
	}
	// LOB locators require a content comparison, including for stale edits.
	edit := p.DBRequest{Action: "query", SQL: "UPDATE " + target + ` SET "raw_data"=? WHERE "id"=1
		AND DBMS_LOB.COMPARE("body",?)=0 AND DBMS_LOB.COMPARE("raw_data",?)=0`,
		ParamTypes: []string{"BINARY", "CLOB", "BINARY"}, Params: []*string{new("0x01"), row[4], row[5]}}
	for _, want := range []int64{1, 0} {
		if affected := d.call(d.writable.SessionID, edit).Affected; affected != want {
			t.Fatalf("DM LOB optimistic update affected %d, want %d", affected, want)
		}
	}
	d.exec("INSERT INTO " + target + " DEFAULT VALUES")
	d.check(`SELECT "id" FROM `+target+` ORDER BY "id"`, "1", "2")
	// The ninth record isn't previewed. Validate it before JDBC can
	// round fractional seconds and roll back the earlier two batches.
	path := filepath.Join(t.TempDir(), "times.csv")
	data := "alarm\n" + strings.Repeat("03:04:05.123456 +05:45\n", 8) + "03:04:05.1234567 +05:45\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	src, view, err := PreviewDatabaseFile(path, dbfile.Options{Format: "csv", Header: true})
	if err != nil || len(view.Rows) != 8 {
		t.Fatal("DM preview:", err)
	}
	_, err = d.s.DatabaseImport(t.Context(), src, DatabaseImport{SessionID: d.writable.SessionID,
		Table: table, Mode: "atomic", BatchSize: 3, Mapping: view.Columns}, nil)
	if err == nil || !strings.Contains(err.Error(), "第 9 行") || !strings.Contains(err.Error(), "已回滚") {
		t.Fatalf("expected DM fractional precision error with rollback: %v", err)
	}
	d.check("SELECT COUNT(*) FROM "+target, "2")
}

func TestDatabaseGaussDBNative(t *testing.T) {
	d, name := vendorFixture(t, "gaussdb", "SELECT version()")
	if mode := cellAt(d.read("SHOW sql_compatibility"), 0, 0); mode == "" || mode != d.reader.Compatibility {
		t.Fatalf("GaussDB mode %q, session %q", mode, d.reader.Compatibility)
	}
	build := cellAt(d.read("SELECT version()"), 0, 0)
	_, release, _ := strings.Cut(strings.ToLower(build), "gaussdb kernel ")
	fields := strings.Fields(release)
	if d.reader.Product != "GaussDB" || len(fields) == 0 || !strings.EqualFold(strings.TrimSuffix(fields[0], ")"), d.reader.Version) {
		t.Fatalf("GaussDB kernel mismatch: %q %q in %q", d.reader.Product, d.reader.Version, build)
	}
	t.Logf("GaussDB compatibility %s, %s", d.reader.Compatibility, build)
	switch d.reader.Compatibility {
	case "A":
		d.check("SELECT LEVEL FROM DUAL CONNECT BY LEVEL<=3", "1", "2", "3")
		d.check("SELECT DECODE(1,1,NVL(NULL,'fallback'),'error') FROM DUAL", "fallback")
	case "B":
		d.check("SELECT IFNULL(NULL, 'yes') AS `测试`", "yes")
		d.check("SELECT IF(1=1,'B','other')", "B")
	case "PG":
		d.check("SELECT array_length(ARRAY[1,2,3],1)", "3")
		d.check("SELECT $tag$Gauss;中文$tag$::text", "Gauss;中文")
	}
	verifyVendorView(t, d, name)
	d.exec("MERGE INTO " + name + " t USING (SELECT 1 AS id) s ON (s.id=t.id) WHEN MATCHED THEN UPDATE SET label='gauss'")
	d.check("SELECT label FROM "+name+" WHERE id=1", "gauss")
	parts := name + "_pt"
	d.create("CREATE TABLE "+parts+" (id INTEGER) PARTITION BY RANGE (id) (PARTITION p1 VALUES LESS THAN (10), PARTITION p2 VALUES LESS THAN (100))", "DROP TABLE "+parts)
	d.exec("INSERT INTO " + parts + " VALUES (13)")
	d.check("SELECT id FROM "+parts+" PARTITION(p2)", "13")
	if !strings.Contains(strings.ToUpper(vendorDDL(t, d, parts, true)), "PARTITION BY RANGE") {
		t.Fatal("GaussDB native partition information missing")
	}
	computed := name + "_gen"
	d.create("CREATE TABLE "+computed+" (id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY, label VARCHAR(40) DEFAULT 'AUTO_INCREMENT', "+
		"derived INTEGER GENERATED ALWAYS AS (CHAR_LENGTH(label)) STORED, ordinary INTEGER DEFAULT CHAR_LENGTH('X'))", "DROP TABLE "+computed)
	d.exec("INSERT INTO " + computed + " (label) VALUES ('abc')")
	d.check("SELECT derived FROM "+computed, "3")
	cols := d.call(d.reader.SessionID, p.DBRequest{Action: "describe", Schema: d.reader.Schema, Catalog: d.reader.Catalog,
		Table: computed, ObjectType: "TABLE"}).Columns
	if len(cols) != 4 || !cols[0].AutoIncrement || !cols[0].Generated || cols[1].AutoIncrement || !cols[2].Generated || cols[2].Default != "" ||
		cols[3].Generated || cols[3].Default == "" {
		t.Fatalf("GaussDB generated column or expression default misclassified: %+v", cols)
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

package studio

import (
	"slices"
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

// Run this only on a disposable HiveServer2 instance. Everything, including
// driver installation, schema inspection and writes, travels through Agent WSS.
func TestDatabaseHiveNative(t *testing.T) {
	d, cfg := openNativeDatabase(t, "hive")
	if cfg.Database == "" {
		cfg.Database = "default"
	}
	if d.reader.Catalog != cfg.Database || d.reader.Schema != "" {
		t.Fatalf("Hive database placement: %+v", d.reader)
	}
	database := "bs_hive_" + p.ID()[:10]
	prefix := "`" + database + "`."
	table, view, parts := prefix+"`orders`", prefix+"`labels`", prefix+"`part_data`"
	d.create("CREATE DATABASE "+database, "DROP DATABASE "+database)
	d.create("CREATE TABLE "+table+" (id BIGINT, label STRING COMMENT '中文备注', amount DECIMAL(36,12), rawbytes BINARY, day_col DATE, time_col TIMESTAMP, enabled BOOLEAN) COMMENT 'test orders' STORED AS ORC", "DROP TABLE "+table)
	d.create("CREATE VIEW "+view+" AS SELECT id,label FROM "+table, "DROP VIEW "+view)
	d.create("CREATE TABLE "+parts+" (val STRING, tags ARRAY<STRING>, attrs MAP<STRING,INT>) PARTITIONED BY (ds STRING COMMENT '分区日') STORED AS ORC", "DROP TABLE "+parts)
	d.exec("ALTER TABLE " + parts + " ADD PARTITION (ds='2025-02-01')")
	if got := d.exec("USE `" + database + "`"); got.Catalog != database {
		t.Fatalf("catalog after USE: %q", got.Catalog)
	}
	d.exec("USE `" + cfg.Database + "`")
	read := func(req p.DBRequest) p.DBResponse { t.Helper(); return d.call(d.reader.SessionID, req) }
	found := read(p.DBRequest{Action: "catalogs", Search: database})
	if len(found.Objects) != 1 || found.Objects[0].Catalog != database {
		t.Fatalf("catalog search: %+v", found.Objects)
	}
	list := read(p.DBRequest{Action: "tables", Catalog: database, Limit: 2})
	if !list.More || len(list.Objects) != 2 {
		t.Fatalf("first table page: %+v", list)
	}
	last := read(p.DBRequest{Action: "tables", Catalog: database, Limit: 2, Offset: 2})
	objects := append(list.Objects, last.Objects...)
	if last.More || len(objects) != 3 || !slices.ContainsFunc(objects, func(obj p.DBObject) bool {
		return obj.Name == "labels" && obj.Type == "VIEW" && obj.Catalog == database && obj.Schema == ""
	}) {
		t.Fatalf("database tables and views: %+v", objects)
	}
	desc := read(p.DBRequest{Action: "describe", Catalog: database, Table: "orders"})
	if len(desc.Columns) != 7 || desc.Columns[0].PrimaryKey || desc.Columns[1].Comment != "中文备注" || desc.Columns[2].Size != 36 {
		t.Errorf("columns: %+v", desc.Columns)
	}
	partitioned := read(p.DBRequest{Action: "describe", Catalog: database, Table: "part_data"})
	if len(partitioned.Columns) != 4 || partitioned.Columns[3].Name != "ds" || partitioned.Columns[3].Comment != "分区日" || partitioned.Columns[1].JDBCType != 2003 {
		t.Errorf("partition columns duplicated/lost: %+v", partitioned.Columns)
	}
	for name, token := range map[string]string{"orders": "TBLPROPERTIES", "labels": "CREATE VIEW", "part_data": "PARTITIONED BY"} {
		typ := "TABLE"
		if name == "labels" {
			typ = "VIEW"
		}
		ddl := read(p.DBRequest{Action: "ddl", Catalog: database, Table: name, ObjectType: typ})
		if !ddl.NativeDDL || !strings.Contains(ddl.DDL, token) || !strings.Contains(ddl.DDL, name) {
			t.Errorf("native DDL: %s", ddl.DDL)
		}
	}
	if got := d.read("SHOW CREATE TABLE " + table); len(got.Rows) < 1 {
		t.Error("SHOW CREATE missing")
	}
	if got := d.read("DESCRIBE FORMATTED " + parts); len(got.Rows) < 5 {
		t.Error("DESCRIBE FORMATTED missing")
	}
	d.check("SHOW PARTITIONS "+parts, "ds=2025-02-01")
	d.check("SHOW VIEWS IN `"+database+"`", "labels")
	if got := d.read("DESCRIBE DATABASE EXTENDED `" + database + "`"); len(got.Rows) == 0 {
		t.Fatal("DESCRIBE DATABASE missing")
	}
	d.exec("ALTER TABLE " + parts + " ADD COLUMNS (memo VARCHAR(120) COMMENT '备注')")
	updated := read(p.DBRequest{Action: "describe", Catalog: database, Table: "part_data"})
	if len(updated.Columns) != 5 || updated.Columns[3].Name != "memo" || updated.Columns[3].Size != 120 || updated.Columns[4].Name != "ds" {
		t.Errorf("altered partitioned table: %+v", updated.Columns)
	}
	if got := read(p.DBRequest{Action: "explain", SQL: "SELECT id FROM " + view + " WHERE id>1"}); len(got.Rows) == 0 {
		t.Error("empty EXPLAIN")
	}
	d.check("--no gap\nSELECT REPLACE('a;b', ';', ':')", "a:b")
	d.check("WITH q AS (SELECT array(1,2,3) AS nums) SELECT sum(item) FROM q LATERAL VIEW explode(nums) v AS item", "6")
	d.check("SELECT map('label','a')['label']", "a")
	d.denied("SELECT `java_method` /* fn */ ('missing','method')")
	for _, sql := range []string{"INSERT OVERWRITE TABLE " + table + " SELECT 1", "LOAD DATA LOCAL INPATH '/tmp/input' INTO TABLE " + table, "SET hive.execution.engine=mr", "DROP TABLE " + table, "ADD JAR '/tmp/missing.jar'", "SELECT TRANSFORM(id) USING 'cat' FROM " + table, "SELECT '${hiveconf:variable}'"} {
		d.denied(sql)
	}
	if _, err := d.s.DatabaseRun(t.Context(), d.writable.SessionID, p.DBRequest{Action: "begin"}); err == nil {
		t.Fatal("Hive reported support for a reversible JDBC transaction")
	}
	q := p.DBRequest{Action: "batch", SQL: "INSERT INTO " + table + " (`id`,`label`,`amount`,`rawbytes`,`day_col`,`time_col`,`enabled`) VALUES (?,?,?,?,?,?,?)"}
	for _, col := range desc.Columns {
		q.ParamTypes = append(q.ParamTypes, col.Type)
	}
	v := func(x string) *string { return &x }
	label := "引号' 行\n\\路径; ${hiveconf:should_be_literal}"
	q.Batch = [][]*string{
		{v("9007199254740999"), v(label), v("123456789012345678901234.123456789012"), v("0x00ff01"), v("2024-02-29"), v("2025-01-02 03:04:05.123456"), v("true")},
		{v("2"), v(""), v("-0.000000000001"), v("0x"), nil, nil, v("false")},
		{v("1"), nil, nil, nil, nil, nil, nil},
	}
	invalid := q
	invalid.SQL += " LIMIT 1"
	if _, err := d.s.DatabaseRun(t.Context(), d.writable.SessionID, invalid); err == nil {
		t.Fatal("unsupported batch template accepted")
	}
	d.call(d.writable.SessionID, q)
	data := d.read("SELECT * FROM " + table + " ORDER BY id DESC")
	if len(data.Rows) != 3 || len(data.Columns) != 7 {
		t.Fatalf("unexpected rows or columns: %+v", data)
	}
	if data.Columns[1].Name != "label" {
		t.Errorf("unexpected qualified column name %q", data.Columns[1].Name)
	}
	for col, want := range []string{"9007199254740999", label, "123456789012345678901234.123456789012", "0x00ff01", "2024-02-29", "2025-01-02 03:04:05.123456", "true"} {
		if got := cellAt(data, 0, col); got != want {
			t.Errorf("column %d expected %q, got %q", col, want, got)
		}
	}
	// BigDecimal.toString() uses scientific notation for very small values.
	small := cellAt(data, 1, 2)
	if data.Rows[1][1] == nil || *data.Rows[1][1] != "" || (small != "-0.000000000001" && small != "-1E-12") || cellAt(data, 1, 3) != "0x" || data.Rows[2][1] != nil || data.Rows[2][3] != nil {
		t.Errorf("null/empty, binary or decimal changed. emptyNull=%v empty=%q decimal=%q bytes=%q nullText=%v nullBytes=%v", data.Rows[1][1] == nil, cellAt(data, 1, 1), cellAt(data, 1, 2), cellAt(data, 1, 3), data.Rows[2][1] == nil, data.Rows[2][3] == nil)
	}
	d.check("SELECT label FROM "+view+" WHERE id>2", label)
	one := "1234567890123456"
	bound := read(p.DBRequest{Action: "query", SQL: "SELECT CAST(? AS BIGINT)", Params: []*string{&one}, ParamTypes: []string{"BIGINT"}})
	if cellAt(bound, 0, 0) != one {
		t.Error("Hive prepared query changed the bound value")
	}
	page := read(p.DBRequest{Action: "query", SQL: "SELECT pos FROM (SELECT split(concat(repeat('x,',2000),'x'), ',') AS parts) t LATERAL VIEW posexplode(parts) p AS pos,token", Limit: 31})
	if !page.More || len(page.Rows) != 31 {
		t.Fatal("Hive first cursor page missing")
	}
	d.check("SELECT current_database()", cfg.Database)
	total := len(page.Rows)
	for page.More && total <= 2001 {
		page = read(p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 500})
		if len(page.Rows) == 0 {
			t.Fatal("empty Hive cursor page")
		}
		total += len(page.Rows)
	}
	if total != 2001 || cellAt(page, len(page.Rows)-1, 0) != "2000" {
		t.Errorf("Hive cursor read %d rows", total)
	}
	t.Log("Hive databases, partition columns, views, DDL, native statements, read-only checks and typed batches exercised")
}

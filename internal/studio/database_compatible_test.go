package studio

import (
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

// Use actual server syntax to guard against losing the native semantics of a
// database behind a MySQL- or PostgreSQL-compatible protocol.
func TestDatabaseStarRocksNative(t *testing.T) {
	d, _ := openNativeDatabase(t, "starrocks")
	table := "bs_sr_" + p.ID()[:8]
	mv := table + "_mv"
	d.create("CREATE TABLE "+table+` (
 dt DATE NOT NULL, id BIGINT NOT NULL, city VARCHAR(30), sales DECIMAL(18,2), tags ARRAY<INT>
) ENGINE=OLAP PRIMARY KEY (dt,id)
PARTITION BY RANGE(dt) (PARTITION p1 VALUES LESS THAN ('2026-02-01'), PARTITION p2 VALUES LESS THAN ('2026-03-01'))
DISTRIBUTED BY HASH(id) BUCKETS 2 PROPERTIES ("replication_num"="1")`, "DROP TABLE "+table)
	d.exec("INSERT INTO " + table + ` VALUES ('2026-01-02',1,'上海',12.34,[1,2]),('2026-02-08',2,'北京',43.21,[3,4])`)
	d.check("SELECT 5--2 AS x", "5")
	d.check("SELECT ARRAY_SUM(tags) FROM "+table+" ORDER BY id", "3", "7")
	d.check("SELECT tag FROM "+table+",UNNEST(tags) AS u(tag) ORDER BY tag", "1", "2", "3", "4")
	d.check("SELECT /*+ SET_VAR(query_timeout=30) */ SUM(sales) FROM "+table+" PARTITION(p1)", "12.34")
	d.exec("UPDATE " + table + " SET sales=19.99 WHERE id=1")
	d.check("SELECT sales FROM "+table+" WHERE id=1", "19.99")
	d.verifyReplicas(table)
	for _, sql := range []string{"SHOW ALTER TABLE COLUMN", "SHOW ALTER TABLE ROLLUP", "SHOW LOAD", "SHOW ROUTINE LOAD",
		"SHOW PARTITIONS FROM " + table, "SHOW CREATE TABLE " + table, "EXPLAIN VERBOSE SELECT * FROM " + table} {
		d.read(sql)
	}
	q := p.DBRequest{Action: "describe", Table: table, Catalog: d.reader.Catalog, ObjectType: "TABLE"}
	desc := d.call(d.reader.SessionID, q)
	if len(desc.Columns) != 5 || !desc.Columns[0].PrimaryKey || !desc.Columns[1].PrimaryKey || desc.Columns[2].PrimaryKey ||
		!strings.Contains(strings.ToLower(desc.Columns[4].Type), "array") {
		t.Fatalf("primary key or ARRAY metadata: %+v", desc.Columns)
	}
	q.Action = "ddl"
	ddl := d.call(d.reader.SessionID, q)
	for _, clause := range []string{"PRIMARY KEY", "PARTITION BY RANGE", "DISTRIBUTED BY HASH", "BUCKETS 2", "PROPERTIES"} {
		if !ddl.NativeDDL || !strings.Contains(ddl.DDL, clause) {
			t.Fatalf("missing %s in %s", clause, ddl.DDL)
		}
	}
	d.create("CREATE MATERIALIZED VIEW "+mv+` DISTRIBUTED BY HASH(city) BUCKETS 1 REFRESH DEFERRED MANUAL
PROPERTIES("replication_num"="1") AS SELECT city,SUM(sales) AS total FROM `+table+" GROUP BY city", "DROP MATERIALIZED VIEW "+mv)
	d.exec("REFRESH MATERIALIZED VIEW " + mv + " WITH SYNC MODE")
	d.check("SELECT total FROM "+mv+" ORDER BY total", "19.99", "43.21")
	d.read("SHOW MATERIALIZED VIEWS")
	res := d.call(d.reader.SessionID, p.DBRequest{Action: "tables", Catalog: q.Catalog, Search: mv})
	if len(res.Objects) != 1 || res.Objects[0].Type != "MATERIALIZED VIEW" {
		t.Fatalf("incorrect MV type: %+v", res.Objects)
	}
	q.Table = mv
	raw := cellAt(d.read("SHOW CREATE MATERIALIZED VIEW "+mv), 0, 1)
	for _, kind := range []string{"MATERIALIZED VIEW", "VIEW"} {
		q.ObjectType = kind
		def := d.call(d.reader.SessionID, q)
		if !def.NativeDDL || !strings.Contains(def.DDL, "REFRESH DEFERRED MANUAL") || def.DDL != strings.TrimSpace(raw) {
			t.Fatalf("%s lost MV properties: %s", kind, def.DDL)
		}
	}
	d.denied("REFRESH MATERIALIZED VIEW " + mv)
	d.denied("ALTER TABLE " + table + " ADD COLUMN nope INT")
	t.Log("StarRocks primary key update, partitions, ARRAY, UNNEST, hints, async MV refresh and native DDL passed")
}

func TestDatabaseTiDBNative(t *testing.T) {
	d, _ := openNativeDatabase(t, "tidb")
	if d.reader.Product != "TiDB" || !strings.Contains(cellAt(d.read("SELECT TIDB_VERSION()"), 0, 0), d.reader.Version) {
		t.Fatalf("wrong TiDB version: %q %q", d.reader.Product, d.reader.Version)
	}
	table := "bs_ti_" + p.ID()[:8]
	d.create("CREATE TABLE "+table+" (id BIGINT PRIMARY KEY AUTO_RANDOM(5),label VARCHAR(40),payload JSON,KEY idx_label(label))", "DROP TABLE "+table)
	d.exec("INSERT INTO " + table + " (label,payload) VALUES ('TiDB',JSON_OBJECT('v',8))")
	d.check("SELECT 5--2 AS x", "7")
	d.check("SELECT /*+ USE_INDEX(t,idx_label) */ JSON_EXTRACT(payload,'$.v') FROM "+table+" t WHERE label='TiDB'", "8")
	d.check("SELECT TIDB_PK_TYPE FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='"+table+"'", "CLUSTERED")
	q := p.DBRequest{Action: "describe", Table: table, Catalog: d.reader.Catalog, ObjectType: "TABLE"}
	m := d.call(d.reader.SessionID, q)
	if len(m.Columns) != 3 || !m.Columns[0].Generated || !m.Columns[0].PrimaryKey || !m.Columns[0].AutoIncrement {
		t.Fatalf("AUTO_RANDOM: %+v %s", m.Columns, m.Message)
	}
	q.Action = "ddl"
	def := d.call(d.reader.SessionID, q)
	if !def.NativeDDL || !strings.Contains(def.DDL, "/*T![auto_rand]") || !strings.Contains(def.DDL, "/*T![clustered_index]") {
		t.Fatal("TiDB feature directives lost", def.DDL)
	}
	clone := table + "_copy"
	d.create(strings.Replace(def.DDL, table, clone, 1), "DROP TABLE "+clone)
	if cellAt(d.read("SHOW TABLE "+clone+" NEXT_ROW_ID"), 0, 4) != "AUTO_RANDOM" {
		t.Fatal("replayed table missing AUTO_RANDOM")
	}
	for _, sql := range []string{"SHOW TABLE " + table + " REGIONS", "SHOW ANALYZE STATUS", "ADMIN CHECK TABLE " + table,
		"ADMIN CHECK INDEX " + table + " idx_label", "ADMIN CHECKSUM TABLE " + table, "EXPLAIN FORMAT='brief' SELECT * FROM " + table} {
		d.read(sql)
	}
	d.denied("ADMIN CLEANUP INDEX " + table + " idx_label")
	if r := d.read("ADMIN SHOW DDL JOBS 2"); len(r.Rows) == 0 || len(r.Rows) > 2 {
		t.Fatalf("expected up to two recent DDL jobs, got %d", len(r.Rows))
	}
	d.read("ADMIN SHOW DDL")
	d.denied("ADMIN CANCEL DDL JOBS 0")
	seq := table + "_seq"
	d.create("CREATE SEQUENCE "+seq+" START WITH 112", "DROP SEQUENCE "+seq)
	if !strings.Contains(cellAt(d.read("SHOW CREATE SEQUENCE "+seq), 0, 1), "112") {
		t.Fatal("missing sequence start")
	}
	d.denied("SELECT 1 /*T! FOR UPDATE */")
	d.call(d.writable.SessionID, p.DBRequest{Action: "begin"})
	d.exec("UPDATE " + table + " SET label='changed'")
	d.check("SELECT label FROM "+table, "TiDB")
	d.call(d.writable.SessionID, p.DBRequest{Action: "rollback"})
	d.check("SELECT label FROM "+table, "TiDB")
	t.Log("TiDB AUTO_RANDOM, CLUSTERED directives, DDL replay, region, index checks, optimizer hints and isolation passed")
}

func TestDatabaseOpenGaussNative(t *testing.T) {
	d, _ := openNativeDatabase(t, "opengauss")
	table := "bs_og_" + p.ID()[:8]
	d.create("CREATE TABLE "+table+` (id INT NOT NULL, order_day DATE NOT NULL,price numeric(18,2),city VARCHAR(30))
WITH (ORIENTATION=COLUMN, COMPRESSION=MIDDLE)
PARTITION BY RANGE (order_day) (
 PARTITION p01 VALUES LESS THAN ('2026-02-01'),
 PARTITION p02 VALUES LESS THAN ('2026-03-01'))`, "DROP TABLE "+table)
	d.exec("INSERT INTO " + table + ` VALUES (1,'2026-01-01',12.34,'广州'),(2,'2026-02-02',3.21,'北京')`)
	d.check("SELECT id FROM "+table+" PARTITION(p01)", "1")
	q := p.DBRequest{Action: "ddl", Table: table, Catalog: d.reader.Catalog, Schema: d.reader.Schema, ObjectType: "TABLE"}
	ddl := d.call(d.reader.SessionID, q)
	for _, clause := range []string{"orientation=column", "compression=middle", "partition by range", "partition p02"} {
		if !ddl.NativeDDL || !strings.Contains(strings.ToLower(ddl.DDL), clause) {
			t.Fatalf("missing %s in %s", clause, ddl.DDL)
		}
	}
	mode := cellAt(d.read("SHOW sql_compatibility"), 0, 0)
	if mode == "" || mode != d.reader.Compatibility || mode != d.writable.Compatibility || mode != ddl.Compatibility {
		t.Fatalf("session mode %q changed across responses: %q %q %q", mode, d.reader.Compatibility, d.writable.Compatibility, ddl.Compatibility)
	}
	switch mode {
	case "A":
		d.check("SELECT NVL(city,'?')||DECODE(id,1,'one','other') FROM "+table+" PARTITION(p01)", "广州one")
		d.check("SELECT LISTAGG(city,',') WITHIN GROUP (ORDER BY id) FROM "+table, "广州,北京")
		fn := table + "_fn"
		d.create("CREATE OR REPLACE FUNCTION "+fn+`(x int) RETURN int IS
BEGIN
  IF x IS NULL THEN RETURN 0; END IF;
  RETURN x+1;
END;
 /`, "DROP FUNCTION "+fn+"(int)")
		d.check("SELECT "+fn+"(5)", "6")
		d.exec("DECLARE n int;\nBEGIN\n n:=9;\n INSERT INTO " + table + " VALUES (n,'2026-01-15',1.1,'备注');\nEND;\n/")
		d.check("SELECT city FROM "+table+" WHERE id=9", "备注")
		t.Log("openGauss A mode NVL, DECODE, LISTAGG, function and anonymous block passed")
	case "PG":
		d.check(`SELECT jsonb_extract_path_text('{"name":"嵌套"}'::jsonb,'name')`, "嵌套")
		d.check("SELECT array_to_string(ARRAY[1,2,3], ':')", "1:2:3")
		d.check("SELECT /* outer /* inner */ still a comment */ $q$pg;ok$q$", "pg;ok")
		t.Log("openGauss PG mode JSONB, arrays and nested comments passed")
	case "B":
		d.check("SELECT IFNULL(null,'兼容')", "兼容")
		owner := strings.ReplaceAll(d.reader.Schema, "`", "``")
		d.check("SELECT GROUP_CONCAT(city ORDER BY id SEPARATOR ':') FROM `"+owner+"`.`"+table+"`", "广州:北京")
		d.check("SELECT 'it''s;ok' AS `a;b`", "it's;ok")
		d.check("SELECT $$ok;abc$$ AS `v`", "ok;abc")
		d.check("SELECT 7 # end of line", "7")
		if got := cellAt(d.read("SHOW CREATE TABLE `"+table+"`"), 0, 1); !strings.Contains(strings.ToLower(got), "orientation=column") {
			t.Fatal("B mode SHOW CREATE TABLE omitted storage properties", got)
		}
		t.Log("openGauss B mode quoted names, IFNULL, GROUP_CONCAT and SHOW CREATE TABLE passed")
	}
	target := table + "_merge"
	d.create("CREATE TABLE "+target+" (id int primary key, v varchar(32))", "DROP TABLE "+target)
	d.exec("INSERT INTO " + target + " VALUES (1, 'A')")
	value := "EXCLUDED.v"
	if mode == "B" {
		value = "VALUES(v)"
	}
	d.exec("INSERT INTO " + target + " VALUES (1, 'B') ON DUPLICATE KEY UPDATE v=" + value)
	d.check("SELECT v FROM "+target, "B")
	d.exec("MERGE INTO " + target + " AS t USING (SELECT 1 AS id,'更新' AS v) s ON (t.id=s.id) WHEN MATCHED THEN UPDATE SET v=s.v WHEN NOT MATCHED THEN INSERT VALUES (s.id,s.v)")
	d.check("SELECT v FROM "+target, "更新")
	d.denied("MERGE INTO " + target + " AS t USING (SELECT 1 AS id) s ON (t.id=s.id) WHEN MATCHED THEN DELETE")
	t.Log("openGauss column storage, partition selection, pg_get_tabledef, ON DUPLICATE KEY and MERGE passed")
}

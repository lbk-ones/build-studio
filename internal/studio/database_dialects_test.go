package studio

import (
	"strings"
	"testing"

	"build-studio/internal/agentruntime"
	p "build-studio/pkg/agentprotocol"
)

func verifyMySQLComments(t *testing.T, d *nativeDatabase) {
	t.Helper()
	prefix := "bs_note_" + p.ID()[:8]
	for _, suffix := range []string{"a", "b"} {
		name := prefix + suffix
		d.create("CREATE TABLE "+name+" (id INT PRIMARY KEY, title VARCHAR(32) COMMENT '书名') COMMENT='图书"+suffix+"'", "DROP TABLE "+name)
	}
	req := p.DBRequest{Action: "tables", Catalog: d.reader.Catalog, ObjectType: "TABLE", Search: prefix, Limit: 1, Offset: 1}
	r := d.call(d.reader.SessionID, req)
	if r.More || len(r.Objects) != 1 || r.Objects[0].Name != prefix+"b" || r.Objects[0].Comment != "图书b" {
		t.Fatalf("paged table comments: %+v", r.Objects)
	}
	desc := d.call(d.reader.SessionID, p.DBRequest{Action: "describe", Catalog: d.reader.Catalog, Table: prefix + "b"})
	if len(desc.Columns) != 2 || desc.Columns[1].Comment != "书名" {
		t.Fatalf("column comments: %+v", desc.Columns)
	}
}

func TestDatabaseMySQLNative(t *testing.T) {
	d, cfg := openNativeDatabase(t, "mysql")
	verifyMySQLComments(t, d)
	table := "bs_my_" + p.ID()[:8]
	if cfg.SSL && cellAt(d.read("SHOW STATUS LIKE 'Ssl_cipher'"), 0, 1) == "" {
		t.Fatal("MySQL session did not negotiate TLS")
	}
	d.create("CREATE TABLE "+table+` (id BIGINT PRIMARY KEY AUTO_INCREMENT, doc JSON,
 code VARCHAR(30) GENERATED ALWAYS AS (json_unquote(json_extract(doc,'$.code'))) STORED,
 INDEX by_code(code)) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`, "DROP TABLE "+table)
	d.exec("INSERT INTO " + table + ` (doc) VALUES (JSON_OBJECT('code','甲;乙','items',JSON_ARRAY(1,2,3)))`)
	d.check("SELECT doc->>'$.code' FROM "+table, "甲;乙")
	d.check("SELECT SUM(j.n) FROM "+table+` t JOIN JSON_TABLE(t.doc,'$.items[*]' COLUMNS (n INT PATH '$')) j`, "6")
	d.check("WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<3) SELECT SUM(n) OVER (ORDER BY n) FROM seq ORDER BY n", "1", "3", "6")
	q := p.DBRequest{Action: "describe", Table: table, Catalog: d.reader.Catalog, ObjectType: "TABLE"}
	desc := d.call(d.reader.SessionID, q)
	if len(desc.Columns) != 3 || !desc.Columns[0].AutoIncrement || !desc.Columns[2].Generated {
		t.Fatalf("generated column metadata: %+v", desc.Columns)
	}
	// The editor removes client DELIMITER commands. Keep both body
	// semicolons and the literal semicolon on the wire.
	proc := table + "_proc"
	d.create("CREATE PROCEDURE "+proc+"() COMMENT '图书查询' BEGIN DECLARE n INT DEFAULT 2; SELECT CONCAT('x;y',n); END", "DROP PROCEDURE "+proc)
	folder := d.call(d.reader.SessionID, p.DBRequest{Action: "objects", Catalog: d.reader.Catalog, ObjectType: "PROCEDURE", Search: proc})
	if len(folder.Objects) != 1 || folder.Objects[0].Comment != "图书查询" {
		t.Fatalf("procedure comment: %+v", folder.Objects)
	}
	if !strings.Contains(cellAt(d.read("SHOW CREATE PROCEDURE "+proc), 0, 2), "x;y") {
		t.Fatal("procedure body missing")
	}
	if cellAt(d.exec("CALL "+proc+"()"), 0, 0) != "x;y2" {
		t.Fatal("CALL result missing")
	}
	d.denied("CALL " + proc + "()")
	t.Log("MySQL generated JSON columns, JSON_TABLE, window CTEs and procedure delimiter handling passed")
}

func TestDatabaseMariaDBNative(t *testing.T) {
	d, _ := openNativeDatabase(t, "mariadb")
	verifyMySQLComments(t, d)
	table := "bs_ma_" + p.ID()[:8]
	seq := table + "_seq"
	d.create("CREATE TABLE "+table+" (id INT PRIMARY KEY,val VARCHAR(64)) WITH SYSTEM VERSIONING", "DROP TABLE "+table)
	if cellAt(d.exec("INSERT INTO "+table+" VALUES(1,'保留') RETURNING val"), 0, 0) != "保留" {
		t.Fatal("RETURNING failed")
	}
	d.exec("UPDATE " + table + " SET val='最新' WHERE id=1")
	d.check("SELECT count(*) FROM "+table+" FOR SYSTEM_TIME ALL", "2")
	d.check("SELECT val FROM "+table, "最新")
	d.check(`SELECT JSON_VALUE('{"val":"新"}','$.val')`, "新")
	d.create("CREATE SEQUENCE "+seq+" START WITH 2 INCREMENT BY 2", "DROP SEQUENCE "+seq)
	if !strings.Contains(strings.ToLower(cellAt(d.read("SHOW CREATE SEQUENCE "+seq), 0, 1)), "increment by 2") {
		t.Fatal("sequence increment missing")
	}
	d.denied("SELECT NEXT VALUE FOR " + seq)
	if cellAt(d.exec("SELECT NEXT VALUE FOR "+seq), 0, 0) != "2" {
		t.Fatal("SEQUENCE not preserved")
	}
	ddl := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Table: table, Catalog: d.reader.Catalog, ObjectType: "TABLE"})
	if !ddl.NativeDDL || !strings.Contains(ddl.DDL, "WITH SYSTEM VERSIONING") {
		t.Fatal("system versioning lost in DDL")
	}
	t.Log("MariaDB system-versioned history, INSERT RETURNING, JSON_VALUE, sequence and native DDL passed")
}

func TestDatabaseOceanBaseNative(t *testing.T) {
	d, _ := openNativeDatabase(t, "oceanbase")
	table := "bs_ob_" + p.ID()[:8]
	d.create("CREATE TABLE "+table+" (id BIGINT NOT NULL,city VARCHAR(32),amount DECIMAL(18,2),PRIMARY KEY(id)) PARTITION BY HASH(id) PARTITIONS 4", "DROP TABLE "+table)
	d.exec("INSERT INTO " + table + " SELECT 1,'杭州',1.20 FROM DUAL")
	d.exec("INSERT INTO " + table + " VALUES (1,'深圳',12.34) ON DUPLICATE KEY UPDATE city=VALUES(city)")
	d.check("SELECT /*+ PARALLEL(2) */ city FROM "+table, "深圳")
	d.check("SELECT COUNT(*) FROM INFORMATION_SCHEMA.PARTITIONS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='"+table+"'", "4")
	if r := d.read("SELECT OB_VERSION(),CURRENT_SCN()"); cellAt(r, 0, 0) == "" || cellAt(r, 0, 1) == "" {
		t.Fatal("missing OB_VERSION or CURRENT_SCN")
	}
	ddl := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Table: table, Catalog: d.reader.Catalog, ObjectType: "TABLE"})
	if !ddl.NativeDDL || !strings.Contains(ddl.DDL, "REPLICA_NUM") || !strings.Contains(strings.ToLower(ddl.DDL), "partition by hash") {
		t.Fatal("missing OB partition and storage clauses", ddl.DDL)
	}
	t.Log("OceanBase MySQL tenant, OB_VERSION, SCN, partitions, native storage properties, hints and upsert passed")
}

func TestDatabaseClickHouseNative(t *testing.T) {
	d, _ := openNativeDatabase(t, "clickhouse")
	table := "bs_ch_" + p.ID()[:8]
	d.create("CREATE TABLE "+table+` (day Date,id UInt64,rev UInt32,tags Array(String),doc String)
 ENGINE=ReplacingMergeTree(rev) PARTITION BY toYYYYMM(day) ORDER BY (day,id)`, "DROP TABLE "+table)
	d.exec("INSERT INTO " + table + ` VALUES ('2026-02-01',18446744073709551615,1,['旧'],'{}'),
 ('2026-02-01',18446744073709551615,2,['天','海'],'{"n":123}')`)
	d.check("SELECT id FROM "+table+" FINAL PREWHERE rev>0 SETTINGS max_threads=1", "18446744073709551615")
	d.check("SELECT arrayJoin(tags) FROM "+table+" FINAL ORDER BY 1", "天", "海")
	d.check("SELECT JSONExtractInt(doc,'n') FROM "+table+" FINAL", "123")
	d.check("SELECT sum(number) FROM numbers(100)", "4950")
	d.check("SELECT $$hello;world$$", "hello;world")
	d.check(`SELECT 'a\';b'`, "a';b")
	d.read("SHOW CREATE TABLE " + table)
	d.read("EXPLAIN SYNTAX SELECT * FROM " + table)
	ddl := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Table: table, Catalog: d.reader.Catalog, ObjectType: "TABLE"})
	if !ddl.NativeDDL || !strings.Contains(ddl.DDL, "ReplacingMergeTree") || !strings.Contains(ddl.DDL, "PARTITION BY") {
		t.Fatal("missing ClickHouse engine and partitions", ddl.DDL)
	}
	t.Log("ClickHouse ReplacingMergeTree, UInt64, arrays, JSON, FINAL, PREWHERE, SETTINGS and native DDL passed")
}

func testEmbeddedDatabase(t *testing.T, engine string) *nativeDatabase {
	t.Helper()
	cfg := databaseServerFixture(t, engine)
	if cfg.Database != ":memory:" {
		t.Skip("requires an isolated in-memory database")
	}
	s, agentID, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true, FileAccess: true})
	_, session := connectTestDatabase(t, s, agentID, cfg)
	// Another in-memory connection would address a different database.
	return &nativeDatabase{t, s, session, session}
}

func TestDatabaseSQLiteNative(t *testing.T) {
	d := testEmbeddedDatabase(t, "sqlite")
	d.exec(`CREATE TABLE items(id INTEGER PRIMARY KEY, doc TEXT, n INTEGER GENERATED ALWAYS AS (json_extract(doc,'$.n')) STORED) STRICT`)
	d.exec(`CREATE TABLE audit(id INTEGER, note TEXT)`)
	d.exec(`CREATE TRIGGER updated AFTER UPDATE ON items BEGIN
 INSERT INTO audit VALUES(new.id,'变更;记录');
 INSERT INTO audit VALUES(old.id,'保留');
END;`)
	d.exec(`INSERT INTO items(id,doc) VALUES (1,'{"n":1}')`)
	d.check(`INSERT INTO items(id,doc) VALUES (1,'{"n":2}') ON CONFLICT(id) DO UPDATE SET doc=excluded.doc RETURNING n`, "2")
	d.check(`SELECT note FROM audit ORDER BY rowid`, "变更;记录", "保留")
	if len(d.read("PRAGMA table_xinfo('items')").Rows) != 3 {
		t.Fatal("missing SQLite table_xinfo")
	}
	ddl := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Catalog: "main", Table: "items", ObjectType: "TABLE"})
	if !ddl.NativeDDL || !strings.Contains(ddl.DDL, "CREATE TRIGGER") || !strings.Contains(ddl.DDL, "STRICT") {
		t.Fatal(ddl.DDL)
	}
	t.Log("SQLite STRICT, generated column, trigger, JSON1, UPSERT RETURNING and table_xinfo passed")
}

func TestDatabaseH2Native(t *testing.T) {
	d := testEmbeddedDatabase(t, "h2")
	d.exec("CREATE TABLE items (id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, doc JSON, price DECIMAL(18,2), doubled DECIMAL(18,2) AS (price*2))")
	d.exec(`MERGE INTO items(id,doc,price) KEY(id) VALUES(1,JSON '{"n":3}',2.50)`)
	d.exec(`MERGE INTO items(id,doc,price) KEY(id) VALUES(1,JSON '{"n":4}',3.50)`)
	d.check("SELECT doubled FROM items", "7.00")
	d.check("SELECT SUM(X) FROM SYSTEM_RANGE(1,1000)", "500500")
	d.check("SELECT $$literal;semicolon$$", "literal;semicolon")
	ddl := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Schema: "PUBLIC", Table: "ITEMS", ObjectType: "TABLE"})
	if !ddl.NativeDDL || !strings.Contains(ddl.DDL, "IDENTITY") || !strings.Contains(ddl.DDL, "JSON") {
		t.Fatal(ddl.DDL)
	}
	t.Log("H2 IDENTITY, JSON, MERGE KEY, generated amount, SYSTEM_RANGE and SCRIPT DDL passed")
}

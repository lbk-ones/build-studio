package studio

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	p "build-studio/pkg/agentprotocol"
)

// These tests use two authenticated Agent sessions against the same disposable
// database so that read-only SQL and metadata are exercised over the real wire.
type nativeDatabase struct {
	t                *testing.T
	s                *Studio
	writable, reader p.DBResponse
}

func openNativeDatabase(t *testing.T, engine string) (*nativeDatabase, databaseServerSpec) {
	t.Helper()
	cfg := databaseServerFixture(t, engine)
	s, agentID, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{Enabled: true})
	_, rw := connectTestDatabase(t, s, agentID, cfg)
	roCfg := cfg
	roCfg.ReadOnly = true
	_, ro := connectTestDatabase(t, s, agentID, roCfg)
	if !ro.ReadOnly || rw.ReadOnly {
		t.Fatal("Agent lost the per-session read-only setting")
	}
	return &nativeDatabase{t, s, rw, ro}, cfg
}

func (d *nativeDatabase) call(id string, q p.DBRequest) p.DBResponse {
	d.t.Helper()
	r, err := d.s.DatabaseRun(d.t.Context(), id, q)
	if err != nil {
		d.t.Fatalf("%s %s %s: %v (%s)", q.Action, q.Table, q.SQL, err, r.SQLState)
	}
	return r
}

func (d *nativeDatabase) exec(sql string) p.DBResponse {
	d.t.Helper()
	return d.call(d.writable.SessionID, p.DBRequest{Action: "query", SQL: sql})
}

func (d *nativeDatabase) read(sql string) p.DBResponse {
	d.t.Helper()
	return d.call(d.reader.SessionID, p.DBRequest{Action: "query", SQL: sql})
}

func (d *nativeDatabase) verifyReplicas(table string) {
	d.t.Helper()
	for _, command := range []string{"STATUS", "DISTRIBUTION"} {
		r := d.read("ADMIN SHOW REPLICA " + command + " FROM " + table)
		if len(r.Rows) == 0 || cellAt(r, 0, 0) == "" {
			d.t.Fatalf("missing replica %s", command)
		}
	}
	d.denied("ADMIN SET REPLICA STATUS")
}

func (d *nativeDatabase) denied(sql string) {
	d.t.Helper()
	r, err := d.s.DatabaseRun(d.t.Context(), d.reader.SessionID, p.DBRequest{Action: "query", SQL: sql})
	if err == nil || r.SQLState != "25006" {
		d.t.Fatalf("read-only statement not rejected by guard: %s (%s, %v)", sql, r.SQLState, err)
	}
}

func (d *nativeDatabase) create(sql, cleanup string) {
	d.t.Helper()
	d.exec(sql)
	d.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := d.s.DatabaseRun(ctx, d.writable.SessionID, p.DBRequest{Action: "query", SQL: cleanup}); err != nil {
			d.t.Errorf("fixture cleanup %s: %v", cleanup, err)
		}
	})
}

func cellAt(r p.DBResponse, row, col int) string {
	if row >= len(r.Rows) || col >= len(r.Rows[row]) || r.Rows[row][col] == nil {
		return ""
	}
	return *r.Rows[row][col]
}

func (d *nativeDatabase) check(sql string, values ...string) {
	d.t.Helper()
	r := d.read(sql)
	if len(r.Rows) != len(values) {
		d.t.Fatalf("%s: got %d rows instead of %d", sql, len(r.Rows), len(values))
	}
	for i, want := range values {
		if got := cellAt(r, i, 0); got != want {
			d.t.Errorf("%s row %d: %q instead of %q", sql, i, got, want)
		}
	}
}

// Doris runs schema changes and MV refreshes asynchronously. Check the
// observable result rather than assuming success when a job is submitted.
func (d *nativeDatabase) await(sql string, ready func(p.DBResponse) bool) {
	d.t.Helper()
	for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); {
		if ready(d.read(sql)) {
			return
		}
		select {
		case <-d.t.Context().Done():
			d.t.Fatal(d.t.Context().Err())
		case <-time.After(350 * time.Millisecond):
		}
	}
	d.t.Fatalf("timed out waiting for %s", sql)
}

func TestDatabaseDorisNative(t *testing.T) {
	d, _ := openNativeDatabase(t, "doris")
	n := "bs_d_" + p.ID()[:8]
	table, async, syncMV := n+"_orders", n+"_async", n+"_sync"
	d.create("CREATE TABLE "+table+` (
  order_day DATE NOT NULL,
  id BIGINT NOT NULL,
  city VARCHAR(32),
  amount DECIMAL(18, 2) DEFAULT '0.00',
  INDEX idx_city (city) USING INVERTED COMMENT 'native index'
) ENGINE=OLAP
DUPLICATE KEY(order_day, id)
COMMENT '中文;订单'
PARTITION BY RANGE(order_day) (
  PARTITION p01 VALUES LESS THAN ("2026-02-01"),
  PARTITION p02 VALUES LESS THAN ("2026-03-01")
)
DISTRIBUTED BY HASH(id) BUCKETS 2
PROPERTIES ("replication_num"="1");`, "DROP TABLE "+table)
	d.exec("INSERT INTO " + table + ` VALUES ('2026-01-01',1,'杭州',12.34),('2026-02-10',2,'上海',34.56),('2026-01-02',3,'杭州',10.11)`)
	d.exec("ALTER TABLE " + table + ` ADD PARTITION p03 VALUES LESS THAN ("2026-04-01")`)
	q := p.DBRequest{Action: "describe", Catalog: d.reader.Catalog, Table: table, ObjectType: "TABLE"}
	desc := d.call(d.reader.SessionID, q)
	if len(desc.Columns) != 4 || desc.Columns[0].PrimaryKey || len(desc.Indexes) != 1 || desc.Indexes[0].Name != "idx_city" ||
		desc.Indexes[0].Unique || !slices.Equal(desc.Indexes[0].Columns, []string{"city"}) {
		t.Fatalf("sort key or inverted index: %+v %+v %s", desc.Columns, desc.Indexes, desc.Message)
	}
	q.Action = "ddl"
	ddl := d.call(d.reader.SessionID, q)
	for _, clause := range []string{"DUPLICATE KEY", "PARTITION BY RANGE", "p03", "DISTRIBUTED BY HASH", "BUCKETS 2", "INVERTED", "PROPERTIES", "中文;订单"} {
		if !ddl.NativeDDL || !strings.Contains(ddl.DDL, clause) {
			t.Fatalf("missing native clause %s in %s", clause, ddl.DDL)
		}
	}
	d.check("--中文注释; 包含分号\nSELECT 5--2\n", "5")
	d.check("SELECT /*+ SET_VAR(query_timeout=20) */ SUM(amount) FROM "+table+" PARTITION(p01)", "22.45")
	d.check("WITH picked AS (SELECT * FROM "+table+") SELECT id FROM picked QUALIFY ROW_NUMBER() OVER (PARTITION BY city ORDER BY id DESC)=1 ORDER BY id", "2", "3")
	d.check("SELECT e FROM (SELECT 'A,B' v) t LATERAL VIEW explode_split(v, ',') lv AS e ORDER BY e", "A", "B")
	for _, sql := range []string{"SHOW CREATE TABLE " + table, "SHOW PARTITIONS FROM " + table, "SHOW INDEX FROM " + table,
		"DESC " + table + " ALL", "EXPLAIN VERBOSE SELECT * FROM " + table, "SHOW ALTER TABLE COLUMN", "SHOW ALTER TABLE ROLLUP",
		"SHOW ROUTINE LOAD", "SHOW LOAD", "SHOW STREAM LOAD", "SHOW DELETE", "SHOW ANALYZE", "SHOW BACKUP"} {
		if result := d.read(sql); len(result.Columns) == 0 {
			t.Errorf("missing result metadata for %s", sql)
		}
	}
	d.denied("ALTER TABLE " + table + " ADD COLUMN nope INT")
	d.denied("INSERT INTO " + table + " SELECT * FROM " + table)
	d.verifyReplicas(table)
	t.Log("Doris partition DDL, inverted index, hints, CTE + QUALIFY, LATERAL VIEW, SHOW, EXPLAIN and read-only checks passed")

	d.create("CREATE MATERIALIZED VIEW "+async+` BUILD DEFERRED REFRESH COMPLETE ON MANUAL
DISTRIBUTED BY HASH(city) BUCKETS 1 PROPERTIES ("replication_num"="1")
AS SELECT city,SUM(amount) AS total FROM `+table+" GROUP BY city", "DROP MATERIALIZED VIEW "+async)
	d.denied("REFRESH MATERIALIZED VIEW " + async + " COMPLETE")
	d.exec("REFRESH MATERIALIZED VIEW " + async + " COMPLETE")
	d.await("SELECT count(*) FROM "+async, func(r p.DBResponse) bool { return cellAt(r, 0, 0) == "2" })
	d.check("SELECT total FROM "+async+" ORDER BY total", "22.45", "34.56")
	found := d.call(d.reader.SessionID, p.DBRequest{Action: "tables", Catalog: q.Catalog, Search: async})
	if len(found.Objects) != 1 || found.Objects[0].Name != async || found.Objects[0].Type != "MATERIALIZED VIEW" {
		t.Fatalf("async MV returned as table: %+v", found.Objects)
	}
	q.Table = async
	raw := cellAt(d.read("SHOW CREATE MATERIALIZED VIEW "+async), 0, 1)
	for _, kind := range []string{"MATERIALIZED VIEW", "TABLE"} {
		q.ObjectType = kind
		got := d.call(d.reader.SessionID, q)
		if !got.NativeDDL || !strings.Contains(got.DDL, "REFRESH COMPLETE ON MANUAL") || got.DDL != strings.TrimSpace(raw) {
			t.Fatalf("wrong %s DDL %s", kind, got.DDL)
		}
	}
	d.create("CREATE MATERIALIZED VIEW "+syncMV+" AS SELECT city AS sync_city, SUM(amount) AS sync_total FROM "+table+" GROUP BY city",
		"DROP MATERIALIZED VIEW "+syncMV+" ON "+table)
	// SHOW CREATE is available before the rollup is usable and droppable.
	d.await("SHOW ALTER TABLE MATERIALIZED VIEW WHERE TableName='"+table+"'", func(r p.DBResponse) bool {
		if cellAt(r, 0, 8) == "CANCELLED" {
			t.Fatalf("Doris rollup cancelled: %s", cellAt(r, 0, 9))
		}
		return cellAt(r, 0, 5) == syncMV && cellAt(r, 0, 8) == "FINISHED"
	})
	d.await("SHOW CREATE MATERIALIZED VIEW "+syncMV+" ON "+table, func(r p.DBResponse) bool { return strings.Contains(cellAt(r, 0, 2), "sync_total") })
	t.Log("Doris async MV discovery, server DDL, manual refresh, sync MV DDL and job inspection passed")

	unique, agg := n+"_uniq", n+"_agg"
	const dist = ` DISTRIBUTED BY HASH(id) BUCKETS 1 PROPERTIES ("replication_num"="1")`
	d.create("CREATE TABLE "+unique+" (id INT NOT NULL,label STRING) ENGINE=OLAP UNIQUE KEY(id)"+dist, "DROP TABLE "+unique)
	d.exec("INSERT INTO " + unique + " VALUES (1,'A')")
	d.exec("INSERT INTO " + unique + " VALUES (1,'B')")
	d.check("SELECT label FROM "+unique, "B")
	d.exec("UPDATE " + unique + " SET label='C' WHERE id=1")
	d.check("SELECT label FROM "+unique, "C")
	d.create("CREATE TABLE "+agg+` (id INT NOT NULL,v BIGINT SUM DEFAULT "0") ENGINE=OLAP AGGREGATE KEY(id)`+dist, "DROP TABLE "+agg)
	d.exec("INSERT INTO " + agg + " VALUES (1,7),(1,5)")
	d.check("SELECT v FROM "+agg, "12")
	t.Log("Doris UNIQUE KEY replace/update and AGGREGATE KEY SUM passed")
}

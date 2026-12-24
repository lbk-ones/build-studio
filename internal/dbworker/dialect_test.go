package dbworker

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
)

// TestNativeDialect exercises the native Flight SQL, Connector/J and openGauss
// paths against explicitly provided disposable instances. In addition to the
// Studio end-to-end smoke test, check quoted identifiers, native views,
// EXPLAIN, data import and whether analytical sort keys are editable.
func TestNativeDialect(t *testing.T) {
	raw := os.Getenv("DBWORKER_DIALECT_TEST")
	if raw == "" {
		t.Skip("set DBWORKER_DIALECT_TEST to a JSON list of disposable database connections")
	}
	var specs []struct {
		DriverID, Host, Database, User, Password string
		Port                                     int
	}
	if err := json.Unmarshal([]byte(raw), &specs); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	drivers, err := dbdrivers.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range specs {
		t.Run(spec.DriverID, func(t *testing.T) {
			driver, err := drivers.Install(t.Context(), spec.DriverID, nil)
			if err != nil {
				t.Fatal(err)
			}
			url, err := dbdrivers.JDBCURL(driver.Driver, spec.Host, spec.Port, spec.Database, false)
			if err != nil {
				t.Fatal(err)
			}
			cfg := Config{CacheDir: dir, Class: driver.Class, Jars: driver.Jars, URL: url, Database: spec.Database, Engine: driver.Engine, User: spec.User, Password: spec.Password}
			session, opened, err := Open(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			t.Log(opened.Product, opened.Version)
			query := func(s string) p.DBResponse { t.Helper(); return run(t, session, p.DBRequest{Action: "query", SQL: s}) }
			if driver.Engine == "doris" && driver.Class == "com.mysql.cj.jdbc.Driver" {
				t.Run("stream", func(t *testing.T) {
					page := run(t, session, p.DBRequest{Action: "pooledRead", Limit: 50,
						SQL: `SELECT number FROM numbers("number"="5001") ORDER BY number LIMIT 5001`})
					if len(page.Rows) != 50 || !page.Streaming || !page.More || page.Cursor == "" {
						t.Fatal("missing live Doris FE stream")
					}
					count := 0
					for {
						for _, row := range page.Rows {
							if row[0] == nil || *row[0] != fmt.Sprint(count) {
								t.Fatalf("gap or duplicate at row %d", count)
							}
							count++
						}
						if !page.More {
							break
						}
						page = run(t, session, p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 500})
					}
					if count != 5001 || page.Streaming || page.Cursor != "" || len(query("SELECT 1").Rows) != 1 {
						t.Fatal("failed to return the connection after EOF")
					}
				})
			}
			name := "bst_" + p.ID()[:10]
			view := name + "_view"
			create := "CREATE TABLE " + name + " (id INT PRIMARY KEY, payload VARCHAR(100))"
			analytical := driver.Engine == "doris" || driver.Engine == "starrocks"
			if analytical {
				if _, err := session.Call(t.Context(), p.DBRequest{Action: "begin"}); err == nil {
					t.Fatal("driver misreported transactional support")
				}
				create = "CREATE TABLE " + name + " (id INT NOT NULL, payload VARCHAR(100)) DUPLICATE KEY(id) DISTRIBUTED BY HASH(id) BUCKETS 1 PROPERTIES(\"replication_num\"=\"1\")"
			}
			query(create)
			defer query("DROP TABLE " + name)
			query("CREATE VIEW " + view + " AS SELECT id,payload FROM " + name)
			defer query("DROP VIEW " + view)
			req := p.DBRequest{Action: "describe", Catalog: opened.Catalog, Schema: opened.Schema, Table: name, ObjectType: "TABLE"}
			desc := run(t, session, req)
			if len(desc.Columns) != 2 || desc.Columns[0].PrimaryKey == analytical {
				t.Fatalf("unexpected metadata: %+v", desc.Columns)
			}
			if driver.Engine == "opengauss" {
				t.Run("typed-edit", func(t *testing.T) { testTypedEdit(t, session, opened, driver.Engine, name+"_typed") })
				t.Run("generated", func(t *testing.T) {
					derived := name + "_derived"
					run(t, session, p.DBRequest{Action: "query", SQL: "CREATE TABLE " + derived + " (id INTEGER, doubled INTEGER GENERATED ALWAYS AS (id*2) STORED, cost INTEGER DEFAULT 99)"})
					defer run(t, session, p.DBRequest{Action: "query", SQL: "DROP TABLE " + derived})
					d := run(t, session, p.DBRequest{Action: "describe", Schema: opened.Schema, Catalog: opened.Catalog, Table: derived})
					if len(d.Columns) != 3 || d.Columns[0].Generated || !d.Columns[1].Generated || d.Columns[1].Default != "" || d.Columns[2].Generated || d.Columns[2].Default != "99" {
						t.Errorf("generated fields: %+v", d.Columns)
					}
				})
				t.Run("foreign-key", func(t *testing.T) {
					child := name + "_child"
					run(t, session, p.DBRequest{Action: "query", SQL: "CREATE TABLE " + child + " (parent_id INTEGER, CONSTRAINT " + name + "_fk FOREIGN KEY (parent_id) REFERENCES " + name + "(id) ON UPDATE CASCADE ON DELETE SET NULL)"})
					defer run(t, session, p.DBRequest{Action: "query", SQL: "DROP TABLE " + child})
					childReq := req
					childReq.Table = child
					keys := run(t, session, childReq).ForeignKeys
					if len(keys) != 1 || keys[0].Name != name+"_fk" || keys[0].Table != name || keys[0].Schema != opened.Schema || keys[0].Catalog != opened.Catalog ||
						keys[0].OnUpdate != "CASCADE" || keys[0].OnDelete != "SET NULL" || keys[0].Columns[0] != "parent_id" || keys[0].ReferencedColumns[0] != "id" {
						t.Fatalf("unexpected imported keys: %+v", keys)
					}
				})
				t.Run("composite-foreign-keys", func(t *testing.T) {
					testOpenGaussForeignKeys(t, session, opened)
				})
				if opened.Compatibility == "B" {
					t.Run("dolphin-generated", func(t *testing.T) {
						testDolphinGenerated(t, session, opened, name+"_dolphin")
					})
				}
			}
			if analytical {
				t.Run("designer", func(t *testing.T) { testAnalyticDesigner(t, session, opened, driver.Engine, name+"_designer") })
			}
			req.Action = "ddl"
			req.Table = view
			req.ObjectType = "VIEW"
			t.Run("view", func(t *testing.T) {
				ddl := run(t, session, req)
				if !ddl.NativeDDL || !strings.Contains(ddl.DDL, name) {
					t.Fatalf("view DDL: %+v", ddl)
				}
			})
			t.Run("plan", func(t *testing.T) {
				plan := run(t, session, p.DBRequest{Action: "explain", SQL: "SELECT id,payload FROM " + view + " ORDER BY id"})
				if len(plan.Rows) == 0 {
					t.Fatal("empty plan")
				}
			})
			t.Run("parameters", func(t *testing.T) {
				sql := "INSERT INTO " + name + " (id,payload) VALUES (?,?)"
				if analytical {
					sql = "INSERT INTO `" + name + "` (`id`,`payload`) VALUES (?,?)"
				}
				values := [][]*string{{val("1"), val("字符'列")}, {val("2"), nil}, {val("3"), val("")}}
				result := run(t, session, p.DBRequest{Action: "batch", SQL: sql, ParamTypes: []string{desc.Columns[0].Type, desc.Columns[1].Type}, Batch: values})
				t.Logf("affected=%d message=%s", result.Affected, result.Message)
				rows := run(t, session, p.DBRequest{Action: "query", SQL: fmt.Sprintf("SELECT payload FROM %s ORDER BY id", view)})
				// openGauss compatibility A represents the empty string as SQL NULL.
				emptyIsNull := false
				if driver.Engine == "opengauss" {
					mode := run(t, session, p.DBRequest{Action: "query", SQL: "SELECT CASE WHEN CAST('' AS VARCHAR(100)) IS NULL THEN 1 ELSE 0 END"})
					emptyIsNull = *mode.Rows[0][0] == "1"
				}
				if len(rows.Rows) != 3 || rows.Rows[0][0] == nil || *rows.Rows[0][0] != "字符'列" || rows.Rows[1][0] != nil || (rows.Rows[2][0] == nil) != emptyIsNull || (!emptyIsNull && *rows.Rows[2][0] != "") {
					t.Fatalf("unexpected imported values (%d rows)", len(rows.Rows))
				}
				// More than two full pages, with another statement sharing the same connection.
				join := "SELECT a.id FROM " + name + " a"
				for _, alias := range []string{"b", "c", "d", "e", "f", "g"} {
					join += " CROSS JOIN " + name + " " + alias
				}
				page := run(t, session, p.DBRequest{Action: "query", SQL: join, Limit: 1000})
				if len(page.Rows) != 1000 || !page.More {
					t.Fatal("missing first page")
				}
				_ = run(t, session, p.DBRequest{Action: "query", SQL: "SELECT 1"})
				total := len(page.Rows)
				for page.More && total <= 2187 {
					page = run(t, session, p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 1000})
					if len(page.Rows) == 0 {
						t.Fatal("empty cursor page")
					}
					total += len(page.Rows)
				}
				if total != 2187 {
					t.Fatalf("expected 2187 rows, got %d", total)
				}
			})
			if driver.Class == "org.apache.arrow.driver.jdbc.ArrowFlightJdbcDriver" {
				t.Run("flight-values", func(t *testing.T) { testFlightValues(t, session, spec.Database, name+"_types") })
			}
		})
	}
}

func testAnalyticDesigner(t *testing.T, s *Session, opened p.DBResponse, engine, table string) {
	query := func(sql string) p.DBResponse { t.Helper(); return run(t, s, p.DBRequest{Action: "query", SQL: sql}) }
	model := "UNIQUE"
	if engine == "starrocks" {
		model = "PRIMARY"
	}
	query("CREATE TABLE " + table + " (id BIGINT NOT NULL, amount DECIMAL(18, 2) NULL DEFAULT '19.95') ENGINE = OLAP " + model + " KEY (id) DISTRIBUTED BY HASH (id) BUCKETS 8 PROPERTIES (\"replication_num\" = \"1\")")
	defer query("DROP TABLE " + table)
	req := p.DBRequest{Action: "describe", Catalog: opened.Catalog, Schema: opened.Schema, Table: table}
	desc := run(t, s, req)
	if len(desc.Columns) != 2 || !desc.Columns[0].PrimaryKey || desc.Columns[1].PrimaryKey || !strings.Contains(desc.Columns[1].Default, "19.95") || desc.Columns[1].Size != 18 {
		t.Errorf("key model or default was lost: %+v", desc.Columns)
	}
	req.Action = "ddl"
	ddl := run(t, s, req)
	if !ddl.NativeDDL || !strings.Contains(ddl.DDL, model+" KEY") || !strings.Contains(ddl.DDL, "19.95") {
		t.Errorf("native definition: %s", ddl.DDL)
	}
	run(t, s, p.DBRequest{Action: "batch", SQL: "INSERT INTO `" + table + "` (`id`,`amount`) VALUES (?,?)", ParamTypes: []string{desc.Columns[0].Type, desc.Columns[1].Type}, Batch: [][]*string{{val("9007199254740999"), val("1234567890123456.78")}}})
	r := query("SELECT id,amount FROM " + table)
	if len(r.Rows) != 1 || *r.Rows[0][0] != "9007199254740999" || *r.Rows[0][1] != "1234567890123456.78" {
		t.Error("exact decimal or integer changed on read")
	}
	query("ALTER TABLE " + table + " ADD COLUMN `memo` VARCHAR(120) NULL")
	req.Action = "describe"
	desc = run(t, s, req)
	if len(desc.Columns) != 3 || desc.Columns[2].Size != 120 || !desc.Columns[2].Nullable {
		t.Errorf("nullable VARCHAR after ALTER: %+v", desc.Columns)
	}
	derived := table + "_derived"
	query("CREATE TABLE " + derived + " (id BIGINT NOT NULL AUTO_INCREMENT, amount INT DEFAULT '99' COMMENT 'contains AS (id) and AUTO_INCREMENT', doubled BIGINT AS (amount * 2)) ENGINE = OLAP " + model + " KEY (id) DISTRIBUTED BY HASH (id) BUCKETS 1 PROPERTIES (\"replication_num\" = \"1\")")
	defer query("DROP TABLE " + derived)
	req.Table = derived
	desc = run(t, s, req)
	if len(desc.Columns) != 3 || !desc.Columns[0].AutoIncrement || desc.Columns[1].AutoIncrement || desc.Columns[1].Generated || !desc.Columns[2].Generated {
		t.Errorf("generated or identity attributes: %+v", desc.Columns)
	}
}

func testFlightValues(t *testing.T, s *Session, db, name string) {
	query := func(sql string) p.DBResponse { t.Helper(); return run(t, s, p.DBRequest{Action: "query", SQL: sql}) }
	query("CREATE TABLE " + name + " (id INT NOT NULL, rawbytes STRING, amount DECIMAL(36,12), birthday DATE) DUPLICATE KEY(id) DISTRIBUTED BY HASH(id) BUCKETS 1 PROPERTIES(\"replication_num\"=\"1\")")
	defer query("DROP TABLE " + name)
	sql := "INSERT INTO `" + db + "`.`" + name + "` (`id`, `rawbytes`, `amount`, `birthday`) VALUES (?, ?, ?, ?)"
	r := p.DBRequest{Action: "batch", SQL: sql, ParamTypes: []string{"INTEGER", "BINARY", "DECIMAL(36,12)", "DATE"}, Batch: [][]*string{
		{val("1"), val("0x00FF01"), val("123456789012345678901234.123456789012"), val("2025-01-23")},
		{val("2"), nil, val("-0.000000000001"), nil},
	}}
	run(t, s, r)
	data := query("SELECT HEX(rawbytes),CAST(amount AS STRING), CAST(birthday AS STRING) FROM " + name + " ORDER BY id")
	if len(data.Rows) != 2 || *data.Rows[0][0] != "00FF01" || *data.Rows[0][1] != "123456789012345678901234.123456789012" || *data.Rows[0][2] != "2025-01-23" || data.Rows[1][0] != nil || *data.Rows[1][1] != "-0.000000000001" || data.Rows[1][2] != nil {
		t.Fatal("Flight data types did not round-trip")
	}
	for _, bad := range []string{sql + " RETURNING *", strings.Replace(sql, "?, ?, ?, ?", "?, 1, ?, ?", 1), strings.Replace(sql, "VALUES", "SELECT", 1)} {
		r.SQL = bad
		if _, err := s.Call(t.Context(), r); err == nil {
			t.Fatal("invalid INSERT template accepted")
		}
	}
}

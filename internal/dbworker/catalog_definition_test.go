package dbworker

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

// The real worker runs against H2 fixtures in a private JVM. These tests
// check catalog SQL, statement binding and fallback behavior, not vendor
// server compatibility or the installation of any optional extension.
func testCatalogDefinition(t *testing.T, cfg Config, classes string) {
	cmd := exec.CommandContext(t.Context(), "javac", "--release", "17", "-proc:none", "-d", classes, filepath.Join("testdata", "CatalogFunctions.java"))
	cmd.Env = append(os.Environ(), javaEnv...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile catalog fixtures: %v %s", err, output)
	}
	t.Run("sqlserver-comments", func(t *testing.T) { testSQLServerComments(t, cfg) })
	for _, engine := range []string{"kingbase", "gbase", "shenzhou"} {
		t.Run(engine, func(t *testing.T) {
			cfg.Engine = engine
			s, opened, err := Open(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			query := func(sql string) p.DBResponse {
				t.Helper()
				return run(t, s, p.DBRequest{Action: "query", SQL: sql})
			}
			view := func(schema, table, expect string) {
				t.Helper()
				r := run(t, s, p.DBRequest{Action: "ddl", Schema: schema, Table: table, ObjectType: "VIEW"})
				if !r.NativeDDL || r.DDL != expect {
					t.Errorf("%s.%s view DDL: %+v", schema, table, r)
				}
			}
			denied := func(q p.DBRequest) {
				t.Helper()
				out, err := s.Call(t.Context(), q)
				if err == nil || out.DDL != "" {
					t.Errorf("unexpected definition for %v: %+v", q, out)
				}
			}
			if engine == "shenzhou" {
				query("CREATE TABLE V_SYS_VIEWS (SCHEMANAME VARCHAR, VIEWNAME VARCHAR, DEFINITION VARCHAR)")
				query("INSERT INTO V_SYS_VIEWS VALUES ('PUBLIC','示例''_%','SELECT 1'),('OTHER','示例''_%','SELECT 2')," +
					"('PUBLIC','示例''xx','SELECT 3'),('PUBLIC','DUP','SELECT 4'),('PUBLIC','DUP','SELECT 5')")
				view("PUBLIC", "示例'_%", "CREATE VIEW \"PUBLIC\".\"示例'_%\" AS\nSELECT 1")
				view("OTHER", "示例'_%", "CREATE VIEW \"OTHER\".\"示例'_%\" AS\nSELECT 2")
				denied(p.DBRequest{Action: "ddl", Catalog: "OTHER_DB", Table: "示例'_%", ObjectType: "VIEW"})
				denied(p.DBRequest{Action: "ddl", Schema: "PUBLIC", Table: "DUP", ObjectType: "VIEW"})
				query("ALTER TABLE V_SYS_VIEWS RENAME COLUMN SCHEMANAME TO SCHEMA_NAME")
				query("ALTER TABLE V_SYS_VIEWS RENAME COLUMN VIEWNAME TO VIEW_NAME")
				view("OTHER", "示例'_%", "CREATE VIEW \"OTHER\".\"示例'_%\" AS\nSELECT 2")
				query("ALTER TABLE V_SYS_VIEWS DROP COLUMN SCHEMA_NAME")
				denied(p.DBRequest{Action: "ddl", Schema: "PUBLIC", Table: "示例'xx", ObjectType: "VIEW"})
				return
			}
			if engine == "gbase" {
				query("CREATE TABLE systables(tabid INT,tabtype CHAR(1),owner CHAR(32),tabname VARCHAR(128))")
				query("CREATE TABLE sysviews(tabid INT,seqno SMALLINT,viewtext CHAR(64))")
				query("INSERT INTO systables VALUES (1,'V','PUBLIC','ORDER'),(2,'V','OTHER','ORDER')," +
					"(3,'T','PUBLIC','TABLE_ONLY'),(4,'V','PUBLIC','GAP'),(5,'V','PUBLIC','O''Neil_%')," +
					"(6,'V','PUBLIC','DUPLICATE'),(7,'V','PUBLIC','INCOMPLETE')")
				// The first split is inside SELECT. The second must preserve
				// a space in a literal spanning two CHAR(64) fragments.
				label := strings.Repeat("x", 58)
				full := "/* ddl */ -- view\nCrEaTe VIEW OTHER.\"ORDER\" AS SELECT 1"
				query("INSERT INTO sysviews VALUES (1,2,'词'' AS label  '),(1,0,'" + strings.Repeat(" ", 61) + "SEL')," +
					"(1,1,'ECT ''" + label + " '),(2,1,'" + full + "'),(3,0,'SELECT 2'),(4,1,'SELECT '),(4,3,'3')," +
					"(5,0,'SELECT 4'),(6,0,'SELECT'),(6,0,'2'),(7,0,NULL)")
				view("PUBLIC", "ORDER", "CREATE VIEW \"PUBLIC\".\"ORDER\" AS\nSELECT '"+label+" 词' AS label")
				view("OTHER", "ORDER", full)
				view("PUBLIC", "O'Neil_%", "CREATE VIEW \"PUBLIC\".\"O'Neil_%\" AS\nSELECT 4")
				for _, name := range []string{"GAP", "MISSING", "TABLE_ONLY", "O'Neil_x", "DUPLICATE", "INCOMPLETE"} {
					denied(p.DBRequest{Action: "ddl", Table: name, ObjectType: "VIEW"})
				}
				denied(p.DBRequest{Action: "ddl", Catalog: "OTHER_DB", Table: "ORDER", ObjectType: "VIEW"})
				return
			}
			query("CREATE SCHEMA SYS_CATALOG")
			query("CREATE SCHEMA DBMS_METADATA")
			query("CREATE SCHEMA OTHER")
			query("CREATE TABLE SYS_CATALOG.SYS_NAMESPACE(oid INT, nspname VARCHAR(64))")
			query("CREATE TABLE SYS_CATALOG.SYS_CLASS(oid INT, relnamespace INT, relkind CHAR(1),relname VARCHAR(64))")
			query("CREATE TABLE SYS_CATALOG.SYS_EXTENSION(extname VARCHAR(64))")
			query("CREATE ALIAS SYS_CATALOG.SYS_GET_VIEWDEF FOR \"CatalogFunctions.view\"")
			query("CREATE ALIAS DBMS_METADATA.GET_DDL FOR \"CatalogFunctions.ddl\"")
			query("CREATE ALIAS DDL_CALLS FOR \"CatalogFunctions.calls\"")
			query("INSERT INTO SYS_CATALOG.SYS_NAMESPACE VALUES (1,'PUBLIC'),(2,'OTHER')")
			query("INSERT INTO SYS_CATALOG.SYS_CLASS VALUES (11,1,'v','V'),(12,2,'v','V'),(13,1,'v','DEFINED'),(14,1,'m','MV'),(15,1,'v','BROKEN')," +
				"(21,1,'r','OK'),(22,2,'r','OK'),(23,1,'r','WRONG_OWNER'),(24,1,'r','WRONG_NAME'),(25,1,'r','BROKEN_EXTENSION'),(26,1,'r','Q\" A')")
			for _, table := range []string{"OK", "WRONG_OWNER", "WRONG_NAME", "BROKEN_EXTENSION", "\"Q\"\" A\""} {
				query("CREATE TABLE " + table + "(ID INTEGER PRIMARY KEY)")
			}
			query("CREATE TABLE OTHER.OK(OTHER_ID INTEGER)")
			table := func(schema, name string, native bool, term string) {
				t.Helper()
				r := run(t, s, p.DBRequest{Action: "ddl", Schema: schema, Table: name, ObjectType: "TABLE"})
				if r.NativeDDL != native || !strings.Contains(r.DDL, term) || (!native && r.Message == "") {
					t.Errorf("table %s.%s: %+v", schema, name, r)
				}
			}
			calls := func(n string) {
				t.Helper()
				r := query("SELECT DDL_CALLS()")
				if len(r.Rows) != 1 || r.Rows[0][0] == nil || *r.Rows[0][0] != n {
					t.Fatalf("wrong extension call count, expected %s", n)
				}
			}
			view("PUBLIC", "V", "CREATE VIEW \"PUBLIC\".\"V\" AS\nSELECT 'public' AS label;")
			view("OTHER", "V", "CREATE VIEW \"OTHER\".\"V\" AS\nSELECT 'other' AS label;")
			view("", "DEFINED", "CREATE OR REPLACE VIEW PUBLIC.DEFINED AS SELECT 1 AS id;")
			m := run(t, s, p.DBRequest{Action: "ddl", Schema: "PUBLIC", Table: "MV", ObjectType: "MATERIALIZED VIEW"})
			if !m.NativeDDL || m.DDL != "CREATE MATERIALIZED VIEW \"PUBLIC\".\"MV\" AS\nSELECT 'cached' AS label" {
				t.Errorf("materialized view: %+v", m)
			}
			denied(p.DBRequest{Action: "ddl", Schema: "PUBLIC", Table: "MV", ObjectType: "VIEW"})
			denied(p.DBRequest{Action: "ddl", Catalog: opened.Catalog + "_other", Table: "OK"})
			table("PUBLIC", "OK", false, "PRIMARY KEY")
			calls("0")
			query("INSERT INTO SYS_CATALOG.SYS_EXTENSION VALUES ('dbms_metadata')")
			table("OTHER", "OK", false, "OTHER_ID")
			calls("0")
			table("PUBLIC", "OK", true, "CREATE TABLE PUBLIC.OK")
			table("PUBLIC", "Q\" A", true, "\"Q\"\" A\"")
			table("PUBLIC", "WRONG_OWNER", false, "PRIMARY KEY")
			table("PUBLIC", "WRONG_NAME", false, "PRIMARY KEY")
			table("PUBLIC", "BROKEN_EXTENSION", false, "PRIMARY KEY")
			calls("5")
			run(t, s, p.DBRequest{Action: "begin"})
			query("INSERT INTO OK VALUES(1)")
			table("PUBLIC", "OK", false, "PRIMARY KEY")
			view("PUBLIC", "V", "CREATE VIEW \"PUBLIC\".\"V\" AS\nSELECT 'public' AS label;")
			denied(p.DBRequest{Action: "ddl", Table: "BROKEN", ObjectType: "VIEW"})
			calls("5")
			if r := query("SELECT ID FROM OK"); !r.InTransaction || len(r.Rows) != 1 {
				t.Fatal("metadata lost uncommitted data")
			}
			run(t, s, p.DBRequest{Action: "rollback"})
			if r := query("SELECT ID FROM OK"); len(r.Rows) != 0 {
				t.Fatal("DDL lookup committed user data")
			}
		})
	}
}

func testSQLServerComments(t *testing.T, cfg Config) {
	cfg.Engine = "sqlserver"
	cfg.URL = "jdbc:h2:mem:comments;MODE=MSSQLServer;NON_KEYWORDS=VALUE"
	s, info, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	query := func(sql string) { t.Helper(); run(t, s, p.DBRequest{Action: "query", SQL: sql}) }
	query("CREATE TABLE QA_A (ID INT PRIMARY KEY)")
	query("CREATE TABLE QA_B (ID INT PRIMARY KEY)")
	query("CREATE VIEW QA_V AS SELECT ID FROM QA_B")
	query("CREATE SCHEMA SYS")
	query("CREATE TABLE SYS.SCHEMAS (schema_id INT, name VARCHAR)")
	query("CREATE TABLE SYS.OBJECTS (schema_id INT, object_id INT, name VARCHAR)")
	query("CREATE TABLE SYS.COLUMNS (object_id INT, column_id INT, name VARCHAR)")
	query("CREATE TABLE SYS.EXTENDED_PROPERTIES (class INT, major_id INT, minor_id INT, name VARCHAR, value VARCHAR)")
	query("INSERT INTO SYS.SCHEMAS VALUES (1,'PUBLIC'),(2,'other')")
	query("INSERT INTO SYS.OBJECTS VALUES (1,1,'QA_A'),(1,2,'QA_B'),(1,3,'QA_V'),(2,4,'QA_B')")
	query("INSERT INTO SYS.COLUMNS VALUES (2,1,'ID'),(4,1,'ID')")
	query("INSERT INTO SYS.EXTENDED_PROPERTIES VALUES (1,2,0,'MS_Description','图书资料'),(1,2,1,'MS_Description','编号')," +
		"(1,3,0,'MS_Description','图书视图'),(1,4,0,'MS_Description','other'),(1,4,1,'MS_Description','other')," +
		"(2,2,0,'MS_Description','other'),(1,2,0,'another','other')")
	page := p.DBRequest{Action: "tables", Catalog: info.Catalog, Schema: info.Schema, Search: "QA_", ObjectType: "TABLE", Limit: 1, Offset: 1}
	first := run(t, s, page)
	if first.More || len(first.Objects) != 1 || first.Objects[0].Name != "QA_B" || first.Objects[0].Comment != "图书资料" {
		t.Fatalf("paged table comments: %+v", first.Objects)
	}
	page.ObjectType, page.Offset = "VIEW", 0
	if v := run(t, s, page); len(v.Objects) != 1 || v.Objects[0].Comment != "图书视图" {
		t.Fatalf("view comments: %+v", v.Objects)
	}
	description := p.DBRequest{Action: "describe", Catalog: info.Catalog, Schema: info.Schema, Table: "QA_B"}
	if cols := run(t, s, description).Columns; len(cols) != 1 || cols[0].Comment != "编号" {
		t.Fatalf("column comments: %+v", cols)
	}
	query("DROP TABLE SYS.EXTENDED_PROPERTIES")
	if v := run(t, s, page); len(v.Objects) != 1 || v.Objects[0].Name != "QA_V" {
		t.Fatal("unavailable comments must not hide objects")
	}
	if cols := run(t, s, description).Columns; len(cols) != 1 || cols[0].Name != "ID" {
		t.Fatal("unavailable comments must not hide columns")
	}
}

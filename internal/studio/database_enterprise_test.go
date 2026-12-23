package studio

import (
	"strings"
	"testing"

	"build-studio/internal/agentruntime"
	p "build-studio/pkg/agentprotocol"
)

func enterpriseDDL(t *testing.T, d *nativeDatabase, table, view, engine string) {
	t.Helper()
	oracle := engine == "oracle"
	q := p.DBRequest{Action: "describe", Catalog: d.reader.Catalog, Schema: d.reader.Schema, Table: table, ObjectType: "TABLE"}
	desc := d.call(d.reader.SessionID, q)
	if len(desc.Columns) < 4 || !desc.Columns[0].PrimaryKey || !desc.Columns[0].AutoIncrement || !desc.Columns[3].Generated {
		t.Fatalf("identity/computed metadata: %+v", desc.Columns)
	}
	if oracle && !desc.Columns[0].Generated || engine != "sqlserver" && desc.Columns[1].Comment != "buyer's note" {
		t.Errorf("missing generation strategy or comment: %+v", desc.Columns)
	}
	if engine == "sqlserver" && (len(desc.Columns) < 6 || !desc.Columns[5].Generated || !strings.EqualFold(desc.Columns[0].Type, "bigint")) {
		t.Errorf("SQL Server identity type or rowversion: %+v", desc.Columns)
	}
	if len(desc.Indexes) < 2 {
		t.Errorf("index metadata: %+v", desc.Indexes)
	}
	q.Action = "ddl"
	ddl := d.call(d.reader.SessionID, q)
	text := strings.ToUpper(ddl.DDL)
	if ddl.NativeDDL != oracle || !strings.Contains(text, "CREATE TABLE") || !strings.Contains(text, "IDENTITY") || !strings.Contains(text, "21") || !strings.Contains(text, "PRIMARY KEY") || !strings.Contains(text, "TOTAL") {
		t.Errorf("table definition (%v): %s", ddl.NativeDDL, ddl.DDL)
	}
	q.Table = view
	q.ObjectType = "VIEW"
	v := d.call(d.reader.SessionID, q)
	if !v.NativeDDL || !strings.Contains(strings.ToUpper(v.DDL), "VIEW") || !strings.Contains(strings.ToUpper(v.DDL), table) {
		t.Errorf("view definition (%v): %s", v.NativeDDL, v.DDL)
	}
	if oracle {
		return
	}
	if len(desc.ForeignKeys) != 1 || desc.ForeignKeys[0].OnDelete != "SET NULL" || !strings.Contains(text, "ON DELETE SET NULL") || !strings.Contains(text, "FOREIGN KEY") || !strings.Contains(text, "_ROOT") {
		t.Errorf("missing foreign key: %+v %s", desc.ForeignKeys, ddl.DDL)
	}
	want := []string{"START WITH 21 INCREMENT BY 3", "GENERATED ALWAYS AS (", "buyer''s note", " DESC", "CHECK"}
	if engine == "sqlserver" {
		want = []string{"IDENTITY(21,3)", "PERSISTED", "NVARCHAR(MAX)", "DESC", "INCLUDE", "WHERE", "CHECK"}
	}
	for _, term := range want {
		if !strings.Contains(text, strings.ToUpper(term)) {
			t.Errorf("missing DDL term %q in %s", term, ddl.DDL)
		}
	}

	// Replay the reconstructed script in an isolated transaction on the
	// disposable schema. Roll back the entire round trip before cleanup.
	d.call(d.writable.SessionID, p.DBRequest{Action: "begin"})
	defer d.call(d.writable.SessionID, p.DBRequest{Action: "rollback"})
	d.exec("DROP VIEW " + view)
	d.exec("DROP TABLE " + table)
	for _, stmt := range strings.Split(ddl.DDL, ";\n") {
		if strings.TrimSpace(stmt) != "" {
			d.exec(stmt)
		}
	}
	d.exec("INSERT INTO " + table + " (CODE) VALUES ('replayA'),('replayB')")
	data := d.exec("SELECT ID, CAST(TOTAL AS INTEGER) FROM " + table + " ORDER BY ID")
	if len(data.Rows) != 2 || cellAt(data, 0, 0) != "21" || cellAt(data, 1, 0) != "24" || cellAt(data, 0, 1) != "2" {
		t.Error("replayed identity, default or computed column mismatch")
	}
	root := desc.ForeignKeys[0].Table
	d.exec("INSERT INTO " + root + " (ID) VALUES (72)")
	d.exec("UPDATE " + table + " SET PARENT_ID=72 WHERE ID=21")
	d.exec("DELETE FROM " + root + " WHERE ID=72")
	if cellAt(d.exec("SELECT COUNT(*) FROM "+table+" WHERE PARENT_ID IS NULL"), 0, 0) != "2" {
		t.Error("replayed ON DELETE SET NULL did not clear the child column")
	}
	t.Log("DDL replay preserved seed 21, increment 3, computed default 2 and ON DELETE SET NULL")
}

func enterprisePlan(t *testing.T, d *nativeDatabase, table, engine string) {
	t.Helper()
	plan := p.DBRequest{Action: "explain", SQL: "SELECT ID FROM " + table + " WHERE ID=21"}
	check := func(result p.DBResponse) {
		t.Helper()
		switch engine {
		case "sqlserver":
			if !strings.Contains(cellAt(result, 0, 0), "ShowPlanXML") {
				t.Fatalf("missing SQL Server XML plan: transaction=%v columns=%v rows=%d value=%.64q", result.InTransaction, result.Columns, len(result.Rows), cellAt(result, 0, 0))
			}
		case "db2":
			if len(result.Rows) < 2 || cellAt(result, 0, 1) == "" || cellAt(result, 0, 2) == "" {
				t.Errorf("missing Db2 plan operators and costs")
			}
		default:
			if len(result.Rows) < 2 || !strings.Contains(strings.ToUpper(cellAt(result, 0, 0)), "PLAN") {
				t.Errorf("missing Oracle plan: %q", cellAt(result, 0, 0))
			}
		}
	}
	r, err := d.s.DatabaseRun(t.Context(), d.reader.SessionID, plan)
	if engine == "sqlserver" {
		if err != nil {
			t.Fatal(err)
		}
		check(r)
		d.check("SELECT 1", "1")
	} else if err == nil || r.SQLState != "25006" {
		t.Fatalf("read-only EXPLAIN writes not blocked: %v (%s)", err, r.SQLState)
	}
	if engine == "oracle" {
		const count = "SELECT COUNT(*) FROM PLAN_TABLE WHERE STATEMENT_ID LIKE 'AG%'"
		before := cellAt(d.exec(count), 0, 0)
		defer func() {
			if after := cellAt(d.exec(count), 0, 0); after != before {
				t.Errorf("Oracle PLAN_TABLE changed from %q to %q", before, after)
			}
		}()
	}
	r, err = d.s.DatabaseRun(t.Context(), d.writable.SessionID, plan)
	if err != nil {
		if engine == "db2" && r.SQLState == "42704" && strings.Contains(err.Error(), "EXPLAIN") && strings.Contains(err.Error(), "SYSTOOLS") {
			t.Log("Db2 EXPLAIN tables not installed. Verified setup guidance and read-only enforcement.")
			return
		}
		t.Fatalf("EXPLAIN failed: %v (%s)", err, r.SQLState)
	}
	check(r)
	if engine != "sqlserver" {
		short := plan
		short.Limit = 1
		partial := d.call(d.writable.SessionID, short)
		if !partial.Truncated || partial.More || partial.Cursor != "" || len(partial.Rows) != 1 {
			t.Fatal("EXPLAIN returned an invalid cursor after rolling back plan records")
		}
	}
	// A sibling query can still be paging when the user asks for a plan.
	// Cross a network fetch window so that a cached first row is insufficient.
	query := "SELECT a.ID FROM " + table + " a"
	for _, alias := range []string{"b", "c", "d", "e", "f", "g", "h"} {
		query += " CROSS JOIN " + table + " " + alias
	}
	withCursor := func() p.DBResponse {
		t.Helper()
		page := d.call(d.writable.SessionID, p.DBRequest{Action: "query", SQL: query, Limit: 1})
		if !page.More || page.Cursor == "" {
			t.Fatal("missing sibling cursor")
		}
		out := d.call(d.writable.SessionID, plan)
		check(out)
		page = d.call(d.writable.SessionID, p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 200})
		if len(page.Rows) != 200 || !page.More {
			t.Fatal("sibling query lost rows after EXPLAIN")
		}
		d.call(d.writable.SessionID, p.DBRequest{Action: "release", Cursor: page.Cursor})
		return out
	}
	withCursor()
	d.call(d.writable.SessionID, p.DBRequest{Action: "begin"})
	defer d.call(d.writable.SessionID, p.DBRequest{Action: "rollback"})
	d.exec("UPDATE " + table + " SET AMOUNT=73 WHERE ID=21")
	value := "21"
	plan.SQL, plan.Params, plan.ParamTypes = "SELECT ID FROM "+table+" WHERE ID=? /* ? */ AND '?'='?'", []*string{&value}, []string{"BIGINT"}
	r = withCursor()
	if engine == "sqlserver" && !strings.Contains(r.Message, "未应用具体参数值") {
		t.Fatal("SQL Server plan omitted the parameter estimation note")
	}
	if !r.InTransaction {
		t.Fatal("EXPLAIN closed the user's transaction")
	}
	if _, err := d.s.DatabaseRun(t.Context(), d.writable.SessionID, p.DBRequest{Action: "explain", SQL: "SELECT missing_column FROM " + table}); err == nil {
		t.Error("invalid EXPLAIN should fail")
	}
	if cellAt(d.exec("SELECT CAST(AMOUNT AS INTEGER) FROM "+table+" WHERE ID=21"), 0, 0) != "73" {
		t.Fatal("EXPLAIN leaked session settings or rolled back an unrelated change")
	}
	t.Log("EXPLAIN in autocommit and transaction with parameter markers, concurrent cursor, read-only guard and recovery verified")
}

func enterpriseBlockGuard(t *testing.T, d *nativeDatabase, valid string) {
	t.Helper()
	d.denied(valid)
	for _, sql := range []string{"BEGIN TRANSACTION", "COMMIT", "ROLLBACK", valid + "; DROP TABLE forbidden", "SELECT 1; " + valid} {
		if _, err := d.s.DatabaseRun(t.Context(), d.writable.SessionID, p.DBRequest{Action: "query", SQL: sql}); err == nil {
			t.Errorf("transaction or multiple statements accepted: %s", sql)
		}
	}
}

func TestDatabaseOracleNative(t *testing.T) {
	d, _ := openNativeDatabase(t, "oracle")
	key := "BSO_" + strings.ToUpper(p.ID()[:9])
	table, view, fn := key+"_T", key+"_V", key+"_F"
	d.create("CREATE TABLE "+table+" (ID NUMBER(12) GENERATED ALWAYS AS IDENTITY (START WITH 21 INCREMENT BY 3) PRIMARY KEY, CODE VARCHAR2(20) NOT NULL UNIQUE, AMOUNT NUMBER(18,2) DEFAULT 1 NOT NULL, TOTAL GENERATED ALWAYS AS (AMOUNT * 2) VIRTUAL, STAMP DATE DEFAULT SYSDATE, RAW_VALUE RAW(12))", "DROP TABLE "+table+" PURGE")
	d.exec("COMMENT ON COLUMN " + table + ".CODE IS 'buyer''s note'")
	d.create("CREATE OR REPLACE VIEW "+view+" AS SELECT ID,CODE,TOTAL FROM "+table, "DROP VIEW "+view)
	d.create("CREATE OR REPLACE FUNCTION "+fn+"(v NUMBER) RETURN NUMBER IS BEGIN RETURN v*2; END;\n/", "DROP FUNCTION "+fn)
	d.exec("INSERT INTO " + table + " (CODE,AMOUNT,RAW_VALUE) VALUES ('A',10,HEXTORAW('00FFA1'))")
	block := "DECLARE n NUMBER := 2; BEGIN IF n=2 THEN INSERT INTO " + table + " (CODE,AMOUNT) VALUES (q'[B]',n); END IF; END"
	d.exec(block + ";\n/")
	d.exec("MERGE INTO " + table + " t USING (SELECT 'A' AS CODE, 11 AS AMOUNT FROM DUAL) s ON (s.CODE=t.CODE) WHEN MATCHED THEN UPDATE SET t.AMOUNT=s.AMOUNT")
	d.check("SELECT "+fn+"(3) FROM DUAL", "6")
	d.check("SELECT q'[O'Reilly;中文]' FROM DUAL", "O'Reilly;中文")
	d.check("SELECT LEVEL FROM DUAL CONNECT BY LEVEL<=3", "1", "2", "3")
	d.check("SELECT CODE FROM (SELECT CODE,ROW_NUMBER() OVER (ORDER BY TOTAL DESC) rn FROM "+view+") WHERE rn=1", "A")
	d.check("SELECT LISTAGG(CODE,',') WITHIN GROUP (ORDER BY ID) FROM "+view, "A,B")
	d.check("SELECT RAWTOHEX(RAW_VALUE) FROM "+table+" WHERE ID=21", "00FFA1")
	d.check("SELECT CODE FROM "+table+" ORDER BY ID OFFSET 1 ROWS FETCH NEXT 1 ROWS ONLY", "B")
	d.denied("SELECT " + key + "_SEQ.NEXTVAL FROM DUAL")
	if !strings.Contains(d.exec("COMMIT").Message, "自动提交") {
		t.Error("expected an autocommit notice")
	}
	d.call(d.writable.SessionID, p.DBRequest{Action: "begin"})
	enterpriseBlockGuard(t, d, block)
	if _, err := d.s.DatabaseRun(t.Context(), d.writable.SessionID, p.DBRequest{Action: "query", SQL: "BEGIN COMMIT; END;"}); err == nil {
		t.Error("PL/SQL committed the panel transaction")
	}
	d.call(d.writable.SessionID, p.DBRequest{Action: "rollback"})
	enterpriseDDL(t, d, table, view, "oracle")
	enterprisePlan(t, d, table, "oracle")
	d.check("SELECT CAST(AMOUNT AS INTEGER) FROM "+table+" WHERE ID=21", "11")
	t.Log("Oracle identity, virtual column, PL/SQL, q-quote, MERGE, hierarchical queries, analytics, native DDL and DBMS_XPLAN exercised")
}

func TestDatabaseOracleRoutines(t *testing.T) {
	cfg := databaseServerFixture(t, "oracle")
	t.Run("agent", func(t *testing.T) {
		d, _ := openNativeDatabase(t, "oracle")
		oracleRoutines(t, d)
	})
	t.Run("local", func(t *testing.T) {
		s, _ := localJDBCStudio(t)
		_, rw := connectTestDatabase(t, s, agentruntime.LocalDatabaseID, cfg)
		ro := cfg
		ro.ReadOnly = true
		_, reader := connectTestDatabase(t, s, agentruntime.LocalDatabaseID, ro)
		oracleRoutines(t, &nativeDatabase{t, s, rw, reader})
	})
}

func oracleRoutines(t *testing.T, d *nativeDatabase) {
	key := "BSR_" + strings.ToUpper(p.ID()[:9])
	table, fn, proc, trg := key+"_T", key+"_F", key+"_P", key+"_TR"
	d.create("CREATE TABLE "+table+" (id NUMBER PRIMARY KEY, amount NUMBER)", "DROP TABLE "+table+" PURGE")
	d.create("CREATE OR REPLACE FUNCTION "+fn+"\n(v IN NUMBER) RETURN NUMBER IS BEGIN RETURN v * 12; END "+fn+";\n/", "DROP FUNCTION "+fn)
	d.create("CREATE OR REPLACE PROCEDURE "+proc+"\n(v IN NUMBER, n OUT NUMBER) IS BEGIN INSERT INTO "+table+
		" (id,amount) VALUES (1,v) RETURNING amount INTO n; END "+proc+";", "DROP PROCEDURE "+proc)
	d.create("CREATE OR REPLACE TRIGGER "+trg+" BEFORE INSERT ON "+table+
		" FOR EACH ROW BEGIN IF :NEW.amount IS NOT NULL THEN :NEW.amount := :NEW.amount+1; END IF; END "+trg+";", "DROP TRIGGER "+trg)
	for kind, name := range map[string]string{"FUNCTION": fn, "PROCEDURE": proc, "TRIGGER": trg} {
		result := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Schema: d.reader.Schema, Table: name, ObjectType: kind})
		if !result.NativeDDL || !strings.Contains(result.DDL, name) {
			t.Fatalf("missing %s definition: %s", kind, result.DDL)
		}
		d.exec(strings.Replace(result.DDL, "* 12", "* 13", 1))
	}
	d.check("SELECT "+fn+"(10000) FROM dual", "130000")
	d.denied("SET SERVEROUTPUT ON")
	d.exec("SET SERVEROUTPUT ON;")
	r := d.exec("DECLARE n NUMBER; BEGIN " + proc + "(10,n); DBMS_OUTPUT.PUT_LINE('金额: ' || n); DBMS_OUTPUT.PUT_LINE('已提交'); COMMIT; END;\n/")
	if r.Message != "金额: 11\n已提交" {
		t.Fatalf("unexpected output %q", r.Message)
	}
	d.exec("SET SERVEROUTPUT OFF")
	if n := d.exec("UPDATE " + table + " SET amount=amount+2 WHERE id=1").Affected; n != 1 {
		t.Fatalf("expected one affected row, got %d", n)
	}
	d.check("SELECT amount FROM "+table+" WHERE id=1", "13")
	pkg := key + "_PK"
	d.create("CREATE PACKAGE "+pkg+" IS FUNCTION f(v NUMBER) RETURN NUMBER; PROCEDURE p; END "+pkg+";", "DROP PACKAGE "+pkg)
	d.exec("CREATE PACKAGE BODY " + pkg + " IS FUNCTION f(v NUMBER) RETURN NUMBER IS BEGIN RETURN v+1; END; PROCEDURE p IS BEGIN NULL; END; END " + pkg + ";")
	for _, kind := range []string{"PACKAGE", "PACKAGE BODY"} {
		ddl := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Schema: d.reader.Schema, ObjectType: kind, Table: pkg})
		d.exec(ddl.DDL)
	}
	d.check("SELECT "+pkg+".f(1) FROM dual", "2")
	bad := "CREATE OR REPLACE FUNCTION " + fn + " RETURN NUMBER IS BEGIN RETURN missing_value; END;"
	r, err := d.s.DatabaseRun(t.Context(), d.writable.SessionID, p.DBRequest{Action: "query", SQL: bad})
	if err == nil || r.ErrorCode != 24344 || !strings.Contains(r.Error, "PLS-") {
		t.Fatalf("missing Oracle compile error: %v %s", err, r.Error)
	}
}

func TestDatabaseSQLServerNative(t *testing.T) {
	d, _ := openNativeDatabase(t, "sqlserver")
	key := "BSS_" + strings.ToUpper(p.ID()[:9])
	table, view, proc := key+"_T", key+"_V", key+"_P"
	d.create("CREATE TABLE "+key+"_ROOT (ID INTEGER NOT NULL PRIMARY KEY)", "DROP TABLE "+key+"_ROOT")
	d.create("CREATE TABLE "+table+" (ID BIGINT IDENTITY(21,3) PRIMARY KEY, CODE NVARCHAR(20) NOT NULL UNIQUE, AMOUNT DECIMAL(18,2) DEFAULT 1 NOT NULL CHECK(AMOUNT>=0), TOTAL AS (AMOUNT * 2) PERSISTED, NOTE NVARCHAR(MAX), TAG ROWVERSION, PARENT_ID INTEGER REFERENCES "+key+"_ROOT(ID) ON DELETE SET NULL)", "DROP TABLE "+table)
	d.exec("CREATE INDEX " + key + "_IX ON " + table + "(AMOUNT DESC) INCLUDE (CODE) WHERE AMOUNT>0")
	d.create("CREATE VIEW "+view+" AS SELECT ID,CODE,TOTAL FROM "+table, "DROP VIEW "+view)
	d.create("CREATE OR ALTER PROCEDURE "+proc+" AS BEGIN SET NOCOUNT ON; SELECT COUNT(*) FROM "+table+"; END;", "DROP PROCEDURE "+proc)
	procedureDDL := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Catalog: d.reader.Catalog, Schema: d.reader.Schema, Table: proc, ObjectType: "PROCEDURE"})
	if !procedureDDL.NativeDDL || !strings.Contains(procedureDDL.DDL, proc) {
		t.Fatalf("bad procedure definition %q", procedureDDL.DDL)
	}
	// SQL Server can canonicalize CREATE OR ALTER to CREATE in sql_modules.
	d.exec("DROP PROCEDURE " + proc)
	d.exec(procedureDDL.DDL)
	idx := d.call(d.reader.SessionID, p.DBRequest{Action: "ddl", Catalog: d.reader.Catalog, Schema: d.reader.Schema, Table: key + "_IX", OwnerTable: table, ObjectType: "INDEX"})
	if idx.NativeDDL || !strings.Contains(idx.DDL, "INCLUDE") || !strings.Contains(idx.DDL, "WHERE") {
		t.Fatalf("bad index definition %q", idx.DDL)
	}
	d.exec("DROP INDEX " + key + "_IX ON " + table)
	d.exec(idx.DDL)
	out := d.exec("INSERT INTO " + table + " (CODE,AMOUNT,NOTE) OUTPUT INSERTED.ID VALUES (N'A',1,N'中文')")
	if cellAt(out, 0, 0) != "21" {
		t.Errorf("SQL Server OUTPUT: %q", cellAt(out, 0, 0))
	}
	block := "BEGIN DECLARE @n INT = 2; IF @n=2 BEGIN INSERT INTO " + table + " (CODE,AMOUNT) VALUES ('B',@n); END; END"
	d.exec(block + ";")
	d.exec("MERGE " + table + " AS t USING (VALUES (N'A',11),(N'C',3)) AS s(CODE,AMOUNT) ON (t.CODE=s.CODE) WHEN MATCHED THEN UPDATE SET t.AMOUNT=s.AMOUNT WHEN NOT MATCHED THEN INSERT(CODE,AMOUNT) VALUES(s.CODE,s.AMOUNT)")
	if value := cellAt(d.exec("EXEC "+proc), 0, 0); value != "3" {
		t.Errorf("stored procedure: %q", value)
	}
	d.check("SELECT TOP (1) [CODE] FROM "+view+" ORDER BY TOTAL DESC", "A")
	d.check("SELECT STRING_AGG(CODE,',') WITHIN GROUP (ORDER BY CODE) FROM "+view, "A,B,C")
	d.check("SELECT JSON_VALUE(N'{\"label\":\"中文\"}','$.label')", "中文")
	d.check("SELECT CODE FROM "+view+" ORDER BY CODE OFFSET 1 ROWS FETCH NEXT 1 ROWS ONLY", "B")
	d.check("WITH ranked AS (SELECT CODE, ROW_NUMBER() OVER(ORDER BY TOTAL) rn FROM "+view+") SELECT CODE FROM ranked WHERE rn=1", "B")
	d.check("SELECT NOTE FROM "+table+" WHERE ID=21", "中文")
	d.denied("SELECT ID INTO #tmp FROM " + table)
	enterpriseBlockGuard(t, d, block)
	enterpriseDDL(t, d, table, view, "sqlserver")
	enterprisePlan(t, d, table, "sqlserver")
	d.check("SELECT CAST(AMOUNT AS INTEGER) FROM "+table+" WHERE ID=21", "11")
	t.Log("SQL Server identity, computed column, filtered index, T-SQL, MERGE, OUTPUT, native view, JSON, SHOWPLAN_XML and analytics exercised")
}

func TestDatabaseDb2Native(t *testing.T) {
	d, _ := openNativeDatabase(t, "db2")
	key := "BSD_" + strings.ToUpper(p.ID()[:9])
	table, view, fn := key+"_T", key+"_V", key+"_F"
	d.create("CREATE TABLE "+key+"_ROOT (ID INTEGER NOT NULL PRIMARY KEY)", "DROP TABLE "+key+"_ROOT")
	d.create("CREATE TABLE "+table+" (ID BIGINT NOT NULL GENERATED ALWAYS AS IDENTITY (START WITH 21 INCREMENT BY 3) PRIMARY KEY, CODE VARCHAR(20) NOT NULL UNIQUE, AMOUNT DECIMAL(18,2) NOT NULL DEFAULT 1 CHECK(AMOUNT>=0), TOTAL DECIMAL(20,2) GENERATED ALWAYS AS (AMOUNT * 2), PARENT_ID INTEGER REFERENCES "+key+"_ROOT(ID) ON DELETE SET NULL)", "DROP TABLE "+table)
	d.exec("CREATE INDEX " + key + "_IX ON " + table + "(AMOUNT DESC)")
	d.exec("COMMENT ON COLUMN " + table + ".CODE IS 'buyer''s note'")
	d.create("CREATE VIEW "+view+" AS SELECT ID,CODE,TOTAL FROM "+table, "DROP VIEW "+view)
	d.create("CREATE OR REPLACE FUNCTION "+fn+"(v INTEGER) RETURNS INTEGER LANGUAGE SQL DETERMINISTIC NO EXTERNAL ACTION BEGIN ATOMIC RETURN v*2; END;", "DROP FUNCTION "+fn+"(INTEGER)")
	out := d.exec("SELECT ID FROM FINAL TABLE (INSERT INTO " + table + " (CODE,AMOUNT) VALUES ('A',1))")
	if cellAt(out, 0, 0) != "21" {
		t.Errorf("Db2 FINAL TABLE identity: %q", cellAt(out, 0, 0))
	}
	block := "BEGIN ATOMIC DECLARE n INTEGER DEFAULT 2; IF n=2 THEN INSERT INTO " + table + " (CODE,AMOUNT) VALUES ('B',n); END IF; END"
	d.exec(block + ";")
	d.exec("MERGE INTO " + table + " AS t USING (VALUES ('A',11),('C',3)) AS s(CODE,AMOUNT) ON t.CODE=s.CODE WHEN MATCHED THEN UPDATE SET AMOUNT=s.AMOUNT WHEN NOT MATCHED THEN INSERT(CODE,AMOUNT) VALUES(s.CODE,s.AMOUNT)")
	d.check("VALUES "+fn+"(3)", "6")
	d.check("SELECT CODE FROM "+view+" ORDER BY TOTAL DESC FETCH FIRST 1 ROW ONLY", "A")
	d.check("SELECT LISTAGG(CODE,',') WITHIN GROUP (ORDER BY CODE) FROM "+view, "A,B,C")
	d.check("WITH ranked AS (SELECT CODE, ROW_NUMBER() OVER(ORDER BY TOTAL) rn FROM "+view+") SELECT CODE FROM ranked WHERE rn=1 WITH UR", "B")
	d.denied("SELECT * FROM FINAL TABLE (INSERT INTO " + table + " (CODE) VALUES ('D'))")
	enterpriseBlockGuard(t, d, block)
	enterpriseDDL(t, d, table, view, "db2")
	enterprisePlan(t, d, table, "db2")
	d.check("SELECT CAST(AMOUNT AS INTEGER) FROM "+table+" WHERE ID=21", "11")
	t.Log("Db2 identity, generated column, SQL PL block, function, FINAL TABLE, MERGE, WITH UR, analytics and native view exercised")
}

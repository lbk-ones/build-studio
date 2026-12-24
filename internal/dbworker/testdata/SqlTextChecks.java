import java.sql.SQLException;
import java.util.*;

final class SqlTextChecks {
    private static SqlText.Parsed parse(String engine, String sql, boolean readOnly) throws Exception {
        return SqlText.single(sql,engine,readOnly,false,false);
    }
    private static void reject(String engine, String sql, boolean readOnly) throws Exception {
        try { parse(engine,sql,readOnly); }
        catch (SQLException expected) { return; }
        throw new AssertionError(engine + " unexpectedly accepted " + sql);
    }

    // These examples test preservation and boundaries without a database.
    // Live JDBC behavior is exercised separately in the Studio tests.
    private static Set<String> checkCatalog(String[] catalog) throws Exception {
        String browse = "SELECT * FROM t";
        for (String engine : catalog) {
            String page = TableBrowse.pageSQL(engine,browse,false,37,51);
            if (!page.contains("37") || !page.contains("51"))
                throw new AssertionError(engine + " did not bound both ends of a table read: " + page);
        }
        if (!TableBrowse.pageSQL("sqlserver",browse,false,0,51).contains("ORDER BY (SELECT NULL)") ||
                TableBrowse.pageSQL("sqlserver",browse+" ORDER BY x",true,0,51).contains("SELECT NULL"))
            throw new AssertionError("SQL Server needs exactly one order clause before OFFSET");
        String generic = TableBrowse.pageSQL("generic",browse,false,37,51);
        if (!generic.equals(browse+"\nOFFSET 37 ROWS FETCH NEXT 51 ROWS ONLY"))
            throw new AssertionError("Unexpected generic JDBC paging: "+generic);
        parse("generic",generic,true);
        reject("generic",generic+"; DELETE FROM t",true);
        parse("dm","EXPLAIN SELECT 1 AS x FROM DUAL",true);
        parse("dm","EXPLAIN WITH t AS (SELECT 1 AS x FROM DUAL) SELECT * FROM t",true);
        parse("dm","EXPLAIN FOR SELECT 1 FROM DUAL",false);
        reject("dm","EXPLAIN /* structured */ FOR SELECT 1 FROM DUAL",true);
        parse("dm","EXPLAIN AS plan_demo FOR SELECT 1 FROM DUAL",false);
        reject("dm","EXPLAIN AS plan_demo FOR SELECT 1 FROM DUAL",true);
        reject("dm","explain /* plan */ as \"plan\" for select 1 from dual",true);
        Map<String,String> samples = Map.ofEntries(
            Map.entry("mysql","SELECT /*+ MAX_EXECUTION_TIME(1000) */ * FROM JSON_TABLE('[1]', '$[*]' COLUMNS (v INT PATH '$')) AS jt"),
            Map.entry("mariadb","SELECT * FROM orders FOR SYSTEM_TIME ALL"),
            Map.entry("postgresql","SELECT row$tag$, payload ->> 'id' FROM orders WHERE payload ? 'id'"),
            Map.entry("h2","SELECT * FROM SYSTEM_RANGE(1,10) WHERE X = 2"),
            Map.entry("duckdb","SELECT * FROM range(10) WHERE range >= 1"),
            Map.entry("trino","SELECT * FROM memory.default.orders LIMIT 10"),
            Map.entry("sqlite","SELECT json_extract(data,'$.a') FROM [order;items]"),
            Map.entry("oracle","SELECT q'[it's; ok]' AS msg FROM dual"),
            Map.entry("db2","SELECT CURRENT SERVER FROM SYSIBM.SYSDUMMY1"),
            Map.entry("sqlserver","SELECT TOP (100) [key;name] FROM [dbo].[order]]history]"),
            Map.entry("doris","SELECT /*+ SET_VAR(query_timeout=60) */ * FROM mv_infos('database'='orders')"),
            Map.entry("starrocks","SHOW CREATE MATERIALIZED VIEW `group;by`"),
            Map.entry("tidb","ADMIN CHECK /* consistency */ INDEX orders idx_city"),
            Map.entry("clickhouse","SELECT $str$a;'b$str$,toUInt64(9) FROM events FINAL PREWHERE id=42"),
            Map.entry("opengauss","SELECT pg_get_tabledef('public.orders')"),
            Map.entry("hive","SELECT e.item FROM t LATERAL VIEW explode(items) e AS item"),
            Map.entry("iris","SELECT TOP 100 %ID,$PIECE(name,';',1) FROM SQLUser.customer WHERE name %STARTSWITH 'A'"),
            Map.entry("dm","SELECT NVL(name, q'[it's; null]') FROM items WHERE ROWNUM <= 10"),
            Map.entry("kingbase","SELECT current_schema(),$tag$Kingbase;ES$tag$"),
            Map.entry("gbase","SELECT FIRST 1 dbinfo('version_gbase','full') FROM systables"),
            Map.entry("shenzhou","SELECT version()"),
            Map.entry("vastbase","SELECT pg_get_viewdef('public.v'::regclass),$$a;b$$"),
            Map.entry("oceanbase","SELECT /*+ PARALLEL(2) */ * FROM orders PARTITION(p0)"),
            Map.entry("gaussdb","SELECT * FROM sales PARTITION(p01) WHERE deptno = 7")
        );
        Set<String> expected = new TreeSet<>(Arrays.asList(catalog));
        if (!samples.keySet().equals(expected))
            throw new AssertionError("driver catalog " + expected + " vs SQL samples " + samples.keySet());
        for (var sample : samples.entrySet()) {
            String engine = sample.getKey(), sql = sample.getValue();
            for (boolean ro : new boolean[]{true,false}) {
                if (!sql.equals(parse(engine,sql+"; -- end",ro).sql()))
                    throw new AssertionError(engine + " rewrote SQL " + sql);
                reject(engine,sql+"; DELETE FROM t",ro);
            }
        }
        return expected;
    }

    private static void flightDiagnostics() {
        var cause = new RuntimeException("io exception", new java.net.ConnectException("private endpoint"));
        var failed = new SQLException("USE test_password: io exception","08001",42,cause);
        Reply reply = Reply.failure(failed,"test_password",true);
        if (!reply.error.contains("arrow_flight_sql_port") || !reply.error.contains("USE ******")
                || reply.error.contains("private endpoint") || reply.error.contains("test_password")
                || !"08001".equals(reply.sqlState) || reply.errorCode != 42)
            throw new AssertionError("missing or unsafe Flight SQL diagnostic");
        if (!"USE ******: io exception".equals(Reply.failure(failed,"test_password",false).error)
                || !"io exception".equals(Reply.failure(new SQLException("io exception"),"",true).error))
            throw new AssertionError("unrelated SQL error was classified as a Flight connection failure");
    }

    private static void characterDeclarations() {
        for (String[] test : new String[][] {
                {"bpchar","CHAR","1"}, {"CHARACTER","CHAR","1"}, {"CHAR(7)","CHAR(7)","1"},
                {"NATIONAL CHARACTER(7)","NCHAR","-15"}, {"CHARACTER VARYING(7)","VARCHAR","12"},
                {"NATIONAL CHAR VARYING","NVARCHAR","-9"}, {"VARCHAR","VARCHAR","12"},
                {"VARCHAR2","VARCHAR2","12"}, {"Nullable(String)","Nullable(String)","12"}}) {
            Column c = new Column();
            c.type = test[0];
            c.jdbcType = java.sql.Types.VARCHAR;
            c.size = c.type.contains("(") && !c.type.startsWith("Nullable") ? 0 : 7;
            Metadata.normalizeCharacterType(c);
            if (!c.type.equals(test[1]) || c.jdbcType != Integer.parseInt(test[2]) || c.size != 7)
                throw new AssertionError(test[0] + " mapped to " + c.type + " / " + c.jdbcType + " / " + c.size);
        }
        Column missing = new Column();
        missing.jdbcType = java.sql.Types.CHAR;
        Metadata.normalizeCharacterType(missing);
        if (!"CHAR".equals(missing.type)) throw new AssertionError("JDBC CHAR lost");
    }

    public static void main(String[] args) throws Exception {
        characterDeclarations();
        flightDiagnostics();
        enterpriseBlocks();
        for (String engine : checkCatalog(args)) {
            reject(engine,"COMMIT",false);
            reject(engine,"SET autocommit = true",false);
            reject(engine,"SELECT 1; SELECT 2",false);
            reject(engine,"WITH x AS (DELETE FROM t) SELECT 1",true);
            reject(engine,"SELECT 1 INTO x",true);
            reject(engine,"SELECT 'unterminated",true);
            reject(engine,"REPLACE INTO t VALUES (1)",true);
            reject(engine,"REPLACE(t) VALUES (1)",true);
            reject(engine,"WITH x AS (SELECT 1) REPLACE /* comment */ t VALUES (2)",true);
            reject(engine,"SELECT REPLACE('x',nextval('seq'),'a')",true);
            reject(engine,"SELECT REPLACE('a','a','b'); DELETE FROM t",true);
            reject(engine,"SELECT REPLACE /* no arguments */",true);
            reject(engine,"SELECT NEXT VALUE FOR seq",true);
            reject(engine,"SELECT fetch, NEXT VALUE FOR seq",true);
            reject(engine,"SELECT 1 FETCH NEXT VALUE FOR seq",true);
            String replace = "SELECT REPLACE/* fn */ ('x',replace('x','a','b'),'a')";
            parse(engine,replace,true);
            SqlText.single(replace,engine,false,true,false);
            parse(engine,"SELECT 1 OFFSET 0 ROWS FETCH NEXT 100 ROWS ONLY",true);
            parse(engine,"SELECT 'text; ''delete''' AS label; -- trailing",true);
        }
        parse("sqlserver","SELECT [x;]]y] /* outer /* inner */ text */ FROM t",true);
        parse("opengauss","SELECT $tag$line; ';$tag$ /* outer /* inner */ text */",true);
        parse("oracle","SELECT q'[it's; a test]' FROM DUAL",true);
        reject("mysql","SELECT 1--3; DELETE FROM t",true);
        reject("mysql","/*! SELECT 1 */",true);
        parse("mysql","SHOW /* header */ CREATE TABLE t",true);
        for (String engine : new String[]{"mysql","mariadb","oceanbase"}) {
            parse(engine,"SHOW CREATE PROCEDURE p",true);
            parse(engine,"SHOW CREATE TRIGGER tr",true);
            reject(engine,"SHOW CREATE PROCEDURE p; CALL p()",true);
            reject(engine,"SHOW CREATE TRIGGER tr INTO OUTFILE 'x'",true);
        }
        parse("mariadb","SHOW CREATE SEQUENCE seq",true);
        reject("mysql","SHOW CREATE SEQUENCE seq",true);
        for (String engine : new String[]{"doris","starrocks"}) {
            parse(engine,"ADMIN SHOW REPLICA STATUS FROM t",true);
            parse(engine,"ADMIN /* inspect */ SHOW REPLICA DISTRIBUTION FROM t",true);
            for (String sql : new String[]{"ADMIN","ADMIN SHOW","ADMIN CHECK TABLE t","ADMIN SHOW DDL",
                    "ADMIN SHOW REPLICA","ADMIN SET REPLICA STATUS","ADMIN SHOW REPLICA SET STATUS",
                    "ADMIN SHOW REPLICA STATUS FROM t; DELETE FROM t","ADMIN SHOW REPLICA DISTRIBUTION FROM t INTO OUTFILE 'x'"})
                reject(engine,sql,true);
        }
        reject("mysql","SHOW CREATE TABLE t; DROP TABLE t",true);
        reject("mysql","SHOW CREATE TABLE t CREATE TABLE t2(id int)",true);
        reject("mysql","SHOW CREATE USER x",true);
        reject("mysql","SHOW ALTER TABLE COLUMN",true);
        reject("mysql","SHOW CREATE MATERIALIZED VIEW mv",true);
        for (String sql : new String[]{
                "--中文注释中带分号; DROP TABLE t\nSELECT 5--2; keep on same line\n",
                "SHOW CREATE MATERIALIZED /* async */ VIEW mv",
                "SHOW CREATE MATERIALIZED VIEW mv ON orders",
                "SHOW ALTER TABLE MATERIALIZED VIEW FROM db",
                "SHOW ALTER TABLE COLUMN FROM db", "SHOW ALTER TABLE ROLLUP",
                "SHOW ROUTINE LOAD", "SHOW CREATE ROUTINE LOAD FOR j", "SHOW STREAM LOAD",
                "SHOW LOAD", "SHOW DELETE", "SHOW ANALYZE", "SHOW BACKUP",
                "SHOW AUTO ANALYZE db.orders WHERE STATE='RUNNING'",
                "SHOW CREATE CATALOG internal", "SHOW PARTITIONS FROM orders",
                "WITH x AS (SELECT /*+ SET_VAR(query_timeout=60) */ 1) SELECT * FROM x"})
            parse("doris",sql,true);
        for (String sql : new String[]{
                "SHOW ALTER DATABASE db", "SHOW ALTER /* hi */", "SHOW ROUTINE DELETE FROM x",
                "SHOW AUTO DROP TABLE orders", "SHOW AUTO ANALYZE orders; DELETE FROM orders",
                "SHOW CREATE MATERIALIZED", "SHOW CREATE MATERIALIZED TABLE t",
                "SHOW CREATE ROUTINE DROP", "SHOW CREATE USER x", "SHOW CREATE VIEW v INTO OUTFILE 'a'",
                "SHOW STREAM LOAD; DELETE FROM orders", "SHOW LOAD DROP TABLE t",
                "SHOW CREATE MATERIALIZED VIEW mv; REFRESH MATERIALIZED VIEW mv COMPLETE",
                "SELECT 1 --only this line;\n; DELETE FROM x",
                "SELECT 1 SHOW DELETE FROM x", "ALTER TABLE t ADD COLUMN v INT",
                "CREATE MATERIALIZED VIEW m AS SELECT 1", "REFRESH MATERIALIZED VIEW m COMPLETE"})
            reject("doris",sql,true);
        parse("duckdb","SELECT /* a /* b */ c */ E'foo\\';bar', $$a;b$$, Some$Tag$ FROM Cases",true);
        reject("duckdb","SELECT row$q$ FROM t; DELETE FROM t WHERE row$q$=1",true);
        parse("postgresql","DO $fn$ BEGIN PERFORM 1; RAISE NOTICE 'ok'; END $fn$;",false);
        for (String engine : List.of("mysql","mariadb")) {
            String sql = "CREATE DEFINER=\"app\"@\"%\" PROCEDURE p() BEGIN DECLARE i INT DEFAULT 1; IF i=1 THEN SELECT 'a;b'; END IF; END";
            parse(engine,sql,false);
            reject(engine,sql+"; DELETE FROM t",false);
        }
        String pkg = "CREATE OR REPLACE PACKAGE BODY p AS PROCEDURE a IS BEGIN NULL; END; FUNCTION f RETURN NUMBER IS BEGIN RETURN 1; END; END p;";
        parse("oracle",pkg,false);
        reject("oracle",pkg+" DROP TABLE t",false);
        reject("oracle","SET SERVEROUTPUT ON",true);
        reject("oracle","SET SERVEROUTPUT ON; DROP TABLE t",false);
        for (String command : List.of("SET SERVEROUTPUT ON SIZE 2000","SET SERVEROUTPUT OFF;","COMMIT","BEGIN COMMIT; END;")) {
            SqlText.single(command,"oracle","",false,false,false,true);
            try {
                SqlText.single(command+"; DELETE FROM t","oracle","",false,false,false,true);
                throw new AssertionError("multiple Oracle statements accepted");
            } catch (SQLException expected) {}
        }
        reject("postgresql","DO $fn$ BEGIN PERFORM 1; END $fn$; SELECT 2",false);
        reject("postgresql","WITH x AS (UPDATE t SET n=1 RETURNING n) SELECT n FROM x",true);
        reject("postgresql","SELECT name$q$ FROM t; DELETE FROM t WHERE name$q$=1",true);
        for (String engine : new String[]{"oracle","dm","gaussdb","opengauss"}) {
            String block = "DECLARE n INTEGER; BEGIN n := 1; IF n=1 THEN n:=2; END IF; END;";
            if (!block.equals(parse(engine,block+"\r\n/\r\n",false).sql()))
                throw new AssertionError("wrong slash delimiter " + engine);
            reject(engine,block+" SELECT 2",false);
            reject(engine,"BEGIN; SELECT 1; END;",false);
            reject(engine,"BEGIN /* note */ TRANSACTION; SELECT 1; END;",false);
            reject(engine,"BEGIN WORK; UPDATE t SET n=1; END;",false);
            reject(engine,"BEGIN UPDATE t SET n=1; COMMIT; END;",false);
            reject(engine,"DECLARE x INTEGER; SELECT 2",false);
            reject(engine,"BEGIN SELECT 1; SELECT 2",false);
        }
        for (String engine : new String[]{"opengauss","gaussdb"}) {
            for (String sql : new String[]{"SHOW CREATE TABLE `public`.`from;table`",
                    "SELECT E'it\\'s;ok' AS `a;b`", "SELECT 'it''s;ok' AS `v` # end; comment",
                    "SELECT IFNULL(null,'b'),GROUP_CONCAT(city ORDER BY id SEPARATOR ':') FROM `orders`"}) {
                if (!sql.equals(SqlText.single(sql,engine,"B",true,false,false).sql()))
                    throw new AssertionError("B mode text changed: " + sql);
                try {
                    SqlText.single(sql+"\n; DELETE FROM t",engine,"B",true,false,false);
                    throw new AssertionError("B mode allowed a second statement");
                } catch (SQLException expected) {}
            }
            reject(engine,"SHOW CREATE TABLE t",true);
            String body = "CREATE FUNCTION f() RETURNS int AS $fn$ BEGIN RETURN 1; END; $fn$ LANGUAGE plpgsql";
            if (!body.equals(parse(engine,body+";",false).sql())) throw new AssertionError("quoted body");
            reject(engine,body+"; DROP TABLE t",false);
            String pl = "CREATE OR REPLACE FUNCTION f RETURN NUMBER IS BEGIN RETURN 1; END;";
            if (!pl.equals(parse(engine,pl+"\n/",false).sql())) throw new AssertionError("Gauss body");
            reject(engine,pl+" SELECT 2",false);
        }
        for (String sql : new String[]{"ADMIN CHECK TABLE t","ADMIN CHECKSUM TABLE t","SHOW ANALYZE STATUS",
                "ADMIN SHOW DDL","ADMIN SHOW DDL JOBS 5","SHOW CREATE SEQUENCE seq"})
            parse("tidb",sql,true);
        for (String sql : new String[]{"ADMIN","ADMIN CHECK","ADMIN CLEANUP INDEX t idx","ADMIN CHECK; DROP TABLE t",
                "ADMIN SHOW","ADMIN SHOW REPLICA STATUS FROM t","ADMIN CANCEL DDL JOBS 0","ADMIN SHOW DDL; DROP TABLE t",
                "ADMIN CHECK TABLE t INTO OUTFILE 'x'","ADMIN CHECKSUM TABLE t; UPDATE t SET v=1",
                "SELECT /*T! FOR UPDATE */ id FROM t","SELECT 1; /*T! DROP TABLE t */"})
            reject("tidb",sql,true);
        String clustered = "CREATE TABLE t (id BIGINT PRIMARY KEY /*T![clustered_index] CLUSTERED */)";
        if (!clustered.equals(parse("tidb",clustered,false).sql())) throw new AssertionError("TiDB feature lost");
        reject("tidb",clustered+"; DROP TABLE t",false);
        reject("tidb","SELECT 1 /*T! ; SELECT 2 */",false);
        reject("tidb","SELECT 1; /*T! DROP TABLE t */",false);
        for (String sql : new String[]{"SELECT reflect('c','f',1)", "SELECT transform(x) USING 'cmd' FROM t",
                "SELECT `java_method`('c','f')", "SELECT `ReFleCt` /* fn */ ('c','f')", "SELECT ${hiveconf:col} FROM t"})
            reject("hive",sql,true);
        parse("hive","SELECT `reflect` FROM t",true);
        String[] engines = {"sqlite","mysql","oracle","oracle"};
        String[] bodies = {
            "CREATE TEMP TRIGGER tr AFTER UPDATE ON x BEGIN INSERT INTO y VALUES(CASE WHEN 1 THEN 1 END); DELETE FROM z; END",
            "CREATE PROCEDURE p() BEGIN IF 1 THEN SELECT 'a;'; END IF; SELECT 2; END",
            "DECLARE n NUMBER; BEGIN IF 1=1 THEN n:=1; END IF; END",
            "CREATE OR REPLACE FUNCTION f RETURN NUMBER IS BEGIN RETURN 1; END"
        };
        for (int i=0; i<engines.length; i++) {
            String sql = bodies[i] + ";";
            String expected = engines[i].equals("oracle") ? sql : bodies[i];
            if (!expected.equals(parse(engines[i],sql,false).sql())) throw new AssertionError("delimiter lost");
            reject(engines[i],sql,true);
            reject(engines[i],sql + " SELECT 1",false);
        }
    }

    private static void enterpriseBlocks() throws Exception {
        String[] engines = {"sqlserver","sqlserver","db2","db2"};
        String[] sql = {
            "BEGIN DECLARE @n INT=2; SELECT CASE WHEN @n=2 THEN 1 ELSE 0 END; END",
            "CREATE OR ALTER PROC p AS BEGIN IF 1=1 BEGIN SELECT 'a;'; END; SELECT 2; END",
            "BEGIN ATOMIC DECLARE v INT DEFAULT 1; IF v=1 THEN SET v=2; END IF; END",
            "CREATE OR REPLACE FUNCTION f() RETURNS INT LANGUAGE SQL BEGIN ATOMIC RETURN 7; END"
        };
        for (int i=0;i<engines.length;i++) {
            String engine=engines[i], block=sql[i];
            if (!block.equals(parse(engine,block+";",false).sql()))
                throw new AssertionError("block delimiter lost");
            reject(engine,block,true);
            reject(engine,block+"; DELETE FROM t",false);
            reject(engine,"SELECT 1; "+block,false);
            reject(engine,"BEGIN TRANSACTION",false);
            reject(engine,"BEGIN TRAN; UPDATE t SET x=1; END",false);
            reject(engine,"BEGIN ATOMIC COMMIT; END",false);
            reject(engine,"BEGIN SELECT 1; ROLLBACK; END",false);
            reject(engine,"BEGIN SELECT 1; SELECT 2",false);
            reject(engine,"CREATE PROCEDURE p AS SELECT 1; SELECT 2",false);
        }
        reject("sqlserver","BEGIN DISTRIBUTED TRANSACTION",false);
        String source = "SELECT @AGENT_0 AS [?]]name], N'it''s ?' AS \"?\", ? /* outer /* ? */ ? */ FROM t WHERE id=?; -- ?";
        SqlText.Parsed plan = SqlText.single(source,"sqlserver",true,true,false);
        if (!plan.planMarkers().equals(List.of(source.indexOf("? /*"),source.indexOf("?;"))))
            throw new AssertionError("SQL Server plan parameter boundaries");
        String sqlPlan = EnterprisePlan.sqlServerSQL(plan,2,new String[]{"NVARCHAR","BIGINT"});
        if (sqlPlan.startsWith("DECLARE @agent_0 ") || !sqlPlan.contains("NVARCHAR(4000)") ||
                !sqlPlan.contains(" BIGINT;") || !sqlPlan.contains("SELECT @AGENT_0 AS [?]]name]") ||
                !sqlPlan.contains("N'it''s ?'") || !sqlPlan.contains("/* outer /* ? */ ? */") || sqlPlan.contains("id=?"))
            throw new AssertionError("invalid SQL Server parameter substitution");
        if (parse("sqlserver","SELECT ?",false).planMarkers()!=null ||
                SqlText.single("SELECT ?","db2",false,true,false).planMarkers()!=null ||
                SqlText.single("SELECT '?'","sqlserver",false,true,false).planMarkers()!=null)
            throw new AssertionError("unexpected SQL Server plan state");
        try {
            EnterprisePlan.sqlServerSQL(plan,2,new String[]{"GEOGRAPHY","BIGINT"});
            throw new AssertionError("unguarded SQL Server plan type");
        } catch (SQLException unsupported) {
            if (!"0A000".equals(unsupported.getSQLState())) throw unsupported;
        }
        try {
            EnterprisePlan.sqlServerSQL(plan,1,new String[0]);
            throw new AssertionError("parameter count mismatch");
        } catch (SQLException mismatch) {
            if (!"07001".equals(mismatch.getSQLState())) throw mismatch;
        }
        if (!parse("sqlserver","MERGE t USING s ON t.id=s.id WHEN MATCHED THEN DELETE -- comment",false).sql()
                .endsWith("\n;")) throw new AssertionError("missing T-SQL MERGE terminator");
    }
}

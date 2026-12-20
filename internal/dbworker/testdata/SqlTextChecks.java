import java.sql.SQLException;

final class SqlTextChecks {
    private static SqlText.Parsed parse(String engine, String sql, boolean readOnly) throws Exception {
        return SqlText.single(sql,engine,engine.equals("mysql"),readOnly,false,false);
    }
    private static void reject(String engine, String sql, boolean readOnly) throws Exception {
        try { parse(engine,sql,readOnly); }
        catch (SQLException expected) { return; }
        throw new AssertionError("unexpectedly accepted " + sql);
    }
    public static void main(String[] args) throws Exception {
        for (String engine : new String[]{"mysql","sqlite","oracle","opengauss","sqlserver","h2"}) {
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
            SqlText.single(replace,engine,engine.equals("mysql"),false,true,false);
            parse(engine,"SELECT 1 OFFSET 0 ROWS FETCH NEXT 100 ROWS ONLY",true);
            parse(engine,"SELECT 'text; ''delete''' AS label; -- trailing",true);
        }
        parse("sqlserver","SELECT [x;]]y] /* outer /* inner */ text */ FROM t",true);
        parse("opengauss","SELECT $tag$line; ';$tag$ /* outer /* inner */ text */",true);
        parse("oracle","SELECT q'[it's; a test]' FROM DUAL",true);
        reject("mysql","SELECT 1--3; DELETE FROM t",true);
        reject("mysql","/*! SELECT 1 */",true);
        parse("mysql","SHOW /* header */ CREATE TABLE t",true);
        reject("mysql","SHOW CREATE TABLE t; DROP TABLE t",true);
        reject("mysql","SHOW CREATE TABLE t CREATE TABLE t2(id int)",true);
        reject("mysql","SHOW CREATE USER x",true);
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
}

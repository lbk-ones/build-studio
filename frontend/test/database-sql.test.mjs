import test from 'node:test'
import assert from 'node:assert/strict'
import { atCursor, selectSQL, splitSQL } from '../src/database/sqlScript.ts'
import { baseTable, dialect, qualified, quote, referencedTable, sqlEngine, tableSQL, viewKind } from '../src/database/dialect.ts'
import { certificatePem, connectionDefaults, engineMatches, engineNames } from '../src/database/connection.ts'

test('a single terminal NUL is accepted in MySQL ca.pem without relaxing single-public-certificate parsing', () => {
  const pem = '-----BEGIN CERTIFICATE-----\nYWJjZA==\n-----END CERTIFICATE-----'
  for (const content of [pem, pem + '\n\0', pem + '\r\n\0  ', '\n' + pem + '\0'])
    assert.equal(certificatePem(content), pem + '\n')
  for (const content of [pem + '\0\0', pem.replace('YW', 'Y\0W'), '\0' + pem, pem + '\n' + pem,
    pem.replaceAll('CERTIFICATE', 'PRIVATE KEY'), pem + '\n-----BEGIN PRIVATE KEY-----\nYWJjZA==\n-----END PRIVATE KEY-----'])
    assert.throws(() => certificatePem(content), /单张 PEM/)
})

test('DuckDB preserves mixed-case names across nested comments and dollar-quoted literals', () => {
  const statements = splitSQL("SELECT /* a /* b */ c */ E'foo\\';bar', $$a;b$$, Some$Tag$ FROM Cases; SELECT 2", 'duckdb')
  assert.equal(statements.length, 2)
  assert.deepEqual(statements[0].references, [['Cases']])
  assert.equal(statements[0].write, false)
})

test('generated SQL uses the correct namespace and escapes each identifier', () => {
  const table = { catalog: 'store.db', schema: 's]ys', name: 't`"1' }
  for (const engine of ['doris', 'starrocks']) {
    assert.equal(qualified(engine, table), '`s]ys`.`store.db`.`t``"1`')
    assert.equal(qualified(engine, { ...table, schema: '' }), '`store.db`.`t``"1`')
  }
  for (const engine of ['hive', 'mysql', 'mariadb', 'sqlite', 'oceanbase', 'clickhouse', 'tidb']) {
    assert.equal(qualified(engine, table), '`store.db`.`t``"1`')
  }
  for (const engine of ['iris', 'postgresql', 'dm', 'opengauss', 'kingbase', 'db2', 'h2', 'oracle', 'shenzhou', 'gbase', 'vastbase', 'gaussdb']) {
    assert.equal(qualified(engine, table), '"s]ys"."t`""1"')
  }
  assert.equal(quote('sqlserver', 'a]b.c'), '[a]]b.c]')
  assert.equal(tableSQL('sqlserver', table, ['name', 'count']), 'SELECT name, count FROM [store.db].[s]]ys].[t`"1]')
  assert.equal(qualified('sqlserver', { ...table, schema: '' }), '[store.db]..[t`"1]')
  assert.equal(dialect('openGauss').language, 'opengauss')
  assert.equal(dialect('postgresql').language, 'postgresql')
  assert.equal(engineNames.postgresql, 'PostgreSQL')
  for (const search of ['PG', 'postgres', 'pgsql', 'PgJDBC']) assert.equal(engineMatches('postgresql', search), true)
  assert.equal(dialect('doris').language, 'doris')
  assert.equal(dialect('clickhouse').language, 'clickhouse')
  assert.deepEqual(connectionDefaults('hive'), { port: 10000, database: 'default', user: 'hive' })
  assert.deepEqual(connectionDefaults('iris'), { port: 1972, database: 'USER', user: '' })
  assert.deepEqual(connectionDefaults('postgresql'), { port: 5432, database: 'postgres', user: '' })
  assert.equal(connectionDefaults('hive', 11001).port, 11001)
  assert.ok(engineMatches('hive', 'HiveServer2'))
  assert.ok(engineMatches('iris', 'InterSystems'))
})

test('DM8 plain EXPLAIN is read-only, named and persisted plans require a writable session', () => {
  const language = dialect('dm').language
  const statements = [
    'EXPLAIN /* FOR */ SELECT * FROM "BSTEST2"."bs_dm_ui" WHERE "flag" = 1',
    'EXPLAIN /* note */ FOR SELECT 1',
    'EXPLAIN AS plan_demo FOR SELECT 1',
    'SELECT TOP 100 "lower;case" FROM bstest2.orders',
    "EXPLAIN SELECT 'FOR;SELECT' FROM dual",
    'EXPLAIN DELETE FROM "BSTEST2"."bs_dm_ui"',
  ]
  const script = splitSQL(statements.join(';\n') + ';', language)
  assert.deepEqual(script.map(s => s.sql), statements)
  assert.deepEqual(script.map(s => s.write), [false, true, true, false, false, true])
  assert.deepEqual(script[0].references, [['BSTEST2', 'bs_dm_ui']])
  assert.deepEqual(script[3].references, [['BSTEST2', 'ORDERS']])
})

test('openGauss Dolphin sessions use schema-qualified backticks, two string delimiters and both line comments', () => {
  const table = { catalog: 'ignored', schema: 'biz', name: 'orders' }
  const statements = [
    'SHOW CREATE TABLE `biz`.`orders`',
    'SELECT IFNULL("x;y", \'it\'\'s;ok\') AS `a;b`, GROUP_CONCAT(n ORDER BY n SEPARATOR \':\') FROM `biz`.`orders`',
    'SELECT v#not a command ; DROP TABLE orders\nFROM `orders`',
    'SELECT 5--2; DELETE FROM orders\nFROM `orders`',
    "INSERT INTO `biz`.`orders` (id, v) VALUES (1, 'x;y') ON DUPLICATE KEY UPDATE v=VALUES(v)",
  ]
  for (const engine of ['opengauss', 'gaussdb']) {
    const b = sqlEngine(engine, 'B')
    assert.equal(b, engine + '-b')
    assert.equal(tableSQL(b, table, ['name']), 'SELECT name FROM biz.orders')
    for (const mode of ['A', 'PG', '', undefined]) {
      assert.equal(sqlEngine(engine, mode), engine)
      assert.equal(qualified(sqlEngine(engine, mode), table), 'biz.orders')
    }
    const language = dialect(b).language
    const input = statements.join(';\n') + ';'
    const script = selectSQL(input, language, 0, 0, 'script')
    assert.deepEqual(script.map(s => s.sql), statements)
    assert.deepEqual(script.map(s => s.write), [false, false, false, false, true])
    assert.deepEqual(script[1].references, [['biz', 'orders']])
    assert.equal(selectSQL(input, language, input.indexOf('a;b') + 2, input.indexOf('a;b') + 2, 'statement')[0].sql, statements[1])
    assert.ok(splitSQL('SHOW CREATE TABLE t DROP TABLE x', language)[0].write)
    const escapes = ["SELECT 'path\\'", "SELECT E'it\\'s;ok'", 'SELECT "path\\"']
    assert.deepEqual(splitSQL(escapes.join(';'), language).map(s => s.sql), escapes)
  }
  for (const engine of ['postgresql', 'mysql', 'vastbase']) assert.equal(sqlEngine(engine, 'B'), engine)
})

test('openGauss and GaussDB slash bodies preserve final semicolons alongside PostgreSQL dollar bodies', () => {
  const proc = "CREATE OR REPLACE FUNCTION plus_one(x int) RETURN int IS\nBEGIN\n  RETURN x + 1;\nEND;"
  const block = "DECLARE n int := 1;\nBEGIN\n  n := n + 1;\nEND;"
  const pg = "CREATE FUNCTION f() RETURNS int AS $b$ BEGIN RETURN 1; END; $b$ LANGUAGE plpgsql"
  for (const engine of ['opengauss', 'gaussdb']) {
    const language = dialect(engine).language
    const input = proc + '\n/\n' + block + '\n/ -- done\n' + pg + ';\nSELECT f();'
    const list = splitSQL(input, language)
    assert.deepEqual(list.map(s => s.sql), [proc, block, pg, 'SELECT f()'], engine)
    assert.deepEqual(list.map(s => s.write), [true, true, true, false])
    for (const stmt of list) assert.equal(input.slice(stmt.from, stmt.to), stmt.sql)
  }
})

test('Hive, IRIS, StarRocks, TiDB and ClickHouse lexical rules remain independent', () => {
  const hive = "SELECT map('name', 'it\\'s; here'), array(1,2) FROM `default`.`events`"
  assert.deepEqual(splitSQL(hive + '; SHOW CREATE TABLE events;', 'hive').map(s => [s.sql, s.write]),
    [[hive, false], ['SHOW CREATE TABLE events', false]])
  for (const sql of ['DFS -ls /', 'ADD JAR x', 'SET a = 1', 'INSERT OVERWRITE TABLE t SELECT * FROM s',
    'SELECT TRANSFORM(x) USING f FROM t', "SELECT reflect('x','y')", "SELECT `Java_Method` /* fn */ ('c','f')",
    'SELECT ${hiveconf:x}', 'DROP FUNCTION f'])
    assert.equal(splitSQL(sql, 'hive')[0].write, true, sql)
  assert.equal(splitSQL('SELECT `reflect` FROM t', 'hive')[0].write, false)
  assert.deepEqual(splitSQL('SELECT TOP 10 %ID FROM %Dictionary.CompiledClass t', 'iris')[0].references,
    [['%Dictionary', 'CompiledClass']])
  for (const engine of ['starrocks', 'doris']) {
    assert.equal(splitSQL('SELECT 5--2; DROP TABLE t', engine).length, 1)
    assert.equal(splitSQL('SHOW CREATE MATERIALIZED VIEW mv', engine)[0].write, false)
    assert.equal(splitSQL('SHOW ALTER TABLE MATERIALIZED VIEW FROM db', engine)[0].write, false)
  }
  assert.equal(splitSQL('SELECT 5--2; SELECT 1', 'tidb').length, 2)
  for (const sql of ['SHOW ANALYZE STATUS', 'ADMIN CHECK TABLE t', 'ADMIN CHECK INDEX t idx', 'ADMIN CHECKSUM TABLE t'])
    assert.equal(splitSQL(sql, 'tidb')[0].write, false, sql)
  for (const sql of ['ADMIN CHECK TABLE t DROP TABLE s', 'ADMIN CANCEL DDL JOBS 42', 'ADMIN CHECKSUM INDEX t idx',
    'SELECT /*T![clustered_index] CLUSTERED */ 1', '/*T![auto_rand] AUTO_RANDOM(5) */'])
    assert.equal(splitSQL(sql, 'tidb')[0].write, true, sql)
  assert.equal(splitSQL('ADMIN CHECK TABLE t', 'mysql')[0].write, true)
  const ch = splitSQL('SELECT $tag$hello;world$tag$; SHOW CREATE TABLE `t`; # semicolon;', 'clickhouse')
  assert.deepEqual(ch.map(x => x.sql), ['SELECT $tag$hello;world$tag$', 'SHOW CREATE TABLE `t`'])
  assert.ok(ch.every(x => !x.write))
})

test('PostgreSQL blocks, escape strings, comments and writable CTEs preserve exact text and offsets', () => {
  const scripts = [
    "DO $body$ BEGIN RAISE NOTICE 'line;'; PERFORM $$a;b$$; END; $body$",
    "SELECT E'it\\'s; here', payload ->> 'k', data #>> '{name}' FROM public.items",
    '/* outer /* inner; */ comment */ WITH x AS (DELETE FROM app.orders RETURNING *) SELECT * FROM x',
    'SELECT * FROM "Odd.Name"."a;""b" AS t',
  ]
  const input = scripts.join(';\n') + ';'
  const statements = splitSQL(input, 'postgresql')
  assert.deepEqual(statements.map(x => x.sql), scripts)
  assert.deepEqual(statements.map(x => x.write), [true, false, true, false])
  assert.deepEqual(statements[3].references, [['Odd.Name', 'a;"b']])
  for (const stmt of statements) assert.equal(input.slice(stmt.from, stmt.to), stmt.sql)
})

test('Doris native DDL, materialized views, hints, WITH and line comments remain intact when submitted', () => {
  const scripts = [
    '--建表; 此处不是分隔符\nCREATE TABLE `warehouse`.`events` (\n  id BIGINT, payload STRING COMMENT \'a;b\'\n)\n' +
    'ENGINE=OLAP DUPLICATE KEY (id)\nDISTRIBUTED BY HASH (id) BUCKETS 4\nPROPERTIES ("replication_num" = "1")',
    'SHOW CREATE TABLE `warehouse`.`events`',
    'SHOW PARTITIONS FROM `warehouse`.`events`',
    'CREATE MATERIALIZED VIEW m AS SELECT city AS sync_city, SUM(amount) AS sync_total FROM orders GROUP BY city',
    'SHOW CREATE MATERIALIZED VIEW m ON orders',
    'WITH recent AS (\n  SELECT /*+ SET_VAR(query_timeout=60) */ * FROM events --no space; DROP TABLE events;\n)\n' +
      'SELECT * FROM recent WHERE payload = "test;more"',
    '# comment; DELETE\nSHOW CREATE MATERIALIZED VIEW mv',
  ]
  const input = scripts.join(';\n\n') + ';'
  const items = selectSQL(input, dialect('doris').language, 0, 0, 'script')
  assert.deepEqual(items.map(x => x.sql), scripts)
  assert.deepEqual(items.map(x => x.write), [true, false, false, true, false, false, false])
  assert.equal(selectSQL(input, 'doris', input.indexOf('SET_VAR'), input.indexOf('SET_VAR'), 'statement')[0].sql, scripts[5])
  assert.deepEqual(splitSQL('SELECT 5--2; SELECT 3;\n;SELECT 4', 'doris').map(x => x.sql), ['SELECT 5--2; SELECT 3;', 'SELECT 4'])
  assert.deepEqual(splitSQL('SELECT 5--2; SELECT 3;', 'mysql').map(x => x.sql), ['SELECT 5--2', 'SELECT 3'])
})

test('Doris SHOW inspection classification is engine-specific and cannot hide subsequent mutations', () => {
  for (const sql of [
    'SHOW CREATE MATERIALIZED /* x */ VIEW m ON t', 'SHOW CREATE MATERIALIZED VIEW mv',
    'SHOW CREATE CATALOG internal', 'SHOW CREATE FUNCTION f', 'SHOW CREATE ROUTINE LOAD FOR orders',
    'SHOW ROUTINE LOAD', 'SHOW LOAD', 'SHOW ALTER TABLE COLUMN', 'SHOW ALTER TABLE ROLLUP',
    "SHOW AUTO ANALYZE db.orders WHERE STATE='RUNNING'",
    'SHOW DELETE FROM db', 'SHOW INDEX FROM events', 'EXPLAIN VERBOSE SELECT * FROM orders', 'SHOW STREAM LOAD', 'SHOW BACKUP', 'SHOW ANALYZE',
  ]) assert.equal(splitSQL(sql, 'doris')[0].write, false, sql)
  for (const sql of [
    'SHOW CREATE PROCEDURE p', 'SHOW CREATE MATERIALIZED', 'SHOW ALTER', 'ALTER TABLE x ADD COLUMN name STRING',
    'SHOW DELETE FROM db DROP TABLE orders', 'SHOW CREATE MATERIALIZED VIEW m ON x DELETE FROM z',
    'SHOW AUTO ANALYZE db.orders DROP TABLE x',
  ]) assert.equal(splitSQL(sql, 'doris')[0].write, true, sql)
  assert.equal(splitSQL('SHOW CREATE MATERIALIZED VIEW mv', 'mysql')[0].write, true)
  assert.equal(baseTable({ type: 'MATERIALIZED VIEW' }), false)
  assert.equal(viewKind({ type: 'MATERIALIZED VIEW' }), '物化视图')
  assert.equal(baseTable({ type: 'BASE TABLE' }), true)
})

test('comments, quotes and dollar-quoted functions stay intact', () => {
  const sql = "/* c; */ SELECT 'x;''y' FROM \"my;name\".\"表\" t JOIN people AS p ON p.id=t.id; -- none;\n" +
    'CREATE FUNCTION f() RETURNS INT AS $x$ BEGIN RETURN 5; END; $x$ LANGUAGE plpgsql; /* a /* b */ ; */'
  const statements = splitSQL(sql, 'postgresql')
  assert.deepEqual(statements.map(s => [s.verb, s.write]), [['SELECT', false], ['CREATE', true]])
  assert.deepEqual(statements[0].references, [['my;name', '表'], ['people']])
  assert.match(statements[1].sql, /RETURN 5; END;/)
  assert.equal(splitSQL(';\t -- noop;\n /* ; */').length, 0)
  assert.equal(splitSQL('SELECT $$a;b$$; CALL foo();', 'sql').length, 2)
})

test('foreign key navigation keeps the source namespace unless JDBC supplies a referenced one', () => {
  const table = { catalog: 'sales', schema: 'shop', name: 'orders' }
  const same = referencedTable(table, { table: 'users', catalog: '', schema: '' })
  assert.equal(qualified('opengauss', same), 'shop.users')
  assert.equal(qualified('sqlite', same), 'sales.users')
  const other = referencedTable(table, { table: 'names', catalog: 'shared', schema: 'dbo' })
  assert.equal(qualified('sqlserver', other), 'shared.dbo.names')
  const noSchema = referencedTable(table, { table: 'names', catalog: 'shared', schema: '' })
  assert.equal(qualified('sqlserver', noSchema), 'shared..names')
})

test('MySQL delimiter, executable comments and escaped quotes', () => {
  const script = "DELIMITER $$\nCREATE PROCEDURE go() BEGIN SELECT 'a\\';b'; END$$\nDELIMITER ;\n" +
    'SELECT `a;``b` FROM `my.db`.`table`; # ;\n/*!40101 SET NAMES utf8 */;'
  const statements = splitSQL(script, 'mysql')
  assert.equal(statements.length, 3)
  assert.match(statements[0].sql, / END$/)
  assert.deepEqual(statements[1].references, [['my.db', 'table']])
  assert.ok(statements[2].write)
  assert.deepEqual(splitSQL("SELECT 5--2; DELETE FROM tmp;", 'mysql').map(x => x.verb), ['SELECT', 'DELETE'])
})

test('completion references respect comma joins, quoted aliases and non-table commas', () => {
  const sql = 'SELECT a.id, b.title FROM authors AS a, "my.books" b WHERE a.id IN (1, 2) ORDER BY a.id, b.title'
  const [item] = splitSQL(sql, 'postgresql')
  assert.deepEqual(item.references, [['authors'], ['my.books']])
  assert.deepEqual(item.aliases, [{ name: 'a', path: ['authors'] }, { name: 'b', path: ['my.books'] }])
})

test('SQLite triggers, Oracle slash blocks and SQL Server GO', () => {
  const trigger = 'CREATE TEMP TRIGGER a AFTER INSERT ON t BEGIN UPDATE t SET x=CASE WHEN id=1 THEN 4 END; INSERT INTO x VALUES (1); END; SELECT 1'
  assert.equal(splitSQL(trigger, 'sqlite').length, 2)
  const oracle = "CREATE OR REPLACE PROCEDURE p AS BEGIN v := q'[a';x]'; END;\n/\nSELECT 42 FROM dual;"
  assert.equal(splitSQL(oracle, 'plsql')[0].sql, oracle.split('\n')[0])
  assert.deepEqual(splitSQL('SELECT [a;]]z] FROM [db].[dbo].[foo]\r\n GO -- test\r\nselect 2;', 'transactsql')
    .map(x => x.references), [[['db', 'dbo', 'foo']], []])
})

test('Oracle output directives, PL/SQL and MySQL native DEFINER headers round-trip as separate statements', () => {
  const directive = 'SET SERVEROUTPUT ON SIZE UNLIMITED'
  const block = "DECLARE v NUMBER; BEGIN p(v); DBMS_OUTPUT.PUT_LINE('ID: ' || v); COMMIT; END;"
  const trigger = 'CREATE OR REPLACE EDITIONABLE TRIGGER "MY"."T" BEFORE UPDATE ON a FOR EACH ROW BEGIN :NEW.x := :OLD.x+1; END;'
  const script = [directive, block, '/', trigger, '/', 'SET SERVEROUTPUT OFF;', 'SELECT 1 FROM dual;'].join('\r\n')
  const statements = splitSQL(script, 'plsql')
  assert.deepEqual(statements.map(s => s.sql), [directive, block, trigger, 'SET SERVEROUTPUT OFF', 'SELECT 1 FROM dual'])
  for (const item of statements) assert.equal(script.slice(item.from, item.to), item.sql)
  const source = "CREATE DEFINER=`app`@`%` PROCEDURE p() BEGIN DECLARE n INT DEFAULT 1; IF n=1 THEN SELECT 'a;b'; END IF; END"
  for (const engine of ['mysql', 'mariadb'])
    assert.deepEqual(splitSQL(source + '; SELECT 1;', engine).map(s => s.sql), [source, 'SELECT 1'])
})

test('T-SQL and Db2 keep nested BEGIN/CASE statements intact and remove client separators', () => {
  const proc = "CREATE OR ALTER PROC dbo.p AS BEGIN SELECT CASE WHEN 1=1 THEN 'a;b' ELSE 'c' END; BEGIN SELECT 2; END; END"
  const block = 'BEGIN SELECT 3; SELECT 4; END'
  const tsql = proc + ';\nGO\n' + block + ';\nGO -- another batch\nSELECT 5;'
  const parts = splitSQL(tsql, 'transactsql')
  assert.deepEqual(parts.map(s => s.sql), [proc, block, 'SELECT 5'])
  for (const item of parts) assert.equal(tsql.slice(item.from, item.to), item.sql)
  const noBlock = 'CREATE PROCEDURE dbo.q AS SELECT 1; SELECT 2;'
  assert.equal(splitSQL(noBlock, 'transactsql').length, 2)
  for (const verb of ['TRAN', 'TRANSACTION', 'DISTRIBUTED TRANSACTION'])
    assert.equal(splitSQL('BEGIN ' + verb + '; SELECT 2;', 'transactsql').length, 2)
  const db2 = 'CREATE OR REPLACE PROCEDURE app.p() LANGUAGE SQL BEGIN ATOMIC\n' +
    ' DECLARE n INTEGER DEFAULT 0;\n IF n = 0 THEN SET n = 1; END IF;\n' +
    ' WHILE n < 3 DO SET n = n + 1; END WHILE;\nEND'
  const atomic = 'BEGIN NOT ATOMIC DECLARE v INT; SET v=CASE WHEN 1=1 THEN 1 ELSE 2 END; END'
  assert.deepEqual(splitSQL(db2 + ';\n' + atomic + '; SELECT 3;', 'db2').map(s => s.sql), [db2, atomic, 'SELECT 3'])
  const custom = '--#SET TERMINATOR @\n' + db2 + '@\n--#SET TERMINATOR ;\nSELECT 1 FROM SYSIBM.SYSDUMMY1;'
  assert.deepEqual(splitSQL(custom, 'db2').map(s => s.sql), [db2, 'SELECT 1 FROM SYSIBM.SYSDUMMY1'])
  const mysql = 'CREATE PROCEDURE q() BEGIN IF TRUE THEN SELECT 1; END IF; SELECT 2; END'
  assert.deepEqual(splitSQL(mysql + ';SELECT 3;', 'mysql').map(s => s.sql), [mysql, 'SELECT 3'])
})

test('cursor, selection and script execution use exact source offsets', () => {
  const text = "   SELECT '汉字;🪶';   \n UPDATE product SET i=2; SELECT 3;"
  const s = splitSQL(text)
  assert.equal(atCursor(s, text.indexOf('🪶')).sql, "SELECT '汉字;🪶'")
  assert.equal(atCursor(s, s[0].end), s[0])
  assert.equal(atCursor(s, text.length), s[2])
  const range = selectSQL(text, 'sql', text.indexOf('UPDATE'), text.length, 'statement')
  assert.deepEqual(range, s.slice(1))
  assert.equal(text.slice(range[0].from, range[0].to), range[0].sql)
  assert.deepEqual(selectSQL(text, 'sql', 1, 2, 'script'), s)
  assert.deepEqual(selectSQL(text, 'sql', 1, 2, 'statement'), [])
  assert.deepEqual(selectSQL('SELECT 1;    DELETE FROM records', 'sql', 9, 12, 'statement'), [])
  assert.deepEqual(selectSQL('  -- comment', 'sql', 0, 0, 'statement'), [])
  assert.equal(splitSQL('WITH d AS (DELETE FROM clients RETURNING *) SELECT * FROM d')[0].write, true)
  assert.equal(splitSQL("SELECT 'DROP TABLE y' FROM customer")[0].write, false)
})
test('read-only classification matches Agent REPLACE functions and SHOW CREATE introspection', () => {
  for (const text of ["SELECT REPLACE('x','x','z')", "SELECT REPLACE /* annotate */ ('x','x','y')",
    "SHOW CREATE TABLE orders", "SHOW CREATE VIEW v1", "SHOW CREATE DATABASE db", "SHOW CREATE PROCEDURE p"]) {
    assert.equal(splitSQL(text, 'mysql')[0].write, false, text)
  }
  for (const text of ["REPLACE INTO x VALUES (1)", "WITH c AS (SELECT 1) REPLACE INTO t SELECT * FROM c",
    "SELECT REPLACE", "SHOW CREATE USER x", "SELECT REPLACE(a,'a','b') INTO OUTFILE 'file'"]) {
    assert.equal(splitSQL(text, 'mysql')[0].write, true, text)
  }
})

test('read-only ADMIN commands and SHOW CREATE variants are dialect-specific', () => {
  for (const engine of ['doris', 'starrocks']) {
    for (const query of ['ADMIN SHOW REPLICA STATUS FROM orders', 'ADMIN SHOW REPLICA /* inspect */ DISTRIBUTION FROM t'])
      assert.equal(splitSQL(query, engine)[0].write, false, query)
    for (const query of ['ADMIN SHOW REPLICA', 'ADMIN SET REPLICA STATUS', 'ADMIN CHECK TABLE t',
      'ADMIN SHOW REPLICA STATUS FROM t INTO OUTFILE x', 'ADMIN SHOW DDL JOBS 3'])
      assert.equal(splitSQL(query, engine)[0].write, true, query)
  }
  for (const query of ['ADMIN SHOW DDL', 'ADMIN SHOW DDL JOBS 2', 'SHOW CREATE SEQUENCE seq'])
    assert.equal(splitSQL(query, 'tidb')[0].write, false, query)
  for (const query of ['ADMIN SHOW REPLICA STATUS FROM t', 'ADMIN SHOW DDL DROP TABLE t', 'SHOW CREATE PROCEDURE p'])
    assert.equal(splitSQL(query, 'tidb')[0].write, true, query)
  assert.equal(splitSQL('SHOW CREATE SEQUENCE seq', 'mariadb')[0].write, false)
  assert.equal(splitSQL('SHOW CREATE SEQUENCE seq', 'mysql')[0].write, true)
  assert.equal(splitSQL('SHOW CREATE PROCEDUREX x', 'mysql')[0].write, true)
})

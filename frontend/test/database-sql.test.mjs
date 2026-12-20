import test from 'node:test'
import assert from 'node:assert/strict'
import { atCursor, selectSQL, splitSQL } from '../src/database/sqlScript.ts'
import { dialect, qualified, quote, referencedTable, tableSQL } from '../src/database/dialect.ts'

test('generated SQL uses the correct namespace and escapes each identifier', () => {
  const table = { catalog: 'store.db', schema: 's]ys', name: 't`"1' }
  for (const engine of ['doris', 'mysql', 'mariadb', 'starrocks', 'sqlite', 'oceanbase', 'clickhouse', 'tidb']) {
    assert.equal(qualified(engine, table), '`store.db`.`t``"1`')
  }
  for (const engine of ['dm', 'opengauss', 'kingbase', 'db2', 'h2', 'oracle', 'shenzhou', 'gbase', 'vastbase', 'gaussdb']) {
    assert.equal(qualified(engine, table), '"s]ys"."t`""1"')
  }
  assert.equal(quote('sqlserver', 'a]b.c'), '[a]]b.c]')
  assert.equal(tableSQL('sqlserver', table, ['name', 'count']), 'SELECT [name], [count] FROM [store.db].[s]]ys].[t`"1]')
  assert.equal(qualified('sqlserver', { ...table, schema: '' }), '[store.db]..[t`"1]')
  assert.equal(dialect('openGauss').language, 'postgresql')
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
  assert.equal(qualified('opengauss', same), '"shop"."users"')
  assert.equal(qualified('sqlite', same), '`sales`.`users`')
  const other = referencedTable(table, { table: 'names', catalog: 'shared', schema: 'dbo' })
  assert.equal(qualified('sqlserver', other), '[shared].[dbo].[names]')
  const noSchema = referencedTable(table, { table: 'names', catalog: 'shared', schema: '' })
  assert.equal(qualified('sqlserver', noSchema), '[shared]..[names]')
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
    "SHOW CREATE TABLE orders", "SHOW CREATE VIEW v1", "SHOW CREATE DATABASE db"]) {
    assert.equal(splitSQL(text, 'mysql')[0].write, false, text)
  }
  for (const text of ["REPLACE INTO x VALUES (1)", "WITH c AS (SELECT 1) REPLACE INTO t SELECT * FROM c",
    "SELECT REPLACE", "SHOW CREATE PROCEDURE p", "SELECT REPLACE(a,'a','b') INTO OUTFILE 'file'"]) {
    assert.equal(splitSQL(text, 'mysql')[0].write, true, text)
  }
})

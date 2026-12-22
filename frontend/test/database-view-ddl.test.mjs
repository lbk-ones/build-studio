import test from 'node:test'
import assert from 'node:assert/strict'
import { dialect, quote } from '../src/database/dialect.ts'
import { engineNames } from '../src/database/engineTemplate.ts'
import { splitSQL } from '../src/database/sqlScript.ts'
import { buildViewDDL, defaultViewName } from '../src/database/viewDDL.ts'

const table = { type: 'TABLE', catalog: 'shop', schema: 'sales', name: 'books', comment: '图书资料' }
const fields = [{ name: 'id', primaryKey: true }, { name: '书名', comment: '标题', generated: true }]

test('every configured dialect creates a zero-row placeholder with all columns, independent of the source table', () => {
  for (const engine of [...Object.keys(engineNames), 'opengauss-b', 'gaussdb-b']) {
    const { sql, issue, comments } = buildViewDDL(engine, table, fields)
    assert.equal(issue, '', engine)
    assert.ok(sql.includes(quote(engine, 'v_books') + ' AS\nSELECT'), engine)
    assert.ok(sql.includes('  NULL AS ' + quote(engine, 'id') + ',\n  NULL AS ' + quote(engine, '书名') + ' -- 标题\n'), engine)
    assert.ok(sql.startsWith('-- ') && sql.includes('-- 图书资料\n'), engine)
    assert.match(sql, /\nWHERE 1 = 0;/, engine)
    assert.doesNotMatch(sql, /\bFROM .*books|OR REPLACE|\bDROP\b/i, engine)
    assert.equal(splitSQL(sql, dialect(engine).language).length, comments + 1, engine)
  }
})

test('native view and column comments are optional and escaped independently of line comments', () => {
  const source = { ...table, schema: 'a"b', comment: "北'京\r\nDROP TABLE books; --" }
  const columns = [{ name: 'title"x', comment: "C:\\book's" }]
  const pg = buildViewDDL('postgresql', source, columns, 'v"x')
  assert.ok(pg.sql.startsWith("-- 北'京 DROP TABLE books; --\n"))
  assert.ok(pg.sql.includes("COMMENT ON VIEW \"a\"\"b\".\"v\"\"x\" IS '北''京 DROP TABLE books; --';"))
  assert.ok(pg.sql.includes("COMMENT ON COLUMN \"a\"\"b\".\"v\"\"x\".\"title\"\"x\" IS E'C:\\\\book''s';"))
  assert.deepEqual(splitSQL(pg.sql, 'postgresql').map(s => s.verb), ['CREATE', 'COMMENT', 'COMMENT'])
  for (const engine of ['oracle', 'db2', 'h2']) {
    const { sql } = buildViewDDL(engine, table, fields)
    assert.match(sql, /COMMENT ON TABLE "sales"\."v_books" IS '图书资料';/)
    assert.match(sql, /COMMENT ON COLUMN "sales"\."v_books"\."书名" IS '标题';/)
  }
  assert.match(buildViewDDL('oracle', table, fields).sql, /FROM DUAL\nWHERE 1 = 0;/)
  assert.match(buildViewDDL('db2', table, fields).sql, /FROM SYSIBM\.SYSDUMMY1\nWHERE 1 = 0;/)
  const inline = buildViewDDL('postgresql', table, fields, 'my view', false)
  assert.equal(inline.comments, 2)
  assert.doesNotMatch(inline.sql, /COMMENT ON/)
  assert.match(inline.sql, /"my view" AS/)
  assert.match(inline.sql, /-- 标题/)
})

test('SQL Server always stays in the current database, and identifier punctuation cannot add a statement', () => {
  const sql = buildViewDDL('sqlserver', { ...table, schema: 'sa]les' }, [{ name: 'a]b' }], 'v];DROP TABLE t;--').sql
  assert.ok(sql.startsWith('-- 目标数据库 shop\n'))
  assert.ok(sql.includes('CREATE VIEW [sa]]les].[v]];DROP TABLE t;--] AS'))
  assert.ok(sql.includes('NULL AS [a]]b]'))
  assert.doesNotMatch(sql, /\[shop\]|\bGO\b|\bUSE\b/i)
  assert.equal(splitSQL(sql, 'transactsql').length, 1)
  assert.ok(buildViewDDL('mysql', table, fields, 'v\x60x').sql.includes('CREATE VIEW \x60shop\x60.\x60v\x60\x60x\x60 AS'))
})

test('invalid data cannot yield partial DDL and generated names respect identifier limits', () => {
  const name = defaultViewName('postgresql', '中文'.repeat(20))
  assert.ok(name.startsWith('v_') && Buffer.byteLength(name) <= 63 && !name.includes('�'))
  assert.equal(defaultViewName('mysql', 'x'.repeat(64)).length, 64)
  for (const target of ['', ' ', 'books', 'line\nbreak', 'x'.repeat(64)]) {
    assert.equal(buildViewDDL('postgresql', table, fields, target).sql, '')
  }
  for (const columns of [[], [{ name: '' }], [{ name: 'x' }, { name: 'x' }], [{ name: 'bad\0key' }]]) {
    assert.equal(buildViewDDL('h2', table, columns).sql, '')
  }
  assert.equal(buildViewDDL('hive', table, [{ name: '$' + '{x}' }]).sql, '')
})

test('SQLite creates the generated view without the source table and returns no invented rows', t => {
  const sqlite = process.getBuiltinModule('node:sqlite')
  if (!sqlite) return t.skip('requires Node with SQLite enabled')
  const db = new sqlite.DatabaseSync(':memory:')
  t.after(() => db.close())
  const { sql } = buildViewDDL('sqlite', { ...table, catalog: 'main' }, fields)
  db.exec(sql)
  assert.deepEqual(db.prepare('SELECT * FROM v_books').all(), [])
  assert.deepEqual(db.prepare("PRAGMA table_info('v_books')").all().map(c => c.name), fields.map(c => c.name))
})

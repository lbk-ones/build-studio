import assert from 'node:assert/strict'
import test from 'node:test'
import { tableCommand } from '../src/database/tableActions.ts'

const table = { catalog: 'shop', schema: 'public', name: 'order detail', type: 'TABLE' }
const operation = { kind: 'copy', table, includeRows: true }
const sql = (engine, extra) => tableCommand({ ...operation, engine, ...extra })

test('copy always creates the _copy sibling, never writes an existing target', () => {
  assert.equal(sql('postgresql'), 'CREATE TABLE "public"."order detail_copy" AS SELECT * FROM "public"."order detail"')
  assert.equal(sql('mysql'), 'CREATE TABLE `shop`.`order detail_copy` AS SELECT * FROM `shop`.`order detail`')
  assert.equal(sql('mariadb', { includeRows: false }), 'CREATE TABLE `shop`.`order detail_copy` LIKE `shop`.`order detail`')
  assert.equal(sql('sqlserver', { includeRows: false }),
    'SELECT * INTO [shop].[public].[order detail_copy] FROM [shop].[public].[order detail] WHERE 1 = 0')
  assert.equal(sql('h2', { includeRows: false }), 'CREATE TABLE "public"."order detail_copy" AS SELECT * FROM "public"."order detail" WHERE 1 = 0')
  assert.throws(() => sql('postgresql', { table: { ...table, name: '甲'.repeat(20) } }), /63/)
})

test('destructive actions are limited to plain tables and quote each name', () => {
  assert.equal(sql('sqlserver', { kind: 'truncate', table: { ...table, name: 'a]b' } }),
    'TRUNCATE TABLE [shop].[public].[a]]b]')
  assert.equal(sql('postgresql', { kind: 'drop', table: { ...table, name: 'a"; DROP TABLE x;--' } }),
    'DROP TABLE "public"."a""; DROP TABLE x;--"')
  assert.equal(sql('mysql', { kind: 'truncate', table: { ...table, name: 'a`b' } }), 'TRUNCATE TABLE `shop`.`a``b`')
  assert.equal(sql('db2', { kind: 'truncate' }), 'TRUNCATE TABLE "public"."order detail" IMMEDIATE')
  for (const type of ['VIEW', 'SYSTEM TABLE', 'PROCEDURE', 'FOREIGN TABLE']) {
    for (const kind of ['drop', 'truncate', 'copy'])
      assert.throws(() => sql('mysql', { kind, table: { ...table, type } }), /普通数据表/)
  }
  for (const [engine, name] of [['mysql', 'a\nb'], ['hive', '${hiveconf:example}'], ['clickhouse', 'a\\b']])
    assert.throws(() => sql(engine, { table: { ...table, name } }), /特殊字符/)
})

test('SQLite copy with and without rows, collisions, clear and drop on an isolated database', t => {
  const sqlite = process.getBuiltinModule('node:sqlite')
  if (!sqlite) return t.skip('requires Node with SQLite enabled')
  const db = new sqlite.DatabaseSync(':memory:')
  t.after(() => db.close())
  const source = { ...table, catalog: 'main', schema: '', name: 'book' }
  const dest = { ...source, name: 'book_copy' }
  db.exec("CREATE TABLE book (id INTEGER PRIMARY KEY, title TEXT); INSERT INTO book VALUES(1,'甲'),(2,NULL)")
  const count = name => db.prepare('SELECT COUNT(*) AS n FROM ' + name).get().n
  const copy = sql('sqlite', { table: source })
  db.exec(copy)
  assert.deepEqual(db.prepare('SELECT * FROM book_copy').all(), db.prepare('SELECT * FROM book').all())
  assert.throws(() => db.exec(copy), /already exists/)
  assert.equal(count('book_copy'), 2)
  db.exec(sql('sqlite', { table: dest, kind: 'truncate' }))
  assert.equal(count('book_copy'), 0)
  assert.equal(count('book'), 2)
  db.exec(sql('sqlite', { table: dest, kind: 'drop' }))
  assert.throws(() => count('book_copy'), /no such table/)
  db.exec(sql('sqlite', { table: source, includeRows: false }))
  assert.equal(count('book_copy'), 0)
  assert.equal(count('book'), 2)
})

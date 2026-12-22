import assert from 'node:assert/strict'
import test from 'node:test'
import { browserScope, objectFolders, relationFolder } from '../src/database/objectFolders.ts'
import { isView, tableCommand } from '../src/database/tableActions.ts'

const connection = { catalog: 'library', schema: 'public' }
const view = { ...connection, name: 'book titles', type: 'VIEW', comment: '' }
const drop = (engine, changes = {}) => tableCommand({
  ...connection, engine, kind: 'dropView', table: { ...view, ...changes },
})

test('result navigation chooses a relation directory and respects database and schema scopes', () => {
  for (const [type, expected] of [
    ['base table', 'TABLE'], ['TABLE', 'TABLE'], ['view', 'VIEW'],
    ['FOREIGN TABLE', 'FOREIGN TABLE'], ['MATERIALIZED VIEW', 'MATERIALIZED VIEW'],
  ]) {
    const folder = relationFolder({ ...view, type })
    assert.equal(folder, expected)
    assert.ok(objectFolders('postgresql').some(f => f.kind === folder && f.relation))
  }
  assert.equal(relationFolder({ ...view, type: 'FUNCTION' }), undefined)
  const other = { ...view, catalog: 'archive', schema: 'history' }
  assert.deepEqual(browserScope('sqlserver', other, connection), { catalog: 'archive', schema: 'history' })
  assert.deepEqual(browserScope('sqlserver', { ...other, schema: '' }, connection), { catalog: 'archive', schema: '' })
  assert.deepEqual(browserScope('mysql', other, connection), { catalog: 'archive', schema: '' })
  assert.deepEqual(browserScope('postgresql', { ...other, catalog: '' }, connection),
    { catalog: 'library', schema: 'history' })
  assert.deepEqual(browserScope('sqlite', { ...view, catalog: '' }, { catalog: '', schema: '' }),
    { catalog: 'main', schema: '' })
})

test('view deletion always uses view SQL, escaped names and the correct database scope', () => {
  assert.equal(drop('mysql', { name: 'a`b' }), 'DROP VIEW `library`.`a``b`')
  assert.equal(drop('sqlserver', { name: 'a]b' }), 'DROP VIEW [public].[a]]b]')
  assert.throws(() => drop('sqlserver', { catalog: 'other' }), /目标数据库/)
  assert.equal(drop('postgresql', { name: 'a"; DROP TABLE x;--' }),
    'DROP VIEW "public"."a""; DROP TABLE x;--"')
  const mv = { type: 'MATERIALIZED VIEW' }
  for (const engine of ['postgresql', 'oracle', 'opengauss'])
    assert.equal(drop(engine, mv), 'DROP MATERIALIZED VIEW "public"."book titles"')
  for (const engine of ['doris', 'starrocks', 'hive'])
    assert.equal(drop(engine, mv), 'DROP MATERIALIZED VIEW `library`.`book titles`')
  assert.equal(drop('clickhouse', mv), 'DROP VIEW `library`.`book titles`')
  for (const type of ['TABLE', 'BASE TABLE', 'FOREIGN TABLE', 'SYSTEM VIEW', 'PROCEDURE', 'VIEW; DELETE']) {
    assert.equal(isView({ ...view, type }), false)
    assert.throws(() => drop('mysql', { type }), /仅可删除视图/)
  }
  for (const name of ['', 'a\nb', 'a\u202eb']) assert.throws(() => drop('sqlite', { name }))
  assert.throws(() => drop('hive', { name: '${hiveconf:name}' }), /特殊字符/)
  assert.throws(() => drop('clickhouse', { name: 'a\\b' }), /特殊字符/)
})

test('SQLite view deletion leaves its source and a same-name view in a different catalog intact', t => {
  const sqlite = process.getBuiltinModule('node:sqlite')
  if (!sqlite) return t.skip('requires Node with SQLite enabled')
  const db = new sqlite.DatabaseSync(':memory:')
  t.after(() => db.close())
  db.exec(`
    CREATE TABLE books (id INTEGER);
    INSERT INTO books VALUES (12);
    CREATE VIEW "book titles" AS SELECT id FROM books;
    ATTACH DATABASE ':memory:' AS archive;
    CREATE VIEW archive."book titles" AS SELECT 42 AS id;
  `)
  db.exec(drop('sqlite', { catalog: 'main' }))
  assert.equal(db.prepare('SELECT id FROM books').get().id, 12)
  assert.equal(db.prepare('SELECT id FROM archive."book titles"').get().id, 42)
  assert.throws(() => db.prepare('SELECT * FROM main."book titles"'), /no such table/)
})

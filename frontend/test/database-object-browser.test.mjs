import assert from 'node:assert/strict'
import test from 'node:test'
import { browserScope, lookupScope, memberGroups, objectFolders, relationFolder } from '../src/database/objectFolders.ts'
import { capabilities, catalogObject, changeLevel, describeObject, namespacePath } from '../src/database/metadata.ts'
import { objectKey, qualified, tableSQL } from '../src/database/dialect.ts'
import { createFolders, objectTree } from '../src/database/objectTree.ts'
import { engineNames, metadataTemplate, nativeEngine } from '../src/database/engineTemplate.ts'
import { isView, tableCommand } from '../src/database/tableActions.ts'

const connection = { catalog: 'library', schema: 'public' }

for (const engine of Object.keys(engineNames).filter(name => !nativeEngine(name))) {
  test(engine + ' fixture keeps namespace, identifier and SQL independent of display groups', () => {
    const metadata = metadataTemplate(engine)
    const levels = capabilities(engine, metadata, 'container').namespaces
    const field = levels.find(level => level.selectable).field
    const scopes = ['a/b.c', 'a.b/c'].map(value => ({ ...connection, [field]: value }))
    const name = '图_% .`"] /:'
    const entries = scopes.map(owner => catalogObject(levels, { ...owner, name, type: 'TABLE', comment: '' }))
    const sql = item => tableSQL(engine, item.object, ['x.y', 'a]"`'], true)
    const before = entries.map(item => [item.id, objectKey(item.object), sql(item)])
    for (let i = 0; i < 3; i++) assert.notEqual(before[0][i], before[1][i])
    const folders = scopes.flatMap((owner, i) => {
      const items = createFolders(engine, { metadata }, { ...owner })
      items.find(item => item.kind === 'TABLE').entries.push(entries[i])
      return items
    })
    for (const serverTools of [true, false]) {
      const { nodes } = objectTree(levels, scopes, [], scopes[0], folders, serverTools)
      const rows = [...nodes.values()].flatMap(node => node.folders.flatMap(folder => folder.entries))
      assert.deepEqual(rows.map(item => [item.id, objectKey(item.object), sql(item)]), before)
      for (const folder of folders) folder.label = name
    }
  })
}

test('Doris physical identifiers and SQL survive cloned scopes, regrouping and punctuation', () => {
  const engine = 'doris', metadata = metadataTemplate(engine)
  const levels = capabilities(engine, metadata).namespaces
  const scopes = [{ schema: 'a.b', catalog: 'c' }, { schema: 'a', catalog: 'b.c' }]
  const folders = scopes.flatMap(owner => createFolders(engine, { metadata }, { ...owner }))
  const entries = folders.filter(f => f.kind === 'TABLE').map(folder => {
    const entry = catalogObject(levels, { ...folder.owner, name: '图_% .`" /:', type: 'TABLE' })
    folder.entries.push(entry)
    return entry
  })
  const physical = () => entries.map(entry => [entry.id, objectKey(entry.object), tableSQL(engine, entry.object, [], true)])
  const before = physical()
  assert.notEqual(before[0][0], before[1][0])
  assert.notEqual(before[0][1], before[1][1])
  assert.deepEqual(before.map(row => row[2]), ['SELECT * FROM `a.b`.`c`.`图_% .``" /:`', 'SELECT * FROM `a`.`b.c`.`图_% .``" /:`'])
  for (const tools of [false, true]) {
    const { nodes } = objectTree(levels, scopes, [], scopes[0], folders, tools)
    const found = [...nodes.values()].flatMap(n => n.folders.flatMap(f => f.entries))
    assert.deepEqual(found, entries)
    for (const group of nodes.values()) if (group.kind === 'GROUP') group.name = '移动 / 显示分组'
    assert.deepEqual(physical(), before)
  }
  assert.notEqual(catalogObject([], entries[0].object).id, catalogObject([], entries[1].object).id)
})
const view = { ...connection, name: 'book titles', type: 'VIEW', comment: '' }
const drop = (engine, changes = {}) => tableCommand({
  ...connection, engine, kind: 'dropView', table: { ...view, ...changes },
})

test('a namespace path may have fixed ancestors, selectable descendants or no levels', () => {
  const namespaces = [
    { kind: 'CONTAINER', field: '', name: 'prod/a' }, { kind: 'CATALOG', field: '', name: 'ops.b' },
    { kind: 'DATABASE', field: 'catalog', selectable: true }, { kind: 'SCHEMA', field: 'schema', selectable: true },
  ]
  const levels = capabilities('generic', { namespaces, kinds: [] }).namespaces
  const path = namespacePath(levels, connection)
  assert.deepEqual(path.map(l => l.name), ['prod/a', 'ops.b', 'library', 'public'])
  assert.equal(path[2].ownerId, path[1].id)
  assert.equal(catalogObject(levels, view).ownerId, path[3].id)
  assert.deepEqual(changeLevel(levels, connection, 2, 'other'), { catalog: 'other', schema: '' })
  assert.deepEqual(lookupScope(levels, ['a.b', 'a_c', 't'], connection), { catalog: 'a.b', schema: 'a_c' })
  const pg = capabilities('postgresql').namespaces
  assert.deepEqual(lookupScope(pg, ['other', 'here', 't'], connection), { catalog: 'library', schema: 'here' })
  assert.deepEqual(capabilities('generic', { namespaces: [], kinds: ['TABLE'] }).namespaces, [])
  assert.equal(qualified('postgresql', view), 'public."book titles"')
  const iris = capabilities('iris', null, 'USER').namespaces
  assert.deepEqual(namespacePath(iris, connection).map(l => l.name), ['USER', 'public'])
  assert.notEqual(catalogObject(iris, view).id, catalogObject(capabilities('iris', null, 'SYS').namespaces, view).id)
})

test('negotiated kinds narrow the tree, global folders never confer relation actions or ownership', () => {
  const metadata = { namespaces: [], kinds: ['VIEW', 'ROLE', 'ROLE', 'TABLESPACE', 'UNKNOWN'] }
  const folders = objectFolders('postgresql', metadata)
  assert.deepEqual(folders.map(f => f.kind), ['VIEW', 'ROLE', 'TABLESPACE'])
  assert.deepEqual(folders.filter(f => f.relation).map(f => f.kind), ['VIEW'])
  assert.deepEqual(objectFolders('postgresql', { ...metadata, kinds: [] }), [])
  assert.ok(!objectFolders('postgresql').some(f => f.kind === 'ROLE'))
  assert.deepEqual(objectFolders('generic').map(f => f.kind), ['TABLE', 'VIEW', 'FUNCTION', 'PROCEDURE'])
  const levels = capabilities('postgresql').namespaces
  for (const folder of folders.slice(1)) {
    const obj = catalogObject(levels, { ...view, type: folder.kind }, folder.global)
    assert.equal(obj.category, folder.kind === 'ROLE' ? 'server' : 'storage')
    assert.equal(obj.ownerId, '[]')
    assert.equal(folder.category, 'virtual')
    assert.notEqual(folder.id, obj.ownerId)
  }
  for (const type of ['SYSTEM TABLE', 'GLOBAL TEMPORARY', 'LOCAL TEMPORARY', 'SYSTEM VERSIONED'])
    assert.equal(relationFolder({ type }), 'TABLE')
  for (const type of ['SEQUENCE', 'INDEX', 'ROLE', 'PACKAGE', 'TYPE', 'PREVIEW'])
    assert.equal(relationFolder({ type }), undefined)
})

test('ownership survives regrouping, overloads and qualified names have distinct identities', () => {
  const levels = capabilities('postgresql').namespaces
  const routine = { ...view, name: 'f', type: 'FUNCTION', specificName: 'f_1' }
  const other = { ...routine, specificName: 'f_2' }
  assert.notEqual(objectKey(routine), objectKey(other))
  assert.notEqual(catalogObject(levels, routine).id, catalogObject(levels, other).id)
  const source = { ...view, name: 'a.b', type: 'TABLE' }
  const table = catalogObject(levels, source)
  assert.notEqual(table.id, catalogObject(levels, { ...source, name: 'b', schema: 'public.a' }).id)
  const idx = { ...source, ownerTable: 'a.b', type: 'INDEX', name: 'key', comment: 'not the owner' }
  const index = catalogObject(levels, idx)
  assert.equal(index.ownerId, table.id)
  assert.notEqual(index.id, catalogObject(levels, { ...idx, ownerTable: 'a' }).id)
  const fk = { name: '', table: 'parent', catalog: '', schema: 'ref', columns: ['id', 'part'], referencedColumns: ['pk', 'part'] }
  const description = {
    columns: [{ name: 'id', type: 'INT' }, { name: 'part', type: 'INT' }],
    indexes: [{ name: 'key', columns: ['id', 'part'], unique: true }], foreignKeys: [fk, { ...fk }, { ...fk, schema: 'other' }],
  }
  const graph = describeObject(levels, table, description)
  assert.equal(graph.indexes[0].id, index.id)
  assert.ok(graph.columns.every(c => c.ownerId === table.id))
  assert.equal(new Set(graph.foreignKeys.map(k => k.id)).size, 3)
  assert.equal(graph.dependencies.length, 2)
  assert.equal(graph.foreignKeys[0].ownerId, table.id)
  assert.equal(graph.foreignKeys[0].reference.target.id, graph.dependencies[0].id)
  assert.notEqual(graph.dependencies[0].ownerId, table.id)
  assert.deepEqual(graph.foreignKeys[0].reference.columns, ['pk', 'part'])
  const groups = memberGroups('postgresql', levels, table, description)
  assert.deepEqual(groups.map(g => g.rows.length), [2, 1, 3, 2])
  assert.equal(groups[2].rows[0].target.schema, 'ref')
  assert.equal(groups[3].rows[1].name, 'other.parent')
  const viewGraph = describeObject(levels, catalogObject(levels, view), {
    columns: description.columns, indexes: [], foreignKeys: [], dependencies: [source, source, { ...source, schema: 'other' }],
  })
  assert.equal(viewGraph.foreignKeys.length, 0)
  assert.equal(viewGraph.dependencies.length, 2)
  assert.equal(viewGraph.dependencies[0].id, table.id)
  assert.deepEqual(memberGroups('postgresql', levels, table, { columns: [], indexes: [], foreignKeys: [] }), [])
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
  assert.equal(drop('mysql', { name: 'a`b' }), 'DROP VIEW library.`a``b`')
  assert.equal(drop('sqlserver', { name: 'a]b' }), 'DROP VIEW [public].[a]]b]')
  assert.throws(() => drop('sqlserver', { catalog: 'other' }), /目标数据库/)
  assert.equal(drop('postgresql', { name: 'a"; DROP TABLE x;--' }),
    'DROP VIEW public."a""; DROP TABLE x;--"')
  const mv = { type: 'MATERIALIZED VIEW' }
  for (const engine of ['postgresql', 'oracle', 'opengauss'])
    assert.equal(drop(engine, mv), engine === 'oracle' ? 'DROP MATERIALIZED VIEW "public"."book titles"' :
      'DROP MATERIALIZED VIEW public."book titles"')
  for (const engine of ['doris', 'starrocks', 'hive'])
    assert.equal(drop(engine, { ...mv, schema: '' }), 'DROP MATERIALIZED VIEW library.`book titles`')
  for (const engine of ['doris', 'starrocks'])
    assert.equal(drop(engine, { ...mv, schema: 'lake.A' }), 'DROP MATERIALIZED VIEW `lake.A`.library.`book titles`')
  assert.equal(drop('clickhouse', mv), 'DROP VIEW library.`book titles`')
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

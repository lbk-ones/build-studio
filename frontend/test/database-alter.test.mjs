import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { qualified, quote } from '../src/database/dialect.ts'
import {
  buildChangeDDL, changeIssue, fieldTypes, newChange, operationIssue, setFieldType,
} from '../src/database/tableDesigner.ts'

function setup(engine, version = '', selected = []) {
  const target = {
    engine, version, readOnly: false, busy: false,
    table: { name: 'orders', type: 'TABLE', catalog: 'store', schema: 'app' },
    description: {
      columns: [{ name: 'id', type: 'INTEGER', primaryKey: true }, { name: 'owner', type: 'VARCHAR' }],
      indexes: [{ name: 'idx_owner', columns: ['owner'] }],
    },
  }
  const change = newChange(engine, selected)
  change.field.name = 'memo'
  const build = () => buildChangeDDL(target, change, { qualified, quote })
  function sql() {
    const result = build()
    assert.equal(result.issue, '')
    assert.ok(result.sql.endsWith(';'))
    return result.sql
  }
  function invalid(re) {
    const result = build()
    assert.equal(result.sql, '')
    assert.match(result.issue, re)
  }
  return { target, change, sql, invalid }
}

for (const engine of ['opengauss-b', 'gaussdb-b']) test(engine + ' add, index and rename target the current schema and guard unsupported names', () => {
  const { change, sql, invalid } = setup(engine, '7.0', ['owner'])
  assert.equal(sql(), 'ALTER TABLE `app`.`orders` ADD COLUMN `memo` VARCHAR(128);')
  change.kind = 'index'
  change.index.name = 'owner_idx'
  assert.equal(sql(), 'CREATE INDEX `owner_idx` ON `app`.`orders` (`owner`);')
  change.kind = 'rename'
  change.rename.to = 'assignee'
  assert.equal(sql(), 'ALTER TABLE `app`.`orders` RENAME COLUMN `owner` TO `assignee`;')
  change.rename.to = 'new`column'
  invalid(/反引号/)
})

test('DM8 and GaussDB rename the original quoted column without requiring a new type', () => {
  for (const engine of ['dm', 'gaussdb']) {
    const { change, sql } = setup(engine, '', ['owner'])
    change.kind = 'rename'
    change.rename.to = 'assignee'
    assert.equal(sql(), 'ALTER TABLE "app"."orders" RENAME COLUMN "owner" TO "assignee";')
  }
})

test('read-only, incomplete metadata, views and unsupported dialects fail closed for all operations', () => {
  for (const engine of ['gbase', 'shenzhou', 'vastbase']) setup(engine).invalid(/尚未验证/)
  for (const kind of ['add', 'index', 'rename']) {
    const { target, change, invalid } = setup('h2', '', ['owner'])
    change.kind = kind
    change.rename.to = 'account'
    change.index.name = 'idx'
    for (const [obj, key, value, error] of [
      [target, 'busy', true, /等待/],
      [target, 'readOnly', true, /只读/],
      [target.description, 'readOnly', true, /只读/],
      [target.table, 'type', 'VIEW', /视图/],
      [target.table, 'type', 'MATERIALIZED VIEW', /视图/],
      [target.table, 'type', 'SYSTEM TABLE', /视图/],
      [target.table, 'schema', 'x\\', /特殊字符/],
      [target, 'error', 'query failed', /刷新/],
      [target.description, 'error', 'driver failed', /刷新/],
      [target.description, 'more', true, /刷新/],
      [target.description, 'truncated', true, /刷新/],
      [target.description, 'columns', [], /刷新/],
      [target.description, 'columns', [{ name: 'x' }], /不完整/],
      [target, 'description', undefined, /刷新/],
      [target, 'engine', 'custom', /尚未验证/],
    ]) {
      const old = obj[key]
      obj[key] = value
      invalid(error)
      obj[key] = old
    }
  }
})

test('column types, numeric constraints, duplicate identifiers and defaults share the CREATE validation', () => {
  for (const engine of 'mysql mariadb tidb oceanbase oracle sqlserver db2 h2 sqlite postgresql opengauss dm kingbase gaussdb clickhouse doris starrocks hive iris'.split(' ')) {
    const { target, change, sql, invalid } = setup(engine)
    const field = change.field
    for (const type of fieldTypes(engine)) {
      setFieldType(engine, field, type)
      assert.ok(sql().startsWith('ALTER TABLE ' + qualified(engine, target.table) + ' ADD '))
      assert.ok(sql().includes(type))
    }
    field.name = 'ID'
    invalid(/已存在/)
    field.name = 'c'
    field.type = 'INTEGER); DROP TABLE orders;--'
    invalid(/字段类型/)
  }
  const { change, invalid, sql } = setup('mysql')
  const f = change.field
  f.size = '120); DROP TABLE orders; --'
  invalid(/长度/)
  f.size = '32'
  f.nullable = false
  invalid(/非空/)
  f.mode = 'literal'
  f.value = "O'Brien"
  assert.equal(sql(), "ALTER TABLE `store`.`orders` ADD COLUMN `memo` VARCHAR(32) NOT NULL DEFAULT 'O''Brien';")
  f.key = true
  invalid(/不支持/)
  f.key = false
  f.mode = 'identity'
  invalid(/不支持/)
})

test('Hive adds columns using ADD COLUMNS and excludes generic indices, IRIS qualifies by SQL schema', () => {
  const hive = setup('hive')
  assert.equal(hive.sql(), 'ALTER TABLE `store`.`orders` ADD COLUMNS (`memo` STRING);')
  hive.change.kind = 'index'
  hive.invalid(/索引/)
  const iris = setup('iris')
  assert.equal(iris.sql(), 'ALTER TABLE "app"."orders" ADD COLUMN "memo" VARCHAR(128);')
})

test('dialect-specific ADD ordering, identifiers and values are deterministic', () => {
  const oracle = setup('oracle')
  assert.equal(oracle.sql(), 'ALTER TABLE "app"."orders" ADD ("memo" VARCHAR2(128));')
  Object.assign(oracle.change.field, { nullable: false, mode: 'literal', value: '' })
  oracle.invalid(/非空/)
  const mssql = setup('sqlserver')
  mssql.target.table.name = 'table]'
  Object.assign(mssql.change.field, { name: 'memo]', nullable: false, mode: 'literal', value: '测试' })
  assert.equal(mssql.sql(), "ALTER TABLE [store].[app].[table]]] ADD [memo]]] NVARCHAR(128) NOT NULL DEFAULT N'测试';")
  const db2 = setup('db2')
  Object.assign(db2.change.field, { nullable: false, mode: 'literal', value: 'ok' })
  assert.equal(db2.sql(), `ALTER TABLE "app"."orders" ADD COLUMN "memo" VARCHAR(128) NOT NULL WITH DEFAULT 'ok';`)
  assert.equal(setup('clickhouse').sql(), 'ALTER TABLE `store`.`orders` ADD COLUMN `memo` Nullable(String);')
  for (const engine of ['doris', 'starrocks']) {
    const { target, change, sql, invalid } = setup(engine)
    change.field.size = '120'
    assert.equal(sql(), 'ALTER TABLE `store`.`orders` ADD COLUMN `memo` VARCHAR(120) NULL;')
    target.description.columns[0].primaryKey = false
    invalid(/原生 DDL/)
    target.ddl = { nativeDdl: true, ddl: 'AGGREGATE KEY (`id`)' }
    invalid(/聚合表/)
    target.ddl.ddl = 'DUPLICATE KEY (`id`)'
    assert.equal(changeIssue(target), '')
    change.kind = 'index'
    invalid(/专用索引/)
  }
})

test('ordered index keys use only real eligible columns and cannot inject expressions', () => {
  const initial = ['owner', 'id']
  const { target, change, sql, invalid } = setup('opengauss', '', initial)
  change.kind = 'index'
  const index = change.index
  index.name = 'ix"owners'
  assert.equal(sql(), 'CREATE INDEX "ix""owners" ON "app"."orders" ("owner", "id");')
  index.unique = true
  index.columns.reverse()
  assert.deepEqual(initial, ['owner', 'id'])
  assert.equal(sql(), 'CREATE UNIQUE INDEX "ix""owners" ON "app"."orders" ("id", "owner");')
  index.name = 'IDX_OWNER'
  invalid(/同名/)
  index.name = 'ix_owners'
  index.columns = []
  invalid(/至少/)
  index.columns = ['owner', 'owner']
  invalid(/重复/)
  index.columns = ['owner DESC', 'id']
  invalid(/不存在/)
  index.columns = ['owner']
  target.engine = 'mysql'
  target.description.columns[1].type = 'LONGTEXT'
  invalid(/前缀/)
  target.description.message = '驱动不提供索引信息'
  invalid(/完整索引/)
  target.engine = 'sqlserver'
  target.description.message = ''
  target.description.columns[1].type = 'NVARCHAR(MAX)'
  invalid(/普通索引/)
  target.description.columns[1].type = 'NVARCHAR(128)'
  assert.equal(sql(), 'CREATE UNIQUE INDEX [ix_owners] ON [store].[app].[orders] ([owner]);')
})

test('rename checks server capabilities and validates source names against live metadata', () => {
  for (const [engine, version, enabled] of [
    ['mysql', '5.7.42', false], ['mysql', '8.0.39-1', true], ['mysql', '', false],
    ['mariadb', '10.5.2-MariaDB', false], ['mariadb', '5.5.5-10.5.3-MariaDB', true],
    ['sqlite', '3.24.0', false], ['sqlite', '3.25.0', true], ['sqlserver', '17.0', false],
    ['oracle', '23.0', true], ['db2', '12.1', true], ['h2', '2.3', true], ['opengauss', '', true], ['postgresql', '16', true],
    ['doris', '4.1', false], ['starrocks', '4.2', false], ['clickhouse', '', false],
  ]) {
    const { target, change, sql, invalid } = setup(engine, version, ['owner'])
    change.kind = 'rename'
    change.rename.to = 'account'
    assert.equal(!operationIssue(target, 'rename'), enabled)
    if (!enabled) { invalid(/版本|依赖/); continue }
    assert.equal(sql(), 'ALTER TABLE ' + qualified(engine, target.table) +
      ' RENAME COLUMN ' + quote(engine, 'owner') + ' TO ' + quote(engine, 'account') + ';')
    change.rename.to = 'ID'
    invalid(/已存在/)
    change.rename.from = 'owner; DROP TABLE orders'
    invalid(/现有字段/)
  }
})

test('SQLite executes generated statements on the attached database only, with literal defaults and quoted names', () => {
  const db = new DatabaseSync(':memory:')
  try {
    db.exec("ATTACH ':memory:' AS store; CREATE TABLE main.orders (id INTEGER); CREATE TABLE store.orders (id INTEGER, owner TEXT); INSERT INTO store.orders VALUES (7, 'alice')")
    const { target, change, sql, invalid } = setup('sqlite', '3.53.4', ['owner', 'id'])
    Object.assign(change.field, { name: 'memo`s', nullable: false, mode: 'literal', value: "x'); DROP TABLE orders; --" })
    db.exec(sql())
    assert.equal(db.prepare('SELECT * FROM store.orders').get()['memo`s'], change.field.value)
    assert.equal(db.prepare('PRAGMA main.table_info(orders)').all().length, 1)
    change.kind = 'index'
    change.index.name = 'sqlite_reserved'
    invalid(/保留/)
    change.index.name = 'ix`orders'
    change.index.unique = true
    db.exec(sql())
    assert.deepEqual(db.prepare("PRAGMA store.index_info('ix`orders')").all().map(row => row.name), ['owner', 'id'])
    assert.equal(db.prepare('PRAGMA main.index_list(orders)').all().length, 0)
    change.kind = 'rename'
    change.rename.from = 'owner'
    change.rename.to = 'user'
    db.exec(sql())
    assert.equal(db.prepare('SELECT user FROM store.orders').get().user, 'alice')
    assert.equal(db.prepare("PRAGMA store.index_info('ix`orders')").all()[0].name, 'user')
    target.description.columns[1].name = 'user'
    invalid(/现有字段/)
  } finally { db.close() }
})

import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { qualified, quote } from '../src/database/dialect.ts'
import {
  buildChangeDDL, changeIssue, fieldForChange, fieldTypes, needsStandardTemplate, newChange, operationIssue, setFieldType,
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

test('only an explicit standard template enables generic DDL preview, with metadata and write guards intact', () => {
  assert.equal(needsStandardTemplate('sqlserver'), false)
  for (const engine of ['generic', 'gbase', 'shenzhou', 'vastbase']) {
    const { target, change, sql, invalid } = setup(engine, '', ['owner'])
    invalid(/尚未验证/)
    target.standardTemplate = needsStandardTemplate(engine)
    change.kind = 'tableName'
    change.tableName = 'archive'
    assert.match(sql(), /RENAME TO "archive";$/)
    change.kind = 'rename'
    change.rename.to = 'buyer'
    assert.match(sql(), /RENAME COLUMN "owner" TO "buyer";$/)
    target.description.truncated = true
    invalid(/刷新/)
    target.readOnly = true
    invalid(/只读/)
  }
})

test('read-only, incomplete metadata, views and unsupported dialects fail closed for all operations', () => {
  for (const engine of ['gbase', 'shenzhou', 'vastbase']) setup(engine).invalid(/尚未验证/)
  for (const kind of ['add', 'index', 'rename', 'tableName', 'tableComment', 'type', 'nullable', 'default', 'comment', 'drop']) {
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
    assert.equal(sql(), 'ALTER TABLE `app`.`store`.`orders` ADD COLUMN `memo` VARCHAR(120) NULL;')
    target.table.schema = ''
    assert.equal(sql(), 'ALTER TABLE `store`.`orders` ADD COLUMN `memo` VARCHAR(120) NULL;')
    target.description.columns[0].primaryKey = false
    invalid(/原生 DDL/)
    target.ddl = { nativeDdl: true, ddl: 'AGGREGATE KEY (`id`)' }
    invalid(/聚合表/)
    target.ddl.ddl = 'DUPLICATE KEY (`id`)'
    assert.equal(changeIssue(target), '')
    change.kind = 'index'
    Object.assign(change.index, { name: 'idx_id', columns: ['id'] })
    assert.equal(sql(), 'CREATE INDEX `idx_id` ON `store`.`orders` (`id`) USING ' + (engine === 'doris' ? 'INVERTED' : 'BITMAP') + ';')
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
    ['sqlite', '3.24.0', false], ['sqlite', '3.25.0', true],
    ['oracle', '23.0', true], ['db2', '12.1', true], ['h2', '2.3', true], ['opengauss', '', true], ['postgresql', '16', true],
    ['doris', '1.1', false], ['doris', '4.1', true], ['starrocks', '3.3.1', false], ['starrocks', '4.2', true], ['clickhouse', '', false],
  ]) {
    const { target, change, sql, invalid } = setup(engine, version, ['owner'])
    change.kind = 'rename'
    change.rename.to = 'account'
    assert.equal(!operationIssue(target, 'rename'), enabled)
    if (!enabled) { invalid(/版本|依赖/); continue }
    assert.equal(sql(), 'ALTER TABLE ' + qualified(engine, target.table) +
      ' RENAME COLUMN ' + quote(engine, 'owner') + (['doris', 'starrocks'].includes(engine) ? ' ' : ' TO ') + quote(engine, 'account') + ';')
    change.rename.to = 'ID'
    invalid(/已存在/)
    change.rename.from = 'owner; DROP TABLE orders'
    invalid(/现有字段/)
  }
})

function olapTarget(engine = 'doris') {
  const fixture = setup(engine, '4.1', ['owner'])
  const { target, change } = fixture
  target.table.schema = '' // Older agents provide only the JDBC database name.
  target.table.comment = 'old'
  const owner = { name: 'owner', type: 'VARCHAR(32)', nullable: false, default: 'A', comment: 'Owner' }
  target.description = { columns: [{ name: 'id', type: 'INT' }, owner, { name: 'n', type: 'INT', nullable: true }], indexes: [] }
  target.ddl = { nativeDdl: true, ddl: [
    'CREATE TABLE `orders` (', '  `id` INT NOT NULL,', '  `owner` VARCHAR(32) NOT NULL DEFAULT "A" COMMENT \'Owner\',',
    '  `n` INT NULL', ') ENGINE=OLAP', 'DUPLICATE KEY(`id`)', 'DISTRIBUTED BY HASH(`id`) BUCKETS 3',
    'PROPERTIES ("light_schema_change" = "true");',
  ].join('\n') }
  change.modify = fieldForChange(engine, owner)
  return fixture
}

for (const engine of ['doris', 'starrocks']) {
  test(engine + ' table and column changes do not require an additive schema change', () => {
    const { target, change, sql, invalid } = olapTarget(engine)
    target.ddl = undefined
    assert.equal(changeIssue(target), '')
    change.kind = 'tableName'
    change.tableName = 'renamed'
    assert.equal(sql(), 'ALTER TABLE `store`.`orders` RENAME `renamed`;')
    change.kind = 'tableComment'
    change.tableComment = "a'; DROP TABLE orders; --"
    assert.equal(sql(), 'ALTER TABLE `store`.`orders` ' + (engine === 'doris' ? 'MODIFY COMMENT' : 'COMMENT =') +
      " 'a''; DROP TABLE orders; --';")
    change.kind = 'comment'
    change.comment = "O'Brien"
    assert.equal(sql(), "ALTER TABLE `store`.`orders` MODIFY COLUMN `owner` COMMENT 'O''Brien';")
    change.comment = ''
    assert.equal(sql(), "ALTER TABLE `store`.`orders` MODIFY COLUMN `owner` COMMENT '';")
    change.kind = 'rename'
    change.rename.to = 'account'
    assert.equal(sql(), 'ALTER TABLE `store`.`orders` RENAME COLUMN `owner` `account`;')
    change.kind = 'type'
    invalid(/原生 DDL/)
    change.kind = 'add'
    invalid(/原生 DDL/)
    change.kind = 'drop'
    invalid(/原生 DDL/)
  })

  test(engine + ' MODIFY preserves original attributes and rejects unsafe definitions and unsupported changes', () => {
    const { target, change, sql, invalid } = olapTarget(engine)
    assert.equal(change.modify.size, '32')
    change.kind = 'type'
    change.modify.size = '80'
    const prefix = 'ALTER TABLE `store`.`orders` MODIFY COLUMN `owner` '
    assert.equal(sql(), prefix + 'VARCHAR(80) NOT NULL DEFAULT "A" COMMENT \'Owner\';')
    change.modify.size = '12'
    invalid(/扩大/)
    change.modify.type = 'INT'
    invalid(/扩宽/)
    change.kind = 'nullable'
    change.modify.nullable = true
    assert.equal(sql(), prefix + 'VARCHAR(32) NULL DEFAULT "A" COMMENT \'Owner\';')
    change.kind = 'default'
    Object.assign(change.modify, { mode: 'literal', value: "a'b" })
    if (engine === 'doris') invalid(/保留原有默认值/)
    else assert.equal(sql(), prefix + "VARCHAR(32) NOT NULL DEFAULT 'a''b' COMMENT 'Owner';")
    change.kind = 'nullable'
    const original = target.ddl.ddl
    target.ddl.ddl = original.replace('DEFAULT "A"', 'DEFAULT "A"; DROP TABLE x; --')
    invalid(/特殊属性/)
    target.ddl.ddl = original.replace('orders', 'other')
    invalid(/表名/)
    change.kind = 'drop'
    invalid(/表名/)
    change.kind = 'nullable'
    target.ddl.ddl = original.replace('VARCHAR(32)', 'STRING')
    invalid(/不一致/)
    target.ddl.ddl = original
    target.ddl.truncated = true
    invalid(/原生/)
    target.ddl.truncated = false
    change.rename.from = 'n'
    change.modify.nullable = false
    invalid(/改为非空/)
    change.kind = 'type'
    change.modify.type = 'BIGINT'
    assert.equal(sql(), 'ALTER TABLE `store`.`orders` MODIFY COLUMN `n` BIGINT NULL;')
    change.kind = 'drop'
    assert.equal(sql(), 'ALTER TABLE `store`.`orders` DROP COLUMN `n`;')
    change.rename.from = 'id'
    invalid(/键列/)
    change.rename.from = 'n'
    target.ddl.ddl = original.replace('HASH(`id`)', 'HASH(`n`)')
    invalid(/分桶/)
    target.ddl.ddl = original.replace('DISTRIBUTED', 'PARTITION BY RANGE(`n`)\nDISTRIBUTED')
    invalid(/分区/)
    target.ddl.ddl = original.replace('DUPLICATE KEY', 'AGGREGATE KEY').replace('`n` INT NULL', '`n` INT SUM NULL')
    change.kind = 'type'
    assert.equal(sql(), 'ALTER TABLE `store`.`orders` MODIFY COLUMN `n` BIGINT SUM NULL;')
    change.kind = 'add'
    invalid(/聚合/)
    change.kind = 'tableComment'
    change.tableComment = 'ok'
    assert.ok(sql().includes("'ok'"))
  })

  test(engine + ' specialized index accepts one eligible column and enforces the key model', () => {
    const { target, change, sql, invalid } = olapTarget(engine)
    change.kind = 'index'
    change.index.name = 'idx_owner'
    const expected = 'CREATE INDEX `idx_owner` ON `store`.`orders` (`owner`) USING ' + (engine === 'doris' ? 'INVERTED' : 'BITMAP') + ';'
    assert.equal(sql(), expected)
    change.index.unique = true
    invalid(/唯一/)
    change.index.unique = false
    change.index.columns.push('id')
    invalid(/单个/)
    change.index.columns = ['id; DROP TABLE t']
    invalid(/不存在/)
    change.index.columns = ['owner']
    target.description.indexes.push({ name: 'idx2', columns: ['owner'] })
    invalid(/已配置索引/)
    target.description.indexes = []
    target.description.columns[1].type = 'DOUBLE'
    invalid(/类型/)
    target.description.columns[1].type = 'VARCHAR(32)'
    target.ddl.ddl = target.ddl.ddl.replace('DUPLICATE KEY', 'UNIQUE KEY')
    invalid(/键列/)
    target.ddl.ddl = target.ddl.ddl.replace('Owner', '"enable_unique_key_merge_on_write" = "true"')
    invalid(/键列/)
    target.ddl.ddl = target.ddl.ddl.replace('"light_schema_change"', '"enable_unique_key_merge_on_write"')
    if (engine === 'doris') assert.equal(sql(), expected)
    else invalid(/键列/)
    target.ddl.ddl = target.ddl.ddl.replace('UNIQUE KEY', 'AGGREGATE KEY')
    invalid(/键列/)
    change.index.columns = ['id']
    assert.ok(sql().includes('(`id`) USING '))
  })
}

test('Doris explicit version, light schema and engine restrictions are operation specific', () => {
  const { target, change, invalid, sql } = olapTarget()
  change.kind = 'rename'
  change.rename.to = 'customer'
  target.ddl.ddl = target.ddl.ddl.replace('"true"', '"false"')
  invalid(/light_schema_change/)
  change.kind = 'index'
  change.index.name = 'ix_owner'
  target.version = '1.2'
  invalid(/2.0/)
  change.kind = 'tableName'
  change.tableName = 'customers'
  assert.ok(sql().includes('RENAME'))
  target.ddl.ddl = target.ddl.ddl.replace('ENGINE=OLAP', 'ENGINE=MYSQL')
  invalid(/外部表/)
})

test('OLAP alter dialog exposes table, field and dedicated index operations', async t => {
  const server = await createServer({
    root: fileURLToPath(new URL('../', import.meta.url)), configFile: false, logLevel: 'silent',
    server: { middlewareMode: true, hmr: false, watch: null }, optimizeDeps: { noDiscovery: true },
    plugins: [vue({ template: { compilerOptions: { isCustomElement: tag => tag === 'el-button' } } })],
  })
  t.after(() => server.close())
  const { default: AlterTable } = await server.ssrLoadModule('/src/database/AlterTable.vue')
  for (const engine of ['doris', 'starrocks']) {
    const { target } = olapTarget(engine)
    const render = selected => {
      const app = createSSRApp(AlterTable, { target, selected })
      app.component('el-dialog', { inheritAttrs: false, setup: (_, { slots }) => () => slots.default() })
      return renderToString(app)
    }
    const table = await render([])
    assert.match(table, /aria-label="新表名"/)
    const groups = table.match(/<button[^>]*aria-pressed="(?:true|false)"[^>]*>/g)
    assert.equal(groups.length, 6)
    assert.ok(groups.every(g => !g.includes('disabled')))
    const field = await render(['owner'])
    assert.match(field, /aria-label="新字段名"/)
    assert.doesNotMatch(field, /VARCHAR\(32\)\(32\)/)
    const index = await render(['owner', 'id'])
    assert.match(index, /aria-label="索引字段"/)
    assert.match(index, engine === 'doris' ? /INVERTED/ : /BITMAP/)
    assert.doesNotMatch(index, /唯一索引/)
  }
})

test('PostgreSQL modifies one attribute at a time and quotes comments independently from identifiers', () => {
  const { target, change, sql, invalid } = setup('postgresql', '16.0', ['owner'])
  const owner = Object.assign(target.description.columns[1], { type: 'varchar', size: 42, nullable: true, comment: 'existing' })
  change.modify = fieldForChange('postgresql', owner)
  change.kind = 'type'
  invalid(/尚未更改/)
  change.modify.size = '120'
  assert.equal(sql(), 'ALTER TABLE "app"."orders" ALTER COLUMN "owner" SET DATA TYPE VARCHAR(120);')
  change.kind = 'nullable'
  invalid(/尚未更改/)
  change.modify.nullable = false
  assert.equal(sql(), 'ALTER TABLE "app"."orders" ALTER COLUMN "owner" SET NOT NULL;')
  change.kind = 'default'
  Object.assign(change.modify, { mode: 'literal', value: "O'Brien" })
  assert.equal(sql(), "ALTER TABLE \"app\".\"orders\" ALTER COLUMN \"owner\" SET DEFAULT 'O''Brien';")
  change.kind = 'comment'
  assert.equal(sql(), 'COMMENT ON COLUMN "app"."orders"."owner" IS NULL;')
  change.comment = "x'; DROP TABLE public.orders; --"
  assert.equal(sql(), "COMMENT ON COLUMN \"app\".\"orders\".\"owner\" IS 'x''; DROP TABLE public.orders; --';")
  target.description.message = '已省略全部字段注释'
  invalid(/未加载/)
  change.kind = 'tableComment'
  change.tableComment = '订单'
  assert.equal(sql(), 'COMMENT ON TABLE "app"."orders" IS \'订单\';')
  change.kind = 'tableName'
  change.tableName = 'new"orders'
  assert.equal(sql(), 'ALTER TABLE "app"."orders" RENAME TO "new""orders";')
})

test('SQL Server switches between adding, updating and dropping extended properties and binds the procedure to the right catalog', () => {
  const { target, change, sql, invalid } = setup('sqlserver', '16.0', ['owner'])
  target.table.name = "O'Brien]"
  change.kind = 'rename'
  change.rename.to = '负责人'
  assert.equal(sql(), "EXEC [store].sys.sp_rename @objname=N'[app].[O''Brien]]].[owner]', @newname=N'负责人', @objtype=N'COLUMN';")
  change.kind = 'tableName'
  change.tableName = 'new table'
  assert.equal(sql(), "EXEC [store].sys.sp_rename @objname=N'[app].[O''Brien]]]', @newname=N'new table', @objtype=N'OBJECT';")
  change.kind = 'tableComment'
  change.tableComment = '订单'
  assert.match(sql(), /^EXEC \[store\]\.sys\.sp_addextendedproperty @name=N'MS_Description', @value=N'订单'/)
  assert.doesNotMatch(sql(), /level2/)
  change.kind = 'comment'
  const owner = Object.assign(target.description.columns[1], { type: 'nvarchar', size: 120, nullable: true, comment: 'previous' })
  change.comment = "customer's name"
  assert.match(sql(), /sp_updateextendedproperty .*@value=N'customer''s name'/)
  assert.match(sql(), /@level2type=N'COLUMN', @level2name=N'owner';$/)
  change.comment = ''
  assert.match(sql(), /sp_dropextendedproperty/)
  assert.doesNotMatch(sql(), /@value/)
  change.kind = 'nullable'
  change.modify = fieldForChange('sqlserver', owner)
  change.modify.nullable = false
  assert.match(sql(), /ALTER COLUMN \[owner\] NVARCHAR\(120\) NOT NULL;/)
  owner.type = 'customType'
  invalid(/完整还原/)
  target.table.schema = ''
  invalid(/表架构/)
})

test('MySQL and MariaDB preserve original definitions and refuse unsupported or partial MODIFY statements', () => {
  for (const engine of ['mysql', 'mariadb', 'tidb', 'oceanbase']) {
    const { target, change, sql, invalid } = setup(engine, '11.4', ['owner'])
    const column = Object.assign(target.description.columns[1], { size: 24, nullable: true, comment: 'old' })
    change.modify = fieldForChange(engine, column)
    change.kind = 'type'
    change.modify.size = '96'
    invalid(/原生建表/)
    const flags = " CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"
    const defaults = " DEFAULT 'it''s me' COMMENT 'old'"
    const definition = type => 'CREATE TABLE `orders` (\n  `id` int NOT NULL,\n  `owner` ' + type + '\n) ENGINE=InnoDB'
    target.ddl = { nativeDdl: true, ddl: definition('varchar(24)' + flags + defaults) }
    assert.ok(sql().endsWith('VARCHAR(96)' + flags + defaults + ';'))
    change.modify.type = 'INT'
    invalid(/不兼容/)
    change.kind = 'nullable'
    change.modify.nullable = false
    assert.ok(sql().endsWith('varchar(24)' + flags + ' NOT NULL' + defaults + ';'))
    change.kind = 'comment'
    change.comment = "another's"
    assert.ok(sql().endsWith('varchar(24)' + flags + " DEFAULT 'it''s me' COMMENT 'another''s';"))
    for (const value of ['INT AS (id+1)', 'INT NOT NULL; DROP TABLE orders', 'VARCHAR(12) DEFAULT (uuid())']) {
      target.ddl.ddl = definition(value)
      invalid(/特殊属性/)
    }
    target.ddl.truncated = true
    invalid(/原生建表/)
  }
})

test('drop column protects keys, index dependencies, auto-generated values, missing columns and SQLite versions', () => {
  const { target, change, invalid, sql } = setup('sqlite', '3.34.0', ['owner'])
  change.kind = 'drop'
  invalid(/3\.35/)
  target.version = '3.35.0'
  invalid(/索引/)
  target.description.indexes = []
  target.description.foreignKeys = [{ columns: ['owner'] }]
  invalid(/外键/)
  target.description.foreignKeys = []
  target.description.columns[1].generated = true
  invalid(/生成列/)
  change.rename.from = 'id'
  invalid(/主键/)
  change.rename.from = 'missing'
  invalid(/现有字段/)
  change.rename.from = 'owner'
  target.description.columns[1].generated = false
  const db = new DatabaseSync(':memory:')
  try {
    db.exec("ATTACH ':memory:' AS store; CREATE TABLE main.orders(id INTEGER, owner TEXT); CREATE TABLE store.orders(id INTEGER, owner TEXT)")
    db.exec(sql())
    change.kind = 'tableName'
    change.tableName = 'new orders'
    db.exec(sql())
    assert.deepEqual(db.prepare("PRAGMA store.table_info('new orders')").all().map(c => c.name), ['id'])
    assert.equal(db.prepare('PRAGMA main.table_info(orders)').all().length, 2)
    change.kind = 'nullable'
    invalid(/3\.53/)
    change.kind = 'type'
    invalid(/重建表/)
  } finally { db.close() }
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

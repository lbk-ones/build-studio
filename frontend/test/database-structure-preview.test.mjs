import { test } from 'node:test'
import assert from 'node:assert/strict'
import { previewColumns, previewTables, previewType } from '../src/database/structurePreview.ts'

test('preview merges browser and lookup objects without collapsing distinct schemas or types', () => {
  const users = { name: 'users', type: 'BASE TABLE', schema: 'app', catalog: 'db', comment: '用户' }
  const archived = { ...users, schema: 'archive' }
  const view = { ...users, type: 'VIEW' }
  const updated = { ...users, comment: '用户资料' }
  const objects = previewTables([users, archived], [updated, view, { ...users, type: 'SEQUENCE' }], '')
  assert.deepEqual(objects, [updated, archived, view])
  assert.deepEqual(previewTables(objects, [], '资料'), [updated])
})

test('keyboard preview prioritises exact and prefix names before substrings and comments', () => {
  const relation = { name: 'sales', type: 'TABLE' }
  const prefix = { name: 'SALES_TODAY', type: 'VIEW' }
  const partial = { name: 'v_sales_year', type: 'MATERIALIZED VIEW' }
  const comment = { name: 'summary', type: 'FOREIGN TABLE', comment: 'All sales' }
  assert.deepEqual(previewTables([comment, partial], [prefix, relation], ' SALES '), [relation, prefix, partial, comment])
})

test('preview fields search names, remarks and displayed types including numeric precision', () => {
  const amount = { name: 'grossAmount', type: 'DECIMAL', size: 18, scale: 2, comment: '账单金额' }
  const label = { name: 'title', type: 'varchar', size: 100 }
  const columns = [amount, label]
  for (const keyword of ['grossamount', '金额', 'Decimal(18,2)']) assert.deepEqual(previewColumns(columns, keyword), [amount])
  assert.deepEqual(previewColumns(columns, 'VARCHAR(100)'), [label])
  assert.equal(previewType({ ...amount, scale: null }), 'DECIMAL')
  assert.equal(previewType({ ...amount, type: 'DECIMAL(18,2)' }), 'DECIMAL(18,2)')
  assert.equal(previewType({ type: 'INTEGER', size: 10 }), 'INTEGER')
})

import assert from 'node:assert/strict'
import test from 'node:test'
import { forceQuote, qualified, quote, tableSQL } from '../src/database/dialect.ts'
import { displayDefinition } from '../src/database/objectDefinition.ts'
import { previewType } from '../src/database/structurePreview.ts'
import { paramType } from '../src/database/gridEdit.ts'

test('ordinary names stay bare and each unsafe component uses its own dialect delimiter', () => {
  const table = { catalog: 'shop', schema: 'public', name: 'books' }
  assert.equal(tableSQL('mysql', table, ['id', 'name', 'order', '1a', 'a.b', 'a`b']),
    'SELECT id, name, `order`, `1a`, `a.b`, `a``b` FROM shop.books')
  assert.equal(tableSQL('mysql', table, ['id'], true), 'SELECT `id` FROM `shop`.`books`')
  assert.equal(qualified('doris', { ...table, schema: 'lake.prod' }), '`lake.prod`.shop.books')
  assert.equal(quote('sqlserver', 'name]; DROP TABLE t;--'), '[name]]; DROP TABLE t;--]')
  assert.equal(forceQuote('mysql', 'id'), '`id`')
  for (const engine of ['postgresql', 'opengauss', 'kingbase', 'vastbase']) {
    assert.equal(tableSQL(engine, table, ['id', 'user', 'FirstName']), 'SELECT id, "user", "FirstName" FROM public.books')
  }
  for (const engine of ['oracle', 'dm', 'db2', 'h2']) {
    assert.equal(quote(engine, 'EMPLOYEE_ID'), 'EMPLOYEE_ID')
    assert.equal(quote(engine, 'EmployeeId'), '"EmployeeId"')
    assert.equal(quote(engine, 'USER'), '"USER"')
  }
})

test('reverse DDL simplifies identifiers only and preserves raw routines, accounts and literals', () => {
  const my = 'CREATE DEFINER=`dev`@`localhost` VIEW `db`.`v` AS SELECT `id`, `key`, "text", \'`name`\' FROM `my table` /* `id` */'
  assert.equal(displayDefinition('mysql', my),
    'CREATE DEFINER=`dev`@`localhost` VIEW db.v AS SELECT id, `key`, "text", \'`name`\' FROM `my table` /* `id` */')
  const body = '$tag$ SELECT "some_column" FROM "t"; $tag$ -- "t"'
  assert.equal(displayDefinition('postgresql', 'CREATE FUNCTION "public"."f"() RETURNS int AS ' + body),
    'CREATE FUNCTION public.f() RETURNS int AS ' + body)
  assert.equal(displayDefinition('oracle', 'CREATE TABLE "HR"."Emp" ("ID" NUMBER, "ORDER" DATE)'),
    'CREATE TABLE HR."Emp" (ID NUMBER, "ORDER" DATE)')
  assert.equal(displayDefinition('sqlserver', "SELECT[id]FROM[dbo].[sales] WHERE [order] = N'[text]'"),
    "SELECT id FROM dbo.sales WHERE [order] = N'[text]'")
  assert.equal(displayDefinition('sqlite', 'CREATE TABLE `items` (`label` TEXT DEFAULT "value")'),
    'CREATE TABLE items (label TEXT DEFAULT "value")')
})

test('mock field labels and bound values distinguish fixed and varying characters, including older Agents', () => {
  for (const [type, jdbcType, expected] of [
    ['bpchar', 1, 'CHAR'], ['CHARACTER', 1, 'CHAR'], ['CHAR(7)', 12, 'CHAR'],
    ['NATIONAL CHARACTER', -15, 'NCHAR'], ['CHARACTER VARYING', 12, 'VARCHAR'],
    ['VARCHAR', 12, 'VARCHAR'], ['NVARCHAR2', -9, 'NVARCHAR2'], ['', 1, 'CHAR'], ['', -15, 'NCHAR'],
  ]) {
    const column = { type, jdbcType, size: 7 }
    assert.equal(previewType(column), expected + '(7)')
    assert.equal(paramType(column, 'postgresql'), expected)
  }
  assert.equal(previewType({ type: 'STRING', size: 7, jdbcType: 12 }), 'STRING')
})

import test from 'node:test'
import assert from 'node:assert/strict'
import { copyRange, gridLayout, sortedPage } from '../src/database/grid.ts'
import { appliedOrder, copyInserts, formatOrder, parseOrder, tableOrder, updateOrder } from '../src/database/gridSql.ts'

const id = { name: 'id', type: 'BIGINT', jdbcType: -5, primaryKey: true }
const title = { name: 'title', type: 'VARCHAR', jdbcType: 12 }
const binary = { name: 'payload', type: 'VARBINARY', jdbcType: -3 }
const table = { catalog: 'shop', schema: 'reading', name: 'book' }

test('SQL result sort is stable, precise, reversible and limited to a single page', () => {
  const rows = [['9007199254740993'], ['9007199254740992'], ['1.20'], [null], ['0.12e1'], ['-1.5'], ['-.2'], ['0'], ['1e-309']]
  const snapshot = structuredClone(rows)
  const ascending = { index: 0, direction: 'ASC' }
  const page = sortedPage(rows, [id], ascending)
  assert.deepEqual(page.flat(), ['-1.5', '-.2', '0', '1e-309', '1.20', '0.12e1', '9007199254740992', '9007199254740993', null])
  assert.deepEqual(sortedPage(rows, [id], { index: 0, direction: 'DESC' }).flat(),
    ['9007199254740993', '9007199254740992', '1.20', '0.12e1', '1e-309', '0', '-.2', '-1.5', null])
  assert.deepEqual(sortedPage([['B10'], ['B2'], ['A']], [title], ascending).flat(), ['A', 'B2', 'B10'])
  assert.equal(sortedPage(rows, [id]), rows)
  assert.deepEqual(rows, snapshot)
  assert.equal(copyRange(page, gridLayout([id], [], new Set(), -1).fields,
    { left: 0, top: 0, right: 0, bottom: 1 }, 'value'), '-1.5\r\n-.2')
})

test('table sort quotes identifiers, includes primary key tie-breakers, and detects only applied order', () => {
  const columns = [id, { ...title, name: 'a]b' }, { ...id, name: 'key' }]
  assert.equal(tableOrder('sqlserver', 'a]b', 'DESC', columns), '[a]]b] DESC, [id], [key]')
  assert.equal(tableOrder('mysql', 'key', 'ASC', columns), '\x60key\x60 ASC, \x60id\x60')
  assert.equal(tableOrder('postgresql', 'a"quote', 'ASC', []), '"a""quote" ASC')
  assert.deepEqual(appliedOrder('sqlserver', 'SELECT * FROM [t]\nORDER BY [a]]b] DESC, [id], [key]', columns),
    { index: 1, direction: 'DESC' })
  assert.equal(appliedOrder('sqlserver', 'SELECT * FROM [t]', columns), undefined)
})

test('multi-column drafts preserve priority, cycle independently and only project known identifiers', () => {
  const columns = [id, { ...title, name: 'book, title]' }, { ...title, name: '中文' }]
  const one = updateOrder([], 1, 'ASC')
  const two = updateOrder(one, 0, 'DESC')
  const three = updateOrder(two, 1, 'DESC')
  assert.equal(formatOrder('sqlserver', three, columns), '[book, title]]] DESC, [id] DESC')
  assert.deepEqual(parseOrder('sqlserver', '[book, title]]] DESC, id desc', columns), three)
  assert.deepEqual(updateOrder(two, 0), one)
  assert.deepEqual(parseOrder('mysql', '中文, ID ASC', columns), [{index: 2, direction: 'ASC'}, {index: 0, direction: 'ASC'}])
  for (const dialect of ['mysql', 'postgresql', 'sqlserver']) {
    assert.deepEqual(parseOrder(dialect, formatOrder(dialect, two, columns), columns), two)
    for (const input of ['func(id)', 'id,', 'id, id', 'missing', '1', 'id; SELECT 1', 'id --']) {
      assert.equal(parseOrder(dialect, input, columns), undefined)
    }
  }
  const rows = [['1', 'B'], ['2', 'A'], ['3', 'B'], ['1', 'A']]
  assert.deepEqual(sortedPage(rows, columns, two), [['2', 'A'], ['1', 'A'], ['3', 'B'], ['1', 'B']])
})

test('INSERT preserves selected order, NULL, escaped text, empty strings and integer precision', () => {
  const values = [["北'京", '9023372036854775807', null], ['', '42', '0x00ff']]
  assert.equal(copyInserts('sqlserver', table, [title, id, binary], values).sql,
    "INSERT INTO [shop].[reading].[book] ([title], [id], [payload]) VALUES (N'北''京', 9023372036854775807, NULL);\n" +
    "INSERT INTO [shop].[reading].[book] ([title], [id], [payload]) VALUES (N'', 42, 0x00ff);")
  assert.equal(copyInserts('postgresql', ['a.b', 't"1'], [title, binary], [["c:\\a", '0x12']]).sql,
    "INSERT INTO \"a.b\".\"t\"\"1\" (\"title\", \"payload\") VALUES (E'c:\\\\a', decode('12', 'hex'));")
  assert.match(copyInserts('mysql', ['a\x60b'], [title], [['x\\y']]).sql, /\x60a\x60\x60b\x60 .*CONVERT\(X'785c79' USING utf8mb4\)/)
  assert.match(copyInserts('sqlite', table, [title, binary], [['001', '0xAB']]).sql, /VALUES \('001', X'AB'\);$/)
  assert.match(copyInserts('postgresql', table, [{ ...id, jdbcType: 16, type: 'BOOLEAN' }], [['t']]).sql, /VALUES \(TRUE\);$/)
  assert.match(copyInserts('oracle', table, [binary], [['0x1234']]).sql, /HEXTORAW\('1234'\)/)
})

test('INSERT skips non-writable columns and refuses lossy or ambiguous cells', () => {
  const fields = [{ ...id, autoIncrement: true }, title, { ...title, generated: true }]
  assert.deepEqual(copyInserts('sqlserver', ['t'], fields, [['1', 'title', 'generated']]),
    { sql: "INSERT INTO [t] ([title]) VALUES (N'title');", omitted: 2 })
  assert.throws(() => copyInserts('mysql', table, [title, title], [['a', 'b']]), /重名/)
  assert.throws(() => copyInserts('generic', table, [title], [['x…[已截断]']], true), /截断/)
  assert.throws(() => copyInserts('sqlite', table, [binary], [['0x123']]), /十六进制/)
  assert.throws(() => copyInserts('mysql', table, [id], [[]]), /缺失/)
  assert.throws(() => copyInserts('postgresql', [], [title], [['a']]), /目标表名/)
  assert.match(copyInserts('sqlite', ['x'], [id], [["1); '"]]).sql, /VALUES \('1\); '''\);$/)
})

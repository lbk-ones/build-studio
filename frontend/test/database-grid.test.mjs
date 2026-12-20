import test from 'node:test'
import assert from 'node:assert/strict'
import {
  columnWindow, copyRange, filterDraft, gridLayout, importMapping, inside, prettyJSON,
  rectangle, rowHeight, rowWindow, searchRows, selectionStats,
} from '../src/database/grid.ts'

const names = (...values) => values.map(name => ({ name, type: 'VARCHAR' }))
const rect = rectangle({ row: 1, col: 2 }, { row: 0, col: 0 })

test('filter drafts keep numeric precision, escape text, deduplicate and handle NULL', () => {
  const field = { name: 'key', jdbcType: -5 }
  assert.equal(filterDraft('h2', 'id', field, ['12345678901234567890', null, '2', '2']),
    '(id IN (12345678901234567890, 2) OR id IS NULL)')
  assert.equal(filterDraft('h2', 'id', field, [null]), 'id IS NULL')
  assert.equal(filterDraft('sqlserver', '[name]', { jdbcType: 12 }, ["张'三"]), "[name] = N'张''三'")
  assert.equal(filterDraft('sqlite', 'label', { jdbcType: 12 }, ['0042']), "label = '0042'")
  assert.throws(() => filterDraft('mysql', 'id', field, ['x\\\\y']), /反斜杠/)
  assert.throws(() => filterDraft('mysql', 'id', field, Array.from({length: 101}, (_, i) => String(i))), /100/)
})

test('wide table windows stay bounded with a pinned and a hidden column', () => {
  const fields = names(...Array.from({ length: 4096 }, (_, i) => 'field_' + i))
  const { fields: layout, width } = gridLayout(fields, Array(4096).fill(140), new Set([7]), 32)
  assert.equal(layout.length, 4095)
  assert.equal(layout[0].index, 32)
  assert(!layout.some(f => f.index === 7))
  const window = columnWindow(layout, width - 760, 760, 32)
  assert.equal(window[0].index, 32)
  assert.equal(window.at(-1).index, 4095)
  assert(window.length < 12)
  assert(gridLayout(fields, [1200], new Set(), 0, 550).fields[0].width <= 275)
  const rows = rowWindow(1000000, 750000 * rowHeight, 280)
  assert(rows.includes(750000))
  assert.equal(rows.length, 20)
})

test('rectangular copy follows displayed order, preserves NULL, quotes, and literal slashes', () => {
  const { fields } = gridLayout(names('id', 'skip', 'name', 'amount'), [], new Set([1]), 2)
  assert(inside(rect, 0, 2))
  assert(!inside(rect, 0, 3))
  const rows = [['42', 'secret', 'A,\n"B"', null], ['43', 'secret', '', '\\N']]
  assert.equal(copyRange(rows, fields, rect, 'header'), 'name, id, amount')
  assert.equal(copyRange(rows, fields, rect, 'csv'), 'name,id,amount\r\n"A,\n""B""",42,\\N\r\n"",43,\\\\N')
  assert.equal(copyRange(rows, fields, rect, 'tsv').split('\r')[0], 'name\tid\tamount')
  assert.deepEqual(JSON.parse(copyRange(rows, fields, rect, 'json'))[0], { name: 'A,\n"B"', id: '42', amount: null })
  assert.deepEqual(searchRows(rows, fields, 'secret'), [])
  assert.deepEqual(searchRows(rows, fields, 'null'), [{ row: 0, col: 2 }])
  assert.throws(() => copyRange(rows, [fields[1], fields[1]], rect, 'json'), /重名/)
})

test('case-folded import matches defer to exact names and skip ambiguous and generated fields', () => {
  const columns = [...names('ID', 'amount', 'Code', 'CODE'), { name: 'virtual', generated: true }]
  assert.deepEqual(importMapping(['id', 'ID', ' AMOUNT ', 'code', 'Code', 'virtual'], columns, false),
    ['', 'ID', 'amount', '', 'Code', ''])
  assert.deepEqual(importMapping(['a', 'b', 'c', 'd', 'e'], columns, true), ['ID', 'amount', 'Code', 'CODE', ''])
  const wide = Array.from({length: 4096}, (_, index) => 'field_' + index)
  assert.deepEqual(importMapping(wide, names(...wide), false), wide)
})

test('JSON viewer never rounds numbers or normalizes duplicate fields and string escapes', () => {
  const raw = '{"id":9223372036854775807,"id":0.0100,"n":[{},[],1.7e-300,"x \\"\\u003a"]}'
  const shown = prettyJSON(raw)
  assert.equal(shown, '{\n  "id": 9223372036854775807,\n  "id": 0.0100,\n  "n": [\n    {},\n    [],\n    1.7e-300,\n    "x \\"\\u003a"\n  ]\n}')
  assert.equal(prettyJSON('bad'), '')
  assert.equal(prettyJSON('[1,]'), '')
  assert.equal(prettyJSON('['.repeat(65) + ']'.repeat(65)), '')
})

test('selection statistics sum decimal strings exactly with signed values and exponents', () => {
  assert.deepEqual(selectionStats([['12345678901234567890', '0.20', '-.1', '+5e-3'], [null, '', ' ', '1e99999', 'text']]), {
    total: 9, nulls: 1, blanks: 2, numeric: 4, sum: '12345678901234567890.105', min: '-0.1', max: '12345678901234567890',
  })
  assert.equal(selectionStats([['-1.2', '1.20']]).sum, '0')
  assert.equal(selectionStats([['1e2', '0.000']]).sum, '100')
  assert.equal(selectionStats([[null, 'not a number']]).max, '')
})

import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import { effectScope, nextTick, reactive } from 'vue'
import { CompletionContext } from '@codemirror/autocomplete'
import { EditorState } from '@codemirror/state'
import { objectKey } from '../src/database/dialect.ts'
import { appendPage, makeResult, trimResults } from '../src/database/paging.ts'
import { splitSQL } from '../src/database/sqlScript.ts'

// Load the real composable without starting Wails or opening any network port.
const server = await createServer({
  root: fileURLToPath(new URL('../', import.meta.url)), configFile: false, logLevel: 'silent',
  server: { middlewareMode: true, hmr: false, watch: null }, optimizeDeps: { noDiscovery: true },
  plugins: [{
    name: 'test-agent-database', enforce: 'pre',
    resolveId(id) {
      if (id === './api' || id === 'mock:api') return '\0mock:api'
      if (id === '../studio') return '\0mock:studio'
    },
    load(id) {
      if (id === '\0mock:api') return 'export const db = {}; export class DatabaseError extends Error {}'
      if (id === '\0mock:studio') return 'export function errorText(error) { return error.message }'
    },
  }],
})
after(() => server.close())
const { useWorkspace } = await server.ssrLoadModule('/src/database/workspace.ts')
const { metadataSource, parserFor } = await server.ssrLoadModule('/src/database/sqlCompletion.ts')
const { exportRequest, importPolicy, inspectMapping, replaySQL } = await server.ssrLoadModule('/src/database/transfer.ts')
const { editBlock, editRequest, fieldsFor, paramType, validateField } = await server.ssrLoadModule('/src/database/gridEdit.ts')
const { db, DatabaseError } = await server.ssrLoadModule('mock:api')

const table = { catalog: 'shop', schema: '', name: 'books', type: 'TABLE', comment: '' }
function response(extra = {}) {
  return { sessionId: 'a', cursor: '', rows: [['1']], columns: [{ name: 'id' }], objects: [], indexes: [],
    catalog: 'shop', schema: '', inTransaction: false, elapsedMs: 3, ...extra }
}
function open(t, run, cancel) {
  const session = reactive({ profile: { engine: 'mysql' }, connection: response(), busy: '', expired: false, transaction: false })
  db.run = run
  db.cancel = cancel
  const scope = effectScope()
  t.after(() => scope.stop())
  return { session, ...scope.run(() => useWorkspace(session)) }
}

test('forward cursors allow previous/next without re-querying and release on close', async t => {
  const requests = []
  const ws = open(t, async (id, req) => {
    assert.equal(id, 'a')
    requests.push(req)
    if (req.action === 'query') return response({ cursor: 'c', more: true })
    if (req.action === 'fetch') return response({ cursor: 'c', more: true, rows: [['2']] })
    return response()
  })
  await ws.openObject(table, 'data')
  assert.equal(requests[0].action, 'describe')
  assert.equal(requests[1].sql, 'SELECT * FROM `shop`.`books`')
  assert.equal(ws.tab.value.description.columns[0].name, 'id')
  assert.equal(ws.page.value.number, 1)
  await ws.flip(1)
  assert.equal(ws.page.value.number, 2)
  assert.equal(ws.page.value.response.rows[0][0], '2')
  await ws.flip(-1)
  assert.equal(ws.page.value.number, 1)
  await ws.flip(1)
  assert.equal(requests.length, 3)
  ws.closeTab(ws.tab.value)
  await ws.metadata({ action: 'tables' })
  assert.deepEqual(requests[3], { action: 'release', cursor: 'c' })
  assert.equal(ws.tab.value.kind, 'query')
})

test('script stops on the first failure and preserves the server transaction state', async t => {
  const sent = []
  const ws = open(t, async (_, req) => {
    sent.push(req.sql || req.action)
    if (req.sql === 'bad') throw Object.assign(new DatabaseError('syntax error'), { result: response({ inTransaction: true }) })
    return response({ inTransaction: req.action !== 'rollback', cursor: req.sql ? 'abc' : '', more: !!req.sql })
  })
  await ws.transaction('begin')
  await ws.execute(ws.tab.value, splitSQL('select 1; bad; delete from books;'), 'script')
  assert.deepEqual(sent, ['begin', 'select 1', 'bad'])
  assert.equal(ws.session.transaction, true)
  assert.equal(ws.tab.value.results.length, 2)
  assert.match(ws.issue.value, /剩余 1 条/)
  assert.equal(ws.history.value[0].error, 'syntax error')
  assert.equal(ws.history.value[1].sql, 'select 1')
  await ws.transaction('rollback')
  assert.equal(ws.session.transaction, false)
  assert.equal(ws.tab.value.results[0].cursor, '')
  assert.equal(ws.tab.value.results[0].pages[0].response.more, false)
})

test('session serializes metadata and query, deduplicates completion and preserves drafts after expiry', async t => {
  const sent = []
  let release
  const wait = new Promise(resolve => { release = resolve })
  const ws = open(t, async (_, req) => {
    sent.push(req.action)
    if (req.action === 'describe') await wait
    return response({ cursor: 'q', more: true })
  })
  const first = ws.describe([table])
  const second = ws.describe([table])
  ws.editor.value.sql = 'SELECT 1;'
  const execute = ws.execute(ws.tab.value, splitSQL(ws.editor.value.sql), 'statement')
  await nextTick()
  assert.deepEqual(sent, ['describe'])
  release()
  await Promise.all([first, second, execute])
  assert.deepEqual(sent, ['describe', 'query'])
  assert.equal(ws.session.drafts, true)
  ws.session.expired = true
  await nextTick()
  assert.equal(ws.result.value.cursor, '')
  assert.equal(ws.busy.value, true)
  assert.equal(ws.editor.value.sql, 'SELECT 1;')
  ws.session.connection = response({ sessionId: 'b' })
  ws.session.expired = false
  await nextTick()
  assert.equal(ws.busy.value, false)
  assert.equal(ws.editor.value.sql, 'SELECT 1;')
  ws.closeTab(ws.tab.value)
  assert.equal(ws.tabs.value.length, 1)
  assert.equal(ws.session.drafts, false)
})

test('cancel prevents subsequent statements even if the first one completes', async t => {
  let finish
  const sent = []
  const ws = open(t, (_, req) => {
    sent.push(req.sql)
    return new Promise(resolve => { finish = resolve })
  }, async id => { assert.equal(id, 'a'); finish(response()) })
  const running = ws.execute(ws.tab.value, splitSQL('SELECT 1; SELECT 2'), 'script')
  await nextTick()
  await ws.stop()
  await running
  assert.deepEqual(sent, ['SELECT 1'])
  assert.equal(ws.session.busy, '')
  assert.match(ws.issue.value, /停止/)
})

test('late cancellation acknowledgement cannot race a new query on the same connection', async t => {
  let finish, acknowledge
  const sent = []
  const ws = open(t, (_, req) => {
    sent.push(req.sql)
    return new Promise(resolve => { finish = resolve })
  }, async () => {
    finish(response())
    await new Promise(resolve => { acknowledge = resolve })
  })
  const running = ws.execute(ws.tab.value, splitSQL('SELECT 1'), 'statement')
  await nextTick()
  const cancel = ws.stop()
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(ws.busy.value, true)
  await ws.execute(ws.tab.value, splitSQL('SELECT 2'), 'statement')
  assert.deepEqual(sent, ['SELECT 1'])
  acknowledge()
  await Promise.all([running, cancel])
  assert.equal(ws.busy.value, false)
})

test('empty tables retain insert metadata and inaccessible metadata does not block reads', async t => {
  const ws = open(t, async (_, req) => {
    if (req.action === 'describe' && req.table === 'locked') throw new Error('permission denied')
    if (req.action === 'describe') return response({ columns: [{ name: 'id', primaryKey: true }] })
    return response({ rows: [] })
  })
  await ws.openObject(table, 'data')
  assert.equal(ws.page.value.response.rows.length, 0)
  assert.equal(ws.tab.value.description.columns[0].primaryKey, true)
  await ws.openObject({ ...table, name: 'locked' }, 'data')
  assert.equal(ws.tab.value.description, undefined)
  assert.equal(ws.page.value.response.rows.length, 0)
  assert.match(ws.issue.value, /permission denied/)
})

test('filters reject extra statements and do not alter the previous result', async t => {
  const sent = []
  const ws = open(t, async (_, req) => { if (req.sql) sent.push(req.sql); return response() })
  await ws.openObject(table, 'data')
  ws.tab.value.filter = 'id > 1; delete from books'
  await ws.browse(ws.tab.value)
  assert.equal(sent.length, 1)
  assert.match(ws.issue.value, /SELECT/)
  ws.tab.value.filter = "name = 'a;b'"
  ws.tab.value.order = 'id DESC'
  await ws.browse(ws.tab.value)
  assert.equal(sent[1], "SELECT * FROM `shop`.`books`\nWHERE name = 'a;b'\nORDER BY id DESC")
})

test('cursor and byte budgets evict least recently used data with the correct page number', () => {
  const results = []
  for (let i = 0; i < 8; i++) {
    const result = makeResult('r', 'select')
    appendPage(result, response({ cursor: String(i), more: true }))
    results.push(result)
  }
  assert.deepEqual(trimResults(results), ['0', '1'])
  assert.equal(results[0].pages[0].response.more, false)
  const last = results.at(-1)
  for (let i = 0; i < 20; i++) appendPage(last, response({ cursor: '7', more: true }))
  trimResults(results)
  assert.equal(last.pages.length, 12)
  assert.equal(last.pages[last.page].number, 21)
  trimResults(results, 1)
  assert.equal(results[2].pages.length, 0)
  assert.equal(last.pages.length, 1)
  assert.equal(last.pages[0].number, 21)
  assert.equal(last.page, 0)
})

const rowColumns = [
  { name: 'tenant', type: 'BIGINT', primaryKey: true },
  { name: 'id', type: 'INTEGER', primaryKey: true, autoIncrement: true },
  { name: 'title', type: 'VARCHAR', nullable: true },
  { name: 'total', type: 'DECIMAL(24,8)' },
  { name: 'rank', type: 'INTEGER', generated: true },
]
function context(mode, engine = 'mysql') {
  return {
    mode, engine, table, columns: rowColumns, row: 0,
    result: response({
      columns: [rowColumns[1], rowColumns[0], ...rowColumns.slice(2)],
      rows: [['3', '9007199254740993', null, '90071992547409.41238533', '8']],
    }),
  }
}

test('row edits reject ambiguous, incomplete, read-only or truncated rows and analytical sorting keys', () => {
  const { columns, result } = context('update')
  const reason = (r = result, c = columns, engine = 'mysql') => editBlock(engine, c, r, 0)
  assert.equal(reason(), '')
  assert.match(reason(result, [{ name: 'title' }]), /主键/)
  assert.match(reason({ ...result, truncated: true }), /截断/)
  assert.match(reason({ ...result, readOnly: true }), /只读/)
  assert.match(reason({ ...result, rows: [[null, ...result.rows[0].slice(1)]] }), /NULL/)
  assert.match(reason({ ...result, columns: [{ name: 'missing' }, ...result.columns.slice(1)] }), /完整/)
  assert.match(reason({ ...result, columns: [...result.columns, result.columns[0]], rows: [[...result.rows[0], '3']] }), /完整/)
  for (const engine of ['doris', 'starrocks', 'clickhouse']) assert.match(reason(result, columns, engine), /唯一/)
})

test('update parameterizes user text and checks full original row including NULL and composite PK', () => {
  const update = context('update')
  const fields = fieldsFor(update)
  const text = "x'; DROP TABLE books; --"
  assert.throws(() => editRequest(update, fields), /未修改/)
  fields[2].kind = 'value'
  fields[2].text = text
  fields[4].text = '0'
  const request = editRequest(update, fields)
  assert.equal(request.action, 'query')
  assert.equal(request.sql, 'UPDATE `shop`.`books` SET `title` = ? WHERE `tenant` = ? AND `id` = ? AND `title` IS NULL AND `total` = ? AND `rank` = ?')
  assert.deepEqual(request.params, [text, '9007199254740993', '3', '90071992547409.41238533', '8'])
  assert.deepEqual(request.paramTypes, ['VARCHAR', 'BIGINT', 'INTEGER', 'DECIMAL', 'INTEGER'])
  const remove = context('delete')
  const deletion = editRequest(remove, fieldsFor(remove))
  assert.match(deletion.sql, /^DELETE FROM `shop`\.`books` WHERE/)
  assert.deepEqual(deletion.params, request.params.slice(1))
})

test('insert and duplicate omit generated/default fields and distinguish SQL NULL from empty strings', () => {
  const insert = context('insert', 'doris')
  insert.result.rows = []
  const fields = fieldsFor(insert)
  fields[0].text = '9007199254740993'
  fields[3].text = '12345.00000001'
  const request = editRequest(insert, fields)
  assert.equal(request.action, 'batch')
  assert.equal(request.sql, 'INSERT INTO `shop`.`books` (`tenant`, `title`, `total`) VALUES (?, ?, ?)')
  assert.deepEqual(request.batch, [['9007199254740993', null, '12345.00000001']])
  const copy = context('duplicate')
  const copyFields = fieldsFor(copy)
  copyFields[2].kind = 'value'
  const duplicate = editRequest(copy, copyFields)
  assert.deepEqual(duplicate.params, ['9007199254740993', '', '90071992547409.41238533'])
  assert.ok(!duplicate.sql.includes('rank') && !duplicate.sql.includes('id'))
  copy.result.truncated = true
  assert.throws(() => editRequest(copy, copyFields), /不完整/)
})

test('row validation preserves 64-bit precision and rejects malformed binary, boolean, JSON and null values', () => {
  const invalid = (type, text, kind = 'value') => validateField('mysql', { column: { type }, text, kind })
  assert.match(invalid('BINARY', '0x1'), /十六进制/)
  assert.equal(invalid('VARBINARY(16)', '0Xab86'), '')
  assert.equal(invalid('BIGINT UNSIGNED', '18446744073709551615'), '')
  assert.match(invalid('INTEGER', '1.5'), /整数/)
  assert.match(invalid('INTEGER', '1', 'null'), /NULL/)
  assert.match(invalid('BOOLEAN', '2'), /布尔值/)
  assert.match(invalid('JSON', 'NaN'), /JSON/)
  assert.equal(paramType({ type: 'timestamp' }, 'sqlserver'), 'BINARY')
  assert.equal(paramType({ type: 'timestamp' }, 'mysql'), 'TIMESTAMP')
  assert.equal(paramType({ type: 'Nullable(Decimal(38, 9))' }, 'clickhouse'), 'DECIMAL')
  assert.equal(paramType({ type: 'DecimalV3(22, 5)' }, 'doris'), 'DECIMAL')
  assert.equal(validateField('opengauss', { column: { type: 'timestamp' }, text: '2025-02-01', kind: 'value' }), '')
})

const exportOptions = { format: 'csv', delimiter: ',', protect: true, header: true }
const selection = { columns: ['id'], rows: [['5']] }
test('page and selection exports use in-memory values and never rerun SQL', () => {
  const page = response({ rows: [['1'], ['2']] })
  const plan = (range, opt = exportOptions) => exportRequest('a', 'mysql', table, 'SELECT * FROM books WHERE id > 2', page, selection, opt, range, false)
  assert.deepEqual(plan('page').rows, page.rows)
  assert.equal(plan('page').sql, '')
  assert.deepEqual(plan('selection').rows, selection.rows)
  assert.throws(() => plan('table'), /确认/)
  assert.throws(() => plan('query'), /确认/)
  page.columns.push({ name: 'id' })
  assert.throws(() => plan('page', { ...exportOptions, format: 'json' }), /重复/)
  page.truncated = true
  assert.throws(() => plan('selection'), /截断/)
})
test('whole exports require a single SELECT, preserve filters and distinguish a full table', () => {
  assert.equal(replaySQL('mysql', 'UPDATE books SET title=1'), '')
  assert.equal(replaySQL('mysql', 'SELECT 1; DELETE FROM books'), '')
  assert.equal(replaySQL('mysql', 'SELECT id INTO NEW_TABLE FROM demo'), '')
  assert.equal(replaySQL('mysql', 'select * from books FOR UPDATE'), '')
  const sql = 'select\n* FROM books WHERE id=88 LIMIT 10;'
  const build = range => exportRequest('a', 'mysql', table, sql, response(), selection, exportOptions, range, true)
  assert.equal(build('query').sql, 'SELECT * FROM books WHERE id=88 LIMIT 10')
  assert.equal(build('table').sql, 'SELECT * FROM `shop`.`books`')
  assert.deepEqual(build('table').rows, [])
  assert.deepEqual(build('query').columns, [])
})
test('import mapping flags conflicting targets, generated columns, invalid values and skipped non-null fields', () => {
  const report = inspectMapping('mysql', rowColumns,
    ['title', 'title', 'id', 'rank', ''], [['title', '', 'xyz', '9', '13']])
  assert.equal(report.errors.size, 4)
  assert.equal(report.skipped, 1)
  assert.match(report.errors.get(0), /重复/)
  assert.match(report.errors.get(1), /重复/)
  assert.match(report.errors.get(2), /整数/)
  assert.match(report.errors.get(3), /生成列/)
  assert.deepEqual(report.missing, ['tenant', 'total'])
  const valid = inspectMapping('mysql', rowColumns, ['tenant', 'total', 'title'], [['1', '99.99012', null]])
  assert.equal(valid.errors.size, 0)
  assert.equal(valid.missing.length, 0)
  assert.equal(importPolicy('sqlite', false), 'atomic')
  assert.equal(importPolicy('opengauss', true), 'current')
  for (const engine of ['doris', 'starrocks', 'clickhouse']) assert.equal(importPolicy(engine, false), 'direct')
})

function atMark(marked, engine = 'mysql') {
  const state = EditorState.create({ doc: marked.replace('|', ''), extensions: [parserFor(engine).extension] })
  return new CompletionContext(state, marked.indexOf('|'), true)
}
test('SQL completion supplies joined columns, keeps ambiguous names scoped, and ignores comments and literals', async () => {
  const tables = [table, { ...table, name: 'authors' }]
  const described = []
  const hints = metadataSource('mysql', {
    tables: () => tables, describe: async refs => {
      described.push(...refs)
      return new Map(refs.map(t => [objectKey(t), [
        { name: 'id', type: 'BIGINT' }, { name: t.name === 'books' ? 'title' : 'pen_name', type: 'TEXT' },
      ]]))
    },
  })
  for (const text of ["SELECT 'sel|' FROM books", '-- SELECT | FROM books', 'SELECT /* title| */ 1', 'SELECT "text|" FROM books'])
    assert.equal(await hints(atMark(text)), null)
  assert.equal(described.length, 0)
  const from = ' FROM `shop`.`books` b JOIN authors AS a ON b.author_id = a.id'
  const all = await hints(atMark('SELECT |' + from))
  assert.ok(all.options.some(o => o.label === 'title'))
  assert.ok(all.options.some(o => o.label === 'pen_name'))
  assert.ok(!all.options.some(o => o.label === 'id'))
  const named = await hints(atMark('SELECT a.|' + from))
  assert.deepEqual(named.options.map(o => o.label), ['id', 'pen_name'])
  assert.equal(named.options[1].apply, '`pen_name`')
})
test('qualified completion queries the typed namespace and replaces a partial quoted identifier exactly once', async () => {
  const tables = [table]
  const calls = []
  const hints = metadataSource('mysql', {
    tables: () => tables, lookup: async path => { calls.push(path); return [{ ...table, catalog: 'logs.db', name: 'events' }] },
  })
  const empty = await hints(atMark('SELECT * FROM `logs.db`.|'))
  assert.deepEqual(calls[0], ['logs.db', ''])
  assert.equal(empty.options[0].apply, '`events`')
  const context = atMark('SELECT * FROM `logs.db`.`ev|` LIMIT 2')
  const partial = await hints(context)
  assert.deepEqual(calls[1], ['logs.db', 'ev'])
  const completed = context.state.doc.replace(partial.from, partial.to, EditorState.create({ doc: partial.options[0].apply }).doc)
  assert.equal(completed.toString(), 'SELECT * FROM `logs.db`.`events` LIMIT 2')
})
test('changing the explorer scope does not redirect unqualified SQL metadata to another database', async () => {
  const tables = [{ ...table, catalog: 'analytics' }]
  const hints = metadataSource('mysql', {
    tables: () => tables, connection: () => ({ catalog: 'shop', schema: '' }),
    lookup: async path => { assert.deepEqual(path, ['shop', 'books']); return [table] },
    describe: async refs => new Map(refs.map(t => [objectKey(t), [{ name: t.catalog + '_id', type: 'BIGINT' }]])),
  })
  const columns = await hints(atMark('SELECT b.| FROM books b'))
  assert.deepEqual(columns.options.map(o => o.label), ['shop_id'])
})

test('query history records the database and transaction active before each statement', async t => {
  let catalog = 'shop'
  const ws = open(t, async (_, req) => {
    if (req.sql === 'USE reports') catalog = 'reports'
    return response({ inTransaction: true, catalog })
  })
  const sql = ws.tab.value
  await ws.transaction('begin')
  await ws.execute(sql, splitSQL('USE reports; SELECT 1;'), 'script')
  assert.equal(ws.history.value[0].scope, 'reports')
  assert.equal(ws.history.value[1].scope, 'shop')
  assert.ok(ws.history.value.every(item => item.inTransaction))
  const restored = ws.newTab('query', 'SELECT 2', undefined, '原库', 'shop')
  assert.equal(restored.origin, 'shop')
  assert.equal(ws.session.connection.catalog, 'reports')
  assert.equal(ws.session.transaction, true)
})

test('completion resolves quoted table aliases and column insertion across supported dialect families', async () => {
  for (const [engine, schema, name, quoted] of [
    ['opengauss', 'biz', 'sales', '"客群"'], ['kingbase', 'biz', 'sales', '"客群"'],
    ['oracle', 'OPS', 'SALES', '"客群"'], ['h2', 'PUBLIC', 'SALES', '"客群"'],
    ['sqlserver', 'dbo', 'sales', '[客群]'], ['doris', '', 'sales', '`客群`'],
    ['starrocks', '', 'sales', '`客群`'], ['sqlite', '', 'sales', '`客群`'],
  ]) {
    const t = { ...table, name, schema }
    const tables = [t]
    const completions = metadataSource(engine, {
      tables: () => tables,
      describe: async () => new Map([[objectKey(t), [{ name: '客群', type: 'TEXT' }]]]),
    })
    const context = atMark('SELECT x.| FROM ' + name + ' x', engine)
    const columns = await completions(context)
    assert.equal(columns?.options[0]?.apply, quoted, engine)
  }
})
test('a slow statement stays on its original tab and rollback invalidates cursors across tabs', async t => {
  let finish
  const sent = []
  const ws = open(t, async (_, req) => {
    sent.push(req.sql || req.action)
    if (req.sql === 'SELECT 1') await new Promise(resolve => { finish = resolve })
    return response({ inTransaction: req.action !== 'rollback', cursor: req.sql || '', more: !!req.sql })
  })
  const first = ws.tab.value
  await ws.transaction('begin')
  const pending = ws.execute(first, splitSQL('SELECT 1'), 'statement')
  await nextTick()
  const second = ws.newTab('query', 'SELECT 2')
  await ws.execute(second, splitSQL('SELECT 2'), 'statement')
  assert.deepEqual(sent, ['begin', 'SELECT 1'])
  finish()
  await pending
  assert.equal(ws.tab.value.id, second.id)
  assert.equal(second.results.length, 0)
  assert.equal(first.results[0].cursor, 'SELECT 1')
  await ws.execute(second, splitSQL('SELECT 2'), 'statement')
  assert.equal(second.results[0].cursor, 'SELECT 2')
  await ws.transaction('rollback')
  assert.deepEqual(sent, ['begin', 'SELECT 1', 'SELECT 2', 'rollback'])
  assert.deepEqual([first, second].map(tab => tab.results[0].cursor), ['', ''])
  assert.equal(ws.session.transaction, false)
})
test('history is connection-local and bounded even when a script emits over a hundred results', async t => {
  const ws = open(t, async () => response())
  const script = Array.from({ length: 112 }, (_, i) => 'SELECT ' + i).join(';')
  await ws.execute(ws.tab.value, splitSQL(script), 'script')
  assert.equal(ws.history.value.length, 100)
  assert.equal(ws.history.value[0].sql, 'SELECT 111')
  assert.equal(ws.history.value.at(-1).sql, 'SELECT 12')
  assert.equal(ws.tab.value.results.length, 32)
  const other = open(t, async () => response())
  assert.equal(other.history.value.length, 0)
})

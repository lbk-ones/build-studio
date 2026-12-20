import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'
import { effectScope, h, nextTick, reactive } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { CompletionContext, snippet } from '@codemirror/autocomplete'
import { keywordCompletionSource } from '@codemirror/lang-sql'
import { EditorState } from '@codemirror/state'
import { dialect, objectKey, sqlEngine } from '../src/database/dialect.ts'
import { engineNames } from '../src/database/connection.ts'
import { appendPage, makeResult, trimResults } from '../src/database/paging.ts'
import { splitSQL } from '../src/database/sqlScript.ts'

// Load the real composable without starting Wails or opening any network port.
const server = await createServer({
  root: fileURLToPath(new URL('../', import.meta.url)), configFile: false, logLevel: 'silent',
  ssr: { noExternal: ['@wailsio/runtime'] },
  server: { middlewareMode: true, hmr: false, watch: null }, optimizeDeps: { noDiscovery: true },
  plugins: [{
    name: 'test-agent-database', enforce: 'pre',
    resolveId(id) {
      if (id === './api' || id === 'mock:api') return '\0mock:api'
      if (id === '../studio') return '\0mock:studio'
      if (id === '@wailsio/runtime') return '\0mock:runtime'
    },
    load(id) {
      if (id === '\0mock:api') return 'export const db = {}; export class DatabaseError extends Error {}'
      if (id === '\0mock:runtime') return 'export const Events = {}'
      if (id === '\0mock:studio') return 'export const api = {}, useStudio = () => ({}), copyText = () => {}, formatBytes = String;' +
        'export function errorText(error) { return error.message }'
    },
  }, vue({ template: { compilerOptions: { isCustomElement: tag => tag === 'el-button' } } })],
})
after(() => server.close())
const { useWorkspace } = await server.ssrLoadModule('/src/database/workspace.ts')
const { metadataSource, parserFor, irisCompletion } = await server.ssrLoadModule('/src/database/sqlCompletion.ts')
const { templatesFor } = await server.ssrLoadModule('/src/database/sqlTemplates.ts')
const { formatSQL, compatibleFormat } = await server.ssrLoadModule('/src/database/sqlFormat.ts')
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

test('PostgreSQL table browsing delegates paging to the Agent and keeps the exact SELECT for export', async t => {
  const requests = []
  const books = { ...table, schema: 'biz', name: 'Book"List' }
  const target = { catalog: 'shop', schema: 'biz', table: books.name, objectType: 'TABLE' }
  const sql = 'SELECT * FROM "biz"."Book""List"'
  const columns = [{ name: 'id', type: 'INTEGER', primaryKey: true }]
  const ws = open(t, async (_, req) => {
    requests.push(req)
    if (req.action === 'browse') return response({ columns, rows: [['1'], ['2']], more: true, cursor: 'pg-page' })
    if (req.action === 'fetch') return response({ columns, rows: [['3']], more: false })
    return response({ columns })
  })
  ws.session.profile.engine = 'postgresql'
  ws.pageSize.value = 1000
  ws.timeout.value = 120
  await ws.openObject(books, 'data')
  assert.deepEqual(requests, [
    { action: 'describe', ...target },
    { action: 'browse', ...target, sql, limit: 1000, timeout: 120 },
  ])
  const tab = ws.tab.value
  tab.filter = "payload ? 'key;1' /* ; */ AND id > 0 -- bound"
  tab.order = '"name" DESC NULLS LAST -- ties'
  await ws.browse(tab)
  const filtered = sql + '\nWHERE ' + tab.filter + '\nORDER BY ' + tab.order
  assert.deepEqual(requests.slice(2), [
    { action: 'release', cursor: 'pg-page' },
    { action: 'browse', ...target, sql: filtered, limit: 1000, timeout: 120 },
  ])
  assert.equal(tab.sql, filtered)
  assert.equal(ws.result.value.sql, filtered)
  assert.equal(ws.history.value.length, 0)
  tab.filter = 'id = 9' // A draft must not change an existing result or export.
  await ws.flip(1)
  assert.deepEqual(requests[4], { action: 'fetch', cursor: 'pg-page', limit: 1000, timeout: 120 })
  assert.equal(ws.page.value.number, 2)
  assert.equal(ws.result.value.cursor, '')
  await ws.flip(-1)
  assert.equal(ws.page.value.number, 1)
  await ws.flip(1)
  await ws.flip(1)
  assert.equal(requests.length, 5)
  const plan = range => exportRequest('a', 'postgresql', books, ws.result.value.sql, ws.page.value.response,
    selection, exportOptions, range, true)
  assert.equal(plan('query').sql, filtered)
  assert.equal(plan('table').sql, sql)
  assert.deepEqual(plan('page').rows, [['3']])
  assert.equal(plan('page').sql, '')
  await ws.browse(tab)
  assert.equal(ws.page.value.number, 1)
  assert.equal(requests.at(-1).action, 'browse')
  ws.closeTab(tab)
  await ws.metadata({ action: 'tables' })
  assert.deepEqual(requests.at(-2), { action: 'release', cursor: 'pg-page' })
})

test('PostgreSQL keyless tables and views show the Agent preview warning without an unbounded retry', async t => {
  const { default: ResultPane } = await server.ssrLoadModule('/src/database/ResultPane.vue')
  const message = '当前对象没有主键，请开启事务查看其余行'
  for (const type of ['TABLE', 'VIEW', 'MATERIALIZED VIEW']) {
    const sent = []
    const ws = open(t, async (_, req) => {
      sent.push(req)
      if (type === 'VIEW' && req.action === 'describe') throw new Error('metadata unavailable')
      return response({ columns: [{ name: 'id', type: 'INTEGER' }], message, more: false })
    })
    ws.session.profile.engine = 'postgresql'
    await ws.openObject({ ...table, schema: 'public', type }, 'data')
    await ws.flip(1)
    assert.deepEqual(sent.map(r => r.action), ['describe', 'browse'])
    assert.equal(sent[1].objectType, type)
    assert.equal(sent[1].sql, 'SELECT * FROM "public"."books"')
    const html = await renderToString(h(ResultPane, {
      session: ws.session, tab: ws.tab.value, busy: false, gridBusy: false, fullscreen: false, collapsed: false,
    }))
    assert.ok(html.includes(message))
    assert.match(html, /aria-label="下一页" disabled/)
    if (type !== 'TABLE') assert.doesNotMatch(html, /aria-label="编辑行"/)
  }
})

test('PostgreSQL transaction and expiry invalidate browse cursors without changing manual SQL or other engines', async t => {
  let transaction = false
  const sent = []
  const ws = open(t, async (_, req) => {
    sent.push(req)
    if (req.action === 'begin') transaction = true
    if (req.action === 'rollback') transaction = false
    return response({ inTransaction: transaction, cursor: req.sql ? 'live' : '', more: !!req.sql })
  })
  ws.session.profile.engine = 'postgresql'
  const manual = 'SELECT * FROM "books"'
  await ws.execute(ws.tab.value, splitSQL(manual, 'postgresql'), 'statement')
  assert.deepEqual(sent[0], { action: 'query', sql: manual, limit: 200, timeout: 60 })
  await ws.openObject(table, 'data')
  assert.equal(sent.at(-1).action, 'browse')
  await ws.transaction('begin')
  await ws.flip(1)
  assert.equal(sent.at(-1).action, 'begin')
  assert.equal(ws.page.value.response.more, false)
  await ws.browse(ws.tab.value)
  assert.deepEqual(sent.at(-1), sent[0])
  await ws.transaction('rollback')
  assert.equal(ws.result.value.cursor, '')
  await ws.browse(ws.tab.value)
  assert.equal(sent.at(-1).action, 'browse')
  assert.deepEqual(ws.history.value.map(log => log.sql), [manual])
  ws.session.expired = true
  await nextTick()
  assert.equal(ws.result.value.cursor, '')
  assert.equal(ws.page.value.response.more, false)
  ws.session.connection = response({ sessionId: 'reconnected' })
  ws.session.expired = false
  await nextTick()
  await ws.flip(1)
  assert.equal(sent.at(-1).action, 'browse')
  for (const engine of ['mysql', 'opengauss', 'gaussdb', 'kingbase']) {
    const ordinary = open(t, async (_, req) => { sent.push(req); return response() })
    ordinary.session.profile.engine = engine
    await ordinary.openObject(table, 'data')
    assert.equal(sent.at(-1).action, 'query', engine)
  }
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

test('reactive openGauss sessions route browsing, completion, row edits and export through the active database mode', async t => {
  const { default: ResultPane } = await server.ssrLoadModule('/src/database/ResultPane.vue')
  const books = { ...table, schema: 'biz' }
  const columns = [{ name: 'id', type: 'INTEGER', primaryKey: true }, { name: 'name', type: 'VARCHAR' }]
  for (const engine of ['opengauss', 'gaussdb']) {
    const sent = []
    const ws = open(t, async (_, req) => {
      sent.push(req)
      // A page can be missing the compatibility field from the open response.
      return response({ schema: 'biz', columns, rows: [['2', 'Alice']] })
    })
    ws.session.profile.engine = engine
    ws.session.connection = response({ schema: 'biz', compatibility: 'B' })
    await ws.openObject(books, 'data')
    assert.equal(ws.session.profile.engine, engine)
    assert.equal(sent.at(-1).sql, 'SELECT * FROM `biz`.`books`')
    const page = ws.page.value.response
    const render = () => renderToString(h(ResultPane, {
      session: ws.session, tab: ws.tab.value, busy: false, gridBusy: false, fullscreen: false, collapsed: false,
    }))
    assert.match(await render(), /aria-label="编辑行"/)
    const b = sqlEngine(engine, page.compatibility)
    assert.equal(b, 'opengauss-b')
    const tables = [books]
    const hints = metadataSource(ws.engine.value, { tables: () => tables, describe: ws.describe })
    const completions = await hints(atMark('SELECT x.| FROM `biz`.`books` x', b))
    assert.deepEqual(completions.options.map(o => o.apply), ['`id`', '`name`'])
    for (const text of ['SELECT "x.|"', "SELECT 'x.|'", 'SELECT 1 # x.|', 'SELECT 1--x.|'])
      assert.equal(await hints(atMark(text, b)), null, text)
    const edit = { mode: 'update', engine: b, table: books, columns, row: 0, result: page }
    const fields = fieldsFor(edit)
    fields[1].text = "O'Connor"
    const request = editRequest(edit, fields)
    assert.equal(request.sql, 'UPDATE `biz`.`books` SET `name` = ? WHERE `id` = ? AND `name` = ?')
    assert.deepEqual(request.params, ["O'Connor", '2', 'Alice'])
    const exported = exportRequest('a', b, books, '', page, selection, exportOptions, 'table', true)
    assert.equal(exported.sql, 'SELECT * FROM `biz`.`books`')
    ws.tab.value.filter = '`name` = "a;b"'
    ws.tab.value.order = '`id` DESC'
    await ws.browse(ws.tab.value)
    assert.equal(sent.at(-1).sql, 'SELECT * FROM `biz`.`books`\nWHERE `name` = "a;b"\nORDER BY `id` DESC')
    ws.session.connection = response({ sessionId: 'new', schema: 'biz', compatibility: 'A' })
    await nextTick()
    assert.equal(ws.engine.value, engine)
    const stale = await render()
    assert.match(stale, /兼容模式已切换/)
    assert.match(stale, /Alice/)
    assert.doesNotMatch(stale, /aria-label="编辑行"|>导入</)
    ws.tab.value.filter = ws.tab.value.order = ''
    await ws.browse(ws.tab.value)
    assert.equal(sent.at(-1).sql, 'SELECT * FROM "biz"."books"')
    assert.match(await render(), /aria-label="编辑行"/)
  }
})

test('PostgreSQL completion distinguishes quoted identifiers and folded bare names', async () => {
  const tables = ['Orders', 'orders'].map(name => ({ ...table, schema: 'public', name }))
  const source = metadataSource('postgresql', {
    tables: () => tables,
    describe: async refs => new Map(refs.map(t => [objectKey(t), [{ name: t.name + '_id', type: 'UUID' }]])),
  })
  for (const [name, expected] of [['"Orders"', 'Orders_id'], ['"orders"', 'orders_id'], ['ORDERS', 'orders_id']]) {
    const context = atMark('SELECT x.| FROM PUBLIC.' + name + ' AS x', 'postgresql')
    assert.equal((await source(context)).options[0].apply, '"' + expected + '"')
  }
})

test('native keyword sources and real CodeMirror snippets across every engine survive formatting and reach the Agent unchanged', async t => {
  const keywords = {
    doris: ['MATERIALIZED', 'BUCKETS', 'DISTRIBUTED', 'DUPLICATE', 'PROPERTIES', 'PARTITIONS', 'MV_INFOS'],
    postgresql: ['JSONB', 'UUID', 'TIMESTAMPTZ', 'RETURNING', 'CONFLICT'],
    opengauss: ['NVL', 'PG_GET_TABLEDEF', 'ORIENTATION', 'DISTRIBUTE'],
    'opengauss-b': ['IFNULL', 'GROUP_CONCAT', 'DUPLICATE', 'AUTO_INCREMENT'],
    starrocks: ['DISTRIBUTED', 'ROLLUP', 'MATERIALIZED', 'BUCKETS'],
    tidb: ['AUTO_RANDOM', 'ADMIN', 'REGIONS', 'CLUSTERED'],
    clickhouse: ['PREWHERE', 'MERGETREE', 'LOWCARDINALITY'],
    hive: ['PARTITIONED', 'TBLPROPERTIES', 'LATERAL', 'EXPLODE', 'STORED'],
    iris: ['TOP', 'IDENTITY', 'IDKEY', 'DATEADD'],
  }
  assert.ok(irisCompletion(atMark('SELECT %I|', 'iris')).options.some(item => item.label === '%ID'))
  assert.ok(irisCompletion(atMark('SELECT $P|', 'iris')).options.some(item => item.label === '$PIECE'))
  const sent = []
  const ws = open(t, async (session, req) => {
    assert.equal(session, 'a')
    if (req.action === 'query') sent.push(req.sql)
    return response()
  })
  for (const engine of [...Object.keys(engineNames), 'opengauss-b']) {
    ws.session.profile.engine = engine === 'opengauss-b' ? 'opengauss' : engine
    ws.session.connection.compatibility = engine === 'opengauss-b' ? 'B' : ''
    const language = dialect(engine).language
    const words = ['SELECT', ...(keywords[engine] ?? [])]
    const parser = parserFor(engine)
    const source = keywordCompletionSource(parser, true)
    const offered = (await source(atMark('SELECT |', engine))).options.map(c => c.label)
    for (const word of words) assert.ok(offered.includes(word), engine + ' ' + word)
    const templates = templatesFor(engine)
    assert.equal(templates.length, new Set(templates.map(t => t.label)).size)
    for (const t of templates) {
      const editor = {
        state: EditorState.create({ extensions: [EditorState.allowMultipleSelections.of(true), parser.extension] }),
        dispatch(transaction) { this.state = transaction.state },
      }
      snippet(t.text)(editor, null, 0, 0)
      const sql = editor.state.doc.toString()
      assert.doesNotMatch(sql, /\$\{|\bBUCKETS\s*\n|replication_num" = ""|query_timeout = \)/)
      const statements = splitSQL(sql, language)
      assert.equal(statements.length, 1, t.label)
      assert.equal(statements[0].write, /^(?:INSERT|UPDATE|CREATE)\s/.test(sql), engine + ' / ' + t.label)
      const formatted = await formatSQL(engine, sql)
      assert.ok(compatibleFormat(engine, sql, formatted), t.label)
      const before = sent.length
      await ws.execute(ws.tab.value, statements, 'statement')
      assert.equal(sent.length, before + 1)
      assert.equal(sent.at(-1), sql.replace(/;$/, ''), engine + ' / ' + t.label)
    }
  }
})

test('format guards protect optimizer hints, variable syntax and routine bodies', async () => {
  const hint = 'SELECT /*+ SET_VAR(query_timeout=60) */ * FROM t'
  assert.equal(compatibleFormat('doris', hint, hint.replace('60', '6')), false)
  assert.equal(compatibleFormat('doris', 'select 5--2;delete from a', 'SELECT 5 - -2; DELETE FROM a'), false)
  const func = "CREATE FUNCTION f() RETURNS INT AS $x$ BEGIN RETURN 5; END; $x$ LANGUAGE plpgsql;"
  assert.equal(compatibleFormat('postgresql', func, func.replace('RETURN 5', 'RETURN 6')), false)
  assert.match(await formatSQL('postgresql', func), /\$x\$ BEGIN RETURN 5; END; \$x\$/)
  assert.equal(compatibleFormat('postgresql', "SELECT 'a'\n'b'", "SELECT 'a' 'b'"), false)
  assert.match(await formatSQL('postgresql', "select a->>'b' as key, id::text from events"), /->> 'b'/)
  const cond = 'CREATE TABLE t(id BIGINT /*T![auto_rand] AUTO_RANDOM(5) */ PRIMARY KEY);'
  assert.match(await formatSQL('tidb', cond), /\/\*T!\[auto_rand\] AUTO_RANDOM\(5\) \*\//)
  assert.equal(compatibleFormat('tidb', cond, cond.replace('AUTO_RANDOM(5)', 'AUTO_RANDOM(6)')), false)
  assert.equal(compatibleFormat('starrocks', hint, hint.replace('SET_VAR', 'REMOVED')), false)
  const ddl = 'CREATE TABLE events(id BIGINT, note STRING COMMENT \'x DISTRIBUTED BY\') ENGINE=OLAP DUPLICATE KEY(id) DISTRIBUTED BY HASH(id) BUCKETS 2 PROPERTIES ("replication_num"="1");'
  for (const engine of ['doris', 'starrocks']) {
    const formatted = await formatSQL(engine, ddl)
    assert.match(formatted, /'x DISTRIBUTED BY'/)
    for (const clause of ['ENGINE', 'DUPLICATE KEY', 'DISTRIBUTED BY', 'PROPERTIES']) assert.ok(formatted.includes('\n' + clause))
  }
  assert.match(await formatSQL('iris', 'select top 10 %ID from SQLUser.t'), /%ID/)
  assert.equal(compatibleFormat('iris', 'SELECT %ID FROM T', 'SELECT % ID FROM T'), false)
  assert.equal(compatibleFormat('hive', "select 'a;b' from events", "select 'ab' from events"), false)
})

test('Hive is append-only with typed batch values and IRIS omits generated identity fields', () => {
  const base = context('insert', 'hive')
  const fields = fieldsFor(base)
  fields[0].text = '1'
  fields[3].text = '5'
  const added = editRequest(base, fields)
  assert.equal(added.action, 'batch')
  assert.deepEqual(added.batch, [['1', null, '5']])
  assert.match(added.sql, /^INSERT INTO `shop`\.`books` /)
  assert.match(editBlock('hive', base.columns, base.result, 0), /不保证唯一/)
  assert.equal(importPolicy('hive', false), 'direct')
  for (const type of ['array<int>', 'map<string,int>', 'struct<x:int>', 'uniontype<int,string>']) {
    assert.match(validateField('hive', { column: { type, nullable: true }, text: '{}', kind: 'value' }), /复杂类型/)
    assert.equal(validateField('hive', { column: { type, nullable: true }, text: '', kind: 'null' }), '')
  }
  const iris = context('duplicate', 'iris')
  iris.table = { ...iris.table, schema: 'SQLUser' }
  const copy = editRequest(iris, fieldsFor(iris))
  assert.match(copy.sql, /^INSERT INTO "SQLUser"\."books" \("tenant", "title", "total"\)/)
  assert.equal(importPolicy('iris', false), 'atomic')
  assert.equal(importPolicy('iris', true), 'current')
})

test('PostgreSQL row edits retain typed parameters, bit strings and text snapshots of JSON and composite values', () => {
  const columns = [
    { name: 'id', type: 'UUID', primaryKey: true }, { name: 'note', type: 'text' },
    { name: 'flags', type: 'bit', jdbcType: -7 }, { name: 'meta', type: 'JSON' },
    { name: 'pair', type: 'pair', jdbcType: 2002 }, { name: 'settings', type: 'jsonb' },
    { name: 'blob', type: 'bytea', jdbcType: -2 }, { name: 'stamp', type: 'timestamptz' },
    { name: 'items', type: '_int4', jdbcType: 2003 },
  ]
  const values = ['77baff90-9c9b-4043-8828-f9986780f5dd', 'a', '01011', '{"x":1}', '(1,2)', '{}', '0x0080', '2026-01-02 12:00:00+08', '{1,2}']
  const edit = { mode: 'update', engine: 'postgresql', table: { ...table, schema: 'app' },
    columns, row: 0, result: response({ columns, rows: [values] }) }
  const fields = fieldsFor(edit)
  fields.forEach(f => assert.equal(validateField('postgresql', f), '', f.column.type))
  fields[1].text = 'b'
  fields[2].text = '00001'
  const update = editRequest(edit, fields)
  assert.match(update.sql, /^UPDATE "app"\."books" SET "note" = \?, "flags" = \? WHERE "id" = \?/)
  assert.match(update.sql, /CAST\("meta" AS TEXT\) = \? AND CAST\("pair" AS TEXT\) = \?/)
  assert.deepEqual(update.params, ['b', '00001', ...values])
  assert.deepEqual(update.paramTypes, ['TEXT', 'BIT', 'UUID', 'TEXT', 'BIT', 'VARCHAR', 'VARCHAR', 'JSONB', 'BINARY', 'TIMESTAMPTZ', '_INT4'])
  assert.match(validateField('postgresql', { ...fields[0], text: 'not-uuid' }), /UUID/)
  assert.match(validateField('postgresql', { ...fields[2], text: 'true' }), /位串/)
  assert.match(validateField('postgresql', { ...fields[7], text: '2026-01-01 00:00:00' }), /时区/)
  assert.equal(importPolicy('postgresql', false), 'atomic')
  edit.table.type = 'MATERIALIZED VIEW'
  assert.throws(() => editRequest({ ...edit, mode: 'insert' }, fields), /基础表/)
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
    ['postgresql', 'biz', 'sales', '"客群"'], ['opengauss', 'biz', 'sales', '"客群"'], ['kingbase', 'biz', 'sales', '"客群"'],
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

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
import { nativeEngine } from '../src/database/engineTemplate.ts'
import { nativeStatement, previewCommand } from '../src/database/nativeCommands.ts'
import { definitionDraft } from '../src/database/objectDefinition.ts'
import { appendPage, makeResult, trimResults } from '../src/database/paging.ts'
import { splitSQL, sqlContext } from '../src/database/sqlScript.ts'
import { objectFolders } from '../src/database/objectFolders.ts'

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
      if (id === '\0mock:api') return 'export const db = {}, localDatabaseID = "local"; export class DatabaseError extends Error {}'
      if (id === '\0mock:runtime') return 'export const Events = {}, Window = {}'
      if (id === '\0mock:studio') return 'export const api = {}, useStudio = () => ({}), copyText = () => {}, formatBytes = String;' +
        'export function errorText(error) { return error.message }'
    },
  }, vue({ template: { compilerOptions: { isCustomElement: tag => tag === 'el-button' } } })],
})
after(() => server.close())
const { useWorkspace, closeTargets, completeColumns, canAutoReconnect } = await server.ssrLoadModule('/src/database/workspace.ts')
const { metadataSource, parserFor, irisCompletion, expandStar, resolveTable } = await server.ssrLoadModule('/src/database/sqlCompletion.ts')
const { templatesFor } = await server.ssrLoadModule('/src/database/sqlTemplates.ts')
const { formatSQL, compatibleFormat } = await server.ssrLoadModule('/src/database/sqlFormat.ts')
const { exportRequest, importPolicy, inspectMapping, replaySQL } = await server.ssrLoadModule('/src/database/transfer.ts')
const { editBlock, editRequest, fieldHint, fieldsFor, locked, paramType, validateField } = await server.ssrLoadModule('/src/database/gridEdit.ts')
const { db, DatabaseError } = await server.ssrLoadModule('mock:api')

test('two-part table references respect the current catalog even when another catalog was loaded first', async () => {
  for (const engine of ['duckdb', 'trino', 'sqlserver']) {
    const current = { catalog: 'db.1', schema: 'a.b', name: 'n%_."x', type: 'TABLE' }
    const other = { ...current, catalog: 'db.2' }
    const hints = { connection: () => current, tables: () => [other, current] }
    assert.equal(await resolveTable(engine, hints, [current.schema, current.name]), current)
    assert.equal(await resolveTable(engine, hints, [other.catalog, other.schema, other.name]), other)
  }
})

test('the two title bars share one pin state and only reflect successful native changes', async () => {
  const { Window } = await server.ssrLoadModule('@wailsio/runtime')
  const { togglePin, pinned, pinPending } = await server.ssrLoadModule('/src/windowControls.ts')
  const { default: WindowPin } = await server.ssrLoadModule('/src/components/WindowPin.vue')
  const calls = []
  const first = Promise.withResolvers()
  Window.SetAlwaysOnTop = next => { calls.push(next); return first.promise }
  const request = togglePin()
  assert.equal(pinPending.value, true)
  await togglePin()
  assert.deepEqual(calls, [true])
  assert.equal(pinned.value, false)
  first.resolve()
  await request
  assert.equal(pinPending.value, false)
  assert.match(await renderToString(h(WindowPin)), /aria-label="取消置顶" aria-pressed="true"/)
  Window.SetAlwaysOnTop = async () => { throw Error('unavailable') }
  await assert.rejects(togglePin(), /unavailable/)
  assert.equal(pinned.value, true)
  assert.equal(pinPending.value, false)
  Window.SetAlwaysOnTop = async next => { calls.push(next) }
  await togglePin()
  assert.deepEqual(calls, [true, false])
  assert.match(await renderToString(h(WindowPin)), /aria-label="窗口置顶" aria-pressed="false"/)
})

test('database window follows drag-to-restore and can maximise again even with a late resize response', async () => {
  const { Window } = await server.ssrLoadModule('@wailsio/runtime')
  const { maximised, windowState, toggleMaximise } = await server.ssrLoadModule('/src/windowControls.ts')
  let native = true
  Window.IsMaximised = async () => native
  Window.ToggleMaximise = async () => { native = !native }
  await windowState()
  assert.equal(maximised.value, true)
  native = false
  await windowState()
  assert.equal(maximised.value, false)
  let resolve
  Window.IsMaximised = () => new Promise(done => { resolve = done })
  const stale = windowState()
  Window.IsMaximised = async () => native
  await toggleMaximise()
  resolve(false)
  await stale
  assert.equal(maximised.value, true)
  await toggleMaximise()
  assert.equal(maximised.value, false)
})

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

function pooled(t, run, maxConnections = 5) {
  const ws = open(t, run, () => assert.fail('pooled cancel must target an operation ID'))
  Object.assign(ws.session.connection, { pooled: true, maxConnections })
  return ws
}

test('native creation checks the selected database and retains the current query and result tabs', async t => {
  const sent = []
  let duplicate = false
  const ws = pooled(t, async (id, req) => {
    assert.equal(id, 'a')
    sent.push(req)
    return response({ objects: duplicate ? [{ name: 'logs' }] : [] })
  }, 1)
  ws.session.profile.engine = 'mongodb'
  ws.session.connection.metadata = { kinds: ['COLLECTION'] }
  const target = { engine: 'mongodb', sessionId: 'a', catalog: 'other', name: 'logs', options: '' }
  const current = ws.tab.value
  const revision = ws.objectsRevision.value
  await ws.createNative(target)
  assert.deepEqual(sent.map(r => [r.action, r.objectType, r.catalog, r.table]), [
    ['objects', 'COLLECTION', 'other', 'logs'], ['query', undefined, undefined, undefined],
  ])
  assert.deepEqual(JSON.parse(sent[1].sql), { create: 'logs', $db: 'other' })
  assert.equal(ws.history.value[0].sql, sent[1].sql)
  assert.equal(ws.history.value[0].scope, 'other')
  assert.equal(ws.tab.value, current)
  assert.equal(ws.objectsRevision.value, revision)
  duplicate = true
  await assert.rejects(ws.createNative(target), /已存在/)
  assert.equal(sent.length, 3)
  assert.equal(sent[2].action, 'objects')
  await assert.rejects(ws.createNative({ ...target, sessionId: 'old' }), /连接已变化/)
  ws.session.profile.readOnly = true
  await assert.rejects(ws.createNative(target), /只读/)
  ws.session.profile.readOnly = false
  ws.session.connection.readOnly = true
  await assert.rejects(ws.createNative(target), /只读/)
  assert.equal(sent.length, 3)
})

test('native creation does not retry or report success on server errors', async t => {
  const calls = []
  const ws = open(t, async (_, req) => {
    calls.push(req)
    throw Object.assign(new DatabaseError('resource_already_exists_exception'), { result: response() })
  })
  ws.session.profile.engine = 'elasticsearch'
  ws.session.connection.metadata = { kinds: ['ES INDEX'] }
  const op = { engine: 'elasticsearch', sessionId: 'a', catalog: '', name: 'books', options: '' }
  await assert.rejects(ws.createNative(op), /already_exists/)
  assert.equal(calls.length, 1)
  assert.equal(calls[0].sql, 'PUT /books\n{}')
  assert.match(ws.history.value[0].error, /already_exists/)
  assert.equal(ws.session.busy, '')
  ws.session.connection.metadata.kinds = []
  await assert.rejects(ws.createNative(op), /不支持/)
  assert.equal(calls.length, 1)
})

test('pooled reads, browsing and metadata run concurrently, cancellation targets only one operation', async t => {
  const requests = []
  const pending = new Map()
  const ws = pooled(t, async (_, req) => {
    requests.push(req)
    if (req.action === 'cancelOperation') {
      pending.get(req.operationId)(response({ rows: [['cancelled']] }))
      return response()
    }
    if (req.action === 'query') return await new Promise(resolve => { pending.set(req.operationId, resolve) })
    return response()
  })
  const first = ws.tab.value
  const a = ws.execute(first, splitSQL('select 1'), 'statement')
  const second = ws.newTab('query')
  assert.equal(ws.busy.value, false)
  const b = ws.execute(second, splitSQL('select 2'), 'statement')
  await ws.openObject(table, 'data')
  await ws.metadata({ action: 'tables' })
  assert.deepEqual(requests.map(r => r.lane), ['read:1', 'read:2', 'meta', 'read:3', 'meta'])
  assert.equal(ws.jobs.size, 2)
  assert.equal(ws.busy.value, false)
  assert.equal(new Set(requests.map(r => r.operationId)).size, 5)
  assert.ok(requests.every(r => /^[a-f0-9]{32}$/.test(r.operationId)))
  await ws.activateTab(first)
  assert.equal(ws.busy.value, true)
  await ws.stop()
  await a
  assert.equal(requests.at(-1).operationId, requests[0].operationId)
  assert.match(first.notice, /停止/)
  assert.ok(ws.session.busy)
  pending.get(requests[1].operationId)(response({ rows: [['second']] }))
  await b
  assert.equal(ws.session.busy, '')
  assert.equal(first.results[0].pages[0].response.rows[0][0], 'cancelled')
  assert.equal(second.results[0].pages[0].response.rows[0][0], 'second')
})

test('independent and shared transactions keep their own cursors across tabs and metadata reads', async t => {
  const requests = []
  const tx = new Set()
  const ws = pooled(t, async (_, req) => {
    requests.push(req)
    if (req.action === 'begin') tx.add(req.lane)
    if (['commit','rollback'].includes(req.action)) tx.delete(req.lane)
    const page = req.action === 'query' ? { cursor: 'c-' + req.lane, more: true } : {}
    return response({ inTransaction: tx.has(req.lane), ...page })
  })
  const first = ws.tab.value
  await ws.execute(first, splitSQL('SELECT 1'), 'statement')
  const independent = ws.newTab('query')
  ws.changeMode(independent, 'independent')
  await ws.transaction('begin')
  await ws.execute(independent, splitSQL('SELECT 2'), 'statement')
  assert.equal(ws.inTransaction.value, true)
  assert.equal(ws.session.independentTransaction, true)
  assert.equal(ws.session.transaction, false)
  ws.changeMode(independent, 'shared')
  ws.closeTab(independent)
  assert.equal(independent.mode, 'independent')
  assert.equal(ws.tab.value, independent)

  const shared = ws.newTab('query')
  await ws.transaction('begin')
  await ws.execute(shared, splitSQL('SELECT 3'), 'statement')
  await ws.metadata({ action: 'tables' })
  assert.equal(ws.session.transaction, true)
  assert.equal(shared.results[0].cursor, 'c-')
  await ws.transaction('rollback')
  assert.equal(ws.session.transaction, false)
  assert.equal(shared.results[0].cursor, '')
  assert.equal(independent.results[0].cursor, 'c-pin:2')
  assert.equal(first.results[0].cursor, 'c-read:1')
  await ws.activateTab(independent)
  await ws.flip(1)
  assert.equal(requests.at(-1).action, 'fetch')
  assert.equal(requests.at(-1).cursor, 'c-pin:2')
  assert.equal(requests.at(-1).lane, 'pin:2')
  await ws.transaction('commit')
  assert.equal(ws.session.independentTransaction, false)
  ws.closeTab(independent)
  assert.equal(requests.at(-1).action, 'releaseLane')
  assert.equal(requests.at(-1).lane, 'pin:2')
  assert.equal(first.results[0].cursor, 'c-read:1')
})

test('a lost transaction never silently becomes autocommit or replays a write', async t => {
  const calls = []
  const ws = pooled(t, async (_, req) => {
    calls.push(req)
    if (req.action === 'begin') return response({ inTransaction: true })
    if (req.action === 'query') {
      throw Object.assign(new DatabaseError('transaction disconnected'), { result: response({ lost: true, transactionLost: true }) })
    }
    return response()
  })
  await ws.transaction('begin')
  await ws.execute(ws.tab.value, splitSQL('UPDATE books SET id = 2; DELETE FROM books'), 'script')
  assert.equal(ws.session.transaction, true)
  assert.equal(ws.transactionLost.value, true)
  await ws.transaction('commit')
  await ws.execute(ws.tab.value, splitSQL('SELECT 2'), 'statement')
  assert.deepEqual(calls.map(q => q.action), ['begin', 'query'])
  await ws.resetLane()
  assert.equal(ws.session.transaction, false)
  assert.equal(ws.transactionLost.value, false)
  assert.deepEqual(calls.map(q => q.action), ['begin', 'query', 'resetLane'])
})

test('pinned context and pooled reads never overwrite shared context, SET keeps subsequent reads on main', async t => {
  const requests = []
  const ws = pooled(t, async (_, req) => {
    requests.push(req)
    return response({ catalog: req.lane ? 'private' : 'shared' })
  })
  const pin = ws.tab.value
  ws.changeMode(pin, 'independent')
  await ws.execute(pin, splitSQL('USE private; SELECT 1;'), 'script')
  assert.equal(ws.contextFor(pin).catalog, 'private')
  assert.equal(ws.session.connection.catalog, 'shop')
  const main = ws.newTab('query')
  await ws.execute(main, splitSQL('SET foo = 1'), 'statement')
  await ws.execute(main, splitSQL('SELECT 2'), 'statement')
  assert.deepEqual(requests.map(r => r.lane), ['pin:1', 'pin:1', '', ''])
  assert.equal(ws.session.connection.catalog, 'shared')
  assert.equal(requests[2].sticky, true)
  ws.session.expired = true
  assert.equal(canAutoReconnect(ws.session), false)
})

test('losing a pooled worker only invalidates its own cursors and retains every cached page', async t => {
  const ws = pooled(t, async (_, req) => {
    if (req.sql === 'SELECT 3') throw Object.assign(new DatabaseError('lost worker'), {
      result: response({ lost: true, invalidCursors: ['c-read:1'] }),
    })
    return response({ cursor: 'c-' + req.lane, more: true })
  })
  const a = ws.tab.value
  await ws.execute(a, splitSQL('SELECT 1'), 'statement')
  const b = ws.newTab('query')
  await ws.execute(b, splitSQL('SELECT 2'), 'statement')
  await ws.execute(ws.newTab('query'), splitSQL('SELECT 3'), 'statement')
  assert.equal(a.results[0].cursor, '')
  assert.equal(a.results[0].pages.length, 1)
  assert.equal(a.results[0].pages[0].response.more, false)
  assert.equal(b.results[0].cursor, 'c-read:2')
  assert.equal(ws.transactionLost.value, false)
})

test('a catalog switch refreshes the namespace even if the database name stays the same', async t => {
  const metadata = { kinds: ['TABLE'], namespaces: [
    { kind: 'CATALOG', field: 'context', name: 'lake' },
    { kind: 'DATABASE', field: 'catalog', selectable: true },
  ] }
  const ws = open(t, async () => response({ catalog: 'shop', metadata }))
  ws.session.profile.engine = 'doris'
  const revision = ws.objectsRevision.value
  await ws.execute(ws.tab.value, splitSQL('SWITCH lake'), 'statement')
  assert.equal(ws.session.connection.metadata.namespaces[0].name, 'lake')
  assert.ok(ws.objectsRevision.value > revision)
})

test('sticky contexts require acknowledgement on loss and reset to the original database', async t => {
  const ws = pooled(t, async (_, req) => {
    if (req.action === 'resetLane') return response()
    if (req.sql === 'USE other') return response({ catalog: 'other' })
    throw Object.assign(new DatabaseError('lost sticky worker'), {
      result: response({ lost: true, resetRequired: true }),
    })
  })
  await ws.execute(ws.tab.value, splitSQL('USE other'), 'statement')
  assert.equal(ws.session.connection.catalog, 'other')
  await ws.execute(ws.tab.value, splitSQL('SELECT 1'), 'statement')
  assert.equal(ws.transactionLost.value, true)
  await ws.resetLane()
  assert.equal(ws.session.connection.catalog, 'shop')
})

test('reconnect guard excludes lost transactions, unconfirmed writes and disabled profiles', async t => {
  let release
  const ws = pooled(t, async () => await new Promise(resolve => { release = resolve }))
  const { session } = ws
  const run = ws.execute(ws.tab.value, splitSQL('UPDATE books SET id = 1'), 'statement')
  session.expired = true
  release(response())
  await run
  assert.equal(session.unconfirmed, true)
  assert.equal(canAutoReconnect(session), false)
  session.unconfirmed = false
  assert.equal(canAutoReconnect(session), true)
  session.independentTransaction = true
  assert.equal(canAutoReconnect(session), false)
  session.independentTransaction = false
  session.transaction = true
  assert.equal(canAutoReconnect(session), false)
  session.transaction = false
  session.profile.pool = { disableReconnect: true }
  assert.equal(canAutoReconnect(session), false)
})

test('single-connection pools keep serialized legacy behavior with operation IDs', async t => {
  const requests = []
  const ws = pooled(t, async (_, req) => { requests.push(req); return response() }, 1)
  ws.changeMode(ws.tab.value, 'independent')
  await ws.execute(ws.tab.value, splitSQL('SELECT 1'), 'statement')
  await ws.metadata({ action: 'tables' })
  assert.deepEqual(requests.map(r => r.lane), ['', ''])
  assert.ok(requests.every(r => r.operationId))
})

function tableOp(kind) {
  return { kind, table, sessionId: 'a', engine: 'mysql', catalog: 'shop', schema: '', transaction: false, includeRows: true }
}

test('table actions reject missing or incorrect confirmation, changed sessions and read-only connections', async t => {
  const calls = []
  const ws = open(t, async (_, req) => { calls.push(req); return response() })
  for (const kind of ['drop', 'truncate']) {
    for (const text of ['', '确认', '我确认 ', '我确定', '我确认\n'])
      await assert.rejects(ws.runTableOperation(tableOp(kind), text), /我确认/)
  }
  for (const changed of [{ sessionId: 'b' }, { engine: 'postgresql' }, { schema: 'test' }, { transaction: true }])
    await assert.rejects(ws.runTableOperation({ ...tableOp('drop'), ...changed }, '我确认'), /变化/)
  ws.session.connection.readOnly = true
  for (const kind of ['copy', 'drop', 'truncate'])
    await assert.rejects(ws.runTableOperation(tableOp(kind), '我确认'), /只读/)
  assert.deepEqual(calls, [])
})

test('copy failures preserve open tabs, do not insert into an existing table, and allow a retry', async t => {
  const calls = []
  const ws = open(t, async (_, req) => {
    calls.push(req)
    if (calls.length === 1) throw new Error('already exists')
    return response()
  })
  const script = ws.tab.value
  await assert.rejects(ws.runTableOperation(tableOp('copy'), ''), /already exists/)
  assert.equal(ws.busy.value, false)
  assert.equal(ws.objectsRevision.value, 0)
  assert.equal(ws.history.value[0].error, 'already exists')
  await ws.runTableOperation(tableOp('copy'), '')
  assert.equal(ws.objectsRevision.value, 1)
  assert.equal(ws.tab.value, script)
  assert.equal(calls.length, 2)
  assert.equal(calls[0].sql, calls[1].sql)
  assert.match(calls[1].sql, /^CREATE TABLE .*books_copy/)
})

test('truncate re-reads the active table with applied clauses, drop closes only matching object tabs', async t => {
  const calls = []
  const ws = open(t, async (_, req) => {
    calls.push(req)
    return response(req.action === 'browse' ? { cursor: 'c', more: true } : {})
  })
  const script = ws.tab.value
  const unrelated = { ...table, catalog: 'other' }
  await ws.openObject(unrelated, 'columns')
  const other = ws.tab.value
  await ws.openObject(table, 'columns')
  await ws.openObject(table, 'data')
  ws.tab.value.filter = 'incomplete ='
  ws.tab.value.order = 'incomplete,'
  await ws.runTableOperation(tableOp('truncate'), '我确认')
  await new Promise(resolve => setImmediate(resolve))
  const index = calls.findIndex(c => c.sql === 'TRUNCATE TABLE shop.books')
  assert.ok(index > 0)
  assert.equal(calls[index - 1].action, 'release')
  assert.equal(calls[index + 1].sql, 'SELECT * FROM `shop`.`books`')
  await ws.runTableOperation(tableOp('drop'), '我确认')
  assert.deepEqual(ws.tabs.value, [script, other])
  assert.equal(calls.filter(r => r.sql === 'DROP TABLE shop.books').length, 1)
  assert.equal(ws.history.value.length, 2)
})

test('each query starts with results collapsed and only an actual run opens its panel', async t => {
  const ws = open(t, async () => response())
  const first = ws.tab.value
  assert.equal(first.resultsCollapsed, true)
  await ws.execute(first, [], 'statement')
  assert.equal(first.resultsCollapsed, true)
  await ws.execute(first, [{ sql: 'SELECT 1', verb: 'SELECT', write: false }], 'statement')
  assert.equal(first.resultsCollapsed, false)
  const second = ws.newTab('query', 'SELECT 2')
  assert.equal(second.resultsCollapsed, true)
  await ws.activateTab(first)
  assert.equal(first.resultsCollapsed, false)
  first.resultsCollapsed = true
  await ws.activateTab(second)
  await ws.activateTab(first)
  assert.equal(first.resultsCollapsed, true)
  await ws.openObject(table, 'data')
  assert.equal(ws.tab.value.resultsCollapsed, false)
})

test('saved scripts open without executing and only unsaved edits require a disconnect warning', t => {
  const { session, newTab, tab } = open(t, () => assert.fail('script executed'))
  const original = tab.value
  const item = newTab('query', 'SELECT 1;\nSELECT 2;', undefined, 'report', 'shop')
  assert.notEqual(original, item)
  assert.equal(session.drafts, true)
  item.script = { id: 'script1', sql: item.sql }
  assert.equal(session.drafts, false)
  item.sql = ''
  assert.equal(session.drafts, true)
  item.sql = item.script.sql
  assert.equal(session.drafts, false)
  original.sql = 'SELECT 3;'
  assert.equal(session.drafts, true)
})

test('refresh only repeats the selected original read, preserving other results, drafts and history', async t => {
  const requests = []
  const ws = open(t, async (_, req) => {
    requests.push(req)
    return response({ rows: [[String(requests.length)]], more: true, cursor: 'c' + requests.length })
  })
  const item = ws.tab.value
  await ws.execute(item, splitSQL('SELECT 1; SELECT 2; UPDATE books SET id = 3'), 'script')
  assert.equal(item.results[2].refresh, undefined)
  const other = item.results[1]
  item.selected = 0
  item.sql = 'DELETE FROM books'
  const entry = ws.result.value
  const refresh = (editing = false) => ws.refreshResult(entry, new AbortController().signal, () => editing)
  assert.equal(await refresh(true), false)
  assert.equal(await refresh(), true)
  await ws.metadata({ action: 'tables' })
  assert.equal(requests[3].sql, 'SELECT 1')
  assert.deepEqual(requests[4], { action: 'release', cursor: 'c1' })
  assert.equal(ws.result.value, entry)
  assert.equal(entry.cursor, 'c4')
  assert.deepEqual(ws.page.value.response.rows, [['4']])
  assert.equal(item.results[1], other)
  assert.equal(ws.history.value.length, 3)
  ws.session.transaction = true
  await assert.rejects(refresh(), /范围/)
  ws.session.transaction = false
  ws.session.connection.schema = 'other'
  await assert.rejects(refresh(), /范围/)
  assert.equal(requests.length, 6)
})

test('idle serial connections dispatch immediately and keep later calls ordered even on error', async t => {
  const first = Promise.withResolvers()
  const calls = []
  const ws = open(t, async (_, req) => {
    calls.push(req.action)
    if (calls.length === 1) return first.promise
    return response()
  })
  const one = ws.metadata({ action: 'tables' })
  const two = ws.metadata({ action: 'objects' })
  assert.deepEqual(calls, ['tables'])
  first.reject(new Error('cancelled'))
  await assert.rejects(one, /cancelled/)
  await two
  assert.deepEqual(calls, ['tables', 'objects'])
})

test('query timing is bounded per tab, independent of SQL history and reset on reconnect', async t => {
  const ws = open(t, async () => response({ timing: { desktopUs: 1 }, rows: [['sensitive cell']] }))
  const item = ws.tab.value
  await ws.execute(item, splitSQL("SELECT 'secret sql'"), 'statement')
  const entry = ws.result.value
  for (let i = 0; i < 31; i++) await ws.refreshResult(entry, new AbortController().signal, () => false)
  assert.equal(item.timings.length, 30)
  assert.equal(item.timings[0].label, '定时刷新')
  assert.equal(item.timings[0].backend.desktopUs, 1)
  assert.doesNotMatch(JSON.stringify(item.timings), /secret sql|sensitive cell/)
  assert.equal(ws.history.value.length, 1)
  ws.session.connection.sessionId = 'b'
  assert.equal(item.timings, undefined)
})

test('manual refresh reloads only the selected original query from later pages and preserves the page on failure', async t => {
  const requests = []
  let fail = false
  const ws = open(t, async (_, req) => {
    requests.push(req)
    if (fail) throw new Error('reload failed')
    if (req.action === 'fetch') return response({ rows: [['page two']], more: true, cursor: 'previous' })
    return response({ rows: [[String(requests.length)]], cursor: requests.length === 2 ? 'previous' : 'c' + requests.length, more: true })
  })
  const item = ws.tab.value
  await ws.execute(item, splitSQL('SELECT 1; SELECT 2'), 'script')
  const [other, entry] = item.results
  item.sql = 'DELETE FROM books'
  await ws.flip(1)
  assert.equal(ws.page.value.number, 2)
  const refresh = () => ws.refreshResult(entry, new AbortController().signal, () => false, 'manual')
  fail = true
  await assert.rejects(refresh(), /reload failed/)
  assert.equal(item.timings[0].failed, true)
  assert.equal(item.timings[1].label, '读取下一页')
  assert.equal(ws.page.value.number, 2)
  assert.deepEqual(ws.page.value.response.rows, [['page two']])
  assert.equal(entry.cursor, 'previous')
  fail = false
  assert.equal(await refresh(), true)
  await ws.metadata({ action: 'tables' })
  assert.equal(item.timings[0].label, '刷新结果')
  assert.equal(item.timings[0].failed, false)
  assert.deepEqual(requests.filter(req => req.action === 'query').map(req => req.sql), ['SELECT 1', 'SELECT 2', 'SELECT 2', 'SELECT 2'])
  assert.deepEqual(requests.filter(req => req.action === 'release'), [{ action: 'release', cursor: 'previous' }])
  assert.equal(ws.result.value, entry)
  assert.equal(ws.page.value.number, 1)
  assert.deepEqual(ws.page.value.response.rows, [['5']])
  assert.equal(item.results[0], other)
  assert.equal(ws.history.value.length, 2)
  assert.equal(item.sql, 'DELETE FROM books')
})

test('manual refresh ignores late rows after a catalog change and never replays a write', async t => {
  const pending = Promise.withResolvers()
  const calls = []
  const ws = open(t, async (_, req) => {
    calls.push(req)
    return calls.length === 3 ? pending.promise : response()
  })
  await ws.execute(ws.tab.value, splitSQL('UPDATE books SET id=1; SELECT 2'), 'script')
  const refresh = () => ws.refreshResult(ws.result.value, new AbortController().signal, () => false, 'manual')
  ws.tab.value.selected = 0
  await assert.rejects(refresh(), /范围/)
  assert.equal(calls.length, 2)
  ws.tab.value.selected = 1
  const loading = refresh()
  await nextTick()
  assert.equal(await refresh(), false)
  ws.session.connection.catalog = 'other'
  pending.resolve(response({ rows: [['obsolete']], more: true, cursor: 'obsolete' }))
  assert.equal(await loading, false)
  assert.equal(ws.tab.value.timings.length, 2)
  await ws.metadata({ action: 'tables' })
  assert.deepEqual(ws.page.value.response.rows, [['1']])
  assert.deepEqual(calls[3], { action: 'release', cursor: 'obsolete' })
})

test('automatic refresh excludes writes, sequence allocation, named locks and side effects', async t => {
  const ws = open(t, async () => response())
  const sql = "SELECT NEXT /* allocation */ VALUE FOR dbo.s; SELECT pg_advisory_lock(42); SELECT pg_catalog.\"pg_notify\"('x','y'); " +
    "SELECT * INTO t FROM source; SELECT * FROM t FOR UPDATE; SELECT 'pg_advisory_lock' FROM t OFFSET 0 ROWS FETCH NEXT 5 ROWS ONLY"
  await ws.execute(ws.tab.value, splitSQL(sql, 'postgresql'), 'script')
  assert.deepEqual(ws.tab.value.results.map(r => !!r.refresh), [false, false, false, false, false, true])
})

test('a cancelled or failed refresh keeps the last page, and closes only the abandoned cursor', async t => {
  const controller = new AbortController()
  const released = []
  let calls = 0, cancels = 0
  const ws = open(t, async (_, req) => {
    if (req.action === 'release') released.push(req.cursor)
    if (req.action !== 'query') return response()
    if (++calls === 2) controller.abort()
    if (calls === 3) throw new Error('statement timeout')
    return response({ rows: [[String(calls)]], cursor: 'read' + calls, more: true })
  }, async () => { ++cancels })
  await ws.execute(ws.tab.value, splitSQL('SELECT * FROM books'), 'statement')
  const result = ws.result.value
  assert.equal(await ws.refreshResult(result, controller.signal, () => false), false)
  assert.equal(cancels, 1)
  assert.equal(ws.busy.value, false)
  await assert.rejects(ws.refreshResult(result, new AbortController().signal, () => false), /timeout/)
  assert.equal(ws.busy.value, false)
  assert.deepEqual(released, ['read2'])
  assert.equal(result.cursor, 'read1')
  assert.deepEqual(ws.page.value.response.rows, [['1']])
})

test('periodic table refresh reuses the applied filter and order, leaving unsent edits alone', async t => {
  const requests = []
  const ws = open(t, async (_, req) => { requests.push(req); return response() })
  await ws.openObject(table, 'data')
  const item = ws.tab.value
  item.filter = 'id > 10'
  item.order = 'id DESC'
  await ws.browse(item)
  item.filter = 'id ='
  item.order = 'unfinished,'
  const old = ws.result.value
  assert.equal(await ws.refreshResult(old, new AbortController().signal, () => false), true)
  assert.deepEqual(requests.at(-1), requests.at(-2))
  await ws.browse(item, old.appliedFilter, old.appliedOrder)
  assert.deepEqual(requests.at(-1), requests.at(-2))
  assert.equal(item.order, 'unfinished,')
  assert.equal(item.filter, 'id =')
})

test('each result inherits the connection page size then refreshes independently from its original SQL', async t => {
  const requests = []
  const ws = open(t, async (_, req) => {
    requests.push(req)
    if (req.limit === 99) throw new Error('resize failed')
    return response({ cursor: 'cursor-' + requests.length, more: true })
  })
  const item = ws.tab.value
  assert.equal(ws.pageSize.value, 50)
  ws.pageSize.value = 200
  await ws.execute(item, splitSQL('SELECT 1; SELECT 2'), 'script')
  const [other, entry] = item.results
  item.sql = 'DELETE FROM books'
  await ws.flip(1)
  assert.equal(ws.page.value.number, 2)
  ws.pageSize.value = 500
  for (const n of [0, -1, 1001, 1.5, NaN, 200]) await ws.resizeResult(entry, n)
  await ws.resizeResult(other, 100)
  assert.equal(requests.length, 3)
  await ws.resizeResult(entry, 73)
  assert.equal(requests[3].sql, 'SELECT 2')
  assert.equal(requests[3].limit, 73)
  assert.equal(entry.pages.length, 1)
  assert.equal(ws.page.value.number, 1)
  assert.equal(other.pageSize, 200)
  assert.equal(entry.pageSize, 73)
  assert.equal(ws.pageSize.value, 500)
  await ws.refreshResult(entry, new AbortController().signal, () => false)
  assert.equal(requests.filter(q => q.action === 'query').at(-1).limit, 73)
  await ws.flip(1)
  assert.equal(requests.at(-1).limit, 73)
  const before = entry.cursor
  await ws.resizeResult(entry, 99)
  assert.match(ws.issue.value, /resize failed/)
  assert.equal(entry.pageSize, 73)
  assert.equal(entry.cursor, before)
  assert.equal(ws.page.value.number, 2)
  assert.equal(ws.history.value.length, 2)
})

test('read projections omit implicit keys and survive page-size changes without running draft filters', async t => {
  const calls = []
  const columns = [{ name: 'id', primaryKey: true }, { name: 'title' }]
  const ws = open(t, async (_, req) => {
    calls.push(req)
    return response({ columns: req.sql?.startsWith('SELECT `title`') ? columns.slice(1) : columns })
  })
  await ws.openObject(table, 'data')
  const item = ws.tab.value
  item.order = '`title` DESC'
  item.filter = 'id > 0'
  assert.equal(calls.length, 2)
  await ws.browse(item, item.filter, item.order, ['title'])
  const query = 'SELECT `title` FROM `shop`.`books`\nWHERE id > 0\nORDER BY `title` DESC, id'
  assert.equal(calls[2].sql, query)
  assert.equal(calls[2].action, 'browse')
  assert.deepEqual(ws.result.value.appliedFields, ['title'])
  item.order = 'unfinished,'
  item.filter = 'id ='
  await ws.resizeResult(ws.result.value, 1000)
  assert.equal(calls[3].sql, query)
  assert.equal(calls[3].limit, 1000)
  assert.equal(calls.length, 4)
  assert.equal(item.description.columns.length, 2)
  await ws.browse(item, '', '')
  assert.equal(calls[4].limit, 1000)
  assert.match(calls[4].sql, /^SELECT \* FROM/)
})

test('PostgreSQL page-size reloads choose the paging strategy for the current transaction', async t => {
  const sent = []
  const ws = open(t, async (_, req) => {
    sent.push(req)
    return response({ schema: 'public', inTransaction: ws.session.transaction })
  })
  ws.session.profile.engine = 'postgresql'
  ws.session.connection.schema = 'public'
  await ws.openObject({ ...table, schema: 'public' }, 'data')
  const entry = ws.result.value
  assert.equal(sent.at(-1).action, 'browse')
  ws.session.transaction = true
  await ws.resizeResult(entry, 200)
  assert.equal(sent.at(-1).action, 'query')
  ws.session.transaction = false
  await ws.resizeResult(entry, 100)
  assert.equal(sent.at(-1).action, 'browse')
  assert.equal(sent.at(-1).table, 'books')
  assert.equal(sent.at(-1).limit, 100)
})

test('page-size changes for non-replayable SQL only repaginate cached rows and preserve the cursor', async t => {
  const calls = []
  const ws = open(t, async (_, req) => {
    calls.push(req)
    if (req.action === 'fetch') return response({ rows: [['4']] })
    return response({ rows: [['1'], ['2'], ['3']], more: true, cursor: 'c' })
  })
  await ws.execute(ws.tab.value, splitSQL('SELECT * FROM books FOR UPDATE'), 'statement')
  const entry = ws.result.value
  assert.equal(entry.refresh, undefined)
  await ws.resizeResult(entry, 2)
  assert.deepEqual(ws.page.value.response.rows, [['1'], ['2']])
  await ws.flip(1)
  assert.deepEqual(ws.page.value.response.rows, [['3']])
  assert.equal(calls.length, 1)
  await ws.flip(1)
  assert.equal(calls[1].action, 'fetch')
  assert.equal(calls[1].limit, 2)
  await ws.resizeResult(entry, 50)
  assert.deepEqual(ws.page.value.response.rows, [['1'], ['2'], ['3'], ['4']])
  assert.equal(ws.page.value.response.more, false)
  assert.equal(calls.length, 2)
})

test('mock rules skip generated and default columns and validate bounded requests', async () => {
  const { makeRule, mockColumns, mockIssue } = await server.ssrLoadModule('/src/database/mockData.ts')
  const fields = [
    { name: 'id', type: 'BIGINT', primaryKey: true },
    { name: 'stamp', type: 'TIMESTAMP', default: 'CURRENT_TIMESTAMP' },
    { name: 'computed', type: 'INT', generated: true },
    { name: 'auto', type: 'INT', autoIncrement: true },
    { name: 'identifier', type: 'UUID', jdbcType: -2 },
    { name: 'email', type: 'VARCHAR' },
    { name: 'n', type: 'DECIMAL' },
  ].map(c => makeRule('h2', c))
  assert.deepEqual(mockColumns(fields).map(c => c.kind), ['sequence', 'uuid', 'email', 'decimal'])
  assert.equal(mockIssue(2_000_000, 500, fields), '')
  for (const [rows, batch] of [[1.5,500],[0,500],[10_000_001,500],[1000,501],[1000,0]]) assert.ok(mockIssue(rows, batch, fields))
  assert.equal(makeRule('sqlserver', { name: 'v', type: 'ROWVERSION' }).locked, true)
  fields[0].kind = 'null'
  assert.match(mockIssue(100, 1, fields), /id/)
  fields[0].kind = 'sequence'
  fields[0].value = 'abc'
  assert.match(mockIssue(100, 1, fields), /起始值/)
})

test('forward cursors allow previous/next without re-querying and release on close', async t => {
  const requests = []
  const ws = open(t, async (id, req) => {
    assert.equal(id, 'a')
    requests.push(req)
    if (req.action === 'browse') return response({ cursor: 'c', more: true })
    if (req.action === 'fetch') return response({ cursor: 'c', more: true, rows: [['2']] })
    return response()
  })
  await ws.openObject(table, 'data')
  assert.equal(requests[0].action, 'describe')
  assert.equal(requests[1].action, 'browse')
  assert.equal(requests[1].limit, 50)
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
  const displaySQL = 'SELECT * FROM biz."Book""List"'
  const suffix = '\nWHERE ' + tab.filter + '\nORDER BY ' + tab.order
  const filtered = displaySQL + suffix
  assert.deepEqual(requests.slice(2), [
    { action: 'release', cursor: 'pg-page' },
    { action: 'browse', ...target, sql: sql + suffix, limit: 1000, timeout: 120 },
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
  assert.equal(plan('table').sql, displaySQL)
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

test('transaction and expiry invalidate browse cursors while other engines also bound generated reads', async t => {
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
  assert.deepEqual(sent[0], { action: 'query', sql: manual, limit: 50, timeout: 60 })
  await ws.openObject(table, 'data')
  assert.equal(sent.at(-1).action, 'browse')
  await ws.transaction('begin')
  await ws.flip(1)
  assert.equal(sent.at(-1).action, 'begin')
  assert.equal(ws.page.value.response.more, false)
  await ws.browse(ws.tab.value)
  assert.deepEqual(sent.at(-1), { ...sent[0], sql: 'SELECT * FROM books' })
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
    assert.equal(sent.at(-1).action, 'browse', engine)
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
  assert.equal(ws.tabs.value.length, 0)
  assert.equal(ws.editor.value, undefined)
  assert.equal(ws.session.drafts, true)
  assert.equal(ws.closedScripts.value[0].sql, 'SELECT 1;')
  ws.forgetScript(ws.closedScripts.value[0])
  assert.equal(ws.session.drafts, false)
})

test('tree, completion, inspection and first browse share one description and refresh only that object', async t => {
  const sent = []
  const ws = pooled(t, async (_, req) => {
    sent.push(req.action)
    return response({ columns: [{ name: 'id', comment: String(sent.length) }],
      indexes: [{ name: 'idx', columns: ['id'] }], ddl: 'create table books (id int)' })
  })
  const [description, fields] = await Promise.all([
    ws.loadDescription(table), ws.describe([table]), ws.openObject(table, 'indexes'),
  ])
  const structure = ws.tab.value
  assert.deepEqual(sent, ['describe'])
  assert.equal(structure.description, description)
  assert.equal(fields.get(objectKey(table)), description.columns)
  await ws.inspect(structure, 'ddl')
  assert.ok(structure.ddl)
  await ws.openObject(table, 'data')
  const page = ws.page.value
  assert.equal(ws.tab.value.description, description)
  const other = { ...table, name: 'authors' }
  const untouched = await ws.loadDescription(other)
  const fresh = await ws.loadDescription(table, true)
  assert.notEqual(fresh, description)
  assert.equal(ws.descriptionFor(table), fresh)
  assert.equal(ws.descriptionFor(other), untouched)
  assert.equal(ws.tab.value.description, fresh)
  assert.equal(structure.description, fresh)
  assert.equal(structure.ddl, undefined)
  assert.equal(ws.page.value, page)
  assert.deepEqual(sent, ['describe', 'ddl', 'browse', 'describe', 'describe'])
})

test('folder invalidation matches kind and exact scope, preserving unrelated tabs and pending requests', async t => {
  const requests = []
  const ws = pooled(t, async (_, req) => {
    if (req.table === 'pending') return new Promise(resolve => requests.push(resolve))
    return response()
  })
  const base = { ...table, type: 'BASE TABLE', schema: 'public' }
  const view = { ...base, type: 'VIEW' }
  const sibling = { ...base, schema: 'private' }
  const other = { ...base, catalog: 'elsewhere' }
  const queued = { ...base, name: 'pending' }
  const script = ws.tab.value
  await ws.openObject(base, 'columns')
  const structure = ws.tab.value
  await ws.openObject(other, 'columns')
  const retained = ws.tab.value
  await ws.activateTab(script)
  await ws.describe([sibling, view])
  const stale = ws.loadDescription(queued)
  const nearby = ws.loadDescription({ ...queued, schema: 'private' })
  await ws.invalidateFolder('TABLE', base)
  assert.equal(structure.description, undefined)
  assert.ok(retained.description)
  assert.equal(ws.descriptionFor(base), undefined)
  for (const item of [view, other, sibling]) assert.ok(ws.descriptionFor(item))

  const replacement = ws.loadDescription(queued)
  requests[0](response())
  await assert.rejects(stale, /失效/)
  const joined = ws.loadDescription(queued)
  assert.equal(requests.length, 3)
  requests[1](response())
  requests[2](response({ columns: [{ name: 'fresh' }] }))
  await Promise.all([nearby, replacement, joined])
  assert.equal(ws.descriptionFor(queued).columns[0].name, 'fresh')
  await ws.invalidateFolder('FUNCTION', base)
  assert.ok(ws.descriptionFor(queued))
  await ws.invalidateFolder('INDEX', base)
  assert.equal(ws.descriptionFor(queued), undefined)
  assert.ok(ws.descriptionFor(sibling))
  assert.ok(ws.descriptionFor(other))
  assert.equal(ws.objectsRevision.value, 0)
})

test('failed and partial descriptions are retried and bounded entries never survive a reconnect', async t => {
  let calls = 0
  const ws = open(t, async id => {
    if (++calls === 1) throw new Error('access denied')
    return response({ sessionId: id, truncated: calls === 2 })
  })
  await assert.rejects(ws.loadDescription(table), /access denied/)
  assert.equal((await ws.loadDescription(table)).truncated, true)
  assert.equal(ws.descriptionFor(table), undefined)
  assert.equal((await ws.loadDescription(table)).truncated, false)
  for (let i = 0; i < 160; i++) await ws.loadDescription({ ...table, name: String(i) })
  assert.equal(ws.descriptionFor(table), undefined)
  const recent = { ...table, name: '159' }
  assert.equal(ws.descriptionFor(recent).sessionId, 'a')
  ws.session.connection = response({ sessionId: 'b' })
  assert.equal(ws.descriptionFor(recent), undefined)
  assert.equal((await ws.loadDescription(recent)).sessionId, 'b')
})

test('a late DDL response cannot replace the visible definition after a folder refresh', async t => {
  let release, calls = 0
  const ws = pooled(t, async (_, req) => {
    assert.equal(req.action, 'ddl')
    if (++calls === 1) {
      await new Promise(resolve => { release = resolve })
      return response({ ddl: 'old' })
    }
    return response({ ddl: 'updated' })
  })
  const inspection = ws.openObject(table, 'ddl')
  await nextTick()
  await ws.invalidateFolder('TABLE', table)
  release()
  await inspection
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(ws.tab.value.ddl.ddl, 'updated')
  assert.equal(calls, 2)
})

test('ending a transaction containing DDL discards metadata read before commit or rollback', async t => {
  let inTransaction = false
  const ws = pooled(t, async (_, req) => {
    if (req.action === 'begin') inTransaction = true
    if (['commit', 'rollback'].includes(req.action)) inTransaction = false
    return response({ inTransaction: req.lane !== 'meta' && inTransaction })
  })
  for (const [mode, action] of [['shared', 'rollback'], ['independent', 'commit']]) {
    ws.changeMode(ws.tab.value, mode)
    await ws.transaction('begin')
    await ws.execute(ws.tab.value, splitSQL('ALTER TABLE books ADD title VARCHAR(20)'), 'statement')
    await ws.loadDescription(table)
    assert.ok(ws.descriptionFor(table))
    await ws.transaction(action)
    assert.equal(ws.descriptionFor(table), undefined)
  }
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

test('invalidated table definitions are restored without replaying a cached page or unsent filters', async t => {
  const sent = []
  const ws = open(t, async (_, req) => {
    sent.push(req.action)
    if (req.action === 'describe') return response({ columns: [{ name: 'id', primaryKey: true }] })
    if (req.action === 'browse' || req.action === 'fetch') return response({ cursor: 'cur', more: true })
    return response()
  })
  const script = ws.tab.value
  await ws.openObject(table, 'data')
  const item = ws.tab.value
  item.filter = 'draft = 9'
  await ws.flip(1)
  const cached = ws.page.value
  await ws.resetMetadata()
  await ws.invalidateFolder('TABLE')
  assert.equal(item.description.columns[0].primaryKey, true)
  await ws.activateTab(script)
  await ws.execute(script, splitSQL('ALTER TABLE books ADD COLUMN title VARCHAR(20)'), 'statement')
  assert.equal(item.description, undefined)
  await ws.activateTab(item)
  assert.equal(item.description.columns[0].primaryKey, true)
  assert.equal(item.filter, 'draft = 9')
  assert.equal(ws.page.value, cached)
  assert.equal(ws.result.value.cursor, 'cur')
  assert.deepEqual(sent, ['describe', 'browse', 'fetch', 'describe', 'describe', 'query', 'describe'])
})

test('manual and periodic refresh reacquire changed columns without executing a second SELECT', async t => {
  const sent = []
  let columns = [{ name: 'id' }]
  const ws = open(t, async (_, req) => {
    sent.push(req.action)
    return response({ columns, rows: [] })
  })
  await ws.openObject(table, 'data')
  columns = [...columns, { name: 'title' }]
  await ws.browse(ws.tab.value)
  assert.equal(ws.tab.value.description.columns.length, 2)
  columns = [...columns, { name: 'author' }]
  await ws.refreshResult(ws.result.value, new AbortController().signal, () => false)
  assert.equal(ws.tab.value.description.columns.length, 3)
  assert.deepEqual(sent, ['describe', 'browse', 'browse', 'describe', 'browse', 'describe'])
})

test('description arriving after cache invalidation cannot overwrite a newer schema', async t => {
  let count = 0, resolve
  const pending = new Promise(done => { resolve = done })
  const ws = open(t, async (_, req) => {
    if (req.action !== 'describe') return response()
    if (++count === 2) await pending
    return response({ columns: [{ name: 'id', comment: String(count) }] })
  })
  await ws.openObject(table, 'data')
  const refreshing = ws.resetMetadata()
  await nextTick()
  assert.equal(ws.tab.value.loadingColumns, true)
  ws.resetMetadata()
  resolve()
  await refreshing
  await new Promise(done => setImmediate(done))
  assert.equal(ws.tab.value.description.columns[0].comment, '3')
  assert.equal(count, 3)
})

test('dropping another table during a workspace task reloads only the surviving page definition when idle', async t => {
  const sent = []
  const ws = open(t, async (_, req) => { sent.push(req.action); return response() })
  await ws.openObject(table, 'data')
  const cached = ws.page.value
  await ws.runTableOperation({ kind: 'drop', table: { ...table, name: 'other' }, includeRows: false, sessionId: 'a',
    engine: 'mysql', catalog: 'shop', schema: '', transaction: false }, '我确认')
  await new Promise(done => setImmediate(done))
  assert.deepEqual(sent, ['describe', 'browse', 'query', 'describe'])
  assert.equal(ws.tab.value.description.columns[0].name, 'id')
  assert.equal(ws.page.value, cached)
})

test('an incomplete definition stays read-only and can be retried without discarding an empty result', async t => {
  const { default: ResultPane } = await server.ssrLoadModule('/src/database/ResultPane.vue')
  const sent = []
  const ws = open(t, async (_, req) => {
    sent.push(req.action)
    if (sent.length === 1) return response({ truncated: true, message: '字段截断' })
    return response({ rows: [], columns: [{ name: 'id', type: 'INTEGER' }] })
  })
  await ws.openObject(table, 'data')
  const render = () => renderToString(h(ResultPane, {
    session: ws.session, tab: ws.tab.value, busy: false, gridBusy: false, fullscreen: false, collapsed: false,
  }))
  const blocked = await render()
  assert.match(blocked, /字段截断/)
  assert.match(blocked, /重读列定义/)
  assert.match(blocked, /aria-label="新增行" disabled/)
  assert.equal(ws.tab.value.description, undefined)
  await ws.reloadColumns(ws.tab.value)
  assert.doesNotMatch(await render(), /字段截断|重读列定义|aria-label="新增行" disabled/)
  assert.deepEqual(sent, ['describe', 'browse', 'describe'])
  ws.session.connection = response({ sessionId: 'next-session' })
  await nextTick()
  assert.match(await render(), /当前页来自上次连接/)
  assert.match(await render(), /aria-label="新增行" disabled/)
  await ws.browse(ws.tab.value)
  assert.doesNotMatch(await render(), /当前页来自上次连接|aria-label="新增行" disabled/)
})

test('column coverage requires nonempty unique names and tolerates only unambiguous JDBC case folding', () => {
  const cols = (...names) => response({ columns: names.map(name => ({ name })) })
  assert.equal(completeColumns(cols('ID', 'Title'), cols('title', 'id')), true)
  assert.equal(completeColumns(cols('a', 'A'), cols('A', 'a')), true)
  for (const invalid of [undefined, {}, cols(), cols(''), cols('a', 'a'), { ...cols('id'), error: 'denied' },
    { ...cols('id'), more: true }, { ...cols('id'), truncated: true }])
    assert.equal(completeColumns(invalid), false)
  for (const page of [cols('id'), cols('id', 'name', 'age'), cols('id', 'id'), cols('id', 'other')])
    assert.equal(completeColumns(cols('id', 'name'), page), false)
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
  assert.equal(request.sql, 'UPDATE shop.books SET title = ? WHERE tenant = ? AND id = ? AND title IS NULL AND total = ? AND `rank` = ?')
  assert.deepEqual(request.params, [text, '9007199254740993', '3', '90071992547409.41238533', '8'])
  assert.deepEqual(request.paramTypes, ['VARCHAR', 'BIGINT', 'INTEGER', 'DECIMAL', 'INTEGER'])
  const remove = context('delete')
  const deletion = editRequest(remove, fieldsFor(remove))
  assert.match(deletion.sql, /^DELETE FROM shop\.books WHERE/)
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
  assert.equal(request.sql, 'INSERT INTO shop.books (tenant, title, total) VALUES (?, ?, ?)')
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
  assert.equal(build('table').sql, 'SELECT * FROM shop.books')
  assert.deepEqual(build('table').rows, [])
  assert.deepEqual(build('query').columns, [])
  const pinned = { ...response(), lane: 'pin:7', sessionId: 'a', workerId: 'physical-1' }
  const from = id => exportRequest(id, 'mysql', undefined, sql, pinned, selection, exportOptions, 'query', true)
  assert.equal(from('a').lane, 'pin:7')
  assert.equal(from('a').workerId, 'physical-1')
  assert.throws(() => from('b'), /独立连接已失效/)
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
test('object folders vary by engine and keep non-tabular objects out of SELECT targets', () => {
  const kinds = engine => objectFolders(engine).map(f => f.kind)
  assert.deepEqual(kinds('sqlite'), ['TABLE', 'VIEW', 'INDEX', 'TRIGGER'])
  assert.ok(kinds('mysql').includes('EVENT'))
  assert.ok(kinds('oracle').includes('PACKAGE'))
  assert.ok(kinds('postgresql').includes('FOREIGN TABLE'))
  assert.deepEqual(kinds('gaussdb-b'), kinds('gaussdb'))
  for (const engine of Object.keys(engineNames)) {
    const groups = objectFolders(engine)
    if (nativeEngine(engine)) {
      // Protocol-specific folders are known only after opening the service.
      assert.deepEqual(groups, [])
      continue
    }
    assert.deepEqual(groups.slice(0, 2).map(g => g.kind), ['TABLE', 'VIEW'])
    assert.ok(groups.filter(g => g.relation).every(g => /TABLE|VIEW/.test(g.kind)))
  }
})

test('rapid navigation keeps only the last pending object and preserves the running result', async t => {
  const sent = []
  let release
  const ws = open(t, async (_, req) => {
    sent.push(req.action + ' ' + req.table)
    if (req.action === 'browse' && req.table === 'books') await new Promise(resolve => { release = resolve })
    return response({ rows: [[req.table]] })
  })
  const pending = ws.openObject(table, 'data')
  await new Promise(resolve => setImmediate(resolve))
  const original = ws.tab.value
  await ws.openObject({ ...table, name: 'ignored' }, 'data')
  await ws.openObject({ ...table, name: 'authors' }, 'data')
  assert.equal(ws.tab.value.title, 'authors')
  assert.equal(ws.waiting.value, ws.tab.value)
  assert.deepEqual(sent, ['describe books', 'browse books'])
  release()
  await pending
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(sent, ['describe books', 'browse books', 'describe authors', 'browse authors'])
  assert.equal(ws.page.value.response.rows[0][0], 'authors')
  assert.equal(original.results[0].pages[0].response.rows[0][0], 'books')
  await ws.activateTab(ws.tabs.value.find(t => t.title === 'ignored'))
  assert.equal(ws.page.value.response.rows[0][0], 'ignored')
})

test('tab close ranges use the context target and closing all leaves no synthetic query', t => {
  const ws = open(t, async () => response())
  const first = ws.tab.value, second = ws.newTab('query', 'select 1'), third = ws.newTab('object', '', table)
  const targets = mode => closeTargets(ws.tabs.value, second, mode)
  assert.deepEqual(targets('left'), [first])
  assert.deepEqual(targets('right'), [third])
  assert.deepEqual(targets('others'), [first, third])
  assert.deepEqual(targets('nonScripts'), [third])
  assert.deepEqual(targets('current'), [second])
  targets('all').forEach(ws.closeTab)
  assert.deepEqual(ws.tabs.value, [])
  assert.equal(ws.current.value, 0)
  assert.equal(ws.tab.value, undefined)
  assert.equal(ws.editor.value, undefined)
  assert.equal(ws.result.value, undefined)
  assert.equal(ws.page.value, undefined)
  assert.equal(ws.sourceScript.value, undefined)
  assert.equal(ws.session.drafts, true)
  assert.deepEqual(ws.closedScripts.value, [second, first])
})

test('an empty workbench can open an object, restore a draft, or create the next query without phantom tabs', async t => {
  const actions = []
  const ws = open(t, async (_, req) => {
    actions.push(req.action)
    return response()
  })
  const draft = ws.tab.value
  draft.sql = 'SELECT 1'
  ws.closeTab(draft)
  ws.closeTab(draft)
  assert.deepEqual(ws.sessionScripts.value, [draft])
  assert.equal(ws.session.drafts, true)
  await ws.openObject(table, 'columns')
  assert.equal(ws.tab.value.kind, 'object')
  assert.equal(ws.sourceScript.value, undefined)
  assert.equal(ws.editor.value, undefined)
  ws.closeTab(ws.tab.value)
  await ws.activateTab(draft)
  assert.deepEqual(ws.tabs.value, [draft])
  assert.equal(ws.editor.value, draft)
  assert.equal(ws.closedScripts.value.length, 0)
  ws.closeTab(draft)
  ws.forgetScript(draft)
  assert.equal(ws.session.drafts, false)
  await ws.activateTab(draft)
  assert.deepEqual(ws.tabs.value, [])
  assert.deepEqual(ws.sessionScripts.value, [])
  assert.equal(ws.newTab('query').title, '查询 2')
  assert.deepEqual(actions, ['describe'])
})

test('sidebar distinguishes closing, discarding a session record and hiding a saved script', async t => {
  const { default: ScriptSidebar } = await server.ssrLoadModule('/src/database/ScriptSidebar.vue')
  const ws = open(t, () => assert.fail('listing scripts must not execute SQL'))
  const draft = ws.newTab('query', 'SELECT 1', undefined, '未保存草稿')
  ws.closeTab(draft)
  const html = await renderToString(h(ScriptSidebar, {
    opened: ws.scripts.value, closed: ws.closedScripts.value, current: ws.current.value,
    disabled: false, loading: false, closeDisabled: true, saved: [{ id: 'sample', name: '统计', scope: 'shop' }],
  }))
  assert.match(html, /<button[^>]*disabled[^>]*aria-label="关闭脚本 查询 1"/)
  assert.match(html, /aria-label="移除编辑记录 未保存草稿"/)
  assert.match(html, /aria-label="关闭所有已关闭脚本"/)
  assert.match(html, /aria-label="隐藏已保存脚本 统计"/)
  assert.match(html, /aria-label="筛选脚本"/)
  assert.doesNotMatch(html, /隐藏脚本列表/)
  assert.doesNotMatch(html, /删除脚本/)
})

test('saved scripts include open and closed documents in first-save order until explicitly hidden', async t => {
  const ws = open(t, () => assert.fail('opening scripts must not execute SQL'))
  const records = Array.from({ length: 12 }, (_, i) => ({
    id: 's' + i, revision: 'r1', name: 'script' + i, scope: '', sql: 'SELECT ' + i,
    updatedAt: 100 - i, sidebarAt: 10 + i,
  }))
  const names = () => ws.availableScripts.value.map(item => item.name)
  ws.savedScripts.value = records
  const expected = records.map(item => item.name).reverse()
  assert.deepEqual(names(), expected)
  assert.equal(ws.recentScripts.value.length, 10)
  const first = ws.scriptTab(records[0])
  const second = ws.scriptTab(records[1])
  ws.closeTab(first)
  assert.deepEqual(names(), expected)
  assert.equal(ws.recentScripts.value[0].name, records[2].name)
  ws.forgetScript(first)
  assert.deepEqual(names(), expected)
  ws.hiddenScripts.value.add(records[1].id)
  assert.deepEqual(names(), expected.filter(name => name !== second.title))
  second.sql = 'SELECT unsaved'
  ws.closeTab(second)
  const reopened = { ...records[1], sidebarAt: 200 }
  ws.savedScripts.value = records.map(item => item.id === reopened.id ? reopened : item)
  assert.equal(ws.scriptTab(reopened), second)
  await ws.activateTab(second)
  assert.equal(second.sql, 'SELECT unsaved')
  assert.equal(names()[0], second.title)
  assert.equal(names().length, records.length)
  const latest = { ...reopened, revision: 'r2', sql: 'SELECT updated' }
  const other = ws.scriptTab(latest)
  assert.notEqual(other, second)
  assert.equal(ws.scriptTab(latest), other)
  assert.equal(second.sql, 'SELECT unsaved')
})

test('closing a split script preserves its document and cached page without keeping a server cursor', async t => {
  const calls = []
  const ws = open(t, async (_, req) => {
    calls.push(req.action)
    return response({ more: true, cursor: 'saved' })
  })
  const item = ws.tab.value
  item.sql = 'SELECT * FROM books'
  item.split = true
  await ws.execute(item, splitSQL(item.sql, 'mysql'), 'statement')
  item.sql += ' WHERE id = 1'
  ws.closeTab(item)
  await nextTick()
  assert.equal(item.results[0].cursor, '')
  assert.equal(item.results[0].pages.length, 1)
  assert.equal(ws.session.drafts, true)
  await ws.activateTab(item)
  assert.equal(ws.editor.value, item)
  assert.equal(ws.editor.value.sql, 'SELECT * FROM books WHERE id = 1')
  assert.equal(ws.editor.value.split, true)
  assert.equal(ws.closedScripts.value.length, 0)
  assert.deepEqual(calls, ['query', 'release'])
})

test('structure return follows the latest source, even for an existing object and a closed script', async t => {
  const ws = open(t, async () => response())
  const first = ws.tab.value
  await ws.openObject(table, 'columns')
  const detail = ws.tab.value
  assert.equal(ws.sourceScript.value, first)
  const second = ws.newTab('query', 'SELECT id FROM books')
  await ws.openObject(table, 'columns')
  assert.equal(ws.tab.value, detail)
  assert.equal(ws.sourceScript.value, second)
  ws.closeTab(second)
  await ws.openObject({ ...table, name: 'authors' }, 'columns')
  assert.equal(ws.sourceScript.value, second)
  await ws.activateTab(ws.sourceScript.value)
  assert.equal(ws.tab.value, second)
  closeTargets(ws.tabs.value, second, 'nonScripts').forEach(ws.closeTab)
  assert.deepEqual(ws.tabs.value, [first, second])
  assert.equal(ws.editor.value, second)
  assert.equal(ws.closedScripts.value.length, 0)
})

test('structure back restores the exact SQL result and cached page without replay, editor navigation resets that target', async t => {
  const requests = []
  const ws = pooled(t, async (_, req) => {
    requests.push(req.action)
    return response({ rows: [[req.sql || 'next']], more: req.action === 'query', cursor: req.action === 'query' ? req.sql : '' })
  })
  const script = ws.tab.value
  await ws.execute(script, splitSQL('SELECT 1; SELECT 2; SELECT 3'), 'script')
  script.selected = 1
  await ws.flip(1)
  const original = ws.result.value
  const secondPage = ws.page.value
  await ws.openObject(table, 'columns', { fullscreen: true })
  const structure = ws.tab.value
  assert.equal(ws.backTarget.value.kind, 'result')
  // Changing indexes or the script's visible result while the structure is
  // open must not change where the back button points.
  ws.closeResult(script, 0)
  script.selected = 1
  script.results[0].page = 0
  script.resultsCollapsed = true
  const before = requests.length
  assert.equal(ws.goBack().origin.fullscreen, true)
  assert.equal(ws.tab.value, script)
  assert.equal(script.resultsCollapsed, false)
  assert.equal(ws.result.value, original)
  assert.equal(ws.page.value, secondPage)
  assert.equal(requests.length, before)
  await ws.openObject(table, 'columns')
  assert.equal(ws.tab.value, structure)
  assert.equal(ws.backTarget.value.kind, 'script')
  ws.goBack()
  assert.equal(ws.tab.value, script)
})

test('browsing many tables keeps the latest editor even when revisiting earlier table tabs', async t => {
  const ws = pooled(t, async () => response())
  await ws.openObject(table, 'data')
  const books = ws.tab.value
  const editor = ws.newTab('query', 'SELECT draft')
  for (const name of ['a', 'b', 'c']) await ws.openObject({ ...table, name }, 'data')
  assert.equal(ws.backTarget.value.tab, editor)
  await ws.activateTab(books)
  await ws.openObject(table, 'columns')
  await ws.openObject({ ...table, name: 'authors' }, 'columns')
  assert.equal(ws.backTarget.value.kind, 'result')
  ws.goBack()
  assert.equal(ws.tab.value, books)
  ws.goBack()
  assert.equal(ws.tab.value, editor)
  assert.equal(ws.tab.value.sql, 'SELECT draft')
  assert.equal(ws.backTarget.value, undefined)
})

test('returning from a structure during first-page loading never submits a second browse', async t => {
  let resolvePage
  let reads = 0
  const ws = pooled(t, async (_, req) => {
    if (req.action !== 'browse') return response()
    reads++
    return new Promise(resolve => { resolvePage = resolve })
  })
  const loading = ws.openObject(table, 'data')
  await new Promise(resolve => setImmediate(resolve))
  const data = ws.tab.value
  assert.equal(ws.result.value, undefined)
  await ws.openObject(table, 'columns', { fullscreen: false })
  assert.equal(ws.goBack().kind, 'result')
  assert.equal(ws.tab.value, data)
  resolvePage(response())
  await loading
  assert.equal(reads, 1)
  assert.equal(ws.page.value.response.rows[0][0], '1')
})

test('closed table results fall back to the script and forgotten scripts are never resurrected', async t => {
  const ws = pooled(t, async () => response())
  const script = ws.tab.value
  await ws.openObject(table, 'data')
  const data = ws.tab.value
  await ws.openObject(table, 'columns')
  assert.equal(ws.backTarget.value.tab, data)
  ws.closeTab(data)
  assert.equal(ws.backTarget.value.tab, script)
  ws.closeTab(script)
  ws.forgetScript(script)
  assert.equal(ws.backTarget.value, undefined)
  assert.equal(ws.goBack(), undefined)
  assert.equal(ws.tabs.value.length, 1)
})

test('WHERE autocompletion looks beyond the visible page, ranks fields and inserts names unchanged', async () => {
  const tables = []
  const completion = metadataSource('mysql', {
    tables: () => tables, connection: () => ({ catalog: 'shop', schema: '' }),
    lookup: async path => { assert.deepEqual(path, ['shop', 'books']); return [table] },
    describe: async () => new Map([[objectKey(table), [{ name: 'title', type: 'VARCHAR' }]]]),
  })
  for (const sql of ['SELECT * FROM books WHERE ', 'SELECT * FROM books b WHERE ti', 'SELECT * FROM books WHERE id=1 AND t']) {
    const state = atMark(sql + '|').state
    const hints = await completion(new CompletionContext(state, sql.length, false))
    assert.equal(hints.options[0].apply, 'title')
    assert.equal(hints.options[0].boost, 99)
  }
  const list = [table]
  const plain = await metadataSource('mysql', { tables: () => list })(atMark('SELECT * FROM bo|'))
  assert.equal(plain.options.find(o => o.label === 'books').apply, 'books')
})

test('table links and wildcard expansion follow lexical SQL, aliases, statement boundaries and nested scopes', async () => {
  const tables = [table, { ...table, name: 'authors' }]
  const hints = { tables: () => tables, describe: async refs =>
    new Map(refs.map(t => [objectKey(t), [{ name: 'id' }, { name: t.name === 'books' ? 'title' : 'name' }]])) }
  const sql = "SELECT 'FROM fake;';SELECT b.* FROM `shop`.`books` AS b JOIN authors a ON a.id=b.id -- FROM fake"
  const ctx = pos => sqlContext(sql, 'mysql', pos)
  assert.deepEqual(ctx(sql.indexOf('books')).clicked, ['shop', 'books'])
  assert.deepEqual(ctx(sql.indexOf('authors')).clicked, ['authors'])
  assert.equal(ctx(sql.indexOf('fake')).clicked, undefined)
  assert.equal(ctx(sql.lastIndexOf('fake')).clicked, undefined)
  assert.equal(ctx(sql.indexOf('SELECT b')).statement.from, sql.indexOf('SELECT b'))
  const expanded = async text => {
    const at = text.indexOf('|')
    const source = text.replace('|', '')
    const { from, to, insert } = await expandStar('mysql', hints, source, at)
    return source.slice(0, from) + insert + source.slice(to)
  }
  assert.equal(await expanded(sql.replace('*', '*|')), sql.replace('b.*', 'b.id, b.title'))
  assert.equal(await expanded('select |* from books'), 'select id, title from books')
  assert.equal(await expanded('select *| from books b join authors a'), 'select b.id, b.title, a.id, a.name from books b join authors a')
  assert.equal(await expanded('select * from (select *| from authors) t'), 'select * from (select id, name from authors) t')
  for (const text of ["select '*|' from books", "select '123' *| b from books", 'select count(*|) from books', 'select a *| b from books', 'select /* *| */ a from books'])
    await assert.rejects(expanded(text))
})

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
  assert.equal(named.options[1].apply, 'pen_name')
  const joined = await hints(atMark('SELECT *' + from + ' WHERE |'))
  assert.deepEqual(joined.options.map(o => o.apply), ['b.id', 'title', 'a.id', 'pen_name'])
  const selfJoin = await hints(atMark('SELECT * FROM books l JOIN books r ON l.id=r.id WHERE |'))
  assert.deepEqual(selfJoin.options.map(o => o.apply), ['l.id', 'l.title', 'r.id', 'r.title'])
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
    assert.equal(sent.at(-1).sql, 'SELECT * FROM `biz`.`books`\nORDER BY id')
    const page = ws.page.value.response
    const render = () => renderToString(h(ResultPane, {
      session: ws.session, tab: ws.tab.value, busy: false, gridBusy: false, fullscreen: false, collapsed: false,
    }))
    assert.match(await render(), /aria-label="编辑行"/)
    const b = sqlEngine(engine, page.compatibility)
    assert.equal(b, engine + '-b')
    const tables = [books]
    const hints = metadataSource(ws.engine.value, { tables: () => tables, describe: ws.describe })
    const completions = await hints(atMark('SELECT x.| FROM `biz`.`books` x', b))
    assert.deepEqual(completions.options.map(o => o.apply), ['id', 'name'])
    for (const text of ['SELECT "x.|"', "SELECT 'x.|'", 'SELECT 1 # x.|', 'SELECT 1--x.|'])
      assert.equal(await hints(atMark(text, b)), null, text)
    const edit = { mode: 'update', engine: b, table: books, columns, row: 0, result: page }
    const fields = fieldsFor(edit)
    fields[1].text = "O'Connor"
    const request = editRequest(edit, fields)
    assert.equal(request.sql, 'UPDATE biz.books SET name = ? WHERE id = ? AND name = ?')
    assert.deepEqual(request.params, ["O'Connor", '2', 'Alice'])
    const exported = exportRequest('a', b, books, '', page, selection, exportOptions, 'table', true)
    assert.equal(exported.sql, 'SELECT * FROM biz.books')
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
    assert.equal(sent.at(-1).sql, 'SELECT * FROM "biz"."books"\nORDER BY id')
    assert.match(await render(), /aria-label="编辑行"/)
  }
})

test('completion distinguishes case-sensitive DM and PostgreSQL family names and folded bare identifiers', async () => {
  for (const engine of ['postgresql', 'gaussdb', 'gaussdb-b', 'opengauss', 'opengauss-b', 'dm']) {
    const q = engine.endsWith('-b') ? '`' : '"'
    const schema = engine === 'dm' ? 'BSTEST2' : 'public'
    const tables = ['Orders', 'orders', 'ORDERS'].map(name => ({ ...table, schema, name }))
    const source = metadataSource(engine, {
      tables: () => tables,
      describe: async refs => new Map(refs.map(t => [objectKey(t), [{ name: t.name + '_id', type: 'INTEGER' }]])),
    })
    for (const [name, expected] of [[q + 'Orders' + q, 'Orders'], [q + 'orders' + q, 'orders'],
      [q + 'ORDERS' + q, 'ORDERS'], ['OrDeRs', engine === 'dm' ? 'ORDERS' : 'orders']]) {
      const context = atMark('SELECT x.| FROM ' + (schema === 'public' ? 'PUBLIC' : 'bstest2') + '.' + name + ' AS X', engine)
      const field = expected + '_id'
      const exact = engine === 'dm' || field !== field.toLowerCase()
      assert.equal((await source(context)).options[0].apply, exact ? q + field + q : field, engine + ' ' + name)
    }
  }
})

test('DM and GaussDB templates preserve exact case and stay within native engine capabilities', () => {
  const native = engine => Object.fromEntries(templatesFor(engine).map(t => [t.label, t.text]))
  const dm = native('dm')
  assert.match(dm.dmcols, /FROM all_tab_columns\nWHERE owner = '\$\{schema_name\}' AND table_name = '\$\{table_name\}'/)
  assert.doesNotMatch(dm.dmcols, /UPPER|user_tab_columns/i)
  assert.match(dm.dmtop, /^SELECT TOP 100 \* FROM "\$\{schema_name\}"\."\$\{table_name\}"/)
  assert.match(dm.dmplan, /^EXPLAIN SELECT/)
  assert.match(dm.dmid, /BIGINT IDENTITY\(1,1\) NOT NULL/)
  for (const engine of ['gaussdb', 'gaussdb-b']) {
    const templates = native(engine)
    assert.match(templates.gaussddl, /pg_get_tabledef/)
    assert.match(templates.gsrange, /PARTITION BY RANGE[\s\S]*VALUES LESS THAN \(MAXVALUE\)/)
    assert.doesNotMatch(Object.values(templates).join('\n'), /SHOW CREATE TABLE|ORIENTATION|DATETIME/i)
    assert.equal(!!templates.dupupdate, engine.endsWith('-b'))
  }
  assert.match(native('opengauss').gausscol, /ORIENTATION/)
  assert.match(native('opengauss-b').showddl, /^SHOW CREATE TABLE/)
})

test('native commands use protected reads and preserve selected names without SQL parsing', async t => {
  const calls = []
  const ws = pooled(t, async (_, req) => { calls.push(req); return response() }, 1)
  for (const [engine, type, catalog, name, version, write] of [
    ['redis', 'KEY', '3', 'space and ; "quote"', '7', 'SET a 2'],
    ['mongodb', 'COLLECTION', 'app', 'sales.logs', '7', '{"insert":"t","documents":[{}]}'],
    ['elasticsearch', 'ES INDEX', '', 'logs-001', '8', 'PUT /logs-001/_doc/2\n{}'],
    ['influxdb', 'MEASUREMENT', 'dev', 'cpu', '1.8', 'DROP MEASUREMENT cpu'],
    ['influxdb', 'MEASUREMENT', 'dev', 'cpu', '2.7', 'WRITE cpu value=1'],
  ]) {
    ws.session.profile.engine = engine
    const text = previewCommand({ type, catalog, name, comment: 'string' }, version)
    const stmt = nativeStatement(engine, text)
    assert.equal(stmt.write, false)
    await ws.execute(ws.tab.value, [stmt], 'statement')
    assert.equal(calls.at(-1).action, 'nativeRead')
    assert.equal(calls.at(-1).sql, text)
    assert.equal(nativeStatement(engine, write).write, true)
  }
  assert.match(calls[0].sql, /^@3 GET /)
  assert.equal(JSON.parse(calls[1].sql).$db, 'app')
  assert.equal(nativeStatement('mongodb', '{"aggregate":"c","pipeline":[{"$out":"d"}]}').write, true)
})

test('DDL tabs select their exact owner or overload and editing never auto-drops an object', async t => {
  const calls = []
  const ws = open(t, async (_, req) => { calls.push(req); return response({ ddl: 'CREATE PROCEDURE p AS SELECT 1' }) })
  const fn = { ...table, type: 'FUNCTION', specificName: 'f_12' }
  await ws.openObject(fn, 'ddl')
  assert.equal(calls[0].action, 'ddl')
  assert.equal(calls[0].specificName, fn.specificName)
  await ws.openObject({ ...table, type: 'TRIGGER', ownerTable: 'events' }, 'ddl')
  assert.equal(calls[1].ownerTable, 'events')
  assert.equal(definitionDraft('sqlserver', fn, 'CREATE PROCEDURE p AS SELECT 1'), 'ALTER PROCEDURE p AS SELECT 1')
  const draft = definitionDraft('mysql', fn, 'CREATE FUNCTION f() RETURNS INT RETURN 1')
  assert.match(draft, /-- DROP FUNCTION/)
  assert.equal(splitSQL(draft, 'mysql').length, 1)
  assert.equal(splitSQL(draft, 'mysql')[0].verb, 'CREATE')
})

test('native keyword sources and real CodeMirror snippets across JDBC engines survive formatting and reach the Agent unchanged', async t => {
  const keywords = {
    doris: ['MATERIALIZED', 'BUCKETS', 'DISTRIBUTED', 'DUPLICATE', 'PROPERTIES', 'PARTITIONS', 'MV_INFOS'],
    postgresql: ['JSONB', 'UUID', 'TIMESTAMPTZ', 'RETURNING', 'CONFLICT'],
    opengauss: ['NVL', 'PG_GET_TABLEDEF', 'ORIENTATION', 'DISTRIBUTE'],
    'opengauss-b': ['IFNULL', 'GROUP_CONCAT', 'DUPLICATE', 'AUTO_INCREMENT'],
    gaussdb: ['NVL', 'PG_GET_TABLEDEF', 'PARTITION', 'MAXVALUE', 'TIMESTAMPTZ'],
    'gaussdb-b': ['PG_GET_TABLEDEF', 'IFNULL', 'GROUP_CONCAT', 'PARTITION', 'AUTO_INCREMENT'],
    dm: ['TOP', 'ROWNUM', 'DATETIME', 'BIGINT', 'IDENTITY', 'ALL_TAB_COLUMNS', 'NVL', 'DBMS_LOB'],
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
  for (const engine of [...Object.keys(engineNames), 'opengauss-b', 'gaussdb-b']) {
    if (nativeEngine(engine)) continue
    ws.session.profile.engine = engine.replace(/-b$/, '')
    ws.session.connection.compatibility = engine.endsWith('-b') ? 'B' : ''
    const language = dialect(engine).language
    const words = ['SELECT', ...(keywords[engine] ?? [])]
    const parser = parserFor(engine)
    const source = keywordCompletionSource(parser, true)
    const offered = (await source(atMark('SELECT |', engine))).options.map(c => c.label)
    for (const word of words) assert.ok(offered.includes(word), engine + ' ' + word)
    if (engine.startsWith('gaussdb')) assert.ok(!offered.includes('DATETIME') && !offered.includes('ORIENTATION'))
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
  assert.match(added.sql, /^INSERT INTO shop\.books /)
  assert.match(editBlock('hive', base.columns, base.result, 0), /不保证唯一/)
  assert.equal(importPolicy('hive', false), 'direct')
  for (const type of ['array<int>', 'map<string,int>', 'struct<x:int>', 'uniontype<int,string>']) {
    assert.match(validateField('hive', { column: { type, nullable: true }, text: '{}', kind: 'value' }), /复杂类型/)
    assert.equal(validateField('hive', { column: { type, nullable: true }, text: '', kind: 'null' }), '')
  }
  const iris = context('duplicate', 'iris')
  iris.table = { ...iris.table, schema: 'SQLUser' }
  const copy = editRequest(iris, fieldsFor(iris))
  assert.match(copy.sql, /^INSERT INTO SQLUser\.books \(tenant, title, total\)/)
  assert.equal(importPolicy('iris', false), 'atomic')
  assert.equal(importPolicy('iris', true), 'current')
})

test('DM8 default inserts, duplicates and imports never supply IDENTITY, even when explicitly edited', () => {
  const id = { name: 'id', type: 'INT', jdbcType: 4, primaryKey: true, autoIncrement: true }
  const flag = { name: 'flag', type: 'BIT', jdbcType: -7, default: '1' }
  for (const columns of [[id], [id, flag]]) {
    const edit = { mode: 'insert', engine: 'dm', table: { ...table, schema: 'BSTEST2' },
      columns, row: 0, result: response({ columns, rows: [['12', '0'].slice(0, columns.length)] }) }
    const fields = fieldsFor(edit)
    assert.equal(locked('dm', 'insert', id), true)
    fields[0].kind = 'value'
    fields[0].text = '88'
    const request = editRequest(edit, fields)
    assert.equal(request.sql, 'INSERT INTO BSTEST2."books" DEFAULT VALUES')
    assert.deepEqual(request.params, [])
    const copy = { ...edit, mode: 'duplicate' }
    assert.equal(locked('dm', 'duplicate', id), true)
    const duplicate = editRequest(copy, fieldsFor(copy))
    assert.doesNotMatch(duplicate.sql, /"id"/)
    assert.deepEqual(duplicate.params, columns.length === 1 ? [] : ['0'])
    const report = inspectMapping('dm', columns, ['id'], [['42']])
    assert.match(report.errors.get(0), /生成列/)
    assert.deepEqual(report.missing, [])
  }
})

test('DM8 updates and deletes compare CLOB and BLOB data with typed DBMS_LOB predicates and preserve nulls', () => {
  const columns = [
    { name: 'id', type: 'INT', jdbcType: 4, primaryKey: true, autoIncrement: true },
    { name: 'body', type: 'CLOB', jdbcType: 2005 }, { name: 'raw_data', type: 'BLOB', jdbcType: 2004 },
    { name: 'missing', type: 'BLOB', jdbcType: 2004, nullable: true },
    { name: 'day', type: 'DATE', jdbcType: 91 }, { name: 'stamp', type: 'DATETIME', jdbcType: 93 },
    { name: 'offset_stamp', type: 'TIMESTAMP WITH TIME ZONE', jdbcType: 2014 },
    { name: 'offset_time', type: 'TIME WITH TIME ZONE', jdbcType: 2013 },
    { name: 'flag', type: 'BIT', jdbcType: -7 },
  ]
  const values = ['1', '原文', '0x00ff', null, '2026-03-30', '2026-01-02 03:04:05.123456',
    '2026-12-20 15:09:28.686684 +00:00', '03:04:05.123456 +05:45', '1']
  const edit = { mode: 'update', engine: 'dm', table: { ...table, schema: 'BSTEST2' },
    columns, row: 0, result: response({ columns, rows: [values] }) }
  const fields = fieldsFor(edit)
  for (const field of fields) assert.equal(validateField('dm', field), '', field.column.type)
  fields[1].text = '内容'
  fields[2].text = '0x25'
  const updated = editRequest(edit, fields)
  const deleted = editRequest({ ...edit, mode: 'delete' }, fields)
  for (const request of [updated, deleted]) {
    assert.match(request.sql, /WHERE "id" = \? AND DBMS_LOB.COMPARE\("body", \?\) = 0 AND DBMS_LOB.COMPARE\("raw_data", \?\) = 0 AND "missing" IS NULL/)
    assert.deepEqual(request.params.slice(-8), values.filter(v => v !== null))
    assert.deepEqual(request.paramTypes.slice(-8),
      ['INT', 'CLOB', 'BINARY', 'DATE', 'DATETIME', 'TIMESTAMP WITH TIME ZONE', 'TIME WITH TIME ZONE', 'BIT'])
  }
  assert.deepEqual(updated.params.slice(0, 2), ['内容', '0x25'])
  assert.deepEqual(updated.paramTypes.slice(0, 2), ['CLOB', 'BINARY'])
  assert.equal(paramType({ type: 'DATE', jdbcType: 93 }, 'dm'), 'TIMESTAMP')
  const report = inspectMapping('dm', columns, ['day', 'stamp', 'offset_stamp', 'offset_time', 'flag'],
    [['2023-02-29', '2024-01-01 24:00:00', '2026-12-20 15:09:28', '03:04:05 +05:91', '00101']])
  assert.equal(report.errors.size, 5)
})

test('DM8 distinguishes unknown scale, whole seconds, microsecond TIME and nanosecond timestamps', () => {
  const check = (type, scale, text) => validateField('dm', { column: { type, scale }, kind: 'value', text })
  for (const zone of [' Z', 'Z', '-12:59', '+14:00', '+1400', '+14', '-00:30'])
    assert.equal(check('TIME WITH TIME ZONE', 0, '12:34:56' + zone), '')
  for (const zone of ['-13', '-13:00', '+14:01', '+1500'])
    assert.match(check('TIMESTAMP WITH TIME ZONE', 6, '2024-02-29 12:34:56' + zone), /时区偏移/)
  for (const scale of [undefined, null, 9]) {
    assert.equal(check('TIMESTAMP', scale, '2024-02-29 12:34:56.123456789'), '')
    assert.equal(check('TIMESTAMP WITH TIME ZONE', scale, '2024-02-29 12:34:56.123456789 +05:45'), '')
    assert.equal(check('DATETIME', scale, '2024-02-29 12:34:56.123456789'), '')
    assert.match(check('TIME', scale, '12:34:56.1234567'), /6 位/)
    assert.match(check('TIME WITH TIME ZONE', scale, '12:34:56.1234567 -05:00'), /6 位/)
  }
  assert.match(check('TIME', 0, '12:34:56.1'), /到秒/)
  assert.equal(check('TIME', 0, '12:34:56.000000'), '')
  assert.match(check('DATETIME', 6, '2024-02-29 12:34:56.1234567'), /6 位/)
  assert.equal(check('TIMESTAMP', 3, '2024-02-29 12:34:56.123000000'), '')
  const report = inspectMapping('dm', [{ name: 'stamp', type: 'TIMESTAMP WITH TIME ZONE', scale: 3 }],
    ['stamp'], [['2024-02-29 12:34:56.123 +08:00'], ['2024-02-29 12:34:56.1234 +08:00']])
  assert.match(report.errors.get(0), /第 2 行.*3 位/)
})

test('column navigation opens the correct structure page, preserves script return and clears the highlight on ordinary open', async t => {
  const { default: Detail } = await server.ssrLoadModule('/src/database/ObjectDetails.vue')
  const columns = Array.from({ length: 178 }, (_, i) => ({ name: 'field_' + i, type: 'INT' }))
  const ws = open(t, async () => response({ columns }))
  const script = ws.tab.value
  await ws.openObject(table, 'columns', undefined, 'field_175')
  assert.equal(ws.backTarget.value.tab, script)
  const detail = ws.tab.value
  const html = await renderToString(h(Detail, { engine: 'mysql', tab: detail, busy: false, readOnly: true }))
  assert.match(html, /aria-current="true"[^>]*><td[^>]*><input[^>]*aria-label="选择 field_175"/)
  assert.doesNotMatch(html, /aria-label="选择 field_0"/)
  await ws.activateTab(script)
  await ws.openObject(table, 'columns')
  assert.equal(ws.tab.value, detail)
  assert.equal(detail.focusColumn, undefined)
})

test('the structure page displays exact decimal scale only when known, without duplicating type dimensions', async () => {
  const { default: Detail } = await server.ssrLoadModule('/src/database/ObjectDetails.vue')
  const columns = [
    { name: 'amount', type: 'DECIMAL', size: 18, scale: 2 },
    { name: 'whole', type: 'numeric', size: 12, scale: 0 },
    { name: 'unknown', type: 'NUMBER', size: 10 },
    { name: 'embedded', type: 'DECIMAL(16,4)', size: 16, scale: 4 },
    { name: 'integer', type: 'INT', size: 10, scale: 0 },
    { name: 'legacy', type: 'NUMBER', size: 0, scale: null },
  ]
  const html = await renderToString(h(Detail, {
    engine: 'dm', tab: { table, detail: 'columns', description: response({ columns }) }, busy: false, readOnly: false,
  }))
  assert.match(html, /title="DECIMAL\(18,2\)"[^>]*>18,2</)
  assert.match(html, /title="numeric\(12,0\)"[^>]*>12,0</)
  assert.match(html, />NUMBER<\/td><td[^>]*>10</)
  assert.match(html, />NUMBER<\/td><td[^>]*>—</)
  assert.match(html, />INT<\/td><td[^>]*>10</)
  assert.equal(html.match(/DECIMAL\(16,4\)/g)?.length, 1)
})

test('GaussDB DATEA, bit strings, offset and microsecond precision are consistent in row edits and import previews', () => {
  const columns = [
    { name: 'id', type: 'int8', jdbcType: -5, primaryKey: true },
    { name: 'fixed', type: 'bit', jdbcType: -7, size: 5 }, { name: 'variable', type: 'varbit', jdbcType: 1111, size: 10 },
    { name: 'active', type: 'bool', jdbcType: -7 }, { name: 'day', type: 'datea', jdbcType: 91 },
    { name: 'stamp', type: 'timestamp', jdbcType: 93 }, { name: 'offset_stamp', type: 'timestamptz', jdbcType: 93 },
    { name: 'offset_time', type: 'timetz', jdbcType: 92 }, { name: 'local_time', type: 'time', jdbcType: 92 },
  ]
  const values = ['1', '00101', '01010', 't', '2024-02-29 20:21:22 AD', '2024-02-29 21:22:23.456789',
    '2024-02-29 23:52:23.456789+08', '21:22:23.456789+05:30', '21:22:23.456789']
  for (const engine of ['gaussdb', 'gaussdb-b']) {
    const edit = { mode: 'update', engine, table: { ...table, schema: 'biz' }, columns, row: 0, result: response({ columns, rows: [values] }) }
    const fields = fieldsFor(edit)
    const validate = (i, text) => validateField(engine, { ...fields[i], text })
    assert.match(fieldHint('BIT', engine), /位串/)
    assert.match(fieldHint('DATEA', engine), /HH:mm:ss/)
    assert.equal(inspectMapping(engine, columns, columns.map(c => c.name), [values]).errors.size, 0)
    fields[1].text = '01001'
    const request = editRequest(edit, fields)
    assert.deepEqual(request.params, ['01001', ...values])
    assert.deepEqual(request.paramTypes, ['BIT', 'INT8', 'BIT', 'VARBIT', 'BOOL', 'DATEA', 'TIMESTAMP', 'TIMESTAMPTZ', 'TIMETZ', 'TIME'])
    assert.match(validate(1, 'true'), /位串/)
    assert.match(validate(1, '0'), /5 位/)
    assert.match(validate(2, '0'.repeat(11)), /10 位/)
    assert.match(validate(3, '01010'), /布尔值/)
    for (const stamp of ['2024-02-29', '2024-02-29 20:21:22', '2024-02-29 20:21:22.000 ad']) assert.equal(validate(4, stamp), '')
    assert.match(validate(4, '2024-02-29 20:21:22.01 AD'), /秒/)
    assert.match(validate(4, '2025-02-29 20:21:22 AD'), /有效日期/)
    assert.match(validate(5, '2024-02-29 20:21:22.1234567'), /精度/)
    assert.equal(validate(5, '2024-02-29 20:21:22.123456000'), '')
    for (const offset of ['Z', '+08', '+0800', ' -08:00']) assert.equal(validate(6, '2024-02-29 23:52:23.456789' + offset), '')
    assert.match(validate(6, '2024-02-29 23:52:23.456789+16:00'), /时区/)
    assert.match(validate(7, '21:22:23.4567891+08'), /精度/)
    assert.match(validate(8, '21:22:63'), /有效时间/)
  }
})

test('GaussDB and openGauss honor declared time scale in edits and imports without rejecting trailing zeroes', () => {
  for (const engine of ['gaussdb', 'gaussdb-b', 'opengauss', 'opengauss-b']) {
    for (const [type, prefix, suffix] of [
      ['time', '', ''], ['timetz', '', '+05:30'],
      ['timestamp', '2024-02-29 ', ''], ['timestamptz', '2024-02-29 ', '+08'],
    ]) {
      const column = { name: 'clock', type }
      const value = fraction => prefix + '12:34:56.' + fraction + suffix
      const check = (scale, fraction) => validateField(engine, { column: { ...column, scale }, kind: 'value', text: value(fraction) })
      for (const scale of [undefined, null, -1, 6]) {
        assert.equal(check(scale, '123456000'), '')
        assert.match(check(scale, '1234561'), /6 位/)
      }
      assert.equal(check(0, '000'), '')
      assert.match(check(0, '1'), /到秒/)
      assert.equal(check(3, '123000'), '')
      assert.match(check(3, '1234'), /3 位/)
      const report = inspectMapping(engine, [{ ...column, scale: 2 }], ['clock'], [[value('1200')], [value('123')]])
      assert.match(report.errors.get(0), /第 2 行.*2 位/)
    }
  }
})

test('openGauss edits follow native driver types across A, B and PG modes', () => {
  for (const mode of ['A', 'B', 'PG']) {
    const engine = sqlEngine('opengauss', mode)
    const b = mode === 'B'
    const columns = [
      { name: 'day', type: mode === 'A' ? 'timestamp' : 'date', jdbcType: mode === 'A' ? 93 : 91 },
      { name: 'stamp', type: b ? 'timestamptz' : 'timestamp', jdbcType: 93 },
      { name: 'clock', type: 'timetz', jdbcType: 92 },
      { name: 'flags', type: 'bit', size: 5, jdbcType: -7 },
      { name: 'bits', type: 'varbit', size: 10, jdbcType: b ? 1 : 1111 },
      { name: 'active', type: 'bool', jdbcType: 16 },
      { name: 'metadata', type: 'jsonb', jdbcType: b ? 1 : 1111 },
    ]
    const date = mode === 'A' ? '2024-02-29 20:21:22' : '2024-02-29'
    const stamp = '2024-02-29 21:22:23.456789' + (b ? '+08' : '')
    const values = [date, stamp, '21:22:23.456789+05:30', '00101', '01010', b ? '1' : 't', '{"id":1}']
    const mapping = columns.map(c => c.name)
    assert.equal(inspectMapping(engine, columns, mapping, [values]).errors.size, 0, mode)
    const bad = [...values]
    bad[0] = '2024-02-29 20:21:22 AD'
    bad[1] = b ? stamp.slice(0, -3) : stamp + '+08'
    bad[2] = '11:14:15'
    bad[3] = 'true'
    bad[6] = '{invalid}'
    const report = inspectMapping(engine, columns, mapping, [bad])
    assert.deepEqual([...report.errors.keys()], [0, 1, 2, 3, 6])
  }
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
  assert.match(update.sql, /^UPDATE app\.books SET note = \?, flags = \? WHERE id = \?/)
  assert.match(update.sql, /CAST\(meta AS TEXT\) = \? AND CAST\(pair AS TEXT\) = \?/)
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
  assert.equal(empty.options[0].apply, 'events')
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

test('table hints work in a fresh editor before the object browser has been opened', async () => {
  const tables = []
  const calls = []
  const connection = { catalog: 'shop', schema: 'internal' }
  const source = metadataSource('doris', { tables: () => tables, connection: () => connection,
    lookup: async (path, exact, context) => { calls.push([path, exact, context]); return [{ ...table, ...context }] } })
  for (const text of ['SELECT * FROM |', 'SELECT * FROM bo|']) {
    const matches = await source(atMark(text, 'doris'))
    assert.equal(matches.options[0].apply, 'books')
  }
  assert.deepEqual(calls, [[[''], false, connection], [['bo'], false, connection]])
})

test('SQL completion keeps same-named tables in separate Doris and StarRocks catalogs', async () => {
  const internal = { ...table, schema: 'internal' }
  const lake = { ...table, schema: 'lake' }
  const tables = [internal, lake]
  const columns = new Map(tables.map(t => [objectKey(t), [{ name: t.schema + '_id', type: 'BIGINT' }]]))
  for (const engine of ['doris', 'starrocks']) {
    const source = metadataSource(engine, { tables: () => tables, connection: () => internal, describe: async () => columns })
    for (const [sql, name] of [
      ['SELECT books.| FROM books', 'internal_id'],
      ['SELECT shop.books.| FROM shop.books', 'internal_id'],
      ['SELECT lake.shop.books.| FROM lake.shop.books', 'lake_id'],
      ['SELECT books.| FROM lake.shop.books', 'lake_id'],
    ]) {
      const matches = await source(atMark(sql, engine))
      assert.deepEqual(matches.options.map(o => o.label), [name], sql)
    }
  }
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

test('alias completion quotes non-ASCII column names with the dialect delimiters', async () => {
  for (const [engine, schema, name] of [
    ['postgresql', 'biz', 'sales'], ['opengauss', 'biz', 'sales'], ['kingbase', 'biz', 'sales'],
    ['oracle', 'OPS', 'SALES'], ['h2', 'PUBLIC', 'SALES'],
    ['sqlserver', 'dbo', 'sales'], ['doris', '', 'sales'],
    ['starrocks', '', 'sales'], ['sqlite', '', 'sales'],
  ]) {
    const t = { ...table, name, schema }
    const tables = [t]
    const completions = metadataSource(engine, {
      tables: () => tables,
      describe: async () => new Map([[objectKey(t), [{ name: '客群', type: 'TEXT' }]]]),
    })
    const context = atMark('SELECT x.| FROM ' + name + ' x', engine)
    const columns = await completions(context)
    const q = dialect(engine).quote ?? '"'
    assert.equal(columns?.options[0]?.apply, q + '客群' + (q === '[' ? ']' : q), engine)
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

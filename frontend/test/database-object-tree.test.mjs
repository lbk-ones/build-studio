import test from 'node:test'
import assert from 'node:assert/strict'
import { h, reactive, shallowRef } from 'vue'
import { setImmediate as settle } from 'node:timers/promises'
import { databaseComponent, mountClient } from '../test-support/database-client.mjs'
import { engineNames, metadataTemplate, nativeEngine } from '../src/database/engineTemplate.ts'
import { objectFolders } from '../src/database/objectFolders.ts'
import { redisKeyRows } from '../src/database/redisKeyTree.ts'
import { dorisInspections } from '../src/database/objectTree.ts'
import { splitSQL } from '../src/database/sqlScript.ts'

const table = { type: 'TABLE', name: 'books', schema: 'public', catalog: 'library', comment: '' }
const connection = (sessionId, kinds) => ({
  sessionId, catalog: table.catalog, schema: table.schema,
  metadata: { kinds, globals: { ROLE: 'server' }, namespaces: [
    { kind: 'DATABASE', field: 'catalog' }, { kind: 'SCHEMA', field: 'schema', selectable: true },
  ] },
})
async function click(el) {
  assert.ok(el && !el.props.disabled)
  el.props.onClick({ stopPropagation() {} })
  await settle()
}

function mockStorage(t) {
  const previous = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  const records = new Map()
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {
    getItem: key => records.get(key) ?? null,
    setItem: (key, value) => records.set(key, value),
    removeItem: key => records.delete(key),
  } })
  t.after(() => {
    if (previous) Object.defineProperty(globalThis, 'localStorage', previous)
    else delete globalThis.localStorage
  })
  return records
}

async function mount(t, request, props = {}, visible = shallowRef(true)) {
  const Browser = await databaseComponent(t, 'ObjectBrowser', {
    '../studio': 'export const copyText = () => {}, errorText = e => e.message',
    './TableDesigner.vue': 'export default "table-designer"',
    './NativeCreateDialog.vue': 'import { h } from "vue"; export default props => h("native-create", props)',
    './ScopePicker.vue': 'export default "scope-picker"',
    // Keep the context menu accessible without an Element Plus popup portal.
    'element-plus': `export const ElDropdown = (_, { slots }) => [slots.default(), slots.dropdown()],
      ElDropdownMenu = (_, { slots }) => slots.default(), ElDropdownItem = 'button'`,
  })
  const session = reactive({ profile: { engine: 'postgresql', database: 'library' }, connection: connection('a', ['TABLE']) })
  const client = mountClient(t, () => h(Browser, {
    session, request, revision: 0, disabled: false, busy: false, visible: visible.value,
    loadDescription: () => assert.fail('unexpected describe'), descriptionFor: () => undefined, ...props,
  }))
  const buttons = () => client.all().filter(el => el.type === 'button')
  const content = el => client.all(el).map(node => node.text).join('').trim()
  const button = name => buttons().find(el => el.props['aria-label'] === name || content(el) === name)
  const folders = () => buttons().filter(el => el.props.class === 'folder')
  await settle()
  return { ...client, button, content, folders, session }
}

test('equivalent session metadata preserves visible views and selection without reloading either page', async t => {
  const kinds = ['TABLE', 'VIEW']
  const session = reactive({ profile: { engine: 'postgresql' }, connection: connection('a', kinds) })
  const calls = []
  const { folders, role } = await mount(t, async req => {
    calls.push(req.objectType)
    return { objects: [req.objectType === 'TABLE' ? table : { ...table, name: 'reading', type: 'VIEW' }] }
  }, { session })
  await click(folders()[1])
  await click(role('treeitem')[1])
  session.connection = connection('a', [...kinds])
  await settle()
  assert.deepEqual(calls, kinds)
  assert.deepEqual(role('treeitem').map(el => el.props['aria-label']), ['books', 'reading'])
  assert.equal(role('treeitem')[1].props['aria-selected'], true)
  session.connection = connection('a', [...kinds, 'SEQUENCE'])
  await settle()
  assert.deepEqual(calls, [...kinds, 'TABLE'])
})

test('refresh keeps both relation pages through errors, verifies a transient empty page and accepts a confirmed deletion', async t => {
  const revision = shallowRef(0)
  const session = reactive({ profile: { engine: 'postgresql' }, connection: connection('a', ['TABLE', 'VIEW']) })
  const pending = Promise.withResolvers()
  let round = 0
  const { button, folders, role } = await mount(t, async req => {
    if (req.objectType === 'VIEW') return { objects: [{ ...table, name: 'reading', type: 'VIEW' }] }
    switch (++round) {
      case 2: return pending.promise
      case 3: case 5: case 6: return { objects: [] }
      default: return { objects: [table] }
    }
  }, { session, get revision() { return revision.value } })
  const names = () => role('treeitem').map(el => el.props['aria-label'])
  await click(folders()[1])
  await click(role('treeitem')[0])
  revision.value++
  await settle()
  assert.deepEqual(names(), ['books', 'reading'])
  pending.reject(Object.assign(new Error('temporary'), { result: { sqlState: '0A000' } }))
  await settle()
  assert.deepEqual(names(), ['books', 'reading'])
  assert.equal(role('alert').length, 1)
  await click(button('重试'))
  assert.equal(round, 4)
  assert.deepEqual(names(), ['books', 'reading'])
  assert.equal(role('treeitem')[0].props['aria-selected'], true)
  await click(button('刷新「表」'))
  assert.equal(round, 6)
  assert.deepEqual(names(), ['reading'])
  assert.equal(folders().length, 2)
})

test('switching catalog in the same session discards stale table, completion and catalog responses', async t => {
  const old = Promise.withResolvers(), listing = Promise.withResolvers()
  const browser = shallowRef()
  const session = reactive({ profile: { engine: 'doris' }, connection: {
    sessionId: 'same', schema: 'internal', catalog: 'sales', metadata: metadataTemplate('doris'),
  } })
  let calls = 0, hints = []
  const { folders, role, button } = await mount(t, req => {
    if (req.action === 'schemas') return ++calls === 1 ? listing.promise : { objects: [{ name: 'lake' }] }
    if (req.schema === 'internal') return old.promise
    return { objects: [{ ...table, schema: '', catalog: '', name: 'now' }] }
  }, { session, ref: browser, onUpdate: value => { hints = value } })
  await click(folders()[0])
  const lookup = browser.value.lookup(['books'], true)
  session.connection.schema = 'lake'
  await settle()
  await click(folders()[0])
  old.resolve({ objects: [table] })
  listing.resolve({ objects: [{ name: 'gone' }] })
  await settle()
  assert.deepEqual(await lookup, [])
  assert.equal(button('目录 gone'), undefined)
  assert.deepEqual(role('treeitem').map(el => el.props['aria-label']), ['now'])
  assert.deepEqual(hints.map(o => [o.schema, o.catalog, o.name]), [['lake', 'sales', 'now']])
})

test('folder and namespace context menus offer a new query without changing the selected connection', async t => {
  const emitted = []
  const { button, session, role } = await mount(t, async () => ({ objects: [table] }), {
    onQuery: sql => emitted.push(sql), onConnectionMenu: () => emitted.push('menu'),
    onTableMenu: (_, item) => emitted.push(item.name),
  })
  const evt = { preventDefault() {} }
  button('模式 public').props.onContextmenu(evt)
  role('treeitem')[0].props.onContextmenu(evt)
  await click(button('新建查询'))
  assert.deepEqual(emitted, ['menu', 'books', ''])
  assert.equal(session.connection.schema, 'public')
})

test('Doris inspections are read-only server shortcuts even without ROLE privileges', async t => {
  const opened = []
  const session = { profile: { engine: 'doris' }, connection: {
    sessionId: 's', catalog: 'sales', schema: 'internal', metadata: { ...metadataTemplate('doris'), kinds: ['TABLE'] },
  } }
  const { button, folders } = await mount(t, async req => {
    assert.equal(req.action, 'schemas')
    return { objects: [] }
  }, { session, onInspectServer: (sql, name) => opened.push([sql, name]) })
  await click(button('Server Objects'))
  assert.equal(folders().length, 1)
  for (const { label, sql } of dorisInspections) {
    const [statement] = splitSQL(sql, 'doris')
    assert.equal(statement.write, false)
    assert.equal(statement.verb, 'SHOW')
    await click(button(label))
    assert.deepEqual(opened.at(-1), [sql, label])
  }
  assert.equal(opened.length, 5)
})

test('the session sidebar shows the namespace immediately but initially leaves all object folders closed', async t => {
  const calls = []
  const { session, folders, button, role } = await mount(t, async req => {
    calls.push(req.action)
    return { objects: [table] }
  }, { initiallyCollapsed: true })
  assert.ok(button('数据库 library'))
  assert.ok(folders().length)
  assert.ok(folders().every(folder => !folder.props['aria-expanded']))
  assert.deepEqual(calls, [])
  await click(folders()[0])
  assert.deepEqual(calls, ['tables'])
  assert.equal(role('treeitem').length, 1)
  session.connection = connection('reconnected', ['TABLE', 'VIEW'])
  await settle()
  assert.equal(folders().length, 2)
  assert.ok(folders().every(folder => !folder.props['aria-expanded']))
  assert.deepEqual(calls, ['tables'])
})

test('table and view refresh preserve closed folders and cache their new pages for the next expansion', async t => {
  const calls = []
  const session = reactive({ profile: { engine: 'postgresql' }, connection: connection('a', ['TABLE', 'VIEW']) })
  const { folders, button, role, all, content } = await mount(t, async ({ objectType }) => {
    calls.push(objectType)
    return { objects: [{ ...table, name: objectType === 'VIEW' ? 'reading' : 'books', type: objectType }] }
  }, { session, initiallyCollapsed: true })
  const expanded = () => folders().map(el => el.props['aria-expanded'])
  await click(button('刷新「表」'))
  assert.deepEqual(expanded(), [false, false])
  const menu = all().find(el => el.type === 'button' && content(el) === '刷新「视图」')
  await click(menu)
  assert.deepEqual(expanded(), [false, false])
  assert.equal(role('treeitem').length, 0)
  await click(folders()[0])
  await click(folders()[1])
  assert.deepEqual(role('treeitem').map(el => el.props['aria-label']), ['books', 'reading'])
  assert.deepEqual(calls, ['TABLE', 'VIEW'])
  await click(folders()[0])
  await click(button('刷新「视图」'))
  assert.deepEqual(expanded(), [false, true])
  assert.deepEqual(calls, ['TABLE', 'VIEW', 'VIEW'])
})

test('root context actions leave the tree expanded and the right-hand refresh reloads just one folder', async t => {
  const requests = [], events = []
  const { find, folders, role } = await mount(t, async req => {
    requests.push(req)
    return { objects: [table] }
  }, { onConnectionMenu: event => events.push(event) })
  const root = find('connection-node')
  const event = { preventDefault() {}, shiftKey: true, key: 'F10' }
  root.props.onContextmenu(event)
  for (const listener of [root.props.onKeydown].flat()) listener(event)
  assert.deepEqual(events, [event, event])
  assert.equal(root.props['aria-expanded'], true)
  const refresh = find('refresh-folder')
  assert.ok(refresh.parent === folders()[0].parent)
  await click(refresh)
  assert.deepEqual(requests.map(r => [r.action, r.objectType]), [['tables', 'TABLE'], ['tables', 'TABLE']])
  assert.equal(role('treeitem').length, 1)
})

test('connection properties display session and profile without exposing secrets or editable settings', async t => {
  const Properties = await databaseComponent(t, 'ConnectionProperties', {
    '../components/Modal.vue': 'export default (_, { slots }) => slots.default()',
    './api': 'export const localDatabaseID = "local"',
  })
  const session = reactive({
    profile: { name: '数据集市', engine: 'starrocks', driverId: 'starrocks@1', agentId: 'remote', user: 'reader',
      ssl: true, trustedCertificate: 'cert-contents', options: { token: 'option-secret' }, host: 'db.local', port: 9030 },
    connection: { product: 'StarRocks', version: '3.4', schema: 'lake', catalog: 'sales', readOnly: true },
  })
  const { all } = mountClient(t, () => h(Properties, { session, agent: 'demo' }))
  const text = all().map(el => el.text).join(' ')
  for (const value of ['数据集市', 'Agent · demo', 'reader', 'db.local', '9030', '只读模式', 'lake / sales', 'StarRocks 3.4'])
    assert.ok(text.includes(value), value)
  assert.doesNotMatch(text, /cert-contents|option-secret/)
  assert.equal(all().some(el => ['input', 'select', 'textarea'].includes(el.type)), false)
})

test('hidden object browser does no discovery, but SQL lookup still works before the first expansion', async t => {
  const browser = shallowRef(), visible = shallowRef(false)
  const calls = []
  const { role, find } = await mount(t, async req => {
    calls.push(req)
    return { objects: [table] }
  }, { ref: browser }, visible)
  assert.deepEqual(calls, [])
  assert.equal((await browser.value.lookup(['books'], true))[0].name, 'books')
  assert.equal(calls[0].table, 'books')
  assert.equal(role('treeitem').length, 0)
  visible.value = true
  await settle()
  assert.equal(role('treeitem').length, 1)
  assert.equal(find('object-list').contains(find('connection-head')), false, 'the connection row must not scroll')
  visible.value = false
  await settle()
  visible.value = true
  await settle()
  assert.equal(calls.length, 2)
})

for (const engine of ['doris', 'starrocks']) test(engine + ' pages through catalogs, scopes the database picker and isolates names', async t => {
  mockStorage(t)
  const initial = engine === 'doris' ? 'internal' : 'default_catalog'
  const other = 'lake.2'
  const session = reactive({
    profile: { id: 'profile', name: engine, agentId: engine === 'doris' ? 'local' : 'remote', engine },
    connection: { sessionId: 'first', catalog: 'library', schema: initial, metadata: metadataTemplate(engine) },
  })
  const browser = shallowRef(), calls = []
  let hints
  const { all, button, find, role, folders } = await mount(t, async req => {
    calls.push(req)
    if (req.action === 'schemas') return {
      objects: (req.offset ? [other, 'warehouse'] : [initial, other]).map(name => ({ name })), more: !req.offset,
    }
    return { objects: [{ ...table, schema: req.schema, catalog: req.catalog }] }
  }, { session, ref: browser, onUpdate: items => { hints = items } })
  const pickers = () => all().filter(el => el.type === 'scope-picker')
  const picker = name => pickers().find(el => el.props.schema === name)
  const apply = async (name, values) => {
    picker(name).props['onUpdate:modelValue'](values)
    await settle()
  }
  assert.deepEqual(calls.map(r => [r.action, r.offset]), [['schemas', 0], ['schemas', 2]])
  assert.deepEqual(pickers().map(el => el.props.schema), [initial, other, 'warehouse'])
  assert.ok(pickers().every(el => el.props.action === 'catalogs' && el.parent.parent.props['data-kind'] === 'DATABASE'))
  assert.deepEqual(picker(initial).props['model-value'], ['library'])
  assert.deepEqual(picker(other).props['model-value'], [])
  await apply(other, ['library', 'analytics'])
  assert.equal(find('scope-chips'), undefined)
  assert.equal(calls.length, 2, 'opening a catalog must not scan every database')
  await click(folders()[0])
  assert.equal(calls.at(-1).schema, initial)
  await browser.value.locate({ ...table, schema: other })
  assert.deepEqual(hints.map(o => o.schema), [initial, other])
  assert.deepEqual(role('treeitem').map(row => row.props['aria-selected']), [false, true])
  await browser.value.lookup(['library', 'books'], true, session.connection)
  assert.equal(calls.at(-1).schema, initial, 'SQL lookup must honor the connection, not the selected branch')
  await browser.value.lookup([other, 'analytics', 'books'], true, session.connection)
  assert.deepEqual([calls.at(-1).schema, calls.at(-1).catalog], [other, 'analytics'])
  assert.equal(session.connection.schema, initial)
  await click(button('目录 ' + other))
  assert.equal(role('treeitem').length, 1)
  await click(button('目录 ' + other))
  session.connection = { ...session.connection, sessionId: 'second' }
  await settle()
  assert.deepEqual(picker(other).props['model-value'], ['library', 'analytics'])
  assert.deepEqual(picker(initial).props['model-value'], ['library'])
  await apply(initial, ['events'])
  session.connection = { ...session.connection, sessionId: 'both-selected' }
  await settle()
  await browser.value.lookup(['books'], true)
  assert.deepEqual([calls.at(-1).schema, calls.at(-1).catalog], [initial, 'events'],
    'after reconnect the first active database belongs to the current catalog regardless of save order')
  await apply(other, [])
  assert.deepEqual(picker(other).props['model-value'], [])
  assert.deepEqual(picker(initial).props['model-value'], ['events'])
  await apply(initial, [])
  await apply(other, ['history'])
  session.connection = { ...session.connection, sessionId: 'third', catalog: 'changed' }
  await settle()
  assert.deepEqual(picker(initial).props['model-value'], ['changed'])
  assert.deepEqual(picker(other).props['model-value'], ['history'])
  assert.equal(all().filter(el => el.props['aria-label'] === 'Server Objects' && el.type === 'button').length, 1)
  assert.equal(all().filter(el => el.type === 'button').at(-1).props['aria-label'], 'Server Objects')
})

test('catalog errors allow retry and a late page from a former session cannot replace the new list', async t => {
  const old = Promise.withResolvers()
  const session = reactive({ profile: { engine: 'doris' },
    connection: { sessionId: 'one', catalog: '', schema: 'internal', metadata: metadataTemplate('doris') } })
  let count = 0
  const { button, role } = await mount(t, async req => {
    assert.equal(req.action, 'schemas')
    if (++count === 1) return old.promise
    if (count === 2) throw new Error('unavailable')
    return { objects: [{ name: 'current' }] }
  }, { session })
  session.connection = { ...session.connection, sessionId: 'two' }
  await settle()
  assert.ok(button('新建表').props.disabled)
  assert.ok(button('目录 internal'))
  assert.equal(role('alert').length, 1)
  await click(button('重试'))
  old.resolve({ objects: [{ name: 'stale' }] })
  await settle()
  assert.ok(button('目录 current'))
  assert.equal(button('目录 stale'), undefined)
  assert.equal(role('alert').length, 0)
})

test('Database Objects belong to the database and preserve each selected schema when reading routines', async t => {
  const calls = []
  const { all, button, folders, session, content } = await mount(t, async req => {
    calls.push(req)
    return { objects: [] }
  })
  session.connection = connection('b', ['TABLE', 'FUNCTION', 'INDEX', 'ROLE', 'EXTENSION'])
  session.connection.metadata.globals.EXTENSION = 'database'
  await settle()
  const picker = all().find(el => el.type === 'scope-picker')
  assert.equal(picker.parent.props.class, 'connection-head')
  picker.props['onUpdate:modelValue'](['public', 'reports'])
  await settle()
  const database = all().find(el => el.props['data-kind'] === 'DATABASE')
  assert.ok(database.contains(button('Database Objects')))
  assert.ok(!database.contains(button('Server Objects')))
  assert.equal(all().filter(el => el.type === 'button' && el.props['aria-label'] === 'Database Objects').length, 1)
  await click(button('模式 public'))
  await click(button('模式 reports'))
  await click(button('Database Objects'))
  const functions = folders().filter(el => content(el) === '函数')
  assert.equal(functions.length, 2)
  const extensions = folders().filter(el => content(el) === '扩展')
  assert.equal(extensions.length, 1)
  await click(extensions[0])
  assert.deepEqual([calls.at(-1).objectType, calls.at(-1).catalog, calls.at(-1).schema], ['EXTENSION', 'library', ''])
  await click(functions[1])
  assert.deepEqual([calls.at(-1).action, calls.at(-1).catalog, calls.at(-1).schema], ['objects', 'library', 'reports'])
})

test('JDBC manifests offer both object groups and honor the negotiated subset', () => {
  for (const engine of Object.keys(engineNames).filter(name => !nativeEngine(name))) {
    const model = metadataTemplate(engine)
    const folders = objectFolders(engine, model)
    assert.deepEqual(folders.map(f => f.kind), model.kinds, engine + ' has unlabeled object kinds')
    assert.ok(folders.some(f => !f.global && !f.relation), engine + ' lacks Database Objects')
    assert.ok(folders.some(f => f.global), engine + ' lacks Server Objects')
    assert.deepEqual(objectFolders(engine, { ...model, kinds: [] }), [])
  }
})

test('ClickHouse dictionaries are scoped to a database while disks belong to the connection', async t => {
  const calls = []
  const session = reactive({
    profile: { engine: 'clickhouse', database: 'dev' },
    connection: { sessionId: 'c', catalog: 'dev', schema: '', metadata: metadataTemplate('clickhouse') },
  })
  const { button, folders, content } = await mount(t, async req => {
    calls.push([req.action, req.objectType, req.catalog, req.schema])
    return { objects: [] }
  }, { session, initiallyCollapsed: true })
  await click(button('Database Objects'))
  await click(button('Server Objects'))
  assert.deepEqual(calls, [])
  await click(folders().find(el => content(el) === '字典'))
  await click(folders().find(el => content(el).startsWith('磁盘')))
  assert.deepEqual(calls, [['objects', 'DICTIONARY', 'dev', ''], ['objects', 'DISK', undefined, undefined]])
})

test('native creation opens the clicked database folder and refreshes only its collection page', async t => {
  const session = reactive({
    profile: { name: 'mongo', engine: 'mongodb', database: 'books' },
    connection: { sessionId: 'm', catalog: 'books', schema: '', metadata: {
      kinds: ['COLLECTION', 'MONGO VIEW'], namespaces: [{ kind: 'DATABASE', field: 'catalog', selectable: true }],
    } },
  })
  const calls = []
  const { button, all, role } = await mount(t, async req => {
    calls.push([req.objectType, req.catalog, req.table])
    return { objects: [{ type: 'COLLECTION', name: req.table || 'old', catalog: req.catalog }], more: !req.table }
  }, { session, createNative: async () => {}, initiallyCollapsed: true })
  all().find(el => el.type === 'scope-picker').props['onUpdate:modelValue'](['books', 'archive'])
  await settle()
  const groups = all().filter(el => el.type === 'button' && el.props['aria-label'] === 'Database Objects')
  await click(groups[1])
  assert.ok(button('创建集合'))
  await click(button('创建集合 · archive'))
  const dialog = () => all().find(el => el.type === 'native-create')
  for (let i = 0; !dialog() && i < 40; i++) await new Promise(resolve => setTimeout(resolve, 5))
  assert.deepEqual(dialog().props.target, { engine: 'mongodb', sessionId: 'm', catalog: 'archive' })
  await dialog().props.onCreated('new')
  assert.deepEqual(calls, [['COLLECTION', 'archive', undefined], ['COLLECTION', 'archive', 'new']])
  assert.equal(role('treeitem')[0].props['aria-selected'], true)
  assert.equal(groups[0].props['aria-expanded'], false)
  session.connection.readOnly = true
  await settle()
  assert.ok(!button('创建集合') && !button('创建集合 · archive'))
})

test('MongoDB views are listed as objects, offered for completion and opened with a scoped find command', async t => {
  const calls = [], commands = []
  let hints
  const view = { type: 'MONGO VIEW', name: 'published', catalog: 'books', schema: '', comment: '' }
  const session = reactive({
    profile: { name: 'mongo', engine: 'mongodb', database: 'books' },
    connection: { sessionId: 'm', catalog: 'books', schema: '', metadata: {
      kinds: ['COLLECTION', 'MONGO VIEW'], namespaces: [{ kind: 'DATABASE', field: 'catalog', selectable: true }],
    } },
  })
  const { button, role, folders } = await mount(t, async req => {
    calls.push(req)
    return { objects: [view] }
  }, { session, onCommand: text => commands.push(JSON.parse(text)), onUpdate: values => { hints = values } })
  await click(button('Database Objects'))
  await click(folders()[1])
  assert.equal(calls.at(-1).action, 'objects')
  assert.equal(calls.at(-1).objectType, view.type)
  assert.deepEqual(hints, [view])
  role('treeitem')[0].props.onDblclick({})
  assert.deepEqual(commands, [{ find: 'published', filter: {}, limit: 100, $db: 'books' }])
})

test('Redis search opens matching prefixes and preserves empty key segments without changing the underlying object', () => {
  const entries = ['', ':', ':account::', 'account', 'account:1', 'a:'.repeat(10000)].map((name, i) =>
    ({ id: String(i), object: { type: 'KEY', name, catalog: '0' } }))
  const rows = redisKeyRows(entries, new Set(), true)
  const leaf = name => rows.find(row => row.object?.name === name)
  assert.equal(leaf(':account::').depth, 3)
  assert.equal(leaf(':account::').label, '（空）')
  assert.equal(rows[leaf(':account::').parent].prefix, ':account::')
  assert.equal(rows[leaf(':').parent].label, '（空）')
  assert.equal(leaf('account:1').label, '1')
  assert.equal(leaf('account').depth, 0)
  assert.ok(rows.length < 50)
  assert.ok(entries.every(entry => leaf(entry.object.name).object === entry.object))
  const prefix = rows.find(row => row.prefix === 'account:')
  const hidden = redisKeyRows(entries, new Set([prefix.id]), true)
  assert.ok(!hidden.some(row => row.object?.name === 'account:1'))
})

test('Redis prefixes merge SCAN pages, navigate visible rows and isolate the same key in two databases', async t => {
  const session = reactive({
    profile: { engine: 'redis', database: '0' },
    connection: { sessionId: 'r', catalog: '0', schema: '', metadata: {
      kinds: ['KEY'], namespaces: [{ kind: 'DATABASE', field: 'catalog', selectable: true }],
    } },
  })
  const calls = [], commands = [], inserts = []
  let hints
  const { all, role, folders, button, focused, content } = await mount(t, async req => {
    calls.push([req.catalog, req.offset])
    const names = req.offset ? ['user:1', 'user:2'] : ['user', 'user:1', 'user::name']
    return { objects: names.map(name => ({ type: 'KEY', name, comment: 'string', catalog: req.catalog, schema: '' })), more: !req.offset }
  }, { session, onCommand: text => commands.push(text), onUpdate: values => { hints = values }, onInsert: name => inserts.push(name) })
  const picker = all().find(el => el.type === 'scope-picker')
  picker.props['onUpdate:modelValue'](['0', '3'])
  await settle()
  for (const el of all().filter(el => el.type === 'button' && el.props['aria-label'] === 'Database Objects')) await click(el)
  assert.deepEqual(calls, [])
  await click(folders()[0])
  await click(folders()[1])
  const rows = name => role('treeitem').filter(el => el.props['aria-label'] === name)
  const key = async (el, key) => {
    el.parentElement = { querySelectorAll: () => el.parent.children.filter(row => row.props.role === 'treeitem') }
    for (const handler of [el.props.onKeydown].flat()) handler({ key, target: el, currentTarget: el, preventDefault() {} })
    await settle()
  }
  assert.equal(rows('user · string').length, 2)
  const [first, second] = rows('键前缀 user:')
  await key(first, 'ArrowRight')
  assert.equal(first.props['aria-expanded'], true)
  assert.equal(second.props['aria-expanded'], false)
  await key(first, 'ArrowRight')
  const nested = rows('键前缀 user::')[0]
  assert.equal(focused(), nested)
  await key(nested, 'Enter')
  await key(nested, 'ArrowDown')
  const item = rows('user::name · string')[0]
  assert.equal(focused(), item)
  assert.equal(item.props['aria-level'], 3)
  assert.match(content(item), /^name/)
  await key(item, 'Enter')
  await click(button('插入对象名'))
  assert.deepEqual(inserts, ['user::name'])
  assert.deepEqual(commands, ['@0 GET "user::name"'])
  await key(item, 'ArrowLeft')
  assert.equal(focused(), nested)
  await click(button('加载更多键'))
  assert.deepEqual(calls, [['0', 0], ['3', 0], ['0', 3]])
  assert.equal(rows('user:1 · string').length, 1)
  assert.equal(rows('user:2 · string').length, 1)
  assert.equal(item.props['aria-selected'], true)
  assert.equal(hints.length, 7)
  assert.ok(hints.every(h => h.type === 'KEY'))
  await click(second)
  rows('user:1 · string')[1].props.onDblclick({})
  assert.equal(commands.at(-1), '@3 GET "user:1"')
  await click(button('刷新「键」'))
  assert.equal(rows('user:2 · string').length, 0)
  assert.equal(hints.length, 6)
})

test('only negotiated routine definitions open a DDL tab and carry the selected overload', async t => {
  const opened = [], inserts = []
  const fn = { ...table, name: 'sum_pay', type: 'FUNCTION', specificName: 'sum_pay_2' }
  const { session, button, role, folders } = await mount(t, async req => ({
    objects: [req.objectType === 'FUNCTION' ? fn : { ...fn, name: 'seq', type: 'SEQUENCE' }],
  }), { onOpen: (...args) => opened.push(args), onInsert: text => inserts.push(text) })
  session.connection = connection('new', ['FUNCTION', 'SEQUENCE'])
  session.connection.metadata.definitions = ['FUNCTION']
  await settle()
  assert.equal(button('Server Objects'), undefined)
  await click(button('Database Objects'))
  await click(folders()[0])
  await click(folders()[1])
  role('treeitem')[0].props.onDblclick({})
  role('treeitem')[1].props.onDblclick({})
  assert.deepEqual(opened, [[fn, 'ddl']])
  assert.deepEqual(inserts, ['seq'])
})

test('nested namespace branches keep the actual catalog, switch databases and retain collapsed pages', async t => {
  const calls = []
  const session = reactive({
    profile: { name: '开发 Doris', engine: 'doris', database: 'dcm' },
    connection: { sessionId: 'd', product: 'Doris', catalog: 'dcm', schema: '', metadata: {
      kinds: ['TABLE'], namespaces: [
        { kind: 'CATALOG', field: 'context', name: 'internal' },
        { kind: 'DATABASE', field: 'catalog', selectable: true },
      ],
    } },
  })
  const { button, role, all, find } = await mount(t, async req => {
    calls.push(req.catalog)
    return { objects: [{ ...table, name: req.catalog === 'dcm' ? 'dwd_object' : 'archive_object', catalog: req.catalog, schema: '' }] }
  }, { session })
  const branches = () => all().filter(el => el.props['data-kind']).map(el => el.props['data-kind'])
  assert.deepEqual(branches(), ['CATALOG', 'DATABASE'])
  assert.equal(role('treeitem')[0].props['aria-label'], 'dwd_object')
  await click(button('目录 internal'))
  assert.deepEqual(branches(), ['CATALOG'])
  assert.equal(role('treeitem').length, 0)
  await click(button('连接 开发 Doris'))
  assert.deepEqual(branches(), [])
  await click(button('连接 开发 Doris'))
  await click(button('目录 internal'))
  assert.deepEqual(calls, ['dcm'])
  assert.ok(find('object-row'))
  const picker = all().find(el => el.type === 'scope-picker')
  assert.equal(picker.props.action, 'catalogs')
  picker.props['onUpdate:modelValue'](['archive'])
  await settle()
  assert.ok(button('数据库 archive'))
  assert.deepEqual(calls, ['dcm', 'archive'])
  assert.equal(session.connection.catalog, 'dcm')
  assert.equal(role('treeitem')[0].props['aria-label'], 'archive_object')
})

test('collapsing the database leaves the server and storage folders accessible', async t => {
  const { session, button, folders, content, role } = await mount(t, async req =>
    ({ objects: req.action === 'tables' ? [table] : [{ name: 'reader', type: 'ROLE' }] }))
  session.connection = connection('b', ['TABLE', 'ROLE', 'TABLESPACE'])
  session.connection.metadata.globals.TABLESPACE = 'storage'
  await settle()
  await click(button('数据库 library'))
  await click(button('Server Objects'))
  assert.deepEqual(folders().map(el => content(el)), ['角色管理', '表空间存储'])
  await click(folders()[0])
  assert.equal(role('treeitem')[0].props['aria-label'], 'reader')
  await click(button('数据库 library'))
  assert.equal(role('treeitem').length, 2)
})

test('multiple databases share one catalog but retain separate pages, hints, refresh and locate state', async t => {
  const calls = [], refreshed = [], browser = shallowRef()
  const session = reactive({
    profile: { name: 'Doris', engine: 'doris', database: 'sales' },
    connection: { sessionId: 'd', catalog: 'sales', schema: '', metadata: {
      kinds: ['TABLE'], namespaces: [
        { kind: 'CATALOG', field: 'context', name: 'internal' },
        { kind: 'DATABASE', field: 'catalog', selectable: true },
      ],
    } },
  })
  let hints
  const { all, button, role } = await mount(t, async req => {
    calls.push([req.catalog, req.offset, req.table])
    const name = req.table || (req.offset ? 'page_two' : 'orders')
    return { objects: [{ ...table, name, catalog: req.catalog, schema: '' }], more: !req.offset && !req.table }
  }, { session, ref: browser, onUpdate: values => { hints = values }, onRefreshFolder: (...args) => refreshed.push(args) })
  const picker = all().find(el => el.type === 'scope-picker')
  picker.props['onUpdate:modelValue'](['sales', 'history'])
  await settle()
  assert.deepEqual(calls.map(c => c[0]), ['sales', 'history'])
  assert.deepEqual(all().filter(el => el.props['data-kind']).map(el => el.props['data-kind']), ['CATALOG', 'DATABASE', 'DATABASE'])
  assert.deepEqual(hints.map(o => [o.catalog, o.name]), [['sales', 'orders'], ['history', 'orders']])
  await click(button('下一页对象'))
  await click(button('数据库 history'))
  assert.deepEqual(role('treeitem').map(el => el.props['aria-label']), ['page_two'])
  assert.equal(button('history'), undefined)
  await click(button('数据库 history'))
  assert.equal(calls.length, 3)
  assert.equal(await browser.value.locate({ ...table, name: 'far_away', catalog: 'history', schema: '' }), true)
  await settle()
  assert.deepEqual(calls.at(-1), ['history', 0, 'far_away'])
  assert.deepEqual(role('treeitem').map(el => el.props['aria-label']), ['page_two', 'far_away'])
  await click(button('刷新「表」'))
  assert.deepEqual(refreshed, [['TABLE', { catalog: 'sales', schema: '' }]])
  assert.ok(hints.some(o => o.catalog === 'history' && o.name === 'far_away'))
  assert.equal(button('移除数据库 sales'), undefined)
  picker.props['onUpdate:modelValue'](['history'])
  await settle()
  assert.deepEqual(role('treeitem').map(el => el.props['aria-label']), ['far_away'])
  assert.ok(hints.every(o => o.catalog === 'history'))
  assert.equal(session.connection.catalog, 'sales')
})

test('reopening a saved connection loads only its selected databases, in order, before any default query', async t => {
  const records = mockStorage(t)
  const calls = []
  async function open(id, sessionId, name = 'MySQL') {
    const session = reactive({
      profile: { id, name, agentId: 'local', engine: 'mysql', user: 'private-login' },
      connection: { sessionId, catalog: 'main', schema: '', metadata: {
        kinds: ['TABLE'], namespaces: [{ kind: 'DATABASE', field: 'catalog', selectable: true }],
      } },
    })
    const browser = shallowRef()
    const { all, button } = await mount(t, async req => {
      calls.push([req.action, req.catalog])
      return { objects: [{ ...table, catalog: req.catalog, schema: '' }] }
    }, { session, ref: browser })
    const picker = () => all().find(el => el.type === 'scope-picker')
    return { session, button, browser, selected: () => picker().props['model-value'],
      async apply(names) { picker().props['onUpdate:modelValue'](names); await settle() } }
  }
  const a = await open('a', 'first')
  assert.equal(records.size, 0)
  await a.apply(['sales.2026', '历史库'])
  assert.equal(records.size, 1)
  assert.ok(![...records.values()][0].includes('private-login'))
  const b = await open('b', 'second')
  assert.deepEqual(b.selected(), ['main'])
  await b.apply(['other'])
  calls.length = 0
  const reopened = await open('a', 'new-session', '改名后')
  assert.deepEqual(reopened.selected(), ['sales.2026', '历史库'])
  assert.deepEqual(calls, [['tables', 'sales.2026'], ['tables', '历史库']])
  assert.equal(reopened.session.connection.catalog, 'main')
  assert.equal(reopened.button('移除数据库 sales.2026'), undefined)
  await reopened.apply(['历史库'])
  await reopened.browser.value.locate({ ...table, catalog: 'temporary', schema: '' })
  await settle()
  assert.deepEqual(reopened.selected(), ['历史库', 'temporary'])
  reopened.session.connection = { ...reopened.session.connection, sessionId: 'reconnect' }
  await settle()
  assert.deepEqual(reopened.selected(), ['历史库'])
  await reopened.apply([])
  assert.equal(records.size, 1)
  assert.deepEqual(reopened.selected(), ['main'])
  reopened.session.connection = { ...reopened.session.connection, sessionId: 'again', catalog: 'new_default' }
  b.session.connection = { ...b.session.connection, sessionId: 'other-session' }
  await settle()
  assert.deepEqual(reopened.selected(), ['new_default'])
  assert.deepEqual(b.selected(), ['other'])
})

test('schema selections follow their fixed parent and invalid or blocked storage falls back safely', async t => {
  const records = mockStorage(t)
  const { session, all } = await mount(t, async () => ({ objects: [] }))
  Object.assign(session.profile, { id: 'pg', agentId: 'local' })
  const picker = () => all().find(el => el.type === 'scope-picker')
  let sessionNumber = 0
  async function reconnect(catalog = 'library') {
    // DatabaseOpen assigns a fresh session ID even when the target is unchanged.
    session.connection = { ...connection('new-' + ++sessionNumber, ['TABLE']), catalog }
    await settle()
    return picker().props['model-value']
  }
  picker().props['onUpdate:modelValue'](['reports', 'sales'])
  await settle()
  assert.deepEqual(await reconnect('other'), ['public'])
  assert.deepEqual(await reconnect(), ['reports', 'sales'])
  const [key, raw] = [...records][0]
  const stored = JSON.parse(raw)
  stored.paths.push(['reports'], [false], [''], null)
  records.set(key, JSON.stringify(stored))
  assert.deepEqual(await reconnect(), ['reports', 'sales'])
  records.set(key, '{')
  assert.deepEqual(await reconnect(), ['public'])
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, get() { throw Error('blocked') } })
  picker().props['onUpdate:modelValue'](['archive'])
  await settle()
  assert.deepEqual(picker().props['model-value'], ['archive'])
  assert.deepEqual(await reconnect(), ['public'])
})

test('late results from a removed scope cannot repopulate its tree or completions', async t => {
  const pending = Promise.withResolvers()
  let hints
  const { all, role, button } = await mount(t, async req => req.schema === 'delayed' ? pending.promise : { objects: [table] },
    { onUpdate: items => { hints = items } })
  const picker = all().find(el => el.type === 'scope-picker')
  picker.props['onUpdate:modelValue'](['public', 'delayed'])
  await settle()
  assert.equal(button('移除模式 delayed'), undefined)
  picker.props['onUpdate:modelValue'](['public'])
  await settle()
  pending.resolve({ objects: [{ ...table, schema: 'delayed', name: 'stale' }] })
  await settle()
  assert.deepEqual(role('treeitem').map(el => el.props['aria-label']), ['books'])
  assert.deepEqual(hints.map(o => o.schema), ['public'])
})

test('SQL Server keeps each database schema selection separate and renders global folders once', async t => {
  mockStorage(t)
  const calls = []
  const session = reactive({ profile: { id: 'ms', engine: 'sqlserver' }, connection: connection('s', ['TABLE', 'ROLE']) })
  session.connection.metadata.namespaces[0].selectable = true
  const { all, folders, content, button } = await mount(t, async req => {
    calls.push([req.catalog, req.schema])
    return { objects: [] }
  }, { session })
  const pickers = () => all().filter(el => el.type === 'scope-picker')
  pickers()[0].props['onUpdate:modelValue'](['library', 'archive'])
  await settle()
  assert.deepEqual(pickers().filter(el => el.props.action === 'schemas').map(el => el.props.catalog), ['library', 'archive'])
  pickers().find(el => el.props.catalog === 'archive').props['onUpdate:modelValue'](['reports'])
  await settle()
  assert.deepEqual(calls, [['library', 'public'], ['archive', ''], ['archive', 'reports']])
  calls.length = 0
  session.connection = { ...session.connection, sessionId: 'again' }
  await settle()
  assert.deepEqual(calls, [['library', 'public'], ['archive', 'reports']])
  await click(button('Server Objects'))
  assert.equal(folders().filter(el => content(el).includes('角色')).length, 1)
})

test('the picker keeps a draft across pages and only applies confirmed selections', async t => {
  const Picker = await databaseComponent(t, 'ScopePicker', {
    '../studio': 'export const errorText = e => e.message',
    'element-plus': `export const ElPopover = {
      inheritAttrs: false,
      emits: ['before-enter', 'before-leave'],
      mounted() { this.$emit('before-enter') },
      methods: { hide() { this.$emit('before-leave') } },
      render() { return [this.$slots.reference(), this.$slots.default()] }
    }`,
  })
  const pages = [], applied = []
  const revision = shallowRef(0)
  const { all, find } = mountClient(t, () => h(Picker, {
    key: revision.value, modelValue: ['sales'], multiple: true, action: 'catalogs', label: '数据库', disabled: false,
    revision: revision.value, schema: 'lake',
    request: async req => {
      assert.equal(req.schema, 'lake')
      pages.push(req.offset)
      return { objects: (req.offset ? ['archive'] : ['sales', 'ops']).map(name => ({ name })), more: !req.offset }
    },
    'onUpdate:modelValue': values => applied.push(values),
  }))
  const byName = name => all().find(el => el.props.title === name || el.props['aria-label'] === name)
  await settle()
  assert.equal(byName('sales').props['aria-pressed'], true)
  await click(byName('ops'))
  await click(byName('下一页名称'))
  await click(byName('archive'))
  await click(byName('上一页名称'))
  assert.deepEqual(pages, [0, 2, 0])
  assert.equal(byName('ops').props['aria-pressed'], true)
  assert.deepEqual(applied, [])
  await click(find('apply'))
  assert.deepEqual(applied, [['sales', 'ops', 'archive']])
  revision.value++
  await settle()
  await click(byName('sales'))
  await click(find('apply'))
  assert.deepEqual(applied.at(-1), [], 'the last database can be cleared from the picker')
})

test('members load on expansion, retain cached structure and refresh independently of the table page', async t => {
  const calls = [], refresh = [], inserted = []
  const description = shallowRef()
  const { button, find, role, folders, content } = await mount(t, async req => {
    calls.push(req.action)
    return { objects: [table] }
  }, {
    loadDescription: async (item, force) => {
      assert.equal(item.name, 'books')
      calls.push(force ? 'refresh' : 'describe')
      return description.value = { columns: [{ name: force ? 'title' : 'id', type: 'TEXT' }], indexes: [], foreignKeys: [] }
    },
    descriptionFor: () => description.value, onInsert: name => inserted.push(name),
    onRefreshFolder: (kind, scope) => refresh.push([kind, scope]),
  })
  assert.equal(folders().length, 1)
  assert.deepEqual(calls, ['tables'])
  await click(button('展开books 的成员'))
  assert.deepEqual(calls, ['tables', 'describe'])
  await click(find('member-group'))
  await click(find('member-item'))
  assert.deepEqual(inserted, ['id'])
  await click(button('刷新 books 的结构'))
  assert.match(content(find('member-item')), /title/)
  await click(button('折叠所有文件夹'))
  assert.equal(role('treeitem').length, 0)
  await click(folders()[0])
  await click(button('展开books 的成员'))
  assert.ok(find('member-group'))
  assert.deepEqual(calls, ['tables', 'describe', 'refresh'])
  await click(button('刷新「表」'))
  assert.deepEqual(calls, ['tables', 'describe', 'refresh', 'tables'])
  assert.deepEqual(refresh, [['TABLE', { catalog: 'library', schema: 'public' }]])
  assert.equal(find('member-group'), undefined)
})

test('reconnect rejects stale pages, renegotiates folders and hides unsupported operations', async t => {
  const old = Promise.withResolvers()
  const requests = []
  const { session, folders, role, content, button } = await mount(t, req => {
    requests.push(req)
    if (requests.length === 1) return old.promise
    if (req.objectType === 'PROCEDURE') throw Object.assign(new Error('unsupported'), { result: { sqlState: '0A000' } })
    return { objects: req.objectType === 'ROLE' ? [{ type: 'ROLE', name: 'reader' }] : [table] }
  })
  session.connection = connection('b', ['TABLE', 'PROCEDURE', 'ROLE'])
  await settle()
  old.resolve({ objects: [{ ...table, name: 'stale' }] })
  await settle()
  assert.deepEqual(role('treeitem').map(row => row.props['aria-label']), ['books'])
  await click(button('Database Objects'))
  await click(button('Server Objects'))
  assert.equal(folders().length, 3)
  await click(folders().find(el => content(el).includes('存储过程')))
  assert.equal(folders().length, 2)
  await click(folders().find(el => content(el).includes('角色')))
  assert.equal(requests.at(-1).action, 'objects')
  assert.equal(requests.at(-1).catalog, undefined)
  assert.equal(requests.at(-1).schema, undefined)
  assert.equal(role('treeitem').at(-1).props['aria-expanded'], undefined)
})

test('dependency navigation resolves the referenced schema without opening a result tab', async t => {
  const requests = []
  const dependency = { ...table, schema: 'archive' }
  const { button, find, role, session } = await mount(t, async req => {
    requests.push(req)
    return { objects: [req.schema === 'archive' ? dependency : table] }
  }, {
    loadDescription: async () => ({
      columns: [], indexes: [], foreignKeys: [], dependencies: [dependency],
    }),
    onOpen: () => assert.fail('locating an object must not execute a data query'),
  })
  await click(button('展开books 的成员'))
  await click(find('member-group'))
  await click(find('member-item'))
  assert.deepEqual(requests.map(r => [r.action, r.schema]), [['tables', 'public'], ['tables', 'archive']])
  assert.deepEqual(role('treeitem').map(el => el.props['aria-selected']), [false, true])
  assert.equal(session.connection.schema, 'public')
})

test('mixed legacy pages advance by the received count and skip non-relations', async t => {
  const offsets = []
  const { button, role } = await mount(t, async req => {
    offsets.push(req.offset)
    return req.offset ? { objects: [table] } :
      { objects: [{ ...table, type: 'SEQUENCE' }, { ...table, type: 'INDEX' }], more: true }
  })
  assert.equal(role('treeitem').length, 0)
  await click(button('下一页对象'))
  assert.equal(role('treeitem').length, 1)
  await click(button('上一页对象'))
  assert.deepEqual(offsets, [0, 2, 0])
})

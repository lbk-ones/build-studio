import test from 'node:test'
import assert from 'node:assert/strict'
import { h, reactive, shallowRef } from 'vue'
import { setImmediate as settle } from 'node:timers/promises'
import { databaseComponent, mountClient } from '../test-support/database-client.mjs'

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

async function mount(t, request, props = {}) {
  const Browser = await databaseComponent(t, 'ObjectBrowser', {
    '../studio': 'export const copyText = () => {}, errorText = e => e.message',
    './TableDesigner.vue': 'export default "table-designer"',
    './ScopePicker.vue': 'export default "scope-picker"',
    // Keep the context menu accessible without an Element Plus popup portal.
    'element-plus': `export const ElDropdown = (_, { slots }) => [slots.default(), slots.dropdown()],
      ElDropdownMenu = (_, { slots }) => slots.default(), ElDropdownItem = 'button'`,
  })
  const session = reactive({ profile: { engine: 'postgresql', database: 'library' }, connection: connection('a', ['TABLE']) })
  const client = mountClient(t, () => h(Browser, {
    session, request, revision: 0, disabled: false, busy: false,
    loadDescription: () => assert.fail('unexpected describe'), descriptionFor: () => undefined, ...props,
  }))
  const buttons = () => client.all().filter(el => el.type === 'button')
  const content = el => client.all(el).map(node => node.text).join('').trim()
  const button = name => buttons().find(el => el.props['aria-label'] === name || content(el) === name)
  const folders = () => buttons().filter(el => el.props.class === 'folder')
  await settle()
  return { ...client, button, content, folders, session }
}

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
  await click(button('history'))
  assert.equal(calls.length, 3)
  assert.equal(await browser.value.locate({ ...table, name: 'far_away', catalog: 'history', schema: '' }), true)
  await settle()
  assert.deepEqual(calls.at(-1), ['history', 0, 'far_away'])
  assert.deepEqual(role('treeitem').map(el => el.props['aria-label']), ['page_two', 'far_away'])
  await click(button('刷新「表」'))
  assert.deepEqual(refreshed, [['TABLE', { catalog: 'sales', schema: '' }]])
  assert.ok(hints.some(o => o.catalog === 'history' && o.name === 'far_away'))
  await click(button('移除数据库 sales'))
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
  await click(reopened.button('移除数据库 sales.2026'))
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
  async function reconnect(catalog = 'library') {
    session.connection = { ...connection('new', ['TABLE']), catalog }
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
  await click(button('移除模式 delayed'))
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
  const { all, folders, content } = await mount(t, async req => {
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
  const { all, find } = mountClient(t, () => h(Picker, {
    modelValue: ['sales'], multiple: true, action: 'catalogs', label: '数据库', disabled: false, revision: 0,
    request: async req => {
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
  assert.deepEqual(pages, [0, 150, 0])
  assert.equal(byName('ops').props['aria-pressed'], true)
  assert.deepEqual(applied, [])
  await click(find('apply'))
  assert.deepEqual(applied, [['sales', 'ops', 'archive']])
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
  const { session, folders, role, content } = await mount(t, req => {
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

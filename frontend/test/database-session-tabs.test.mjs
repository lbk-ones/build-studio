import test from 'node:test'
import assert from 'node:assert/strict'
import { h, nextTick, ref, shallowRef } from 'vue'
import { databaseComponent, mountClient } from '../test-support/database-client.mjs'

function mount(t, Tabs) {
  const current = ref('8'), active = ref(true), disconnected = []
  const sessions = Array.from({ length: 8 }, (_, i) => ({
    profile: { id: String(i + 1), name: '连接 ' + (i + 1), engine: i ? 'hive' : 'postgresql', agentId: String(i + 1) },
    busy: '', transaction: i === 1, expired: i === 2,
  }))
  let resize, observed = new Set()
  globalThis.ResizeObserver = class {
    constructor(fn) { resize = fn }
    observe(el) { observed.add(el) }
    disconnect() { observed.clear() }
  }
  globalThis.document = new EventTarget()
  const client = mountClient(t, () => h(Tabs, {
    modelValue: current.value, active: active.value, sessions, agentName: id => 'Agent-' + id,
    'onUpdate:modelValue': id => { current.value = id }, onDisconnect: session => disconnected.push(session.profile.id),
  }))
  t.after(() => {
    delete globalThis.ResizeObserver
    delete globalThis.document
    assert.equal(observed.size, 0)
  })
  const width = async px => { client.find('session-switch').clientWidth = px; resize(); await nextTick() }
  return { current, active, disconnected, width, ...client }
}

test('overflow switcher reveals hidden connections, handles IME and keyboard navigation and closes on page changes', async t => {
  const { current, active, disconnected, width, find, role, focused, all } = mount(t, await databaseComponent(t, 'SessionTabs'))
  const toggle = () => find('session-toggle')
  const input = () => role('combobox')[0]
  const key = async (el, key, extra = {}) => {
    el.props.onKeydown({ key, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...extra })
    await nextTick()
  }
  const click = async el => { el.props.onClick({ stopPropagation() {} }); await nextTick() }
  assert.ok(!toggle())
  await width(420)
  assert.ok(toggle())
  const strip = find('session-strip')
  const scroll = (deltaY, extra) => {
    let handled = false
    strip.props.onWheel({ deltaY, deltaX: 0, preventDefault() { handled = true }, ...extra })
    return handled
  }
  assert.ok(scroll(40))
  assert.ok(scroll(-1, { deltaMode: 1 }))
  assert.equal(strip.scrollLeft, 8)
  assert.equal(scroll(10, { ctrlKey: true }), false)
  assert.equal(scroll(10, { deltaX: 40 }), false)
  await click(toggle())
  assert.equal(role('option').length, 8)
  assert.ok(role('option')[7].scrolled)
  assert.ok(input() === focused())
  const content = el => all(el).map(item => item.text).join(' ')
  assert.match(content(role('option')[0]), /PostgreSQL · Agent-1/)
  assert.match(content(role('option')[1]), /事务中/)
  assert.match(content(role('option')[2]), /已断开/)
  await click(role('option')[0])
  assert.equal(current.value, '1')
  assert.ok(role('tab')[0].scrolled)
  assert.ok(!input())
  await key(role('tab')[0], 'ArrowLeft')
  assert.ok(focused() === role('tab')[7])
  await key(focused(), 'ArrowDown')
  await key(input(), 'End')
  await key(input(), 'Enter', { isComposing: true })
  assert.equal(current.value, '1')
  await key(input(), 'Enter')
  assert.equal(current.value, '8')
  await click(toggle())
  input().value = 'agent-3'
  input().props['onUpdate:modelValue'](input().value)
  await nextTick()
  assert.equal(role('option').length, 1)
  await key(input(), 'Enter')
  assert.equal(current.value, '3')
  await click(toggle())
  await key(input(), 'Escape')
  assert.ok(focused() === toggle())
  await click(toggle())
  document.dispatchEvent(new Event('pointerdown'))
  await nextTick()
  assert.ok(!input())
  await click(toggle())
  active.value = false
  await nextTick()
  active.value = true
  await nextTick()
  assert.ok(!input())
  assert.deepEqual(disconnected, [])
  await width(800)
  assert.ok(!toggle())
  assert.equal(scroll(42), false)
  await click(role('tab')[1].children.find(el => el.type === 'button'))
  assert.deepEqual(disconnected, ['2'])
})

test('workspace tabs keep the current tab visible through re-selection, resize and reactivation', async t => {
  const Strip = await databaseComponent(t, 'TabStrip')
  const items = [{ id: 1, name: '查询 1' }, { id: 2, name: 'library.orders' }, { id: 3, name: 'lake.sales.orders' }]
  const refStrip = shallowRef(), current = shallowRef(items[2]), active = ref(true)
  let resize
  globalThis.ResizeObserver = class {
    constructor(fn) { resize = fn }
    observe() {}
    disconnect() {}
  }
  globalThis.document = new EventTarget()
  t.after(() => { delete globalThis.ResizeObserver; delete globalThis.document })
  const { find, role, focused } = mountClient(t, () => h(Strip, {
    ref: refStrip, workspace: true, active: active.value, current: current.value, items,
    idOf: item => item.id, titleOf: item => item.name,
    matchesText: (item, text) => item.name.includes(text),
    onSelect: item => { current.value = item },
  }, {
    default: ({ choose }) => items.map(item => h('button', { key: item.id, role: 'tab',
      'aria-selected': item === current.value, onClick: () => choose(item) }, item.name)),
    option: ({ item }) => item.name,
  }))
  const strip = find('tab-strip')
  find('work-switch').clientWidth = 440
  strip.clientWidth = 360
  resize()
  await nextTick()
  assert.ok(find('session-toggle'))
  strip.scrollLeft = 320
  find('scroll-tabs').props.onClick()
  assert.equal(strip.scrollLeft, 32)
  const target = role('tab')[2]
  target.scrolled = false
  target.props.onClick()
  assert.equal(target.scrolled, true)
  refStrip.value.show()
  await nextTick()
  const search = role('combobox')[0]
  assert.ok(search === focused())
  search.value = 'LIBRARY'
  search.props['onUpdate:modelValue'](search.value)
  await nextTick()
  assert.equal(role('option').length, 1)
  search.props.onKeydown({ key: 'Enter', preventDefault() {}, stopPropagation() {} })
  await nextTick()
  assert.equal(current.value.id, 2)
  const orders = role('tab')[1]
  assert.equal(orders.scrolled, true)
  orders.scrolled = false
  resize()
  await nextTick()
  assert.equal(orders.scrolled, true)
  active.value = false
  await nextTick()
  orders.scrolled = false
  active.value = true
  await nextTick()
  await nextTick()
  assert.equal(orders.scrolled, true)
})

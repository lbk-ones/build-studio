import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import { createRenderer, h, markRaw, nextTick, ref } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'

// Compile the client template, including Vue's keyboard modifiers, without a
// browser. The renderer supplies only layout, focus and scroll measurements.
async function component(t) {
  const path = fileURLToPath(new URL('../src/database/SessionTabs.vue', import.meta.url))
  const { descriptor } = parse(await readFile(path, 'utf8'), { filename: path })
  const server = await createServer({
    root: fileURLToPath(new URL('../', import.meta.url)), configFile: false, logLevel: 'silent',
    server: { middlewareMode: true, hmr: false, watch: null }, optimizeDeps: { noDiscovery: true },
    plugins: [{
      name: 'session-tab-client',
      resolveId(id) {
        if (id.endsWith('/SessionTabs.test.ts')) return path.replaceAll('\\', '/').replace('.vue', '.test.ts')
      },
      load(id) {
        if (id.endsWith('/SessionTabs.test.ts')) return compileScript(descriptor, { id: 'tabs', inlineTemplate: true }).content
      },
    }],
  })
  t.after(() => server.close())
  return (await server.ssrLoadModule('/src/database/SessionTabs.test.ts')).default
}

function mount(t, Tabs) {
  const current = ref('8'), active = ref(true), disconnected = []
  const sessions = Array.from({ length: 8 }, (_, i) => ({
    profile: { id: String(i + 1), name: '连接 ' + (i + 1), engine: i ? 'hive' : 'postgresql', agentId: String(i + 1) },
    busy: '', transaction: i === 1, expired: i === 2,
  }))
  let resize, focus, observed = new Set()
  globalThis.ResizeObserver = class {
    constructor(fn) { resize = fn }
    observe(el) { observed.add(el) }
    disconnect() { observed.clear() }
  }
  globalThis.document = new EventTarget()
  const node = type => markRaw({
    type, props: {}, childNodes: [], clientWidth: 800, scrollWidth: 800, scrollLeft: 0, scrolled: false,
    get children() { return this.childNodes.filter(el => !el.type.startsWith('#')) },
    focus() { focus = this }, scrollIntoView() { this.scrolled = true },
    addEventListener() {}, contains(el) { return el === this || this.children.some(child => child.contains(el)) },
    querySelector(selector) {
      const name = selector === '[aria-selected=true]' ? 'aria-selected' : 'data-current'
      return all(this).find(el => el.props[name] === true)
    },
  })
  function all(el) { return [el, ...el.childNodes.flatMap(all)] }
  const root = node('root')
  const renderer = createRenderer({
    createElement: node, createText: text => Object.assign(node('#text'), { text }), createComment: () => node('#comment'),
    setText(el, text) { el.text = text }, setElementText(el, text) { el.text = text },
    patchProp(el, key, _, value) { el.props[key] = value },
    parentNode: el => el.parent, nextSibling: el => el.parent?.childNodes[el.parent.childNodes.indexOf(el) + 1],
    insert(el, parent, before) {
      const index = before ? parent.childNodes.indexOf(before) : parent.childNodes.length
      parent.childNodes.splice(index, 0, el)
      el.parent = parent
    },
    remove(el) { el.parent.childNodes.splice(el.parent.childNodes.indexOf(el), 1) },
  })
  const app = renderer.createApp(() => h(Tabs, {
    modelValue: current.value, active: active.value, sessions, agentName: id => 'Agent-' + id,
    'onUpdate:modelValue': id => { current.value = id }, onDisconnect: session => disconnected.push(session.profile.id),
  }))
  t.after(() => {
    app.unmount()
    delete globalThis.ResizeObserver
    delete globalThis.document
    assert.equal(observed.size, 0)
  })
  app.mount(root)
  const find = cls => all(root).find(el => el.props.class?.split(' ').includes(cls))
  const role = role => all(root).filter(el => el.props.role === role)
  const width = async px => { find('session-switch').clientWidth = px; resize(); await nextTick() }
  return { current, active, disconnected, width, find, role, focused: () => focus, all }
}

test('overflow switcher reveals hidden connections, handles IME and keyboard navigation and closes on page changes', async t => {
  const { current, active, disconnected, width, find, role, focused, all } = mount(t, await component(t))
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

import assert from 'node:assert/strict'
import test from 'node:test'
import { getCurrentInstance, h, markRaw, nextTick, reactive } from 'vue'
import { databaseComponent, mountClient } from '../test-support/database-client.mjs'
import { gridLayout, headerHeight, transposedLayout } from '../src/database/grid.ts'
import { makeResult } from '../src/database/paging.ts'

const columns = [{ name: 'id', type: 'INTEGER' }, { name: 'name', type: 'VARCHAR' }]
function result(rows, fields = columns) {
  const entry = makeResult('查询', 'SELECT * FROM books')
  entry.pages = [{ number: 1, response: markRaw({ rows, columns: fields, readOnly: true }) }]
  return entry
}

async function pane(t, entry, table = false, props = {}) {
  const tab = reactive({
    selected: 0, results: [entry], order: '', kind: table ? 'table' : 'query',
    table: table ? { name: 'books', type: 'TABLE', catalog: 'app', schema: '' } : undefined,
  })
  const session = { connection: { sessionId: 'local' }, profile: { engine: 'mysql', readOnly: true }, transaction: false }
  const copied = [], orders = [], flips = []
  globalThis.window = new EventTarget()
  globalThis.document = new EventTarget()
  globalThis.copyGrid = value => copied.push(value)
  globalThis.ResizeObserver = class {
    constructor(callback) { this.callback = callback }
    observe(el) {
      el.clientHeight = 300
      el.scrollTop ??= 0
      this.callback()
    }
    disconnect() {}
  }
  const Pane = await databaseComponent(t, 'ResultPane', {
    '../studio': 'export const copyText=globalThis.copyGrid, errorText=String, useStudio=()=>({tell(){}})',
    './workspace': 'export {completeColumns} from "/src/database/descriptionCache.ts"',
    '../components/Modal.vue': 'export default (_, {slots}) => [slots.default?.(), slots.footer?.()]',
    './GridRowEditor.vue': 'export default () => null',
    './TransferDialog.vue': 'export default () => null',
    './PageSizeSelect.vue': 'export default () => null',
    '@wailsio/runtime': 'export const Events = { On: () => () => {} }',
    'element-plus': 'export const ElDropdown = () => null, ElDropdownItem = ElDropdown, ElDropdownMenu = ElDropdown',
  })
  const ui = mountClient(t, () => {
    const components = getCurrentInstance().appContext.components
    components['el-button'] ??= (_, { slots, attrs }) => h('button', attrs, slots.default?.())
    components['el-input'] ??= () => null
    components['el-input-number'] ??= () => null
    return h(Pane, {
      tab, session, busy: false, gridBusy: false, fullscreen: false, collapsed: false,
      onFlip(step) { flips.push(step); tab.results[tab.selected].page += step }, onSort(order) { orders.push(order) },
      ...props,
    })
  })
  t.after(() => { delete globalThis.window; delete globalThis.document; delete globalThis.ResizeObserver; delete globalThis.copyGrid })
  const button = label => ui.all().find(el => el.props['aria-label'] === label)
  const click = async el => { el.props.onClick({ stopPropagation() {} }); await nextTick() }
  const toggle = async () => { await click(button('转置结果')); await nextTick() }
  const key = async (key, modifiers = {}) => {
    ui.find('viewport').props.onKeydown({ key, ...modifiers, preventDefault() {}, stopPropagation() {} })
    await nextTick()
  }
  const values = () => ui.role('gridcell').map(el => el.text ?? '')
  const selected = () => ui.role('gridcell').filter(el => el.props['aria-selected']).map(el => el.text)
  await nextTick()
  return { ...ui, tab, button, click, toggle, key, copied, orders, flips, values, selected }
}

test('50-row refresh reuses untouched rows, updates visible values and keeps keyboard selection and scrolling live', async t => {
  const rows = Array.from({ length: 50 }, (_, i) => [String(i), 'book ' + i])
  const ui = await pane(t, result(rows))
  await ui.key('ArrowRight')
  const viewport = ui.find('viewport')
  const untouched = ui.role('gridcell')[2].props.style
  const next = rows.map(row => [...row])
  next[0][1] = null
  next[49][1] = 'new last value'
  ui.tab.results[0].pages[0].response = markRaw({ columns: columns.map(c => ({ ...c })), rows: next })
  await nextTick()
  assert.equal(ui.find('viewport'), viewport)
  assert.equal(ui.role('gridcell')[2].props.style, untouched)
  assert.deepEqual(ui.selected(), ['NULL'])
  assert.match(ui.role('gridcell')[1].props.class, /nil/)
  await ui.key('ArrowDown', { shiftKey: true })
  assert.deepEqual(ui.selected(), ['NULL', 'book 1'])
  await ui.key('End', { ctrlKey: true })
  assert.deepEqual(ui.selected(), ['new last value'])
  await ui.key('c', { ctrlKey: true })
  assert.equal(ui.copied.at(-1), 'new last value')
  ui.tab.results[0].pages[0].response = markRaw({ columns, rows: [['1', 'only']] })
  await nextTick()
  assert.deepEqual(ui.selected(), ['only'])
})

test('table toolbar reuses the result refresh unless the connection or column metadata changed', async t => {
  const entry = result([['1', 'one']])
  entry.refresh = { sessionId: 'local' }
  const calls = []
  const ui = await pane(t, entry, true, {
    active: true,
    refreshResult: async (_, signal, editing, mode) => { calls.push(mode); return true },
    onRefresh: () => calls.push('browse'),
  })
  ui.tab.tableSessionId = 'local'
  ui.tab.description = { columns }
  await nextTick()
  await ui.click(ui.button('刷新表数据'))
  ui.tab.description = { columns: columns.slice(0, 1) }
  await nextTick()
  await ui.click(ui.button('刷新表数据'))
  ui.tab.description = { columns }
  ui.tab.tableSessionId = 'previous'
  await nextTick()
  await ui.click(ui.button('刷新表数据'))
  assert.deepEqual(calls, ['manual', 'browse', 'browse'])
})

test('transpose preserves logical records, NULLs, empty strings and complete long values through keyboard and copy', async t => {
  const long = '长文本'.repeat(800) + '末尾'
  const ui = await pane(t, result([['1', null], ['2', long], ['3', '']]))
  assert.equal(ui.button('转置结果').props['aria-pressed'], false)
  await ui.toggle()
  assert.equal(ui.button('转置结果').props['aria-pressed'], true)
  assert.equal(ui.focused(), ui.find('viewport'))
  assert.deepEqual(ui.role('columnheader').map(el => el.text), ['第 1 行', '第 2 行', '第 3 行'])
  assert.deepEqual(ui.role('rowheader').map(el => el.props.title), ['id · INTEGER', 'name · VARCHAR'])
  assert.deepEqual(ui.values(), ['1', '2', '3', 'NULL', long.slice(0, 500), ''])
  assert.match(ui.role('gridcell')[3].props.class, /nil/)
  assert.equal(ui.role('gridcell')[4].props.style.left, ui.role('columnheader')[1].props.style.left)
  await ui.key('ArrowDown')
  await ui.key('c', { ctrlKey: true })
  assert.equal(ui.copied.at(-1), 'NULL')
  await ui.key('ArrowRight')
  await ui.key('c', { ctrlKey: true })
  assert.equal(ui.copied.at(-1), long)
  await ui.key('Enter')
  assert.equal(ui.find('viewer').text, long)
  await ui.click(ui.all().find(el => el.type === 'button' && el.children.length === 0 && el.childNodes.some(n => n.text === '关闭')))
  await ui.toggle()
  assert.deepEqual(ui.selected(), [long.slice(0, 500)])
  await ui.key('ArrowLeft')
  assert.deepEqual(ui.selected(), ['2'])
  await ui.toggle()
  await ui.click(ui.button('选择第 1 行'))
  assert.deepEqual(ui.selected(), ['1', 'NULL'])
  ui.button('选择第 3 行').props.onClick({ ctrlKey: true })
  await ui.key('c', { ctrlKey: true })
  assert.equal(ui.copied.at(-1), '1\t\\N\r\n3\t""')
  assert.equal(ui.button('编辑行'), undefined)
  assert.equal(ui.button('删除行'), undefined)
})

test('sort, navigation and result tabs use the original page and keep orientation per result', async t => {
  const original = [['10', 'ten'], ['2', 'two']]
  const entry = result(original)
  entry.pages[0].response.more = true
  entry.pages.push({ number: 2, response: { columns, rows: [['30', 'thirty'], ['11', 'eleven']] } })
  const ui = await pane(t, entry)
  await ui.toggle()
  await ui.click(ui.button('当前页升序 · id'))
  await ui.click(ui.all().find(el => el.type === 'button' && el.childNodes.some(node => node.text === '应用排序')))
  await ui.click(ui.all().find(el => el.type === 'button' && el.childNodes.some(node => node.text === '显示全部字段')))
  assert.equal(ui.role('rowheader')[0].props['aria-sort'], 'ascending')
  assert.deepEqual(ui.values(), ['2', '10', 'two', 'ten'])
  assert.deepEqual(original, [['10', 'ten'], ['2', 'two']])
  await ui.click(ui.button('选择第 2 行'))
  await ui.key('c', { ctrlKey: true, shiftKey: true })
  assert.equal(ui.copied.at(-1), 'id\tname\r\n10\tten')
  await ui.key('ArrowLeft', { shiftKey: true })
  await ui.key('c', { ctrlKey: true })
  assert.equal(ui.copied.at(-1), '2\ttwo\r\n10\tten')
  await ui.click(ui.button('下一页'))
  assert.deepEqual(ui.values(), ['11', '30', 'eleven', 'thirty'])
  assert.ok(ui.button('下一页').props.disabled)
  await ui.click(ui.button('上一页'))
  assert.deepEqual(ui.flips, [1, -1])
  assert.deepEqual(ui.values(), ['2', '10', 'two', 'ten'])
  ui.tab.results.push(result([['9', 'nine']]))
  ui.tab.selected = 1
  await nextTick()
  assert.equal(ui.button('转置结果').props['aria-pressed'], false)
  ui.tab.selected = 0
  await nextTick()
  assert.equal(ui.button('转置结果').props['aria-pressed'], true)
  assert.deepEqual(ui.values(), ['2', '10', 'two', 'ten'])
})

test('table sorting emits the original field and replacement data keeps transpose even with zero rows', async t => {
  const ui = await pane(t, result([['5', 'five']]), true)
  await ui.toggle()
  await ui.click(ui.button('全表升序 · id'))
  assert.deepEqual(ui.orders, ['id ASC'])
  ui.tab.results = [result([])]
  await nextTick()
  assert.equal(ui.button('转置结果').props['aria-pressed'], true)
  assert.deepEqual(ui.values(), [])
  assert.equal(ui.role('rowheader').length, columns.length)
  assert.match(ui.find('empty').text, /没有匹配/)
  assert.equal(ui.button('编辑行'), undefined)
})

test('both axes are virtualized, pinned fields stay visible and keyboard moves to the far corner', async t => {
  const fields = Array.from({ length: 1024 }, (_, index) => ({ name: 'field_' + index, type: 'TEXT' }))
  const { fields: layout } = gridLayout(fields, [], new Set([1]), 4)
  const virtual = transposedLayout(layout, 1000, 4, { left: 50000, top: headerHeight * 500, width: 780, height: 240 })
  assert.equal(virtual.fields[0].index, 4)
  assert.ok(virtual.fields.some(f => f.order === 500))
  assert.ok(virtual.fields.length < 20 && virtual.records.length < 10 && virtual.records[0] > 0)
  const rows = Array.from({ length: 1000 }, () => Array(fields.length).fill('text'))
  rows.at(-1)[fields.length - 1] = 'end'
  const ui = await pane(t, result(rows, fields))
  await ui.toggle()
  assert.ok(ui.role('gridcell').length < 150)
  await ui.key('End', { ctrlKey: true })
  assert.deepEqual(ui.selected(), ['end'])
  assert.ok(ui.find('viewport').scrollTop > 0 && ui.find('viewport').scrollLeft > 0)
  assert.equal(ui.role('columnheader').at(-1).text, '第 1000 行')
  assert.equal(ui.role('rowheader').at(-1).props.title, 'field_1023 · TEXT')
  assert.ok(ui.role('gridcell').length < 150)
})

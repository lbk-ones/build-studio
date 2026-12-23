import assert from 'node:assert/strict'
import test from 'node:test'
import { getCurrentInstance, h, nextTick, reactive } from 'vue'
import { deleteRowsPlan } from '../src/database/gridEdit.ts'
import { databaseComponent, mountClient } from '../test-support/database-client.mjs'

const table = { type: 'TABLE', catalog: 'sales', schema: '', name: 'books' }
const id = { name: 'id', type: 'INTEGER', primaryKey: true }
const name = { name: 'name', type: 'VARCHAR' }
const columns = [id, name]
const rows = [['1', 'one'], ['2', 'two'], ['3', 'three'], ['4', 'four']]
const edit = { mode: 'delete', engine: 'mysql', table, columns, result: { columns, rows } }

test('multi-row delete aligns composite keys and guards every original value including mixed and constant NULLs', () => {
  const tenant = { name: 'tenant', type: 'VARCHAR', primaryKey: true }
  const extra = { name: 'extra', type: 'VARCHAR' }
  const untrusted = "x' OR 1=1 --"
  const result = {
    columns: [name, id, extra, tenant],
    rows: [[null, '1', null, 'west'], ['skip', '2', null, 'west'], [untrusted, '1', null, 'east']],
  }
  const { request, keys, identities } = deleteRowsPlan({ ...edit, columns: [tenant, id, name, extra], result }, [0, 2])
  assert.deepEqual(keys, ['tenant', 'id'])
  assert.deepEqual(identities, [{ row: 0, values: ['west', '1'] }, { row: 2, values: ['east', '1'] }])
  assert.equal(request.action, 'deleteRows')
  assert.equal(request.sql, 'DELETE FROM `sales`.`books` WHERE CAST(`tenant` AS BINARY) = CAST(? AS BINARY) AND ' +
    '`id` = ? AND (CAST(`name` AS BINARY) = CAST(? AS BINARY) OR (`name` IS NULL AND ? = 1)) AND `extra` IS NULL')
  assert.deepEqual(request.paramTypes, ['VARCHAR', 'INTEGER', 'VARCHAR', 'INTEGER'])
  assert.deepEqual(request.batch, [['west', '1', null, '1'], ['east', '1', untrusted, '0']])
})

test('multi-row delete refuses unsafe or incomplete snapshots before sending SQL', () => {
  const unsafe = changes => deleteRowsPlan({ ...edit, ...changes }, [0, 1])
  assert.throws(() => unsafe({ table: { ...table, type: 'VIEW' } }), /基础表/)
  assert.throws(() => unsafe({ engine: 'doris' }), /排序键/)
  assert.throws(() => unsafe({ result: { ...edit.result, readOnly: true } }), /只读/)
  assert.throws(() => unsafe({ result: { ...edit.result, truncated: true } }), /截断/)
  assert.throws(() => unsafe({ columns: [id] }), /表结构不一致/)
  assert.throws(() => unsafe({ result: { columns, rows: [rows[0], rows[0]] } }), /重复主键/)
  assert.throws(() => unsafe({ result: { columns, rows: [rows[0], [null, 'x']] } }), /第 2 行.*主键包含 NULL/)
  assert.throws(() => unsafe({ result: { columns, rows: [rows[0]] } }), /第 2 行.*缺少/)
  assert.throws(() => unsafe({ columns: [{ ...id, primaryKey: false }, name] }), /未找到数据库主键/)
})

async function grid(t, run) {
  const props = reactive({
    profile: { engine: 'mysql' }, sessionId: 'session', table, description: { columns },
    busy: false, page: 1, inTransaction: false, canPrevious: false, result: { columns, rows },
  })
  const calls = [], events = []
  globalThis.window = new EventTarget()
  globalThis.ResizeObserver = class { observe() {} disconnect() {} }
  globalThis.gridTest = {
    copy: text => events.push(text),
    async run(...args) {
      calls.push(args)
      return run?.(...args) ?? { inTransaction: false, affected: 2 }
    },
  }
  const Grid = await databaseComponent(t, 'DataGrid', {
    '../studio': 'export const copyText=globalThis.gridTest.copy, errorText=e=>e.message, useStudio=()=>({tell(){}})',
    './api': 'export class DatabaseError extends Error {}; export const db=globalThis.gridTest',
    './workspace': 'export {completeColumns} from "/src/database/descriptionCache.ts"',
    '../components/Modal.vue': 'export default (_, {slots}) => [slots.default?.(), slots.footer?.()]',
    './TransferDialog.vue': 'export default () => null',
    './SortChoice.vue': 'export default () => null',
    './PageSizeSelect.vue': 'export default () => null',
  })
  const ui = mountClient(t, () => {
    const components = getCurrentInstance().appContext.components
    components['el-button'] ??= (_, { slots, attrs }) => h('button', attrs, slots.default?.())
    components['el-input'] ??= () => null
    components['el-checkbox'] ??= () => null
    return h(Grid, { ...props, onRunning: active => events.push(active), onRefresh: () => events.push('refresh') })
  })
  t.after(() => { delete globalThis.gridTest; delete globalThis.window; delete globalThis.ResizeObserver })
  const viewport = ui.find('viewport')
  Object.assign(viewport, { clientHeight: 400, scrollTop: 0 })
  viewport.props.onScroll()
  await nextTick()
  const button = label => ui.all().find(el => el.props['aria-label'] === label)
  const clickRow = (number, modifiers = {}) => button('选择第 ' + number + ' 行').props.onClick(modifiers)
  const key = (key, modifiers = {}) => viewport.props.onKeydown({ key, preventDefault() {}, stopPropagation() {}, ...modifiers })
  const selected = () => ui.role('gridcell').filter(cell => cell.props['aria-selected']).map(cell => cell.text)
  const confirm = () => ui.all().find(el => el.type === 'button' && el.props.type === 'danger')
  return { ...ui, button, clickRow, key, selected, confirm, props, events, calls }
}

test('Shift range follows its anchor in both directions and Ctrl / Cmd toggles disjoint rows for copy and delete', async t => {
  const ui = await grid(t)
  ui.clickRow(3)
  ui.clickRow(1, { shiftKey: true })
  await nextTick()
  assert.deepEqual(ui.selected(), rows.slice(0, 3).flat())
  ui.key('ArrowDown', { shiftKey: true })
  await nextTick()
  assert.deepEqual(ui.selected(), rows.slice(1, 3).flat())
  ui.clickRow(1, { metaKey: true })
  ui.clickRow(2, { ctrlKey: true })
  await nextTick()
  assert.deepEqual(ui.selected(), [...rows[0], ...rows[2]])
  ui.key('c', { ctrlKey: true })
  assert.deepEqual(ui.events, ['1\tone\r\n3\tthree'])
  ui.button('删除选中的 2 行').props.onClick()
  await nextTick()
  assert.equal(ui.calls.length, 0)
  assert.deepEqual(ui.all(ui.find('delete-preview')).filter(el => el.type === 'td').map(el => el.text), ['1', '3'])
  await ui.confirm().props.onClick()
  await nextTick()
  assert.equal(ui.calls.length, 1)
  assert.equal(ui.calls[0][0], 'session')
  assert.equal(ui.calls[0][1].action, 'deleteRows')
  assert.deepEqual(ui.calls[0][1].batch, [rows[0], rows[2]])
  assert.deepEqual(ui.events.slice(1), [true, false, 'refresh'])
  assert.equal(ui.find('delete-preview'), undefined)
})

test('cell ranges still copy rectangles, Ctrl-click extends them to disjoint rows, and single-row delete is unchanged', async t => {
  const ui = await grid(t, () => ({ affected: 1, inTransaction: false }))
  const select = (index, modifiers = {}) => ui.role('gridcell')[index].props.onPointerdown({
    button: 0, preventDefault() {}, ...modifiers,
  })
  select(1)
  select(3, { shiftKey: true })
  ui.key('c', { ctrlKey: true })
  assert.equal(ui.events[0], 'one\r\ntwo')
  select(6, { ctrlKey: true })
  await nextTick()
  assert.deepEqual(ui.selected(), [...rows[0], ...rows[1], ...rows[3]])
  ui.clickRow(2)
  ui.key('Delete')
  await nextTick()
  await ui.confirm().props.onClick()
  assert.equal(ui.calls.length, 1)
  assert.equal(ui.calls[0][1].action, 'query')
  assert.deepEqual(ui.calls[0][1].params, rows[1])
})

test('Delete ignores column-only and read-only selections, and a refreshed result invalidates an open confirmation', async t => {
  const ui = await grid(t)
  ui.role('columnheader')[0].props.onClick()
  ui.key('Delete')
  await nextTick()
  assert.equal(ui.confirm(), undefined)
  ui.props.profile.readOnly = true
  await nextTick()
  ui.clickRow(1)
  ui.clickRow(3, { shiftKey: true })
  ui.key('Delete')
  await nextTick()
  assert.equal(ui.confirm(), undefined)
  ui.props.profile.readOnly = false
  await nextTick()
  ui.key('Delete')
  await nextTick()
  assert.ok(ui.confirm())
  ui.props.result = { columns, rows: [...rows].reverse() }
  await nextTick()
  await ui.confirm().props.onClick()
  await nextTick()
  assert.equal(ui.calls.length, 0)
  assert.equal(ui.confirm().props.disabled, true)
})

test('failed transport after confirmation prevents retry with an unknown commit state', async t => {
  const ui = await grid(t, () => { throw new Error('connection lost') })
  ui.clickRow(1)
  ui.clickRow(2, { shiftKey: true })
  ui.key('Delete')
  await nextTick()
  await ui.confirm().props.onClick()
  await nextTick()
  assert.equal(ui.confirm().props.disabled, true)
  assert.ok(ui.role('alert').length)
  await ui.confirm().props.onClick()
  assert.equal(ui.calls.length, 1)
  assert.deepEqual(ui.events, [true, false])
})

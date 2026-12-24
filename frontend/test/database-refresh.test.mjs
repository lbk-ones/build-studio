import test from 'node:test'
import assert from 'node:assert/strict'
import { h, nextTick, reactive, ref } from 'vue'
import { databaseComponent, mountClient } from '../test-support/database-client.mjs'
import { createRefreshManager, checkInterval } from '../src/database/refreshTasks.ts'

test('immediate refresh works without a timer, prevents duplicate clicks and cancels on unmount', async t => {
  const Control = await databaseComponent(t, 'RefreshControl', {
    '@wailsio/runtime': 'export const Events = { On: () => () => {} }',
    'element-plus': 'export const ElDropdown = (_, {slots}) => [slots.default(), slots.dropdown()], ElDropdownMenu = (_, {slots}) => slots.default(), ElDropdownItem = "button"',
    '../components/Modal.vue': 'export default () => null',
    '../studio': 'export const errorText = e => e.message',
  })
  const connection = { sessionId: 'one', catalog: 'books', schema: 'public' }
  const session = reactive({ connection: { ...connection }, profile: { name: 'test' } })
  const result = reactive({ id: 42, title: 'SELECT', page: 0, pages: [{ number: 2 }], refresh: connection })
  const tab = reactive({ title: 'query', kind: 'query' })
  const visible = ref(true)
  const editing = ref(false)
  const calls = []
  let pending = Promise.withResolvers()
  const refresh = (entry, signal, isEditing, mode) => {
    calls.push({ entry, signal, isEditing, mode })
    return pending.promise
  }
  globalThis.document = new EventTarget()
  const { all } = mountClient(t, () => visible.value
    ? h(Control, { result, tab, session, active: true, editing: editing.value, busy: false, refresh }) : null,
  app => { for (const name of ['el-button', 'el-input-number']) app.component(name, () => null) })
  t.after(() => { delete globalThis.document })
  const button = label => all().find(el => el.props['aria-label'] === label)
  const now = () => button('立即刷新')
  assert.equal(button('定时刷新').props.disabled, true)
  assert.equal(now().props.disabled, false)
  const running = now().props.onClick()
  await now().props.onClick()
  assert.equal(calls.length, 1)
  assert.equal(calls[0].mode, 'manual')
  assert.equal(calls[0].entry, result)
  assert.equal(now().props['aria-busy'], true)
  pending.reject(new Error('read failed'))
  await running
  await nextTick()
  assert.equal(tab.notice, 'read failed')
  assert.equal(now().props.disabled, false)
  assert.equal(button('停止定时刷新'), undefined)
  editing.value = true
  await nextTick()
  assert.equal(now().props.disabled, true)
  editing.value = false
  session.connection.catalog = 'other'
  await nextTick()
  assert.equal(now().props.disabled, true)
  session.connection.catalog = 'books'
  result.pages[0].number = 1
  await nextTick()
  const interval = all().find(el => el.type === 'button' && all(el).map(node => node.text).join('').trim() === '每 5 秒')
  interval.props.onClick()
  await nextTick()
  pending = Promise.withResolvers()
  const scheduled = now().props.onClick()
  assert.equal(calls.length, 2)
  assert.equal(calls[1].mode, undefined)
  pending.resolve(true)
  await scheduled
  await nextTick()
  button('停止定时刷新').props.onClick()
  await nextTick()
  pending = Promise.withResolvers()
  const last = now().props.onClick()
  visible.value = false
  await nextTick()
  assert.equal(calls[2].signal.aborted, true)
  pending.resolve(false)
  await last
})

test('refresh interval has safe bounds and pausing or editing does not start a query', async t => {
  const manager = createRefreshManager()
  t.after(() => manager.stopAll())
  for (const bad of [0, 1.5, NaN, 86401, Infinity, '5']) assert.equal(checkInterval(bad), false)
  assert.equal(checkInterval(1), true)
  assert.equal(checkInterval(86400), true)
  let count = 0
  manager.start(1, 'test', 'abc', 30, async () => ++count > 1)
  const job = manager.current(1)
  await manager.runNow(job)
  assert.equal(job.runs, 0)
  assert.match(job.detail, /跳过/)
  manager.pause(job)
  manager.setIntervalSeconds(job, 10)
  assert.equal(job.next, 0)
  assert.equal(job.state, 'paused')
  await manager.runNow(job)
  assert.equal(job.runs, 1)
  assert.equal(job.state, 'paused')
  manager.resume(job)
  assert.equal(job.state, 'waiting')
  assert.equal(job.seconds, 10)
  assert.ok(job.next > job.last)
})

test('no overlap, pause/resume during JDBC cancellation, stale jobs cannot control a restarted task', async t => {
  const manager = createRefreshManager()
  t.after(() => manager.stopAll())
  let signal, finish, calls = 0
  manager.start(2, 'dev', 'query', 5, async s => {
    signal = s
    calls++
    return new Promise(resolve => { finish = resolve })
  })
  const job = manager.current(2)
  const first = manager.runNow(job)
  await manager.runNow(job)
  assert.equal(job.state, 'running')
  manager.pause(job)
  assert.equal(signal.aborted, true)
  manager.resume(job)
  await manager.runNow(job)
  assert.equal(calls, 1)
  finish(true)
  await first
  assert.equal(job.runs, 0)
  assert.equal(job.state, 'waiting')
  const second = manager.runNow(job)
  manager.stopAll('left page')
  assert.equal(signal.aborted, true)
  finish(true)
  await second
  assert.equal(job.detail, 'left page')
  assert.equal(manager.active.value.length, 0)
  manager.start(2, 'dev', 'query', 10, async () => true)
  manager.pause(job)
  manager.stop(job)
  assert.equal(manager.jobs.length, 1)
  assert.equal(manager.current(2).state, 'waiting')
})

test('failures suspend scheduling until resumed and history is bounded', async t => {
  const manager = createRefreshManager()
  t.after(() => manager.stopAll())
  manager.start(1, 'a', 'b', 20, async () => { throw new Error('statement timeout') })
  const job = manager.current(1)
  await manager.runNow(job)
  assert.equal(job.state, 'failed')
  assert.equal(job.next, 0)
  assert.match(job.detail, /timeout/)
  manager.resume(job)
  assert.ok(job.next > Date.now())
  for (let id = 2; id <= 40; ++id) {
    manager.start(id, 'c', 'd', 5, async () => true)
    manager.stop(manager.current(id))
  }
  assert.equal(manager.jobs.length, 31)
  manager.clear()
  assert.deepEqual(manager.jobs.map(j => j.id), [1])
})

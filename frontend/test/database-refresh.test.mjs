import test from 'node:test'
import assert from 'node:assert/strict'
import { createRefreshManager, checkInterval } from '../src/database/refreshTasks.ts'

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

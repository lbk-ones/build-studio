import test from 'node:test'
import assert from 'node:assert/strict'
import { poolValues, poolOverrides, poolCommand, releaseBlock } from '../src/database/connectionPool.ts'

test('pool defaults preserve legacy profiles and avoid persisting irrelevant file settings', () => {
  const values = poolValues(null)
  assert.deepEqual(values, {
    maxConnections: 5, idleMinutes: 5, acquireSeconds: 10, validationSeconds: 3, cancelSeconds: 10,
    disableReconnect: false,
  })
  assert.equal(poolOverrides(values, false), undefined)
  const saved = { maxConnections: 7, idleMinutes: 4, cancelSeconds: 20, disableReconnect: true }
  const edited = poolValues(saved)
  assert.deepEqual(poolOverrides(edited, false), saved)
  assert.deepEqual(poolOverrides(edited, true), { cancelSeconds: 20, disableReconnect: true })
  edited.maxConnections = 1
  assert.equal(saved.maxConnections, 7)
})

const busy = { workerId: 'w1', lane: 'read:1', operationId: 'q1', busy: true, lastActive: 1745009902040 }
const idle = { ...busy, busy: false, operationId: '', lane: '' }

test('confirming a cancellation targets only the original operation, even if a worker is reused', () => {
  for (const action of ['cancelOperation', 'forceOperation']) {
    assert.deepEqual(poolCommand(action, busy, [busy]), { action, operationId: busy.operationId })
    for (const row of [idle, { ...busy, operationId: 'q2' }, { ...busy, workerId: 'w2' }])
      assert.equal(poolCommand(action, busy, [row]), undefined)
    assert.equal(poolCommand(action, busy, []), undefined)
    assert.equal(poolCommand(action, idle, [idle]), undefined)
  }
  const stopping = { ...busy, stopping: true }
  assert.equal(poolCommand('cancelOperation', busy, [stopping]), undefined)
  assert.deepEqual(poolCommand('forceOperation', busy, [stopping]), { action: 'forceOperation', operationId: 'q1' })
})

test('releasing a connection requires an unchanged idle worker without a pinned editor, transaction or cursor', () => {
  assert.deepEqual(poolCommand('closeWorker', idle, [idle]), {
    action: 'closeWorker', workerId: idle.workerId, lastActive: idle.lastActive,
  })
  for (const changed of [{ busy: true }, { cursors: 1 }, { lane: 'pin:1' }, { inTransaction: true }]) {
    const worker = { ...idle, ...changed }
    assert.ok(releaseBlock(worker))
    assert.equal(poolCommand('closeWorker', idle, [worker]), undefined)
  }
  for (const changed of [{ lane: 'read:1' }, { lastActive: idle.lastActive + 1 }, { workerId: 'w2' }])
    assert.equal(poolCommand('closeWorker', idle, [{ ...idle, ...changed }]), undefined)
})

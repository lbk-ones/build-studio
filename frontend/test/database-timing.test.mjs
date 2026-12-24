import test from 'node:test'
import assert from 'node:assert/strict'
import { nextTick, reactive } from 'vue'
import { beginQuery, queryStages, totalMs, recordQuery } from '../src/database/queryTiming.ts'

const trace = { ...beginQuery('刷新结果', 1, 10), queued: 11, sent: 13, received: 43, ready: 44, dom: 50, frame: 54 }

test('nested Agent, JDBC, bridge and paint spans are counted exactly once', () => {
  const backend = {
    desktopUs: 26000, remoteUs: 24000, executorUs: 20000, acquireUs: 3000, validateUs: 1000, workerUs: 15000,
    jdbc: { javaUs: 10000, executeUs: 6000, rowsUs: 2000, encodeUs: 1000, requestUs: 1000, decodeUs: 1500, checkUs: 500 },
  }
  const stages = queryStages({ ...trace, backend })
  const get = name => stages.find(s => s.name === name).ms
  assert.equal(get('JDBC 执行'), 6)
  assert.equal(get('管道往返与调度'), 2)
  assert.equal(get('Agent 通信与调度'), 4)
  assert.equal(get('Wails 往返与调度'), 4)
  assert.equal(get('Vue 更新 DOM'), 6)
  assert.equal(get('等待首帧（估算）'), 4)
  assert.equal(stages.reduce((n, s) => n + s.ms, 0), 44)
  assert.equal(totalMs(trace), 44)
})

test('legacy and native results do not report fictitious JDBC spans, and skew cannot make a stage negative', () => {
  for (const backend of [undefined, { desktopUs: 12000, remoteUs: 11000 },
    { desktopUs: 20000, executorUs: 20100, workerUs: 21000 }]) {
    const stages = queryStages({ ...trace, backend })
    assert.ok(stages.every(s => s.ms >= 0 && s.group !== 'jdbc'))
    assert.equal(stages.reduce((n, s) => n + s.ms, 0), totalMs(trace))
  }
})

test('late frame cannot mark a replaced sample or a hidden result as painted', async t => {
  const frames = []
  globalThis.document = { hidden: false }
  globalThis.requestAnimationFrame = cb => frames.push(cb)
  t.after(() => { delete globalThis.document; delete globalThis.requestAnimationFrame })
  const tab = reactive({})
  for (let i = 0; i < 2; i++) {
    recordQuery(tab, beginQuery('刷新结果', 1), () => true)
    await nextTick()
  }
  assert.equal(frames.length, 2)
  frames[0]()
  document.hidden = true
  frames[1]()
  await new Promise(resolve => setTimeout(resolve, 5))
  assert.ok(tab.timings.every(s => s.dom != null && s.frame == null))
})

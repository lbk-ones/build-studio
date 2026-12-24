import { nextTick, shallowReactive } from 'vue'
import type { DBTiming } from '../../bindings/build-studio/pkg/agentprotocol/models'
import type { Tab } from './workspace'

// Keep only durations and counts, never the query, arguments, rows or credentials.
export type QuerySample = {
  label: string; resultId: number; at: number; started: number
  queued?: number; sent?: number; received?: number; ready: number
  describeMs?: number; reloadMs?: number
  dom?: number; frame?: number; backend?: DBTiming
  rows: number; columns: number; failed: boolean
}

export function beginQuery(label: string, resultId: number, started = performance.now()): QuerySample {
  return { label, resultId, at: Date.now(), started, ready: started, rows: 0, columns: 0, failed: false }
}

export function recordQuery(tab: Tab, trace: QuerySample, visible: () => boolean) {
  trace.ready = performance.now()
  const sample = shallowReactive(trace)
  tab.timings = [sample, ...(tab.timings ?? []).slice(0, 29)]
  if (typeof requestAnimationFrame !== 'function' || document.hidden || !visible()) return
  const current = () => visible() && !document.hidden && tab.timings?.[0] === sample
  void nextTick(() => {
    if (!current()) return
    sample.dom = performance.now()
    // The timer after rAF estimates a paint opportunity without forcing layout.
    requestAnimationFrame(() => {
      if (current()) setTimeout(() => { if (current()) sample.frame = performance.now() }, 0)
    })
  })
}

export function totalMs(sample: QuerySample) {
  return Math.max(0, (sample.frame ?? sample.dom ?? sample.ready) - sample.started)
}

export function formatMs(value: number) {
  return value > 0 && value < 0.01 ? '<0.01' : value.toLocaleString('zh-CN', { maximumFractionDigits: 2 })
}

// Split nested spans into non-overlapping stages. Never subtract wall clocks
// across hosts. Quantisation or a skewed Agent can only consume its own span.
export function queryStages(sample: QuerySample) {
  const stages: { name: string; ms: number; group: string }[] = []
  function add(group: string, name: string, ms: number) {
    stages.push({ group, name, ms: Math.max(0, ms) })
  }
  function split(budget: number) {
    let left = Math.max(0, budget)
    return (us?: number) => {
      const used = us == null ? left : Math.max(0, Math.min(left, us / 1000))
      left -= used
      return used
    }
  }
  const { started, queued, sent, received, ready, dom, frame, backend: b } = sample
  if (sent != null && received != null) {
    add('ui', '前端准备', (queued ?? sent) - started - (sample.describeMs ?? 0))
    if (sample.describeMs) add('bridge', '读取列定义', sample.describeMs)
    add('ui', '前端排队', sent - (queued ?? sent))
    const call = split(received - sent)
    if (b?.desktopUs != null) {
      const desktop = split(call(b.desktopUs))
      add('bridge', 'Wails 往返与调度', call())
      const remote = b.remoteUs != null
      const route = remote ? split(desktop(b.remoteUs)) : desktop
      if (b.executorUs != null) {
        const executor = split(route(b.executorUs))
        add('go', '获取连接（含新建）', executor(b.acquireUs ?? 0))
        if (b.validateUs) add('go', '连接有效性检查', executor(b.validateUs))
        const worker = split(executor(b.workerUs ?? 0))
        const j = b.jdbc
        if (j) {
          const java = split(worker(j.javaUs))
          add('go', 'Go 编码请求', worker(j.requestUs))
          add('jdbc', 'JDBC 执行', java(j.executeUs))
          add('jdbc', '结果集读取与转换', java(j.rowsUs))
          add('jdbc', 'Java 编码响应', java(j.encodeUs))
          add('jdbc', 'Java 准备与其他处理', java())
          add('go', 'Go 解码响应', worker(j.decodeUs))
          add('go', '响应大小校验', worker(j.checkUs))
          add('bridge', '管道往返与调度', worker())
        } else if (b.workerUs) add('go', '数据库客户端执行', worker())
        add('go', '执行器其他处理', executor())
      }
      if (remote) add('bridge', b.executorUs == null ? '远程往返（含 Agent 执行）' : 'Agent 通信与调度', route())
      add('go', '桌面端 Go 调度', desktop())
    } else add('bridge', '请求往返（含后端执行）', call())
    if (sample.reloadMs) add('bridge', '重新读取列定义', sample.reloadMs)
    add('ui', '前端结果处理', ready - received - (sample.reloadMs ?? 0))
  } else add('ui', '前端处理', ready - started)
  if (dom != null) add('ui', 'Vue 更新 DOM', dom - ready)
  if (dom != null && frame != null) add('ui', '等待首帧（估算）', frame - dom)
  return stages
}

import type { ConnectionInfo, PoolSettings, Request } from './api'

// Matches the local executor and a newly configured Agent. Connected nodes
// advertise their actual physical budget through the database policy.
export const defaultDatabaseConnections = 12

export const poolFields = [
  { key: 'maxConnections', label: '最大连接数', unit: '个', initial: 5, max: 12 },
  { key: 'idleMinutes', label: '空闲回收', unit: '分钟', initial: 5, max: 60 },
  { key: 'acquireSeconds', label: '获取连接超时', unit: '秒', initial: 10, max: 60 },
  { key: 'validationSeconds', label: '有效性检测超时', unit: '秒', initial: 3, max: 10 },
  { key: 'cancelSeconds', label: '取消等待时间', unit: '秒', initial: 10, max: 60 },
] as const

export function poolValues(saved?: PoolSettings | null) {
  const values = {} as Required<PoolSettings>
  for (const { key, initial } of poolFields) values[key] = saved?.[key] || initial
  values.disableReconnect = !!saved?.disableReconnect
  return values
}

// An absent pool lets the runtime use its defaults and keeps older profiles unchanged.
export function poolOverrides(values: PoolSettings, file: boolean): PoolSettings | undefined {
  const result: PoolSettings = {}
  for (const { key, initial } of poolFields) {
    if (file && (key === 'maxConnections' || key === 'idleMinutes')) continue
    if (values[key] && values[key] !== initial) result[key] = values[key]
  }
  if (values.disableReconnect) result.disableReconnect = true
  return Object.keys(result).length ? result : undefined
}

export type PoolAction = 'cancelOperation' | 'forceOperation' | 'closeWorker'
export function releaseBlock(item: ConnectionInfo) {
  if (item.busy) return '连接正在执行操作'
  if (item.inTransaction) return '请先提交或回滚事务'
  if (item.cursors) return '请先关闭关联的分页结果'
  if (item.lane.startsWith('pin:')) return '请在编辑器中解除独立连接'
  return ''
}

// A worker can be reused between a click and confirmation. Never resolve a
// target from the row index or substitute the worker's new active operation.
export function poolCommand(action: PoolAction, snapshot: ConnectionInfo, current: ConnectionInfo[]): Request | undefined {
  const worker = current.find(row => row.workerId === snapshot.workerId)
  if (!worker) return
  if (action === 'closeWorker') {
    if (!releaseBlock(worker) && worker.lastActive === snapshot.lastActive && worker.lane === snapshot.lane)
      return { action, workerId: snapshot.workerId, lastActive: snapshot.lastActive }
  } else if (worker.busy && snapshot.operationId && worker.operationId === snapshot.operationId &&
    (!worker.stopping || action === 'forceOperation')) {
    return { action, operationId: snapshot.operationId }
  }
}

import type { Response } from './api'

export type RedisStats = Record<string, string | null>
export type Snapshot = { time: number, nodes: RedisStats[] }

export function snapshot(response: Response): Snapshot {
  if (response.truncated || response.more) throw new Error('监控数据不完整，请检查集群规模和 Agent 版本')
  const names = response.columns.map(c => c.name)
  const nodes: RedisStats[] = response.rows.map(row => Object.fromEntries(names.map((key, i) => [key, row[i]])))
  if (!nodes.length || !names.includes('node') || !names.includes('used_memory'))
    throw new Error('未获取到监控数据，请检查 INFO 权限并确认 Agent 已升级')
  return { time: Date.now(), nodes }
}

export function summary(frame: Snapshot, address: string) {
  const nodes = frame.nodes.filter(node => !address || node.node === address)
  const sum = (field: string) => nodes.length ? nodes.reduce((n, row) =>
    n + (row[field] == null ? NaN : Number(row[field])), 0) : NaN
  const hits = sum('keyspace_hits'), misses = sum('keyspace_misses')
  return {
    ops: sum('instantaneous_ops_per_sec'), memory: sum('used_memory'), clients: sum('connected_clients'),
    blocked: sum('blocked_clients'), hitRate: hits / (hits + misses) * 100,
    input: sum('instantaneous_input_kbps'), output: sum('instantaneous_output_kbps'),
    keys: sum('keys'), expires: sum('expires'), evicted: sum('evicted_keys'),
  }
}

export function metric(n: number, unit = '') {
  return Number.isFinite(n) ? n.toLocaleString('zh-CN', { maximumFractionDigits: 2 }) + unit : '—'
}

export function sparkline(values: number[]) {
  const points = values.filter(Number.isFinite)
  if (!points.length) return ''
  const min = Math.min(...points), max = Math.max(...points)
  return points.map((v, i) => [points.length === 1 ? 100 : 200 * i / (points.length - 1),
    min === max ? 20 : 37 - 34 * (v - min) / (max - min)].join(',')).join(' ')
}

import type { AgentNode, AgentSample } from './studio'

export function utilization(total: number | undefined, available: number) {
  if (!total || total < 0 || available < 0 || available > total) return undefined
  return 100 * (total - available) / total
}

export function percent(value?: number) {
  return value == null ? '—' : value.toFixed(1) + '%'
}

export function uptime(seconds?: number) {
  if (seconds == null) return '—'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor(seconds / 3600) % 24
  const minutes = Math.floor(seconds / 60) % 60
  return (days ? days + ' 天 ' : '') + (hours || days ? hours + ' 小时 ' : '') + minutes + ' 分'
}

export const highUsage = 90
export function warnings(node: AgentNode) {
  if (node.connection !== 'ONLINE') return []
  const { resources: r, host } = node.health
  const alarms: string[] = []
  if (r.cpuUsage >= highUsage) alarms.push('CPU')
  if ((utilization(r.memoryTotal, r.memoryAvailable) ?? 0) >= highUsage) alarms.push('内存')
  if ((utilization(r.diskTotal, r.diskAvailable) ?? 0) >= highUsage) alarms.push('工作区磁盘')
  for (const disk of host?.volumes ?? []) {
    if ((utilization(disk.total, disk.available) ?? 0) >= highUsage) alarms.push(disk.mount)
  }
  return alarms
}

export type Series = { label: string; color: string; read: (s: AgentSample) => number | undefined }
export const trends: Record<string, Series[]> = {
  usage: [
    { label: 'CPU', color: '#6656db', read: s => s.resources.cpuCount ? s.resources.cpuUsage : undefined },
    { label: '内存', color: '#1189a6', read: s => utilization(s.resources.memoryTotal, s.resources.memoryAvailable) },
  ],
  network: [
    { label: '接收', color: '#147c60', read: s => s.network?.in },
    { label: '发送', color: '#3d75d8', read: s => s.network?.out },
  ],
  disk: [
    { label: '读取', color: '#9662c9', read: s => s.diskIO?.in },
    { label: '写入', color: '#cc6b24', read: s => s.diskIO?.out },
  ],
}

// 采样间断时分段绘制，缺失值既不连线也不按 0 计算。
export function segments(samples: AgentSample[], series: Series) {
  const groups: { at: number; value: number }[][] = []
  let line: { at: number; value: number }[] | undefined
  for (const sample of samples) {
    const value = series.read(sample)
    if (value == null || !Number.isFinite(value) || value < 0) {
      line = undefined
      continue
    }
    if (!line || sample.at - line[line.length - 1].at > 32000) {
      line = []
      groups.push(line)
    }
    line.push({ at: sample.at, value })
  }
  return groups
}

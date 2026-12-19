const labels: Record<string, string> = {
  waiting: '等待本机', local: '本机准备', packing: '打包源码', uploading: '上传源码',
  verifying: '校验源码', assigned: '等待 Agent', extracting: '解压源码', checkout: '拉取 Git', building: 'Agent 构建',
}
const bundle = ['local', 'packing', 'uploading', 'verifying', 'assigned', 'extracting', 'building']

export function sourceProgress(run: {
  phase?: string
  sourceTotal?: number
  sourceBytes?: number
  sourceCommit?: string
  status: string
}) {
  const phase = run.phase ?? ''
  const total = run.sourceTotal ?? 0
  const percent = total > 0 ? Math.min(100, Math.floor((run.sourceBytes ?? 0) * 100 / total)) : 0
  const phases = phase === 'checkout' || (!total && run.sourceCommit)
    ? ['checkout', 'building']
    : phase === 'building' && !total ? ['building'] : bundle
  const current = phases.indexOf(phase)
  return {
    percent,
    label: labels[phase] ?? '',
    stages: phases.map((key, i) => ({
      label: labels[key],
      state: i < current || run.status === 'SUCCEEDED' ? 'done' : i === current ? 'current' : 'pending',
    })),
  }
}

// 单独填写主机时采用 Agent 默认端口。完整 URL 可省略 HTTPS 默认端口。
export function agentPort(input: string) {
  const value = input.trim()
  const port = value.split(':').length > 2 && !value.includes(']') && !value.includes('://')
    ? '' : value.match(/:(\d+)\/?$/)?.[1]
  return port ? String(Number(port)) : /^https?:\/\//i.test(value) ? '' : '18765'
}

export function agentHTTPSAddress(input: string, host: string) {
  const authority = host.includes(':') ? '[' + host + ']' : host
  const port = agentPort(input)
  return 'https://' + authority + (port ? ':' + port : '')
}

export function agentTags(value: string) {
  return [...new Set(value.split(/[,，\s]+/).filter(Boolean))]
}

export interface DatabaseSetup {
  enabled: boolean
  fileAccess: boolean
  readOnly: boolean
  maxSessions: number
  idleMinutes: number
  allowedHosts: string[]
}

export function databaseSetupIssue(policy: DatabaseSetup) {
  if (!policy.enabled) return ''
  if (!Number.isInteger(policy.maxSessions) || policy.maxSessions < 1 || policy.maxSessions > 32)
    return '数据库连接上限应为 1 到 32'
  if (!Number.isInteger(policy.idleMinutes) || policy.idleMinutes < 1 || policy.idleMinutes > 1440)
    return '数据库空闲时间应为 1 到 1440 分钟'
  for (const host of policy.allowedHosts) {
    const match = /^(?:[^\s:/\\#;?*@[\]]+|\[[0-9a-f:.]+\]):([1-9]\d{0,4})$/i.exec(host)
    if (!match || Number(match[1]) > 65535) return '请逐个填写主机和端口，例如 db.example.com:3306 或 [::1]:5432'
  }
  return ''
}

export interface AgentTemplate {
  agentId: string
  password: string
  listen: string
  tlsCertFile: string
  tlsKeyFile: string
  controllerCertificates: Record<string, string>
  shell: { enabled: boolean; allowlistEnabled: boolean; allowlist: Record<string, string[]> }
  database?: DatabaseSetup
}

// 路径属于远程 Agent。不能将本机生成证书的目录写进服务器配置。
export function agentConfigJSON(template: AgentTemplate, address: string, directory?: string, shellEnabled = true, database?: DatabaseSetup) {
  if (database && databaseSetupIssue(database)) return ''
  // SSH 部署在独立的工作目录启动，证书和 agent.json 位于同一目录。
  let base = ''
  if (directory !== undefined) {
    const dir = directory.trim()
    if (!/^(?:\/|[a-z]:[\\/]|\\\\[^\\]+\\[^\\]+)/i.test(dir) || /[\r\n\0]/.test(dir)) return ''
    base = dir.replace(/[\\/]+$/, '') + (dir.includes('\\') ? '\\' : '/')
  }
  const listenHost = address.startsWith('https://[') ? '[::]' : '0.0.0.0'
  const port = agentPort(address) || '443'
  return JSON.stringify({
    ...template,
    shell: directory === undefined ? { ...template.shell, enabled: shellEnabled, allowlistEnabled: false } : template.shell,
    database: database?.enabled ? database : template.database,
    listen: listenHost + ':' + port,
    tlsCertFile: base + 'server.crt',
    tlsKeyFile: base + 'server.key',
  }, null, 2)
}

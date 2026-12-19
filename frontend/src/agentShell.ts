import type { AgentNode } from './studio'

export function shellUnavailable(item: AgentNode) {
  if (item.management !== 'ENABLED') return '请先启用节点'
  if (item.connection !== 'ONLINE') return '节点已离线'
  if (!item.address.startsWith('https://')) return '需要 HTTPS 连接'
  const policy = item.capabilities.shell
  if (!policy) return '请升级远程 Agent'
  if (!policy.enabled) return 'Agent Shell 未开启'
  // Older Agents can advertise SSH access or only a command list. The new
  // Agent reports native support automatically after reading its config.
  if (policy.allowlistEnabled === false) return policy.native ? '' : '请升级远程 Agent'
  if (!policy.commands?.length) return policy.allowlistEnabled ? '命令白名单为空' : '请升级远程 Agent'
  return ''
}

export function usesNativeTerminal(item: AgentNode) {
  return item.capabilities.shell?.allowlistEnabled === false && !shellUnavailable(item)
}

// Keep a disconnected tab's scrollback while its socket is down. Reconnecting
// the Agent must not silently create a new process in place of the old one.
export function showNativeSessions(item: AgentNode, hasTabs: boolean) {
  if (hasTabs && item.management === 'ENABLED' && item.connection !== 'ONLINE') return true
  return usesNativeTerminal(item)
}

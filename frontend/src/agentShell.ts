import type { AgentNode } from './studio'
import type { TerminalTab } from './terminalWorkspace'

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

export type BatchTarget = TerminalTab & { sendInput: (input: string) => Promise<void> }

export function canSendCommands(tab: TerminalTab): tab is BatchTarget {
  return tab.kind === 'agent' && !!tab.agentID && !!tab.sendInput
}

export function batchInput(text: string) {
  // A terminal expects Enter (CR). Keep indentation and intentional blank
  // lines, including those within a pasted multi-line shell statement.
  let input = text.replace(/\r\n?|\n/g, '\r')
  if (!input.endsWith('\r')) input += '\r'
  if (!input.trim()) return { error: '请输入要发送的命令' }
  if (/[\x00-\x0c\x0e-\x1f\x7f-\x9f]/.test(input)) return { error: '请移除制表符、转义符等终端控制字符' }
  // Fit in one packet of SshTerminal.write, without truncating a command.
  if (input.length > 64 * 1024) return { error: '命令和回车合计不能超过 65,536 个字符' }
  return { input, lines: input.split('\r').length - 1 }
}

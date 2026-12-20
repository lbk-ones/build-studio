import { computed, nextTick, onScopeDispose, ref, shallowReactive, watchEffect } from 'vue'
import { defineStore } from 'pinia'
import type { Router } from 'vue-router'

export interface TerminalTab {
  id: string
  agentID?: string
  kind: 'ssh' | 'agent' | 'files' | 'command'
  name: string
  target: string
  platform?: string
  active: boolean
  status?: string
  sendInput?: (input: string) => Promise<void>
  select?: () => void
  close?: () => void
  newSession?: () => void
}

// KeepAlive keeps the connections in their owning views. Only expose tab
// descriptions and actions here, never credentials or the terminal buffers.
export const useTerminalWorkspace = defineStore('terminalWorkspace', () => {
  const expanded = ref(false)
  const groups = shallowReactive(new Map<symbol, TerminalTab[]>())
  const tabs = computed(() => Array.from(groups.values()).flat())
  const agentTabs = computed(() => tabs.value.filter(tab => tab.agentID))
  const current = computed(() => tabs.value.find(tab => tab.active))
  return { expanded, groups, tabs, agentTabs, current }
})

export function registerTerminalTabs(describe: () => TerminalTab[]) {
  const workspace = useTerminalWorkspace()
  const key = Symbol()
  watchEffect(() => { workspace.groups.set(key, describe()) })
  onScopeDispose(() => { workspace.groups.delete(key) })
}

export function useTerminalNavigation(router: Router) {
  const workspace = useTerminalWorkspace()

  async function select(tab: TerminalTab) {
    tab.select?.()
    if (tab.active) return
    if (tab.agentID) await router.replace({ path: '/agent-shell', query: { agent: tab.agentID } })
    else if (router.currentRoute.value.path !== '/ssh-shell') await router.replace('/ssh-shell')
  }

  function resumeAgent(id?: string) {
    const route = router.currentRoute.value
    // An explicit node link or the expanded bar's "打开 Agent Shell" takes priority.
    if (!id || workspace.expanded || route.path !== '/agent-shell' || route.query.agent) return
    const tab = workspace.agentTabs.find(item => item.id === id)
    if (tab) return select(tab)
  }

  async function newSSH() {
    if (router.currentRoute.value.path !== '/ssh-shell') {
      await router.replace('/ssh-shell')
      await nextTick()
    }
    // A new view already shows its own chooser. A cached view can still
    // have an active session that needs to be kept open in the background.
    if (workspace.current && !workspace.current.agentID) workspace.current.newSession?.()
  }

  function newTerminal() {
    if (workspace.current?.newSession) workspace.current.newSession()
    else if (router.currentRoute.value.path === '/agent-shell') return router.replace('/agent-shell')
    else return newSSH()
  }

  function cycle(direction: 1 | -1) {
    const tabs = workspace.tabs
    if (!tabs.length) return
    const index = tabs.findIndex(tab => tab.active)
    const next = index < 0 && direction === -1 ? tabs.length - 1 : (index + direction + tabs.length) % tabs.length
    return select(tabs[next])
  }

  return { select, resumeAgent, newSSH, newTerminal, cycle }
}

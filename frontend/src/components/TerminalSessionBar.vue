<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ElDropdown, ElDropdownItem, ElDropdownMenu } from 'element-plus'
import { ChevronDown, FolderOpen, Plus, Send, Server, SquareTerminal, Terminal, X } from 'lucide-vue-next'
import { useTerminalNavigation, useTerminalWorkspace } from '../terminalWorkspace'
import { canSendCommands } from '../agentShell'
import AgentBatchDialog from './AgentBatchDialog.vue'
import TerminalExpandButton from './TerminalExpandButton.vue'

const props = defineProps<{ agentOnly?: boolean }>()
const workspace = useTerminalWorkspace()
const router = useRouter()
const { select, newSSH, newTerminal } = useTerminalNavigation(router)
const list = ref<HTMLElement>()
const tabs = computed(() => props.agentOnly ? workspace.agentTabs : workspace.tabs)
const batch = ref(false)

watch(() => workspace.current?.id, async () => {
  await nextTick()
  list.value?.querySelector('.active')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}, { immediate: true })
</script>

<template>
  <div class="terminal-bar">
    <div ref="list" class="tabs" role="group" aria-label="已打开的会话"
      :aria-keyshortcuts="agentOnly ? undefined : 'Control+Shift+PageUp Control+Shift+PageDown'">
      <div v-for="tab in tabs" :key="tab.id" class="tab" :class="{ active: tab.active }">
        <button class="select" :aria-pressed="tab.active" :title="tab.target + (agentOnly ? '' : ' · Ctrl+Shift+PageUp / PageDown 切换会话')"
          @mousedown.prevent @click="select(tab)">
          <component :is="tab.kind === 'files' ? FolderOpen : tab.kind === 'command' ? Terminal : SquareTerminal" :size="15" />
          <span class="truncate">{{ tab.name }}</span>
          <small v-if="tab.status">{{ tab.status }}</small>
        </button>
        <button v-if="tab.active && tab.close" class="close" title="关闭会话" aria-label="关闭会话" @click="tab.close"><X :size="14" /></button>
      </div>
    </div>
    <button v-if="(agentOnly || workspace.current?.agentID) && workspace.agentTabs.some(canSendCommands)" class="batch" @click="batch = true">
      <Send :size="15" />批量发送
    </button>
    <div v-if="!agentOnly" class="new-session">
      <button v-if="workspace.current" class="open" @click="newTerminal"><Plus :size="16" />新建终端</button>
      <el-dropdown trigger="click" placement="bottom-end">
        <button class="more" aria-label="选择终端类型" title="选择终端类型">
          <span v-if="!workspace.current">终端类型</span><ChevronDown :size="15" />
        </button>
        <template #dropdown>
          <el-dropdown-menu>
            <el-dropdown-item @click="newSSH"><SquareTerminal :size="15" />新建 SSH 终端</el-dropdown-item>
            <el-dropdown-item @click="router.replace('/agent-shell')"><Server :size="15" />打开 Agent Shell</el-dropdown-item>
          </el-dropdown-menu>
        </template>
      </el-dropdown>
    </div>
    <TerminalExpandButton v-if="!agentOnly" expanded @toggle="workspace.expanded = false" />
    <AgentBatchDialog v-if="batch" @close="batch = false" />
  </div>
</template>

<style scoped lang="scss">
.terminal-bar, .tabs, .tab, .new-session, button { display: flex; align-items: center; }
.terminal-bar { flex: none; gap: 10px; min-width: 0; }
.tabs { flex: 1; gap: 6px; overflow-x: auto; scrollbar-width: thin; }
.tab, .new-session { color: var(--muted); background: #ecedf5; border-radius: 8px; flex: none; }
.tab:hover, .tab.active { color: var(--accent-dark); background: #e5e1ff; }
.tab.active { font-weight: 650; }
button {
  height: 32px; padding: 0 9px; gap: 6px; border: 0; background: transparent; border-radius: 7px;
  white-space: nowrap; color: inherit; font-size: 12px;
  &:hover { background: #e0ddf8; color: var(--accent-dark); }
  &:focus-visible { outline-offset: -2px; }
}
.select span { max-width: 175px; }
.close { padding: 0 6px; margin-right: 3px; height: 24px; }
.new-session, .batch { color: var(--accent-dark); background: #eeebff; font-weight: 600; }
.more { padding: 0 7px; color: var(--accent-dark); }
.open + .ep-dropdown .more { border-left: 1px solid #dad6f7; border-radius: 0 7px 7px 0; }
</style>

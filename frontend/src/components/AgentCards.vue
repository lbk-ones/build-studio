<script lang="ts">
import type { AgentNode } from '../studio'

export function shellUnavailable(item: AgentNode) {
  if (item.management !== 'ENABLED') return '请先启用节点'
  if (item.connection !== 'ONLINE') return '节点已离线'
  if (!item.address.startsWith('https://')) return '需要 HTTPS 连接'
  if (!item.capabilities.shell) return '请升级远程 Agent'
  if (!item.capabilities.shell.enabled) return 'Agent Shell 未开启'
  if (item.capabilities.shell.allowlistEnabled !== false && !item.capabilities.shell.commands?.length) return '命令白名单为空'
  return ''
}

export function usesInteractiveSSH(item: AgentNode) {
  return item.capabilities.shell?.allowlistEnabled === false && !shellUnavailable(item)
}
</script>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { Server } from 'lucide-vue-next'
import RemoteCardGrid, { type RemoteCardItem } from './RemoteCardGrid.vue'
import RemoteListToolbar from './RemoteListToolbar.vue'

const props = defineProps<{
  nodes: AgentNode[]
  loading: boolean
  disabled?: boolean
  shell?: boolean
  hidden?: boolean
  runningId?: string
  failed?: boolean
}>()
defineEmits<{ open: [id: string], refresh: [] }>()
const query = ref('')
const filtered = ref(false)
type NodeCard = RemoteCardItem & { available: boolean }
const cards = computed(() => props.nodes.map((node): NodeCard => {
  const platform = [node.capabilities.platform.os, node.capabilities.platform.arch].filter(Boolean).join(' ')
  const online = node.connection === 'ONLINE'
  const status = node.management === 'DISABLED' ? '已禁用'
    : node.management !== 'ENABLED' || !node.address ? '待配置' : online ? '在线' : '离线'
  const base = { id: node.id, name: node.name, address: node.address || '尚未配置地址' }
  if (!props.shell) {
    const tasks = node.health.runningTasks + ' / ' + (node.health.maxConcurrency || node.maxConcurrency) + ' 任务'
    return { ...base, status, available: online, tone: status === '在线' ? 'success' : status === '待配置' ? 'warning' : 'neutral',
      detail: [platform, online ? tasks : node.tags?.join(' · ')].filter(Boolean).join(' · ') || '等待节点上报' }
  }
  const reason = shellUnavailable(node)
  const mode = usesInteractiveSSH(node) ? 'SSH 交互' : '白名单 · ' + (node.capabilities.shell?.commands?.length ?? 0) + ' 条命令'
  const running = props.runningId === node.id
  return { ...base, available: !reason || running, status: running ? '执行中' : !reason ? '可用' : status === '在线' ? '未就绪' : status,
    tone: running ? 'primary' : !reason ? 'success' : online ? 'warning' : 'neutral',
    detail: running ? '命令运行中' : reason || [platform, mode].filter(Boolean).join(' · '),
    action: running ? '查看输出' : reason ? '查看状态' : '打开终端',
    disabled: !!props.runningId && !running }
}))
const count = computed(() => cards.value.filter(item => item.available).length)
const visible = computed(() => {
  const keyword = query.value.trim().toLowerCase()
  return cards.value.filter((card, index) => {
    if (filtered.value && !card.available) return false
    if (!keyword) return true
    return [card.name, card.address, card.id, ...(props.nodes[index].tags ?? [])].some(text => text.toLowerCase().includes(keyword))
  })
})
</script>

<template>
  <div v-if="!hidden" class="agent-cards">
    <div v-if="!nodes.length" class="card empty-state">
      <span class="empty-icon"><Server :size="24" /></span>
      <strong>{{ loading ? '正在读取节点…' : failed ? '无法读取节点' : '还没有远程节点' }}</strong>
      <el-button v-if="!loading && failed" @click="$emit('refresh')">重新读取</el-button>
      <slot v-else-if="!loading" name="empty" />
    </div>
    <template v-else>
      <RemoteListToolbar v-model:query="query" v-model:filtered="filtered" label="全部节点" :filter-label="shell ? '可用' : '在线'"
        :count="nodes.length" :filter-count="count" placeholder="搜索名称、地址或标签" :loading="loading" :disabled="disabled" @refresh="$emit('refresh')" />
      <RemoteCardGrid v-if="visible.length" :items="visible" :kind="shell ? 'shell' : 'agent'" action="查看详情" :disabled="disabled"
        :selected="runningId" @open="id => $emit('open', id)" />
      <div v-else class="card empty-state">
        <h2>没有符合条件的节点</h2>
        <el-button @click="query = ''; filtered = false">清除筛选</el-button>
      </div>
    </template>
  </div>
</template>

<style scoped>
.agent-cards { display: grid; gap: 14px; min-width: 0; }
</style>

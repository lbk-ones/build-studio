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
import { computed, ref, watch } from 'vue'
import { RefreshCw, Server } from 'lucide-vue-next'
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
defineEmits<{ open: [id: string], refresh: [], update: [nodes: AgentNode[]] }>()
const checked = defineModel<string[]>('checked', { default: () => [] })
const query = ref('')
const filtered = ref(false)
type NodeCard = RemoteCardItem & { available: boolean; node: AgentNode }
const cards = computed(() => props.nodes.map((node): NodeCard => {
  const platform = [node.capabilities.platform.os, node.capabilities.platform.arch].filter(Boolean).join(' ')
  const online = node.connection === 'ONLINE'
  const status = node.management === 'DISABLED' ? '已禁用'
    : node.management !== 'ENABLED' || !node.address ? '待配置' : online ? '在线' : '离线'
  const base = { node, id: node.id, name: node.name, address: node.address || '尚未配置地址' }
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
  return cards.value.filter(card => {
    if (filtered.value && !card.available) return false
    if (!keyword) return true
    return [card.name, card.address, card.id, ...(card.node.tags ?? [])].some(text => text.toLowerCase().includes(keyword))
  })
})

const versionLabels: Record<string, string> = {
  available: '有新版本', current: '版本一致', ahead: '节点版本更高',
  unknown: '版本待确认', unbundled: '未内置', unsupported: '平台不支持',
}
function unavailable(node: AgentNode) {
  if (node.management !== 'ENABLED' || !node.address) return '请先配置并启用节点'
  if (node.versionStatus !== 'available' && node.versionStatus !== 'current') return versionLabels[node.versionStatus ?? 'unknown'] || '无法确认版本'
  if (node.connection === 'ONLINE' && node.health.runningTasks > 0) return '有任务运行中'
  return ''
}
const checkedSet = computed(() => new Set(checked.value))
const selectedNodes = computed(() => props.nodes.filter(node => checkedSet.value.has(node.id) && !unavailable(node)))
const upgrades = computed(() => visible.value.map(item => item.node)
  .filter(node => node.versionStatus === 'available' && !unavailable(node)))
const selectedUpgrades = computed(() => upgrades.value.filter(node => checkedSet.value.has(node.id)).length)
function selectNodes(nodes: AgentNode[], select: boolean) {
  const ids = new Set(checked.value)
  for (const node of nodes) {
    if (select) ids.add(node.id)
    else ids.delete(node.id)
  }
  checked.value = [...ids]
}
watch(() => props.nodes, () => {
  if (!props.shell && checked.value.length !== selectedNodes.value.length) checked.value = selectedNodes.value.map(node => node.id)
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
      <div v-if="!shell" class="update-toolbar">
        <el-checkbox :model-value="!!upgrades.length && selectedUpgrades === upgrades.length"
          :indeterminate="selectedUpgrades > 0 && selectedUpgrades < upgrades.length" :disabled="disabled || !upgrades.length"
          title="仅选择当前筛选结果中可升级的节点" @change="value => selectNodes(upgrades, !!value)">
          全选可更新（{{ upgrades.length }}）
        </el-checkbox>
        <span class="bundle">桌面端内置 Agent {{ nodes[0]?.bundledVersion || '未打包' }}</span>
        <el-button v-if="checked.length" link :disabled="disabled" @click="checked = []">清空选择</el-button>
        <el-button type="primary" :disabled="disabled || !selectedNodes.length" @click="$emit('update', selectedNodes)">
          <RefreshCw :size="14" />批量更新{{ selectedNodes.length ? '（' + selectedNodes.length + '）' : '' }}
        </el-button>
      </div>
      <RemoteCardGrid v-if="visible.length" :items="visible" :kind="shell ? 'shell' : 'agent'" action="查看详情" :disabled="disabled"
        :selected="runningId" :checked="checkedSet" @open="id => $emit('open', id)">
        <template v-if="!shell" #meta="{ item: { node } }">
          <div class="version-line">
            <el-checkbox :model-value="checkedSet.has(node.id)" @change="value => selectNodes([node], !!value)" :aria-label="'选择节点 ' + node.name"
              :disabled="disabled || !!unavailable(node)" :title="unavailable(node) || '选择 ' + node.name" />
            <span class="version truncate" :title="node.version || '暂无版本信息'">
              {{ node.version ? (node.connection === 'ONLINE' ? '当前 ' : '上次上报 ') + node.version : '版本未上报' }}
            </span>
            <span class="version-state" :class="{ upgrade: node.versionStatus === 'available' }">{{ versionLabels[node.versionStatus || 'unknown'] }}</span>
          </div>
        </template>
      </RemoteCardGrid>
      <div v-else class="card empty-state">
        <h2>没有符合条件的节点</h2>
        <el-button @click="query = ''; filtered = false">清除筛选</el-button>
      </div>
    </template>
  </div>
</template>

<style scoped>
.agent-cards { display: grid; gap: 14px; min-width: 0; }
.update-toolbar, .version-line { display: flex; align-items: center; gap: 10px; color: var(--muted); font-size: 12px; }
.update-toolbar { flex-wrap: wrap; padding: 9px 14px; background: white; border: 1px solid var(--line); border-radius: 10px; }
.bundle { margin-right: auto; overflow-wrap: anywhere; }
.version-line { margin-top: 12px; gap: 7px; }
.version-line .ep-checkbox { position: relative; z-index: 2; height: 22px; }
.version { font-variant-numeric: tabular-nums; }
.version-state { margin-left: auto; font-size: 11px; white-space: nowrap; }
.upgrade { color: #6045bf; background: #efedff; padding: 3px 7px; border-radius: 6px; font-weight: 600; }
</style>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Events } from '@wailsio/runtime'
import { api, errorText, formatBytes, type AgentNode, type WorkerSelection } from '../studio'

const props = defineProps<{
  label: string
  inheritLabel?: string
  inherited?: WorkerSelection
  agentProp?: string
  onlineOnly?: boolean
  standalone?: boolean
  repository?: string
}>()
const worker = defineModel<WorkerSelection>({ required: true })
const nodes = defineModel<AgentNode[]>('nodes', { required: true })
const agentMenuOpen = ref(false)
const agentProblem = ref('')
const remote = computed(() => Boolean(worker.value.mode && worker.value.mode !== 'local'))
const knownTags = computed(() => [...new Set(nodes.value.flatMap(node => node.tags ?? []))].sort())
const directories = computed(() => [...new Set(nodes.value
  .filter(node => worker.value.mode !== 'agent' || node.id === worker.value.agentId)
  .flatMap(node => node.capabilities.authorizedDirectories ?? []))].sort())
const sourceOptions = computed(() => [
  {
    value: '', label: '使用默认工作区',
    note: '项目或含本机准备步骤时上传源码，其他独立执行使用空工作区。',
  },
  {
    value: 'source_bundle', label: '上传本地源码包',
    note: '所有本机准备步骤成功后，将工作目录打包上传到 Agent。',
  },
  {
    value: 'git_branch', label: 'Agent 拉取分支最新代码',
    note: '由 Agent 在开始构建时直接拉取 HTTPS 仓库指定分支。',
  },
  {
    value: 'git_commit', label: '拉取当前 Git 提交', projectOnly: true,
    note: 'Agent 从 HTTPS 仓库拉取预览时确定的 Git 提交。',
  },
  {
    value: 'authorized_directory', label: '复制 Agent 授权目录',
    note: '按目录别名将 Agent 上已授权的目录复制到本次工作区。',
  },
  {
    value: 'empty', label: '空工作区',
    note: 'Agent 创建空目录，由流水线步骤准备所需文件。',
  },
].filter(option => !props.standalone || !option.projectOnly))

let nodesRequest = 0

async function refreshNodes() {
  const request = ++nodesRequest
  try {
    const agents = await api.Agents()
    if (request !== nodesRequest) return
    nodes.value = agents ?? []
    agentProblem.value = ''
  } catch (reason) {
    if (request === nodesRequest) agentProblem.value = errorText(reason)
  }
}

onMounted(refreshNodes)
onUnmounted(() => { nodesRequest++ })
defineExpose({ refreshNodes })

watch([() => worker.value.mode, agentMenuOpen], ([mode, open], [previousMode], onCleanup) => {
  if (mode !== 'agent') {
    agentMenuOpen.value = false
    return
  }
  if (open || previousMode !== 'agent') void refreshNodes()
  if (!open) return

  let timer: ReturnType<typeof setTimeout> | undefined
  const unsubscribe = Events.On('studio:changed', () => {
    if (timer !== undefined) return
    timer = setTimeout(() => {
      timer = undefined
      void refreshNodes()
    }, 500)
  })
  onCleanup(() => {
    unsubscribe()
    clearTimeout(timer)
  })
})

function update(change: Partial<WorkerSelection>) {
  worker.value = { ...worker.value, ...change }
}

function changeMode(mode: string) {
  if (mode === 'inherit' || mode === 'local') {
    worker.value = { mode: mode === 'inherit' ? '' : mode, requirements: {} }
    return
  }
  const base = remote.value ? worker.value : props.inherited
  worker.value = {
    ...base,
    mode,
    agentId: mode === 'agent' ? base?.agentId : undefined,
    tags: mode === 'labels' ? base?.tags : undefined,
    requirements: mode === 'agent'
      ? { minMemory: base?.requirements.minMemory, minDisk: base?.requirements.minDisk }
      : { ...base?.requirements },
  }
}

function changeSource(sourceMode: string) {
  update({
    sourceMode,
    directory: sourceMode === 'authorized_directory' ? worker.value.directory : undefined,
    repository: ['git_commit', 'git_branch'].includes(sourceMode) ? worker.value.repository : undefined,
    branch: sourceMode === 'git_branch' ? worker.value.branch : undefined,
  })
}
</script>

<template>
  <div :class="{ 'form-grid': $slots['before-mode'] }">
    <slot name="before-mode" />
    <el-form-item :label="label">
      <el-select :model-value="worker.mode || (inheritLabel ? 'inherit' : 'local')" @update:model-value="changeMode">
        <el-option v-if="inheritLabel" value="inherit" :label="inheritLabel" />
        <el-option value="local" label="本机" />
        <el-option value="agent" label="指定 Agent" />
        <el-option value="labels" label="按标签匹配 Agent" />
        <el-option value="auto" label="自动选择 Agent" />
      </el-select>
    </el-form-item>
  </div>
  <el-form-item v-if="worker.mode === 'agent'" label="Agent" :prop="agentProp"
    :rules="agentProp ? { required: true, message: '请选择 Agent', trigger: 'change' } : undefined">
    <el-select :model-value="worker.agentId" filterable placeholder="选择 Agent" aria-label="Agent" class="worker-agent-picker"
      @visible-change="agentMenuOpen = $event" @update:model-value="update({ agentId: $event })">
      <el-option v-for="node in nodes" :key="node.id" :value="node.id" :label="node.name" class="worker-agent-option"
        :disabled="onlineOnly && node.connection !== 'ONLINE'">
        <div class="worker-agent-heading">
          <span class="worker-agent-name" :title="node.name">{{ node.name }}</span>
          <span v-if="node.connection === 'ONLINE'" class="worker-agent-stats">
            任务 {{ node.health.maxConcurrency > 0 ? node.health.runningTasks : '—' }}/{{ node.health.maxConcurrency || node.maxConcurrency }}
          </span>
          <span v-else>{{ node.management === 'DISABLED' ? '已禁用' : '离线' }}</span>
        </div>
        <div v-if="node.connection === 'ONLINE' && node.health.resources.cpuCount > 0" class="worker-agent-stats">
          <span>
            CPU {{ node.capabilities.platform.arch }} · {{ node.health.resources.cpuCount }} 逻辑核 · {{ node.health.resources.cpuUsage.toFixed(1) }}%
          </span>
          <span>可用内存 {{ node.health.resources.memoryTotal > 0 ? formatBytes(node.health.resources.memoryAvailable) : '—' }}</span>
          <span>可用磁盘 {{ formatBytes(node.health.resources.diskAvailable) }}</span>
        </div>
        <div v-else-if="node.connection === 'ONLINE'" class="worker-agent-stats">等待资源上报</div>
      </el-option>
    </el-select>
  </el-form-item>
  <div v-if="agentProblem" class="inline-error" role="alert">读取 Agent 信息失败 · {{ agentProblem }}</div>
  <el-form-item v-if="worker.mode === 'labels'" label="节点标签">
    <el-select :model-value="worker.tags ?? []" multiple filterable allow-create default-first-option
      placeholder="选择标签，或输入后按回车" @update:model-value="update({ tags: $event })">
      <el-option v-for="tag in knownTags" :key="tag" :value="tag" :label="tag" />
    </el-select>
  </el-form-item>
  <template v-if="remote">
    <div v-if="worker.mode !== 'agent'" class="worker-platform">
      <el-form-item label="Agent 操作系统">
        <el-select placeholder="任意系统" :model-value="worker.requirements.os || ''" @update:model-value="update({ requirements: { ...worker.requirements, os: $event } })">
          <el-option label="任意系统" value="" />
          <el-option label="Windows" value="windows" /><el-option label="Linux" value="linux" /><el-option label="macOS" value="darwin" />
        </el-select>
      </el-form-item>
      <el-form-item label="Agent CPU 架构">
        <el-select placeholder="任意架构" :model-value="worker.requirements.arch || ''" @update:model-value="update({ requirements: { ...worker.requirements, arch: $event } })">
          <el-option label="任意架构" value="" />
          <el-option label="x64" value="amd64" /><el-option label="ARM64" value="arm64" />
        </el-select>
      </el-form-item>
    </div>
    <small v-if="worker.mode !== 'agent'" class="worker-hint">按 Agent 的系统和处理器架构筛选执行节点。无平台要求时选「任意」。</small>
    <el-form-item label="工作区来源">
      <el-select placeholder="使用默认工作区" :model-value="worker.sourceMode || ''" @update:model-value="changeSource">
        <el-option v-for="option in sourceOptions" :key="option.value" :value="option.value" :label="option.label" class="worker-source-option">
          <span>{{ option.label }}</span>
          <small class="worker-source-note">{{ option.note }}</small>
        </el-option>
      </el-select>
    </el-form-item>
    <template v-if="!worker.sourceMode || worker.sourceMode === 'source_bundle'">
      <el-form-item label="源码包过滤">
        <el-checkbox :model-value="!worker.includeIgnored" @change="update({ includeIgnored: !$event })">应用项目 .gitignore 规则</el-checkbox>
        <el-input :model-value="worker.excludes" type="textarea" :rows="3" aria-label="源码包额外排除规则"
          :placeholder="'额外排除，每行一条，例如\nnode_modules/\n.env*'" @input="update({ excludes: $event })" />
        <small class="worker-hint">始终跳过 .git。未提交文件也会上传，请排除密钥和本地配置。独立流水线需先在本机准备源码。</small>
      </el-form-item>
    </template>
    <el-form-item v-if="worker.sourceMode === 'git_commit' || worker.sourceMode === 'git_branch'" label="HTTPS Git 仓库">
      <el-input :model-value="worker.repository" :placeholder="repository || (standalone ? 'https://example.com/org/repo.git' : '留空使用项目的 Git 地址')" @input="update({ repository: $event })" />
    </el-form-item>
    <el-form-item v-if="worker.sourceMode === 'git_branch'" label="Git 分支">
      <el-input :model-value="worker.branch" :placeholder="standalone ? '例如 main' : '留空使用项目当前分支'" @input="update({ branch: $event.trim() })" />
      <small class="worker-hint">Agent 需要 Git 和仓库访问权限。本机保存的凭证不会发送到 Agent。</small>
    </el-form-item>
    <el-form-item v-if="worker.sourceMode === 'authorized_directory'" label="授权目录别名">
      <el-select :model-value="worker.directory" filterable allow-create default-first-option
        placeholder="选择别名，或输入后按回车" @update:model-value="update({ directory: $event })">
        <el-option v-for="dir in directories" :key="dir" :value="dir" :label="dir" />
      </el-select>
    </el-form-item>
  </template>
</template>

<style scoped>
.worker-agent-picker { width: 100%; }
.worker-agent-option.ep-select-dropdown__item { height: auto; line-height: 1.5; padding-block: 7px; white-space: normal; }
.worker-agent-heading { display: flex; align-items: baseline; justify-content: space-between; gap: 8px; }
.worker-agent-heading > :last-child { flex-shrink: 0; }
.worker-agent-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.worker-agent-stats { display: flex; flex-wrap: wrap; column-gap: 12px; color: var(--ep-text-color-secondary); font-size: 12px; font-weight: normal; }
.worker-agent-stats span { white-space: nowrap; }
.worker-source-option.ep-select-dropdown__item { display: flex; flex-wrap: wrap; align-items: baseline; gap: 2px 10px; height: auto; line-height: 1.5; padding-block: 7px; white-space: normal; }
.worker-source-option > span { white-space: nowrap; }
.worker-source-note { color: var(--ep-text-color-secondary); font-size: 12px; font-weight: normal; }
.worker-platform { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 180px), 1fr)); gap: 11px; }
.worker-platform :deep(.el-select) { width: 100%; min-width: 0; }
.worker-hint { display: block; width: 100%; color: var(--ep-text-color-secondary); }
</style>

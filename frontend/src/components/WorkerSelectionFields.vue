<script setup lang="ts">
import { computed } from 'vue'
import type { AgentNode, WorkerSelection } from '../studio'

const props = defineProps<{
  nodes: AgentNode[]
  label: string
  inheritLabel?: string
  inherited?: WorkerSelection
  onlineOnly?: boolean
  standalone?: boolean
  repository?: string
}>()
const worker = defineModel<WorkerSelection>({ required: true })
const remote = computed(() => Boolean(worker.value.mode && worker.value.mode !== 'local'))
const knownTags = computed(() => [...new Set(props.nodes.flatMap(node => node.tags ?? []))].sort())
const directories = computed(() => [...new Set(props.nodes
  .filter(node => worker.value.mode !== 'agent' || node.id === worker.value.agentId)
  .flatMap(node => node.capabilities.authorizedDirectories ?? []))].sort())
const sourceHint = computed(() => {
  switch (worker.value.sourceMode) {
    case 'source_bundle': return '把本机项目的当前文件打包上传到 Agent。'
    case 'git_commit': return 'Agent 从 HTTPS 仓库拉取本次预览的 Git 提交。'
    case 'authorized_directory': return '将 Agent 上已授权的目录复制到本次工作区。'
    case 'empty': return 'Agent 创建空工作区，由流水线步骤准备所需文件。'
    default: return props.standalone ? '独立流水线默认使用空工作区。' : '项目构建默认上传本机文件，独立流水线默认使用空工作区。'
  }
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
    repository: sourceMode === 'git_commit' ? worker.value.repository : undefined,
  })
}
</script>

<template>
  <el-form-item :label="label">
    <el-select :model-value="worker.mode || (inheritLabel ? 'inherit' : 'local')" @update:model-value="changeMode">
      <el-option v-if="inheritLabel" value="inherit" :label="inheritLabel" />
      <el-option value="local" label="本机" />
      <el-option value="agent" label="指定 Agent" />
      <el-option value="labels" label="按标签匹配 Agent" />
      <el-option value="auto" label="自动选择 Agent" />
    </el-select>
  </el-form-item>
  <el-form-item v-if="worker.mode === 'agent'" label="Agent">
    <el-select :model-value="worker.agentId" filterable placeholder="选择 Agent" @update:model-value="update({ agentId: $event })">
      <el-option v-for="node in nodes" :key="node.id" :value="node.id" :label="node.name"
        :disabled="onlineOnly && node.connection !== 'ONLINE'" />
    </el-select>
  </el-form-item>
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
        <el-option value="" label="使用默认工作区" />
        <el-option v-if="!standalone" value="source_bundle" label="上传本地源码包" />
        <el-option v-if="!standalone" value="git_commit" label="拉取当前 Git 提交" />
        <el-option value="authorized_directory" label="复制 Agent 授权目录" />
        <el-option value="empty" label="空工作区" />
      </el-select>
      <small class="worker-hint">{{ sourceHint }}</small>
    </el-form-item>
    <el-form-item v-if="worker.sourceMode === 'git_commit'" label="HTTPS Git 仓库">
      <el-input :model-value="worker.repository" :placeholder="repository || '留空使用项目的 Git 地址'" @input="update({ repository: $event })" />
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
.worker-platform { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 180px), 1fr)); gap: 11px; }
.worker-platform :deep(.el-select) { width: 100%; min-width: 0; }
.worker-hint { display: block; width: 100%; color: var(--ep-text-color-secondary); }
</style>

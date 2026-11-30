<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import type { FormInstance, InputInstance } from 'element-plus'
import { FolderKanban, FolderOpen, GitBranch } from 'lucide-vue-next'
import Modal from './Modal.vue'
import { api, errorText, requiredField, useStudio, type Credential, type Pipeline, type ProjectImportSource } from '../studio'

const store = useStudio()
const router = useRouter()
const form = ref<FormInstance>()
const sourceInput = ref<InputInstance>()
const projectNameInput = ref<InputInstance>()
const source = ref('local')
const folder = ref('')
const remote = ref('')
const name = ref('')
const pipelineMode = ref<'existing' | 'derive' | 'create'>('existing')
const pipelineId = ref('')
const pipelines = ref<Pipeline[]>([])
const pipelinesLoading = ref(false)
const pipelinesProblem = ref('')
const busy = ref(false)
const problem = ref('')
const credentialId = ref('')
const gitCredentials = ref<Credential[]>([])
const history = ref<ProjectImportSource[]>([])
const historyProblem = ref('')
const gitProtocol = computed(() => remote.value.trim().match(/^(https?):\/\//i)?.[1]?.toLowerCase() ?? '')
const needsPipeline = computed(() => source.value === 'pipeline' && pipelineMode.value !== 'create')
const opensPipelineEditor = computed(() => source.value === 'pipeline' && pipelineMode.value !== 'existing')

watch(gitProtocol, () => { credentialId.value = '' })
watch(source, value => {
  if (value === 'pipeline' && !pipelines.value.length) void loadPipelines()
})

async function loadPipelines() {
  if (pipelinesLoading.value) return
  pipelinesLoading.value = true
  pipelinesProblem.value = ''
  try {
    pipelines.value = await api.Pipelines() ?? []
    if (!pipelines.value.some(item => item.id === pipelineId.value)) pipelineId.value = ''
  } catch (reason) {
    pipelinesProblem.value = errorText(reason)
  } finally {
    pipelinesLoading.value = false
  }
}

onMounted(async () => {
  const [credentialsResult, historyResult] = await Promise.allSettled([api.Credentials(), api.ProjectImportHistory()])
  if (credentialsResult.status === 'fulfilled') {
    gitCredentials.value = (credentialsResult.value ?? []).filter(item => item.kind === 'git')
  } else {
    problem.value = errorText(credentialsResult.reason)
  }
  if (historyResult.status === 'fulfilled') {
    history.value = historyResult.value ?? []
  } else {
    historyProblem.value = errorText(historyResult.reason)
  }
})

function close() { store.importOpen = false }

async function reuse(entry: ProjectImportSource) {
  source.value = entry.source
  if (entry.source === 'local') {
    folder.value = entry.value
  } else if (entry.source === 'git') {
    if (remote.value !== entry.value) credentialId.value = ''
    remote.value = entry.value
  } else if (entry.source === 'pipeline') {
    name.value = entry.name ?? ''
    pipelineMode.value = 'existing'
    pipelineId.value = pipelines.value.some(item => item.id === entry.value) || !pipelines.value.length ? entry.value : ''
  }
  problem.value = ''
  await nextTick()
  form.value?.clearValidate()
  if (entry.source === 'pipeline') projectNameInput.value?.focus()
  else sourceInput.value?.focus()
}

async function pick() {
  try {
    const path = await api.PickFolder()
    if (path) folder.value = path
  } catch (reason) {
    problem.value = errorText(reason)
  }
}

async function add() {
  if (busy.value) return
  problem.value = ''
  busy.value = true
  try {
    if (!await form.value?.validate().catch(() => false)) return
    if (opensPipelineEditor.value) {
      const failure = await router.push({
        path: '/pipelines',
        query: { createProject: name.value.trim(), derivePipeline: pipelineMode.value === 'derive' ? pipelineId.value : undefined },
      })
      if (!failure) close()
      return
    }
    const value = source.value === 'pipeline' ? pipelineId.value : source.value === 'local' ? folder.value : remote.value
    const project = await api.Import({ source: source.value, value, name: name.value,
      credentialId: source.value === 'git' && gitProtocol.value ? credentialId.value : undefined })
    await store.refresh()
    close()
    await router.push({ path: '/projects', query: { project: project.id } })
    store.tell((project.source === 'pipeline' ? '已添加 ' : '已导入 ') + project.name)
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal title="添加项目" width="min(820px, calc(100vw - 40px))" :busy="busy" @close="close">
    <el-form ref="form" :model="{ folder, remote, name, pipelineId }" :disabled="busy" label-position="top" class="form-stack" @submit.prevent="add">
      <el-radio-group v-model="source" class="source-options" aria-label="项目来源" @change="problem = ''">
        <el-radio value="local" border><span class="source-option"><FolderOpen :size="21" /><strong>本地文件夹</strong><small>在原目录中构建</small></span></el-radio>
        <el-radio value="git" border><span class="source-option"><GitBranch :size="21" /><strong>Git 仓库</strong><small>克隆到托管目录</small></span></el-radio>
        <el-radio value="pipeline" border><span class="source-option"><FolderKanban :size="21" /><strong>流水线项目</strong><small>每次执行分配工作目录</small></span></el-radio>
      </el-radio-group>
      <el-form-item v-if="source === 'local'" key="folder" label="项目目录" prop="folder" :rules="requiredField('项目目录')">
        <div class="field-inline">
          <el-input ref="sourceInput" v-model="folder" aria-label="项目目录" placeholder="选择或输入本地路径" />
          <el-button @click="pick"><FolderOpen :size="16" />浏览</el-button>
        </div>
      </el-form-item>
      <el-form-item v-else-if="source === 'git'" key="remote" label="仓库地址" prop="remote" :rules="requiredField('仓库地址')">
        <el-input ref="sourceInput" v-model="remote" aria-label="仓库地址" placeholder="http://…、https://… 或 git@host:org/repo.git" />
        <small>SSH 仓库使用本机 SSH Agent 和 known_hosts。</small>
      </el-form-item>
      <el-form-item v-if="source === 'git' && gitProtocol" label="Git 凭证">
        <el-select v-model="credentialId">
          <el-option value="" label="使用 Git 默认认证" />
          <el-option v-for="item in gitCredentials" :key="item.id" :label="item.name + ' · ' + item.host" :value="item.id" />
        </el-select>
      </el-form-item>
      <el-form-item label="项目名称" prop="name" :rules="source === 'pipeline' ? requiredField('项目名称') : undefined">
        <el-input ref="projectNameInput" v-model="name" :placeholder="source === 'pipeline' ? '输入项目名称' : '留空时使用目录或仓库名称'" />
      </el-form-item>
      <template v-if="source === 'pipeline'">
        <el-form-item label="默认流水线">
          <el-radio-group v-model="pipelineMode">
            <el-radio value="existing">关联已有流水线</el-radio>
            <el-radio value="derive">从已有流水线派生</el-radio>
            <el-radio value="create">自定义新建</el-radio>
          </el-radio-group>
        </el-form-item>
        <el-form-item v-if="needsPipeline" :label="pipelineMode === 'derive' ? '来源流水线' : '选择流水线'"
          prop="pipelineId" :rules="requiredField('流水线')">
          <el-select v-model="pipelineId" filterable :loading="pipelinesLoading"
            :placeholder="pipelineMode === 'derive' ? '选择要派生的流水线' : '选择项目的默认流水线'">
            <el-option v-for="item in pipelines" :key="item.id" :value="item.id"
              :label="item.name + (item.builtin ? ' · 内置模板' : ' · v' + item.version)" />
          </el-select>
          <small v-if="pipelinesProblem" class="warning-text">读取流水线失败（{{ pipelinesProblem }}）</small>
        </el-form-item>
      </template>
      <section v-if="history.length || historyProblem" class="import-history" aria-labelledby="import-history-heading">
        <h3 id="import-history-heading">添加历史</h3>
        <ul v-if="history.length">
          <li v-for="entry in history" :key="entry.source + ':' + entry.value">
            <button type="button" :disabled="busy" :title="entry.name || entry.value" @click="reuse(entry)">
              <FolderOpen v-if="entry.source === 'local'" :size="15" aria-hidden="true" />
              <FolderKanban v-else-if="entry.source === 'pipeline'" :size="15" aria-hidden="true" />
              <GitBranch v-else :size="15" aria-hidden="true" />
              <span>{{ entry.name || entry.value }}</span>
            </button>
          </li>
        </ul>
        <small v-else class="muted">读取添加历史失败（{{ historyProblem }}）</small>
      </section>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      <div class="dialog-actions">
        <el-button @click="close">取消</el-button>
        <el-button type="primary" native-type="submit" :loading="busy"
          :disabled="needsPipeline && pipelinesLoading">
          {{ opensPipelineEditor ? '下一步：编辑流水线' : '添加项目' }}
        </el-button>
      </div>
    </el-form>
  </Modal>
</template>

<style scoped lang="scss">
.source-options { grid-template-columns: repeat(auto-fit, minmax(min(100%, 165px), 1fr)); }
.import-history {
  display: grid;
  gap: 6px;
  min-width: 0;

  h3 { color: var(--text); font-size: 12px; font-weight: 650; }
  ul {
    max-height: 116px;
    overflow: auto;
    list-style: none;
    padding: 3px;
    border: 1px solid var(--line);
    border-radius: 7px;
  }
  button {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
    min-width: 0;
    padding: 8px;
    border: 0;
    border-radius: 4px;
    background: transparent;
    color: var(--text);
    font-size: 12px;
    text-align: left;

    &:hover:enabled { background: var(--canvas); }
    &:focus-visible { outline-offset: -2px; }
    &:disabled { cursor: default; color: var(--muted); }
    svg { flex: 0 0 auto; color: var(--accent); }
    span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  }
}
</style>

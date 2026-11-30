<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { CircleAlert, Play, RefreshCw } from 'lucide-vue-next'
import Modal from './Modal.vue'
import PipelineTagBadge from './PipelineTagBadge.vue'
import { api, errorText, pairText, parsePairs, useStudio, type AgentNode, type Pipeline, type Plan, type WorkerSelection } from '../studio'

const store = useStudio()
const router = useRouter()
const plan = ref<Plan>()
const pipelines = ref<Pipeline[]>([])
const chosen = ref(store.runRequest?.pipelineId ?? '')
const parameters = ref('')
const needsPreview = ref(false)
const busy = ref(false)
const problem = ref('')
const nodes = ref<AgentNode[]>([])
const worker = ref<WorkerSelection>({ mode: '', requirements: {} })
const tags = ref('')
const remote = computed(() => Boolean(worker.value.mode && worker.value.mode !== 'local'))
const historical = Boolean(store.runRequest?.rerunId)
const workflow = Boolean(store.runRequest?.workflowSourceId)
const canChoosePipeline = !historical && !workflow && !store.runRequest?.pipelineId
const standalone = computed(() => plan.value?.project.source === 'pipeline' ||
  (!historical && !workflow && !store.runRequest?.projectId))
const locationNotice = computed(() => {
  if (remote.value) return 'Agent 会在任务工作区运行以下步骤，制品与日志回传到本地执行中心。'
  if (standalone.value) return historical ? '本次重跑使用历史流水线配置，并创建新的工作目录。' : '开始执行时会自动创建此工作目录。'
  return historical ? '本次重跑使用历史流水线配置与当前工作目录内容。' : '确认后将在本机执行以下步骤，构建可能写入项目目录。'
})

function close() { store.runRequest = undefined }

function changeWorkerMode(value: string) {
  worker.value.mode = value
  needsPreview.value = true
}

function selectedWorker(): WorkerSelection | undefined {
  if (!worker.value.mode) return undefined
  if (worker.value.mode === 'local') return { mode: 'local', requirements: {} }
  return { ...worker.value, tags: worker.value.mode === 'labels' ? tags.value.split(/[,，\s]+/).filter(Boolean) : worker.value.tags }
}

async function preview(loadDefaults = false) {
  if (!store.runRequest || busy.value) return
  busy.value = true
  needsPreview.value = true
  problem.value = ''
  try {
    const params = loadDefaults ? {} : parsePairs(parameters.value)
    plan.value = await api.Preview({ ...store.runRequest, pipelineId: chosen.value, params, worker: selectedWorker() })
    if (!worker.value.mode && plan.value.worker.mode) {
      worker.value = { ...plan.value.worker }
      tags.value = worker.value.tags?.join(', ') || ''
    }
    if (loadDefaults) {
      parameters.value = pairText(plan.value.params, plan.value.pipeline.paramComments)
    } else {
      const missing = Object.entries(plan.value.params ?? {}).filter(([key]) => !Object.hasOwn(params, key))
      if (missing.length) parameters.value = [parameters.value, pairText(Object.fromEntries(missing), plan.value.pipeline.paramComments)].filter(Boolean).join('\n')
    }
    needsPreview.value = false
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}

onMounted(() => {
  void preview(true)
  if (!workflow) void api.Agents().then(all => { nodes.value = all ?? [] }).catch(reason => { problem.value = errorText(reason) })
  if (canChoosePipeline) void api.Pipelines().then(all => { pipelines.value = all ?? [] }).catch(reason => { problem.value = errorText(reason) })
})

async function start() {
  if (!plan.value || !store.runRequest || busy.value || needsPreview.value) return
  busy.value = true
  problem.value = ''
  try {
    const run = await api.Start({ ...store.runRequest, pipelineId: chosen.value, params: parsePairs(parameters.value), approval: plan.value.approval, worker: selectedWorker() })
    close()
    await router.push('/executions/' + run.id)
    void store.refresh()
    store.tell(run.standaloneDir ? '流水线已加入执行队列' : '构建已加入执行队列')
  } catch (reason) {
    problem.value = errorText(reason)
    needsPreview.value = true
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal :title="historical ? '使用历史配置重跑' : standalone ? '预览并执行流水线' : '预览并执行构建'" wide :busy="busy" @close="close">
    <div v-if="busy && !plan" class="empty-state compact">正在解析流水线…</div>
    <el-form v-if="plan" :disabled="busy" label-position="top" class="form-stack" @submit.prevent>
      <div class="build-preview-head"><strong>{{ standalone ? '独立执行' : plan.project.name }}</strong><div class="row-actions"><PipelineTagBadge :tag="plan.tag" /><el-tag>{{ plan.pipeline.name }} · v{{ plan.pipeline.version }}</el-tag></div></div>
      <el-form-item v-if="canChoosePipeline" label="流水线">
        <el-select v-model="chosen" @change="preview(true)">
          <el-option value="" label="项目默认流水线" />
          <el-option v-for="p in pipelines" :key="p.id" :value="p.id" :label="p.name" />
        </el-select>
      </el-form-item>
      <template v-if="!workflow">
        <el-form-item label="执行节点">
          <el-select :model-value="worker.mode || 'local'" @change="changeWorkerMode">
            <el-option value="local" label="本机" />
            <el-option value="agent" label="指定 Agent" />
            <el-option value="labels" label="按标签匹配 Agent" />
            <el-option value="auto" label="自动选择 Agent" />
          </el-select>
        </el-form-item>
        <el-form-item v-if="worker.mode === 'agent'" label="Agent">
          <el-select v-model="worker.agentId" @change="needsPreview = true">
            <el-option v-for="node in nodes" :key="node.id" :value="node.id" :label="node.name" :disabled="node.connection !== 'ONLINE'" />
          </el-select>
        </el-form-item>
        <el-form-item v-if="worker.mode === 'labels'" label="节点标签">
          <el-input v-model="tags" placeholder="可填写多个标签，用逗号分隔" @input="needsPreview = true" />
        </el-form-item>
        <template v-if="remote">
          <div class="row-actions">
            <el-form-item label="目标系统">
              <el-select v-model="worker.requirements.os" clearable placeholder="任意系统" @change="needsPreview = true">
                <el-option label="Windows" value="windows" /><el-option label="Linux" value="linux" /><el-option label="macOS" value="darwin" />
              </el-select>
            </el-form-item>
            <el-form-item label="目标架构">
              <el-select v-model="worker.requirements.arch" clearable placeholder="任意架构" @change="needsPreview = true">
                <el-option label="x64" value="amd64" /><el-option label="ARM64" value="arm64" />
              </el-select>
            </el-form-item>
          </div>
          <el-form-item label="源码">
            <el-select v-model="worker.sourceMode" placeholder="使用默认源码" @change="needsPreview = true">
              <el-option v-if="!standalone" value="source_bundle" label="上传本地源码包" />
              <el-option v-if="!standalone" value="git_commit" label="拉取当前 Git 提交" />
              <el-option value="authorized_directory" label="复制 Agent 授权目录" />
              <el-option value="empty" label="空工作区" />
            </el-select>
          </el-form-item>
          <el-form-item v-if="worker.sourceMode === 'git_commit'" label="HTTPS Git 仓库">
            <el-input v-model="worker.repository" :placeholder="plan?.project.remote || 'https://git.example/repository.git'" @input="needsPreview = true" />
          </el-form-item>
          <el-form-item v-if="worker.sourceMode === 'authorized_directory'" label="授权目录别名">
            <el-input v-model="worker.directory" @input="needsPreview = true" />
          </el-form-item>
        </template>
      </template>
      <div v-if="remote" class="preview-location"><strong>目标 Agent</strong><span>{{ plan?.agentName || '等待预览选择节点' }}</span></div>
      <div v-else class="preview-location"><strong>工作目录</strong><code>{{ plan?.dir }}</code></div>
      <el-form-item label="运行参数">
        <el-input v-model="parameters" type="textarea" :autosize="{ minRows: 5, maxRows: 12 }" resize="none" placeholder="名称=值，每行一项" @input="needsPreview = true" />
        <div v-if="plan?.pipeline.requiredParams?.length" class="row-actions required-parameters" aria-label="必填参数">
          <span>必填</span><el-tag v-for="key in plan?.pipeline.requiredParams" :key="key" size="small">{{ key }}</el-tag>
        </div>
        <small>支持以 # 开头的整行注释。</small>
      </el-form-item>
      <div class="info-line"><CircleAlert :size="17" /><span>{{ locationNotice }}<template v-if="plan?.project.dirty"> 当前 Git 工作树存在未提交修改。</template></span></div>
      <ol class="preview-steps">
        <li v-for="(step, i) in plan?.steps" :key="i">
          <div class="preview-step-heading">
            <strong>{{ step.stage }} / {{ step.name }}</strong>
            <el-tag v-if="step.tool" size="small" type="info">{{ step.tool }}{{ step.toolVersion ? ' · ' + step.toolVersion : '' }}</el-tag>
          </div>
          <code v-if="step.path">{{ [step.path, ...(step.args ?? [])].map(value => JSON.stringify(value)).join(' ') }}</code>
          <code v-if="!step.path || step.component === 'act'" class="delivery-detail">{{ step.detail || step.pattern }}</code>
          <small v-if="step.workDir">工作目录 · {{ step.workDir === '.' ? '项目工作目录' : step.workDir }}</small>
          <details v-if="step.settings?.source === 'inline' && step.settings?.script" class="script-preview">
            <summary>查看内联脚本</summary>
            <code class="delivery-detail">{{ step.settings.script }}</code>
          </details>
          <small v-if="step.credentialName">凭证 · {{ step.credentialName }}</small>
        </li>
      </ol>
      <ul v-if="plan?.problems?.length" class="inline-error preview-problems"><li v-for="p in plan?.problems" :key="p">{{ p }}</li></ul>
    </el-form>
    <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    <div class="dialog-actions">
      <el-button :disabled="busy" @click="close">返回</el-button>
      <el-button v-if="needsPreview || problem" :disabled="busy" @click="preview()"><RefreshCw :size="15" />重新预览</el-button>
      <el-button type="primary" :disabled="busy || needsPreview || !plan || !!plan.problems?.length" @click="start"><Play :size="15" />确认执行</el-button>
    </div>
  </Modal>
</template>

<style scoped>
.required-parameters { flex-wrap: wrap; width: 100%; margin-top: 6px; }
</style>

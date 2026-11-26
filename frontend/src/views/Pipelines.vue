<script setup lang="ts">
import { computed, onMounted, ref, toRaw } from 'vue'
import type { FormInstance } from 'element-plus'
import { ArrowDown, ArrowUp, Container, Copy, GitFork, Plus, Trash2, Upload } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import DeliveryFields from '../components/DeliveryFields.vue'
import { api, errorText, pairText, parsePairs, requiredField, useStudio, type Component, type Credential, type Pipeline, type Stage, type Step, type Tool } from '../studio'

const store = useStudio()
const items = ref<Pipeline[]>([])
type StepDraft = Omit<Step, 'args'> & { argsText: string; selectedTool?: string }
type PipelineDraft = Omit<Pipeline, 'stages'> & { stages: (Omit<Stage, 'steps'> & { steps: StepDraft[] })[] }
const scriptTools: Partial<Record<string, string>> = { 'js-script': 'node', 'python-script': 'python', 'shell-script': 'bash' }
const form = ref<FormInstance>()
const draft = ref<PipelineDraft>()
const removal = ref<Pipeline>()
const params = ref('')
const busy = ref(false)
const problem = ref('')
const tools = ref<Tool[]>([])
const toolsLoading = ref(false)
const toolsProblem = ref('')
const credentials = ref<Credential[]>([])
const components = ref<Component[]>([])
const toolsByName = computed(() => new Map(tools.value.map(tool => [tool.name, tool])))
const custom = computed(() => items.value.filter(p => !p.builtin))
const templates = computed(() => items.value.filter(p => p.builtin))

function emptyStep(): StepDraft {
  return { name: '', component: 'process', command: '', selectedTool: '', argsText: '', pattern: '', timeout: 0, always: false }
}

function chooseComponent(step: StepDraft, component: string) {
  if (step.component === component) return
  step.component = component
  step.credentialId = ''
  step.toolVersion = ''
  if (scriptTools[component]) step.settings = { source: 'inline' }
  else if (component === 'upload') step.settings = { protocol: 'sftp' }
  else if (component === 'notify') step.settings = { channel: 'desktop', smtpMode: 'starttls' }
  else step.settings = {}
}

function addCombination(kind: 'file' | 'docker') {
  if (!draft.value) return
  const makeStep = (component: string, name: string, settings: Record<string, string> = {}): StepDraft => {
    const step = { ...emptyStep(), name }
    chooseComponent(step, component)
    step.settings = { ...step.settings, ...settings }
    return step
  }
  const image = '$' + '{params.image}'
  const steps = kind === 'file'
    ? [makeStep('upload', '上传文件', { source: 'dist/**/*' })]
    : [makeStep('docker-build', '构建镜像', { image, context: '.' }), makeStep('docker-push', '推送镜像', { image })]
  if (kind === 'docker' && !/^\s*image\s*=/m.test(params.value)) {
    params.value = [params.value, 'image='].filter(Boolean).join('\n')
  }
  steps.push(makeStep('ssh', '执行部署命令'), makeStep('notify', '部署完成通知', { title: '部署完成', message: '$' + '{project.name} 已完成部署' }))
  const stages = draft.value.stages
  const original = stages[0]?.steps[0]
  if (stages.length === 1 && stages[0].steps.length === 1 && original?.component === 'process' && !original.name && !original.command && !original.argsText) {
    stages.pop()
  }
  stages.push({ name: kind === 'file' ? '文件部署' : '镜像部署', steps })
}

async function load() {
  try {
    items.value = await api.Pipelines() ?? []
  } catch (reason) {
    problem.value = errorText(reason)
  }
}
onMounted(load)

async function loadTools() {
  toolsLoading.value = true
  toolsProblem.value = ''
  try {
    const [availableTools, availableComponents, availableCredentials] = await Promise.all([api.Tools(), api.Components(), api.Credentials()])
    tools.value = availableTools ?? []
    components.value = availableComponents ?? []
    credentials.value = availableCredentials ?? []
  } catch (reason) {
    toolsProblem.value = errorText(reason)
  } finally {
    toolsLoading.value = false
  }
}

function selectedTool(step: StepDraft) {
  return step.selectedTool ?? (step.toolVersion || toolsByName.value.has(step.command) ? step.command : '')
}

function selectTool(step: StepDraft, name: string) {
  step.selectedTool = name
  step.toolVersion = ''
  if (name) step.command = name
}

function toolVersions(step: StepDraft) {
  return toolsByName.value.get(scriptTools[step.component] ?? selectedTool(step))?.versions ?? []
}

function updateScriptSetting(step: StepDraft, key: 'source' | 'file' | 'script', value: string) {
  step.settings = { ...step.settings, [key]: value }
}

function edit(p?: Pipeline, copy = false) {
  problem.value = ''
  draft.value = p ? {
    ...structuredClone(toRaw(p)),
    stages: (p.stages ?? []).map(stage => ({
      ...stage,
      steps: (stage.steps ?? []).map(({ args, ...step }) => ({ ...step, argsText: (args ?? []).join('\n') })),
    })),
  } : {
    id: '', name: '', description: '', version: 0, builtin: false, params: {},
    stages: [{ name: '构建', steps: [emptyStep()] }],
  }
  if (copy && draft.value) {
    draft.value.id = ''
    draft.value.name += ' 副本'
    draft.value.builtin = false
  }
  params.value = pairText(draft.value?.params)
  void loadTools()
}

function move<T>(list: T[], index: number, direction: number) {
  const target = index + direction
  if (target < 0 || target >= list.length) return
  const [value] = list.splice(index, 1)
  list.splice(target, 0, value)
}

async function save() {
  if (!draft.value || busy.value) return
  problem.value = ''
  busy.value = true
  try {
    if (!await form.value?.validate().catch(() => false)) return
    const stages = draft.value.stages.map(stage => ({
      ...stage,
      steps: stage.steps.map(({ argsText, selectedTool: _selectedTool, ...step }) => ({
        ...step,
        toolVersion: step.component === 'process' || scriptTools[step.component] ? step.toolVersion : undefined,
        args: argsText.split('\n').filter(value => value.length > 0),
      })),
    }))
    await api.SavePipeline({ ...draft.value, stages, params: parsePairs(params.value) })
    draft.value = undefined
    await load()
    store.tell('已保存流水线版本')
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}

async function remove() {
  if (!removal.value) return
  problem.value = ''
  busy.value = true
  try {
    await api.DeletePipeline(removal.value.id)
    removal.value = undefined
    await load()
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="page">
    <header class="page-heading"><div><h1>流水线</h1><p>组合可复用的构建步骤，为项目选择默认流程。</p></div><el-button type="primary" @click="edit()"><Plus :size="18" />新建流水线</el-button></header>
    <div v-if="problem && !draft && !removal" class="inline-error" role="alert">{{ problem }}</div>
    <section class="collection"><h2>自定义流水线</h2>
      <div v-if="!custom.length" class="card empty-state horizontal"><span class="empty-icon"><GitFork :size="22" /></span><div><strong>暂无自定义流水线</strong><p>新建流水线，或复制下方模板后修改。</p></div></div>
      <div v-else class="library-grid"><article v-for="p in custom" :key="p.id" class="card library-card">
        <div class="library-card-top"><span class="icon-tile purple"><GitFork :size="19" /></span><el-tag size="small">v{{ p.version }}</el-tag></div>
        <h3>{{ p.name }}</h3><p>{{ p.description }}</p><div class="stage-chips"><el-tag v-for="(stage, i) in p.stages" :key="i" size="small">{{ stage.name }}</el-tag></div>
        <div class="row-actions"><el-button @click="edit(p)">编辑</el-button><el-button class="icon-button" text title="复制流水线" aria-label="复制流水线" @click="edit(p, true)"><Copy :size="16" /></el-button><el-button class="icon-button destructive" type="danger" text title="删除流水线" aria-label="删除流水线" @click="removal = p; problem = ''"><Trash2 :size="16" /></el-button></div>
      </article></div>
    </section>
    <section class="collection"><h2>内置模板</h2><div class="library-grid">
      <article v-for="p in templates" :key="p.id" class="card library-card">
        <div class="library-card-top"><span class="icon-tile blue"><GitFork :size="19" /></span><el-tag size="small">{{ p.stages?.length ?? 0 }} 个阶段</el-tag></div>
        <h3>{{ p.name }}</h3><p>{{ p.description }}</p><div class="stage-chips"><el-tag v-for="(stage, i) in p.stages" :key="i" size="small">{{ stage.name }}</el-tag></div>
        <div class="row-actions"><el-button @click="edit(p, true)"><Copy :size="15" />从模板创建</el-button></div>
      </article>
    </div></section>
  </div>
  <Modal v-if="draft" :title="draft.id ? '编辑流水线' : '新建流水线'" wide :busy="busy" @close="draft = undefined">
    <el-form id="pipeline-editor" ref="form" :model="draft" :disabled="busy" label-position="top" class="form-stack" @submit.prevent="save">
      <div class="form-grid">
        <el-form-item label="名称" prop="name" :rules="requiredField('名称')"><el-input v-model="draft.name" /></el-form-item>
        <el-form-item label="描述"><el-input v-model="draft.description" /></el-form-item>
      </div>
      <el-form-item label="默认参数"><el-input v-model="params" type="textarea" :rows="2" placeholder="名称=值，每行一项" /></el-form-item>
      <div v-if="toolsProblem" class="inline-error" role="alert">加载编辑器选项失败 · {{ toolsProblem }} <el-button size="small" @click="loadTools">重试</el-button></div>
      <section v-for="(stage, si) in draft.stages" :key="si" class="editor-stage">
        <div class="editor-row">
          <el-form-item class="editor-name" :prop="`stages.${si}.name`" :rules="requiredField('阶段名称')">
            <el-input v-model="stage.name" aria-label="阶段名称" placeholder="阶段名称" />
          </el-form-item>
          <el-button class="icon-button" text title="上移阶段" aria-label="上移阶段" :disabled="si === 0" @click="move(draft.stages, si, -1)"><ArrowUp :size="16" /></el-button>
          <el-button class="icon-button" text title="下移阶段" aria-label="下移阶段" :disabled="si === draft.stages.length - 1" @click="move(draft.stages, si, 1)"><ArrowDown :size="16" /></el-button>
          <el-button class="icon-button destructive" type="danger" text title="删除阶段" aria-label="删除阶段" @click="draft.stages.splice(si, 1)"><Trash2 :size="16" /></el-button>
        </div>
        <div v-for="(step, i) in stage.steps" :key="i" class="editor-step form-stack">
          <div class="editor-row">
            <el-form-item class="editor-name" :prop="`stages.${si}.steps.${i}.name`" :rules="requiredField('步骤名称')">
              <el-input v-model="step.name" aria-label="步骤名称" placeholder="步骤名称" />
            </el-form-item>
            <el-form-item class="editor-component">
              <el-select :model-value="step.component" aria-label="组件" @update:model-value="chooseComponent(step, $event)">
                <el-option v-for="component in components" :key="component.id" :value="component.id" :label="component.name" />
              </el-select>
            </el-form-item>
            <el-button class="icon-button" text title="上移步骤" aria-label="上移步骤" :disabled="i === 0" @click="move(stage.steps, i, -1)"><ArrowUp :size="16" /></el-button>
            <el-button class="icon-button" text title="下移步骤" aria-label="下移步骤" :disabled="i === stage.steps.length - 1" @click="move(stage.steps, i, 1)"><ArrowDown :size="16" /></el-button>
            <el-button class="icon-button destructive" type="danger" text title="删除步骤" aria-label="删除步骤" @click="stage.steps.splice(i, 1)"><Trash2 :size="16" /></el-button>
          </div>
          <template v-if="step.component === 'process' || scriptTools[step.component]">
            <div :class="{ 'form-grid': scriptTools[step.component] || selectedTool(step) }">
              <el-form-item v-if="scriptTools[step.component]" label="脚本来源">
                <el-select :model-value="step.settings?.source || 'inline'" aria-label="脚本来源" @update:model-value="updateScriptSetting(step, 'source', $event)">
                  <el-option value="inline" label="内联脚本" />
                  <el-option value="file" label="项目文件" />
                </el-select>
              </el-form-item>
              <el-form-item v-else label="工具链">
                <el-select :model-value="selectedTool(step)" aria-label="工具链" filterable :loading="toolsLoading" @update:model-value="selectTool(step, $event)">
                  <el-option value="" label="自定义命令" />
                  <el-option v-if="selectedTool(step) && !toolsByName.has(selectedTool(step))" :value="selectedTool(step)" :label="selectedTool(step)" />
                  <el-option v-for="tool in tools" :key="tool.name" :value="tool.name" :label="tool.label === tool.name ? tool.label : `${tool.label} · ${tool.name}`" />
                </el-select>
              </el-form-item>
              <el-form-item v-if="scriptTools[step.component] || selectedTool(step)" :label="scriptTools[step.component] ? '解释器版本' : '工具版本'">
                <el-select :model-value="step.toolVersion || ''" :aria-label="scriptTools[step.component] ? '解释器版本' : '工具版本'" @update:model-value="step.toolVersion = $event">
                  <el-option value="" label="跟随项目或全局默认" />
                  <el-option v-if="step.toolVersion && !toolVersions(step).some(entry => entry.version === step.toolVersion)" :value="step.toolVersion" :label="step.toolVersion + ' · 未配置'" disabled />
                  <el-option v-for="entry in toolVersions(step)" :key="entry.version" :value="entry.version" :label="entry.available ? entry.version : entry.version + ' · 路径不可用'" :disabled="!entry.available" />
                </el-select>
                <small v-if="!toolsLoading && !toolsProblem && !step.toolVersion && !toolVersions(step).some(entry => entry.available)">可在工具链中安装或登记版本。</small>
              </el-form-item>
            </div>
            <template v-if="scriptTools[step.component]">
              <el-form-item v-if="step.settings?.source === 'file'" label="脚本文件" :prop="`stages.${si}.steps.${i}.settings.file`" :rules="requiredField('脚本文件路径')">
                <el-input :model-value="step.settings?.file" placeholder="相对于项目工作目录" @update:model-value="updateScriptSetting(step, 'file', $event)" />
              </el-form-item>
              <el-form-item v-else label="脚本内容" :prop="`stages.${si}.steps.${i}.settings.script`" :rules="requiredField('脚本内容')">
                <el-input :model-value="step.settings?.script" class="script-input" type="textarea" :rows="6" spellcheck="false" @update:model-value="updateScriptSetting(step, 'script', $event)" />
                <small>脚本按原文执行，可通过下方参数传入流水线变量。</small>
              </el-form-item>
            </template>
            <el-form-item v-else-if="!selectedTool(step)" label="可执行程序" :prop="`stages.${si}.steps.${i}.command`" :rules="requiredField('可执行程序')">
              <el-input :model-value="step.command" placeholder="命令名称、绝对路径或变量" @update:model-value="step.command = $event; step.selectedTool = ''" />
            </el-form-item>
            <el-form-item label="参数"><el-input v-model="step.argsText" type="textarea" :rows="3" placeholder="每行一个参数" /></el-form-item>
          </template>
          <el-form-item v-else-if="step.component === 'archive'" label="归档匹配规则" :prop="`stages.${si}.steps.${i}.pattern`" :rules="requiredField('归档匹配规则')"><el-input v-model="step.pattern" placeholder="例如 dist/**" /></el-form-item>
          <DeliveryFields v-else :step="step" :credentials="credentials" />
          <div class="editor-row editor-options">
            <el-form-item label="超时秒数"><el-input-number v-model="step.timeout" :min="0" :max="3600" :precision="0" :value-on-clear="0" /></el-form-item>
            <el-form-item><el-checkbox v-model="step.always">前序失败后仍执行</el-checkbox></el-form-item>
          </div>
        </div>
        <el-button type="primary" text @click="stage.steps.push(emptyStep())"><Plus :size="15" />添加步骤</el-button>
      </section>
      <el-button @click="draft.stages.push({ name: '', steps: [emptyStep()] })"><Plus :size="16" />添加阶段</el-button>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    </el-form>
    <template #footer>
      <div class="pipeline-footer">
        <div class="row-actions">
          <el-button :disabled="busy" title="文件上传、SSH 命令和桌面通知" @click="addCombination('file')"><Upload :size="16" />文件部署</el-button>
          <el-button :disabled="busy" title="构建镜像、推送镜像、SSH 命令和桌面通知" @click="addCombination('docker')"><Container :size="16" />镜像部署</el-button>
        </div>
        <div class="row-actions"><el-button :disabled="busy" @click="draft = undefined">取消</el-button><el-button type="primary" native-type="submit" form="pipeline-editor" :loading="busy">保存版本</el-button></div>
      </div>
    </template>
  </Modal>
  <Modal v-if="removal" title="删除流水线" :busy="busy" @close="removal = undefined"><p class="muted">删除「{{ removal.name }}」及其版本。历史执行快照会继续保留。</p><div v-if="problem" class="inline-error">{{ problem }}</div><div class="dialog-actions"><el-button @click="removal = undefined" :disabled="busy">取消</el-button><el-button type="danger" plain :disabled="busy" @click="remove">删除</el-button></div></Modal>
</template>

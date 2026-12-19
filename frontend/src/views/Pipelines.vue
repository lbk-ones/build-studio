<script setup lang="ts">
import { computed, nextTick, onMounted, ref, shallowRef, toRaw } from 'vue'
import { storeToRefs } from 'pinia'
import { useRoute, useRouter } from 'vue-router'
import type { FormInstance } from 'element-plus'
import { Archive, ArrowDown, ArrowUp, Bell, Container, Copy, FileTerminal, GitBranch, GripVertical, Plus, Search, Server, Tags, Terminal, Trash2, Upload } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import PipelineStepFields from '../components/PipelineStepFields.vue'
import StepWorkDir from '../components/StepWorkDir.vue'
import ProjectSidebar from '../components/ProjectSidebar.vue'
import PipelineTagBadge from '../components/PipelineTagBadge.vue'
import WorkerSelectionFields from '../components/WorkerSelectionFields.vue'
import PipelineTagsDialog from '../components/PipelineTagsDialog.vue'
import PipelineHistoryDialog from '../components/PipelineHistoryDialog.vue'
import ReferenceInput from '../components/ReferenceInput.vue'
import { globalParameterReferences } from '../parameterReferences'
import { savedStep, stepDraft, type StepDraft } from '../pipelineSteps'
import { useTagGroups } from '../tagGroups'
import { api, defaultTagID, errorText, pairText, parameterLines, parsePairs, requiredField, scriptTools, useStudio, type AgentNode, type Component, type Credential, type GlobalVariable, type Pipeline, type PipelineTag, type Project, type Stage, type Tool, type WorkerSelection } from '../studio'

const store = useStudio()
const route = useRoute()
const router = useRouter()
const items = ref<Pipeline[]>([])
const tags = ref<PipelineTag[]>([])
const tagsOpen = ref(false)
const { groupPipelinesByTag: grouped, pipelineTagFilter: tagFilter } = storeToRefs(store)
const search = ref('')
const tagsByID = computed(() => new Map(tags.value.map(tag => [tag.id, tag])))
type StageDraft = Omit<Stage, 'steps'> & { steps: StepDraft[] }
type PipelineDraft = Omit<Pipeline, 'stages' | 'worker'> & { stages: StageDraft[]; worker: WorkerSelection }
type OutlineEntry = StageDraft | StepDraft
const form = ref<FormInstance>()
const workerFields = ref<InstanceType<typeof WorkerSelectionFields>>()
const draft = ref<PipelineDraft>()
const agentNodes = ref<AgentNode[]>([])
const projectSource = ref<Project>()
const newProjectName = ref('')
const activeSection = ref<OutlineEntry>()
const dragSource = shallowRef<{ siblings: OutlineEntry[]; entry: OutlineEntry }>()
const dropTarget = shallowRef<{ entry: OutlineEntry; after: boolean }>()
const outlineKeys = new WeakMap<OutlineEntry, number>()
let nextOutlineKey = 0
const removal = ref<Pipeline>()
const historyPipeline = ref<Pipeline>()
const params = ref('')
const globalVariables = ref<GlobalVariable[]>([])
const referenceProblem = ref('')
const referenceTarget = shallowRef<HTMLInputElement | HTMLTextAreaElement>()
const referenceNotice = ref('')
const parameterKeys = computed(() => [...new Set(parameterLines(params.value).flatMap(line => {
  const match = line.match(/^\s*([\w.-]+)\s*=/)
  return match ? [match[1]] : []
}))])
const requiredOptions = computed(() => [...new Set([...parameterKeys.value, ...(draft.value?.requiredParams ?? [])])])
const referenceGroups = computed(() => [
  { label: '默认参数', entries: parameterKeys.value.map(name => ({
    syntax: '${params.' + name + '}', detail: draft.value?.paramComments?.[name] ?? '',
  })) },
  { label: '全局参数', entries: globalParameterReferences },
  { label: '全局变量', entries: globalVariables.value.map(item => ({ syntax: '${vars.' + item.name + '}', detail: '' })) },
])
const busy = ref(false)
const pageProblem = ref('')
const editorProblem = ref('')
const removalProblem = ref('')
const tools = ref<Tool[]>([])
const localToolNames = computed(() => new Set(tools.value
  .filter(tool => tool.path || tool.versions?.some(version => version.available))
  .map(tool => tool.name)))
const agentToolNames = computed(() => {
  const worker = draft.value?.worker
  if (worker?.mode !== 'agent' || !worker.agentId) return undefined
  const agent = agentNodes.value.find(node => node.id === worker.agentId)
  if (agent?.connection !== 'ONLINE' || !agent.capabilities.toolchains) return null
  return new Set(agent.capabilities.toolchains.map(tool => tool.name))
})
const executionTools = computed(() => {
  const worker = draft.value?.worker
  if (!worker?.mode || worker.mode === 'local') return tools.value
  const reported = new Map<string, Set<string>>()
  for (const node of agentNodes.value) {
    const platform = node.capabilities.platform
    if ((worker.mode === 'agent' && node.id !== worker.agentId) ||
      (worker.mode === 'labels' && !worker.tags?.every(tag => node.tags?.includes(tag))) ||
      (worker.mode !== 'agent' && ((worker.requirements.os && worker.requirements.os !== platform.os) ||
        (worker.requirements.arch && worker.requirements.arch !== platform.arch)))) continue
    for (const entry of node.capabilities.toolchains ?? []) {
      if (!entry.version) continue
      const versions = reported.get(entry.name) ?? new Set<string>()
      versions.add(entry.version)
      reported.set(entry.name, versions)
    }
  }
  return tools.value.map(tool => {
    const versions = new Map((tool.versions ?? []).map(entry => [entry.version, entry]))
    for (const version of [...(reported.get(tool.name) ?? [])].sort()) {
      if (!versions.get(version)?.available) versions.set(version, { version, path: '', available: true, managed: true })
    }
    return { ...tool, versions: [...versions.values()] }
  })
})
const toolsLoading = ref(false)
const toolsProblem = ref('')

function refreshSelectedAgentTools() {
  if (draft.value?.worker.mode === 'agent' && draft.value.worker.agentId) void workerFields.value?.refreshNodes()
}
const credentials = ref<Credential[]>([])
const components = ref<Component[]>([])
const shortcutIcons = { 'git-vcs': GitBranch, ssh: Server, 'shell-script': FileTerminal, process: Terminal, archive: Archive }
const stepShortcuts = computed(() => Object.entries(shortcutIcons).flatMap(([id, icon]) => {
  const component = components.value.find(item => item.id === id)
  return component ? [{ component, icon, label: id === 'git-vcs' ? 'Git 代码拉取' : component.name }] : []
}))
const shortcutStageIndex = computed(() => {
  const index = draft.value?.stages.findIndex(stage =>
    stage === activeSection.value || stage.steps.some(step => step === activeSection.value)) ?? -1
  return Math.max(0, index)
})
const shortcutStageName = computed(() =>
  draft.value?.stages[shortcutStageIndex.value]?.name.trim() || `阶段 ${shortcutStageIndex.value + 1}`)
const tagId = (pipeline: Pipeline) => pipeline.tagId ?? defaultTagID
const { groups, selected, showGroups } = useTagGroups(items, tags, grouped, tagFilter, tagId)
const visiblePipelines = computed(() => {
  const query = search.value.trim().toLowerCase()
  return items.value.filter(p =>
    (!selected.value || tagId(p) === selected.value) &&
    (!query || p.name.toLowerCase().includes(query) || p.description.toLowerCase().includes(query)))
})
const custom = computed(() => visiblePipelines.value.filter(p => !p.builtin))
const templates = computed(() => visiblePipelines.value.filter(p => p.builtin))
const fileDeployment = computed(() => items.value.find(p => p.id === 'file-deploy' && p.builtin))
const imageDeployment = computed(() => items.value.find(p => p.id === 'image-deploy' && p.builtin))

function updateTags(updated: PipelineTag[]) {
  tags.value = updated
  if (tagFilter.value && !updated.some(tag => tag.id === tagFilter.value)) tagFilter.value = ''
}

function stageSummary(stages: Pipeline['stages']) {
  return (stages ?? []).map(stage => [stage.name, ...(stage.steps ?? []).map(step => '  ' + step.name)].join('\n')).join('\n')
}

function nextOutlineName(label: string, siblings: OutlineEntry[] = []) {
  const names = new Set(siblings.map(entry => entry.name.trim()))
  let number = 1
  while (names.has(`${label} ${number}`)) number++
  return `${label} ${number}`
}

const firstStepName = nextOutlineName('步骤')

function emptyStep(name = firstStepName): StepDraft {
  return { name, component: 'process', command: '', selectedTool: '', argsText: '', pattern: '', timeout: 0, always: false }
}

const remoteBundle = computed(() => {
  const worker = draft.value?.worker
  return worker?.mode && worker.mode !== 'local' && (!worker.sourceMode || worker.sourceMode === 'source_bundle')
})

function chooseComponent(step: StepDraft, component: string) {
  if (step.component === component) return
  step.component = component
  step.credentialId = ''
  step.toolVersion = ''
  if (scriptTools[component]) step.settings = { source: 'inline' }
  else if (component === 'file-operation') step.settings = { operation: 'list' }
  else if (component === 'upload') step.settings = { protocol: 'sftp' }
  else if (component === 'notify') step.settings = { channel: 'desktop', smtpMode: 'starttls' }
  else if (component === 'git-vcs') {
    if (remoteBundle.value) step.local = true
    step.settings = { operation: remoteBundle.value ? 'pull' : 'clone' }
  }
  else if (component === 'act') step.settings = { mode: 'docker' }
  else step.settings = {}
}

function stageDraft({ steps, ...stage }: Stage): StageDraft {
  return {
    ...stage,
    steps: (steps ?? []).map(stepDraft),
  }
}

function addNotification() {
  if (!draft.value) return
  const step = { ...emptyStep('桌面通知'), component: 'notify', settings: {
    channel: 'desktop',
    title: '构建成功',
    message: '${project.name} -${project.tag} 构建成功',
  } }
  const stages = draft.value.stages
  stages.push({ name: '消息通知', steps: [step] })
  void showSection(stages.at(-1)?.steps[0], stages.length - 1, 0)
}

function addDeployment(template?: Pipeline) {
  if (!draft.value || !template?.stages?.length) return
  const existing = new Set(params.value.split(/\r\n|\n|\r/).map(line => line.match(/^\s*([\w.-]+)\s*=/)?.[1]))
  const defaults = Object.entries(template.params ?? {}).filter(([key]) => !existing.has(key))
  if (defaults.length) {
    params.value = [params.value, pairText(Object.fromEntries(defaults), template.paramComments)].filter(Boolean).join('\n')
    draft.value.paramComments = { ...draft.value.paramComments }
    for (const [key] of defaults) {
      const comment = template.paramComments?.[key]
      if (comment) draft.value.paramComments[key] = comment
    }
  }
  if (template.requiredParams?.length) {
    draft.value.requiredParams = [...new Set([...(draft.value.requiredParams ?? []), ...template.requiredParams])]
  }
  const stages = draft.value.stages
  const original = stages[0]?.steps[0]
  if (stages.length === 1 && stages[0].steps.length === 1 && original?.component === 'process' &&
      (!original.name || original.name === firstStepName) && !original.command && !original.argsText && !original.workDir && !original.post) {
    stages.pop()
  }
  const start = stages.length
  stages.push(...template.stages.map(stageDraft))
  void showSection(stages[start], start)
}

async function load() {
  try {
    tags.value = await api.PipelineTags() ?? []
    items.value = await api.Pipelines() ?? []
    pageProblem.value = ''
  } catch (reason) {
    pageProblem.value = errorText(reason)
  }
}
onMounted(async () => {
  await load()
  const { createProject, derivePipeline, project, template } = route.query
  if (pageProblem.value) return
  if (typeof createProject === 'string' && createProject.trim()) {
    const source = items.value.find(item => item.id === derivePipeline)
    if (derivePipeline && !source) {
      pageProblem.value = '来源流水线已不可用，请返回项目管理重新选择'
      return
    }
    newProjectName.value = createProject.trim()
    edit(source, !!source)
    if (draft.value) draft.value.name = newProjectName.value
    return
  }
  if (typeof project !== 'string' || typeof template !== 'string') return
  try {
    const source = (await api.Projects())?.find(item => item.id === project)
    const base = items.value.find(item => item.builtin && item.id === template)
    if (!source || !base) throw new Error('项目或流水线模板已不可用')
    projectSource.value = source
    edit(base, true)
    if (draft.value) {
      const suffix = ' 流水线'
      const encoder = new TextEncoder()
      const { read } = encoder.encodeInto(source.name, new Uint8Array(150 - encoder.encode(suffix).length))
      draft.value.name = source.name.slice(0, read).trimEnd() + suffix
    }
  } catch (reason) {
    pageProblem.value = errorText(reason)
  }
})

async function loadTools() {
  toolsLoading.value = true
  toolsProblem.value = ''
  try {
    components.value = await api.Components() ?? []
    tools.value = await api.Tools() ?? []
    credentials.value = await api.Credentials() ?? []
  } catch (reason) {
    toolsProblem.value = errorText(reason)
  } finally {
    toolsLoading.value = false
  }
}

async function loadReferences() {
  referenceProblem.value = ''
  try {
    globalVariables.value = await api.GlobalVariables() ?? []
  } catch (reason) {
    referenceProblem.value = errorText(reason)
  }
}

function trackReferenceTarget(event: FocusEvent) {
  const element = event.target
  referenceTarget.value = ((element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement) &&
    element.closest('[data-reference-input]') && element.selectionStart !== null) ? element : undefined
  referenceNotice.value = ''
}

async function insertReference(syntax: string) {
  const target = referenceTarget.value
  if (!target?.isConnected || target.disabled || target.readOnly) {
    referenceNotice.value = '请先聚焦带 { } 标记的输入框'
    return
  }
  const start = target.selectionStart ?? target.value.length
  target.setRangeText(syntax, start, target.selectionEnd ?? start, 'end')
  target.dispatchEvent(new Event('input', { bubbles: true }))
  await nextTick()
  if (!target.isConnected) return
  target.focus()
  target.setSelectionRange(start + syntax.length, start + syntax.length)
}

async function afterRestore() {
  historyPipeline.value = undefined
  await load()
}

function edit(p?: Pipeline, copy = false) {
  editorProblem.value = ''
  referenceTarget.value = undefined
  referenceNotice.value = ''
  activeSection.value = undefined
  endOutlineDrag()
  draft.value = p ? {
    ...structuredClone(toRaw(p)),
    tagId: tagId(p),
    requiredParams: [...(p.requiredParams ?? [])],
    stages: (p.stages ?? []).map(stageDraft),
    worker: { ...p.worker, mode: p.worker?.mode || 'local', requirements: { ...p.worker?.requirements } },
  } : {
    id: '', name: '', description: '', version: 0, builtin: false, tagId: selected.value || defaultTagID, params: {}, requiredParams: [],
    stages: [{ name: '构建', steps: [emptyStep()] }],
    worker: { mode: 'local', requirements: {} },
  }
  if (copy && draft.value) {
    draft.value.id = ''
    draft.value.version = 0
    draft.value.projectId = undefined
    draft.value.name += ' 副本'
    draft.value.builtin = false
  }
  params.value = pairText(draft.value?.params, draft.value?.paramComments)
  void loadTools()
  void loadReferences()
}

function closeEditor() {
  editorProblem.value = ''
  draft.value = undefined
  if (projectSource.value || newProjectName.value) {
    projectSource.value = undefined
    newProjectName.value = ''
    void router.replace('/projects')
  }
}

async function showSection(section?: StageDraft | StepDraft, stageIndex?: number, stepIndex?: number) {
  activeSection.value = section
  await nextTick()
  const content: HTMLElement | undefined = form.value?.$el
  if (!content) return
  const selector = stageIndex === undefined ? '#pipeline-details'
    : stepIndex === undefined ? `#pipeline-stage-${stageIndex}` : `#pipeline-step-${stageIndex}-${stepIndex}`
  const target = content.querySelector(selector)
  if (!target) return
  const top = content.scrollTop + target.getBoundingClientRect().top - content.getBoundingClientRect().top
  const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  content.scrollTo({ top: top - 8, behavior: reducedMotion ? 'instant' : 'smooth' })
}

function addStage(index = draft.value?.stages.length ?? 0) {
  if (!draft.value) return
  const { stages } = draft.value
  stages.splice(index, 0, { name: nextOutlineName('阶段', stages), steps: [emptyStep()] })
  void showSection(stages[index], index)
}

function insertStep(stage: StageDraft, stageIndex: number, index: number, step: StepDraft, replace = false) {
  stage.steps.splice(index, replace ? 1 : 0, step)
  void showSection(stage.steps[index], stageIndex, index)
}

function addStep(stage: StageDraft, stageIndex: number, index = stage.steps.length) {
  insertStep(stage, stageIndex, index, emptyStep(nextOutlineName('步骤', stage.steps)))
}

function addQuickStep(component: Component, label: string) {
  if (!draft.value || busy.value) return
  const { stages } = draft.value
  const index = component.id === 'git-vcs' && remoteBundle.value ? 0 : shortcutStageIndex.value
  if (!stages.length) stages.push({ name: nextOutlineName('阶段'), steps: [] })
  const stage = stages[index]
  const step = emptyStep(nextOutlineName(label, stage.steps))
  chooseComponent(step, component.id)
  if (component.id === 'git-vcs') {
    if (remoteBundle.value) {
      insertStep(stage, index, 0, step)
      return
    }
    step.post = { ...emptyStep('清理工作目录'), component: 'file-operation', settings: {
      operation: 'delete', source: '${runtime.workspacePath}',
    } }
    const [first] = stage.steps
    if (stage.steps.length === 1 && first.name === firstStepName && first.component === 'process' &&
        !first.command && !first.argsText && !first.workDir && !first.post && !first.timeout && !first.always && !first.toolVersion) {
      insertStep(stage, index, 0, step, true)
      return
    }
  }
  insertStep(stage, index, stage.steps.length, step)
}

function removeStage(stageIndex: number) {
  if (!draft.value) return
  const [stage] = draft.value.stages.splice(stageIndex, 1)
  if (activeSection.value === stage || stage.steps.some(step => step === activeSection.value)) activeSection.value = undefined
}

function removeStep(stage: StageDraft, stepIndex: number) {
  const [step] = stage.steps.splice(stepIndex, 1)
  if (activeSection.value === step) activeSection.value = stage
}

function move<T>(list: T[], index: number, target: number) {
  if (index === target || index < 0 || index >= list.length || target < 0 || target >= list.length) return
  const [value] = list.splice(index, 1)
  list.splice(target, 0, value)
}

function outlineKey(entry: OutlineEntry) {
  let key = outlineKeys.get(entry)
  if (key === undefined) {
    key = nextOutlineKey++
    outlineKeys.set(entry, key)
  }
  return key
}

function startOutlineDrag(event: DragEvent, siblings: OutlineEntry[], entry: OutlineEntry) {
  if (busy.value || !event.dataTransfer) {
    event.preventDefault()
    return
  }
  dragSource.value = { siblings, entry }
  event.dataTransfer.effectAllowed = 'move'
  event.dataTransfer.setData('application/x-build-studio-outline', 'move')
  const row = (event.currentTarget as HTMLElement).closest('.outline-row')
  if (row) event.dataTransfer.setDragImage(row, 8, row.clientHeight / 2)
}

function endOutlineDrag() {
  dragSource.value = undefined
  dropTarget.value = undefined
}

function outlinePlacement(event: DragEvent, siblings: OutlineEntry[], entry: OutlineEntry) {
  const source = dragSource.value
  if (busy.value || source?.siblings !== siblings || source.entry === entry) return
  const { top, height } = (event.currentTarget as HTMLElement).getBoundingClientRect()
  return { entry, after: event.clientY >= top + height / 2 }
}

function overOutlineRow(event: DragEvent, siblings: OutlineEntry[], entry: OutlineEntry) {
  const placement = outlinePlacement(event, siblings, entry)
  dropTarget.value = placement
  if (!placement) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
}

function leaveOutlineRow(event: DragEvent, entry: OutlineEntry) {
  if (dropTarget.value?.entry !== entry) return
  const next = event.relatedTarget
  if (next instanceof Node && (event.currentTarget as HTMLElement).contains(next)) return
  dropTarget.value = undefined
}

function dropOutlineRow(event: DragEvent, siblings: OutlineEntry[], entry: OutlineEntry, stageIndex?: number) {
  const source = dragSource.value
  const placement = outlinePlacement(event, siblings, entry)
  endOutlineDrag()
  if (!placement || !source) return
  event.preventDefault()
  const from = siblings.indexOf(source.entry)
  const target = siblings.indexOf(entry)
  if (from < 0 || target < 0) return
  const to = target + (placement.after ? 1 : 0) - (from < target ? 1 : 0)
  move(siblings, from, to)
  void showSection(source.entry, stageIndex ?? to, stageIndex === undefined ? undefined : to)
}

function outlineDropClass(entry: OutlineEntry) {
  if (dropTarget.value?.entry === entry) return dropTarget.value.after ? 'drop-after' : 'drop-before'
  if (dragSource.value?.entry === entry) return 'drag-source'
}

async function save() {
  if (!draft.value || busy.value) return
  editorProblem.value = ''
  busy.value = true
  try {
    if (!await form.value?.validate().catch(() => false)) return
    const stages = draft.value.stages.map(stage => ({
      ...stage,
      steps: stage.steps.map(savedStep),
    }))
    const pipeline = { ...draft.value, stages, params: parsePairs(params.value) }
    if (newProjectName.value) {
      const project = await api.Import({ source: 'pipeline', name: newProjectName.value, value: '', pipeline })
      await store.refresh()
      closeEditor()
      store.tell('已添加 ' + project.name)
      return
    }
    if (projectSource.value) {
      await api.CreateProjectPipeline(projectSource.value.id, pipeline)
      await store.refresh()
      closeEditor()
      store.tell('已创建并关联到项目')
      return
    }
    await api.SavePipeline(pipeline)
    closeEditor()
    await load()
    store.tell('已保存流水线版本')
  } catch (reason) {
    editorProblem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}

function closeRemoval() {
  removalProblem.value = ''
  removal.value = undefined
}

async function remove() {
  if (!removal.value) return
  removalProblem.value = ''
  busy.value = true
  try {
    await api.DeletePipeline(removal.value.id)
    closeRemoval()
    await load()
  } catch (reason) {
    removalProblem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="page pipelines-page">
    <header class="page-heading"><h1>流水线</h1>
      <div class="row-actions">
        <el-input v-model="search" class="pipeline-search" aria-label="搜索流水线" placeholder="搜索标题或简介" clearable>
          <template #prefix><Search :size="16" /></template>
        </el-input>
        <el-switch v-model="grouped" aria-label="按标签分组" active-text="按标签分组" />
        <el-button @click="tagsOpen = true"><Tags :size="16" />标签维护</el-button>
        <el-button type="primary" @click="edit()"><Plus :size="18" />新建流水线</el-button>
      </div>
    </header>
    <div v-if="pageProblem && !draft && !removal" class="inline-error" role="alert">{{ pageProblem }}</div>
    <div class="project-split" :class="{ 'with-projects': showGroups }">
      <ProjectSidebar v-if="showGroups" label="流水线标签" count-label="流水线数" :projects="groups" :selected="selected"
        @select="tagFilter = $event" />
      <div class="pipeline-collections">
        <section class="collection"><h2>自定义流水线</h2>
          <div v-if="!custom.length" class="card empty-state compact">{{ selected || search.trim() ? '没有匹配的自定义流水线' : '暂无自定义流水线' }}</div>
          <div v-else class="library-grid"><article v-for="p in custom" :key="p.id" class="card library-card">
            <h3 :title="p.name">{{ p.name }}</h3>
            <div class="row-actions"><PipelineTagBadge :tag="tagsByID.get(p.tagId ?? defaultTagID)" /><el-tag size="small">v{{ p.version }}</el-tag></div>
            <p :title="p.description">{{ p.description }}</p>
            <div class="stage-chips" :title="stageSummary(p.stages)"><el-tag v-for="(stage, i) in p.stages" :key="i" size="small">{{ stage.name }}</el-tag></div>
            <div class="row-actions pipeline-card-actions">
              <el-button @click="edit(p)">编辑</el-button><el-button text @click="historyPipeline = p">版本</el-button>
              <el-button class="icon-button" text title="复制流水线" aria-label="复制流水线" @click="edit(p, true)"><Copy :size="16" /></el-button>
              <el-button class="icon-button destructive" type="danger" text title="删除流水线" aria-label="删除流水线" @click="removal = p"><Trash2 :size="16" /></el-button>
              <el-button class="pipeline-run-button" type="primary" link @click="store.runPipeline(p.id)">执行</el-button>
            </div>
          </article></div>
        </section>
        <section class="collection"><h2>内置模板</h2>
          <div v-if="!templates.length" class="card empty-state compact">没有匹配的内置模板</div>
          <div v-else class="library-grid">
          <article v-for="p in templates" :key="p.id" class="card library-card">
            <div class="template-heading">
              <h3 :title="p.name">{{ p.name }}</h3>
              <div class="row-actions pipeline-card-actions">
                <el-button text type="primary" :aria-label="'从模板创建 · ' + p.name" @click="edit(p, true)"><Plus :size="14" />创建</el-button>
                <el-button class="pipeline-run-button" link type="primary" :aria-label="'执行 · ' + p.name" @click="store.runPipeline(p.id)">执行</el-button>
              </div>
            </div>
            <p :title="p.description">{{ p.description }}</p>
            <div class="stage-chips" :title="stageSummary(p.stages)"><el-tag v-for="(stage, i) in p.stages" :key="i" size="small">{{ stage.name }}</el-tag></div>
          </article>
        </div></section>
      </div>
    </div>
  </div>
  <PipelineTagsDialog v-if="tagsOpen" :tags="tags" @changed="updateTags" @close="tagsOpen = false" />
  <PipelineHistoryDialog v-if="historyPipeline" :pipeline="historyPipeline" @restored="afterRestore" @close="historyPipeline = undefined" />
  <Modal v-if="draft" :title="draft.id ? '编辑流水线' : '新建流水线'" class="pipeline-dialog"
    width="min(1620px, calc(100vw - 32px))" :busy="busy" @close="closeEditor">
    <nav class="pipeline-outline" aria-label="流水线阶段和步骤">
      <button type="button" class="outline-name" :aria-current="!activeSection ? 'location' : undefined" @click="showSection()">基本设置</button>
      <ol>
        <li v-for="(stage, si) in draft.stages" :key="outlineKey(stage)" class="outline-entry" :class="outlineDropClass(stage)">
          <div class="outline-row" @dragover.stop="overOutlineRow($event, draft.stages, stage)"
            @dragleave.stop="leaveOutlineRow($event, stage)" @drop.stop="dropOutlineRow($event, draft.stages, stage)">
            <span class="outline-grip" :draggable="!busy" title="拖动排序" aria-hidden="true"
              @dragstart.stop="startOutlineDrag($event, draft.stages, stage)" @dragend="endOutlineDrag"><GripVertical :size="14" /></span>
            <button type="button" class="outline-name" :aria-current="activeSection === stage ? 'location' : undefined" :title="stage.name"
              @click="showSection(stage, si)">{{ stage.name || `阶段 ${si + 1}` }}</button>
            <div class="outline-actions">
              <button type="button" title="首插步骤" aria-label="首插步骤" :disabled="busy" @click="addStep(stage, si, 0)">加步</button>
              <button type="button" title="上加阶段" aria-label="上加阶段" :disabled="busy" @click="addStage(si)">上加</button>
              <button type="button" title="下加阶段" aria-label="下加阶段" :disabled="busy" @click="addStage(si + 1)">下加</button>
              <button type="button" class="outline-delete" title="删除阶段" aria-label="删除阶段" :disabled="busy" @click="removeStage(si)"><Trash2 :size="13" /></button>
            </div>
          </div>
          <ol v-if="stage.steps.length">
            <li v-for="(step, i) in stage.steps" :key="outlineKey(step)" class="outline-entry" :class="outlineDropClass(step)">
              <div class="outline-row" @dragover.stop="overOutlineRow($event, stage.steps, step)"
                @dragleave.stop="leaveOutlineRow($event, step)" @drop.stop="dropOutlineRow($event, stage.steps, step, si)">
                <span class="outline-grip" :draggable="!busy" title="拖动排序" aria-hidden="true"
                  @dragstart.stop="startOutlineDrag($event, stage.steps, step)" @dragend="endOutlineDrag"><GripVertical :size="14" /></span>
                <button type="button" class="outline-name" :aria-current="activeSection === step ? 'location' : undefined" :title="step.name"
                  @click="showSection(step, si, i)">{{ step.name || `步骤 ${i + 1}` }}</button>
                <div class="outline-actions">
                  <button type="button" title="上加步骤" aria-label="上加步骤" :disabled="busy" @click="addStep(stage, si, i)">上加</button>
                  <button type="button" title="下加步骤" aria-label="下加步骤" :disabled="busy" @click="addStep(stage, si, i + 1)">下加</button>
                  <button type="button" class="outline-delete" title="删除步骤" aria-label="删除步骤" :disabled="busy" @click="removeStep(stage, i)"><Trash2 :size="13" /></button>
                </div>
              </div>
            </li>
          </ol>
        </li>
      </ol>
    </nav>
    <el-form id="pipeline-editor" ref="form" :model="draft" :disabled="busy" scroll-to-error
      :scroll-into-view-options="{ block: 'nearest' }" label-position="top" class="form-stack pipeline-content"
      @focusin="trackReferenceTarget" @submit.prevent="save">
      <div id="pipeline-details" class="form-stack">
        <p v-if="newProjectName || projectSource" class="muted">保存后，此流水线将成为「{{ newProjectName || projectSource?.name }}」的默认流水线。</p>
        <div class="form-grid">
          <el-form-item label="名称" prop="name" :rules="requiredField('名称')"><el-input v-model="draft.name" /></el-form-item>
          <el-form-item label="描述"><el-input v-model="draft.description" /></el-form-item>
        </div>
        <WorkerSelectionFields ref="workerFields" v-model="draft.worker" v-model:nodes="agentNodes" label="默认执行节点" agent-prop="worker.agentId">
          <template #before-mode>
            <el-form-item label="环境标签" prop="tagId" :rules="requiredField('环境标签')">
              <el-select v-model="draft.tagId" aria-label="环境标签">
                <el-option v-for="tag in tags" :key="tag.id" :value="tag.id" :label="`${tag.name} (${tag.code})`" />
              </el-select>
            </el-form-item>
          </template>
        </WorkerSelectionFields>
        <el-form-item label="默认参数" for="pipeline-parameters">
          <ReferenceInput id="pipeline-parameters" v-model="params" type="textarea" :autosize="{ minRows: 5, maxRows: 12 }" resize="none"
            spellcheck="false" placeholder="名称=值，每行一项" />
          <small>支持以 # 开头的整行注释。</small>
        </el-form-item>
        <el-form-item label="运行时必填参数">
          <el-select v-model="draft.requiredParams" multiple filterable clearable aria-label="运行时必填参数" placeholder="从默认参数中选择">
            <el-option v-for="key in requiredOptions" :key="key" :value="key" :label="key" />
          </el-select>
          <small>必填参数在预览时必须有值，可由默认参数、项目覆盖或运行参数提供。</small>
        </el-form-item>
      </div>
      <div v-if="toolsProblem" class="inline-error" role="alert">加载编辑器选项失败 · {{ toolsProblem }} <el-button size="small" @click="loadTools">重试</el-button></div>
      <section v-for="(stage, si) in draft.stages" :id="`pipeline-stage-${si}`" :key="outlineKey(stage)" class="editor-stage">
        <div class="editor-row">
          <el-form-item class="editor-name" :prop="`stages.${si}.name`" :rules="requiredField('阶段名称')">
            <el-input v-model="stage.name" aria-label="阶段名称" placeholder="阶段名称" />
          </el-form-item>
          <el-button class="icon-button" text title="上移阶段" aria-label="上移阶段" :disabled="si === 0" @click="move(draft.stages, si, si - 1)"><ArrowUp :size="16" /></el-button>
          <el-button class="icon-button" text title="下移阶段" aria-label="下移阶段" :disabled="si === draft.stages.length - 1" @click="move(draft.stages, si, si + 1)"><ArrowDown :size="16" /></el-button>
          <el-button class="icon-button destructive" type="danger" text title="删除阶段" aria-label="删除阶段" @click="removeStage(si)"><Trash2 :size="16" /></el-button>
        </div>
        <div v-for="(step, i) in stage.steps" :id="`pipeline-step-${si}-${i}`" :key="outlineKey(step)"
          class="editor-step form-stack" :class="{ 'is-active': activeSection === step }">
          <div class="editor-row">
            <el-form-item class="editor-name" :prop="`stages.${si}.steps.${i}.name`" :rules="requiredField('步骤名称')">
              <el-input v-model="step.name" aria-label="步骤名称" placeholder="步骤名称" />
            </el-form-item>
            <el-form-item class="editor-workdir"><StepWorkDir v-model="step.workDir" /></el-form-item>
            <el-form-item class="editor-component">
              <el-select :model-value="step.component" filterable placeholder="搜索组件" aria-label="组件" @update:model-value="chooseComponent(step, $event)">
                <el-option v-for="component in components" :key="component.id" :value="component.id" :label="component.name" />
              </el-select>
            </el-form-item>
            <el-button class="icon-button" text title="上移步骤" aria-label="上移步骤" :disabled="i === 0" @click="move(stage.steps, i, i - 1)"><ArrowUp :size="16" /></el-button>
            <el-button class="icon-button" text title="下移步骤" aria-label="下移步骤" :disabled="i === stage.steps.length - 1" @click="move(stage.steps, i, i + 1)"><ArrowDown :size="16" /></el-button>
            <el-button class="icon-button destructive" type="danger" text title="删除步骤" aria-label="删除步骤" @click="removeStep(stage, i)"><Trash2 :size="16" /></el-button>
          </div>
          <div class="row-actions">
            <el-checkbox v-model="step.local">上传前在本机执行</el-checkbox>
            <small v-if="step.local" class="muted">远程构建时，本机步骤及其 Post 全部成功后上传。<template v-if="step.component === 'git-vcs'">已有项目选 Pull，空目录选 Clone 到「.」。</template></small>
            <small v-else-if="draft.worker.mode !== 'local'" class="muted">跟随流水线，在 Agent 执行</small>
          </div>
          <PipelineStepFields :step="step" :path="`stages.${si}.steps.${i}`" :tools="step.local ? tools : executionTools"
            :local-build="!!step.local || draft.worker.mode === 'local'" :local-tool-names="localToolNames" :agent-tool-names="step.local ? undefined : agentToolNames" :credentials="credentials"
            :tools-loading="toolsLoading" :tools-problem="toolsProblem" @tool-menu-open="refreshSelectedAgentTools" />
          <details class="step-post">
            <summary>{{ step.post ? 'Post · ' + step.post.name : 'Post' }}</summary>
            <div v-if="step.post" class="editor-step form-stack">
              <div class="editor-row">
                <el-form-item class="editor-name" :prop="`stages.${si}.steps.${i}.post.name`" :rules="requiredField('Post 名称')">
                  <el-input v-model="step.post.name" aria-label="Post 名称" placeholder="Post 名称" />
                </el-form-item>
                <el-form-item class="editor-workdir">
                  <StepWorkDir v-model="step.post.workDir" />
                </el-form-item>
                <el-form-item class="editor-component">
                  <el-select :model-value="step.post.component" filterable aria-label="Post 组件" @update:model-value="chooseComponent(step.post, $event)">
                    <el-option v-for="component in components" :key="component.id" :value="component.id" :label="component.name" />
                  </el-select>
                </el-form-item>
                <el-button class="icon-button destructive" type="danger" text title="移除 Post" aria-label="移除 Post" @click="step.post = undefined"><Trash2 :size="16" /></el-button>
              </div>
              <PipelineStepFields :key="outlineKey(step.post)" :step="step.post" :path="`stages.${si}.steps.${i}.post`" :tools="step.local ? tools : executionTools"
                :local-build="!!step.local || draft.worker.mode === 'local'" :local-tool-names="localToolNames" :agent-tool-names="step.local ? undefined : agentToolNames" :credentials="credentials"
                :tools-loading="toolsLoading" :tools-problem="toolsProblem" post @tool-menu-open="refreshSelectedAgentTools" />
            </div>
            <div v-else class="post-empty">
              <small>主步骤开始后，其 Post 会在主流程结束时执行。</small>
              <el-button text type="primary" @click="step.post = emptyStep('收尾步骤')"><Plus :size="15" />添加 Post</el-button>
            </div>
          </details>

        </div>
        <el-button type="primary" text @click="addStep(stage, si)"><Plus :size="15" />添加步骤</el-button>
      </section>
      <el-button @click="addStage()"><Plus :size="16" />添加阶段</el-button>
    </el-form>
    <aside class="pipeline-references" aria-label="插入引用">
      <div class="reference-heading">
        <strong>插入引用</strong>
        <small role="status">{{ referenceNotice || (referenceTarget ? '插入到光标位置' : '选择带 { } 标记的输入框') }}</small>
      </div>
      <div v-if="referenceProblem" class="inline-error" role="alert">全局变量加载失败 <el-button text @click="loadReferences">重试</el-button></div>
      <div class="reference-groups">
        <section v-for="group in referenceGroups" :key="group.label">
          <h3>{{ group.label }}</h3>
          <button v-for="entry in group.entries" :key="entry.syntax" type="button" :title="entry.detail ? entry.syntax + '\n' + entry.detail : entry.syntax"
            :disabled="busy" @pointerdown.prevent @click="insertReference(entry.syntax)"><code>{{ entry.syntax.slice(2, -1).replace(/^(params|vars)\./, '') }}</code></button>
          <small v-if="!group.entries.length">暂无</small>
        </section>
      </div>
    </aside>
    <template #footer>
      <div v-if="editorProblem" class="inline-error pipeline-error" role="alert">{{ editorProblem }}</div>
      <div v-if="stepShortcuts.length" class="row-actions pipeline-step-shortcuts" role="group" aria-label="快捷添加步骤">
        <span class="muted truncate" :title="shortcutStageName">添加到「{{ shortcutStageName }}」</span>
        <el-button v-for="{ component, icon, label } in stepShortcuts" :key="component.id" :disabled="busy"
          :title="component.description" @click="addQuickStep(component, label)">
          <component :is="icon" :size="16" />{{ label }}
        </el-button>
      </div>
      <div class="pipeline-footer">
        <div class="row-actions">
          <el-button :disabled="busy || !fileDeployment" :title="fileDeployment?.description" @click="addDeployment(fileDeployment)"><Upload :size="16" />文件部署</el-button>
          <el-button :disabled="busy || !imageDeployment" :title="imageDeployment?.description" @click="addDeployment(imageDeployment)"><Container :size="16" />镜像部署</el-button>
          <el-button :disabled="busy" @click="addNotification"><Bell :size="16" />桌面通知</el-button>
        </div>
        <div class="row-actions"><el-button :disabled="busy" @click="closeEditor">取消</el-button><el-button type="primary" native-type="submit" form="pipeline-editor" :loading="busy">{{ newProjectName ? '创建项目和流水线' : projectSource ? '创建并关联' : '保存版本' }}</el-button></div>
      </div>
    </template>
  </Modal>
  <Modal v-if="removal" title="删除流水线" :busy="busy" @close="closeRemoval"><p class="muted">删除「{{ removal.name }}」及其版本。历史执行快照会继续保留。</p><div v-if="removalProblem" class="inline-error" role="alert">{{ removalProblem }}</div><div class="dialog-actions"><el-button @click="closeRemoval" :disabled="busy">取消</el-button><el-button type="danger" plain :disabled="busy" @click="remove">删除</el-button></div></Modal>
</template>

<style scoped>
.pipeline-card-actions { flex-wrap: nowrap; gap: 4px; }
.pipeline-card-actions :deep(.ep-button) { height: 28px; margin-inline-start: 0; padding-inline: 7px; font-size: 12px; }
.pipeline-card-actions :deep(.ep-button.icon-button) { width: 28px; padding-inline: 0; }
.pipeline-card-actions :deep(.ep-button.pipeline-run-button) { height: 24px; padding-inline: 4px; }
.pipeline-references { min-width: 0; min-height: 0; overflow: auto; padding: 4px 0 6px 10px; border-left: 1px solid var(--line); }
.reference-heading { display: flex; flex-wrap: wrap; align-items: baseline; justify-content: space-between; gap: 4px; margin-bottom: 8px; }
.reference-heading strong { font-size: 13px; }
.reference-groups { display: grid; gap: 6px; }
.reference-groups section { min-width: 0; }
.reference-groups section + section { border-top: 1px solid var(--line); padding-top: 6px; }
.reference-groups h3 { padding: 4px 3px; font-size: 12px; }
.reference-groups button { display: block; width: 100%; border: 0; border-radius: 4px; background: transparent; color: var(--accent-dark); padding: 4px 3px; text-align: left; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.reference-groups button:hover, .reference-groups button:focus-visible { background: var(--ep-color-primary-light-9); }
.reference-groups code { font-size: 11px; }
.pipeline-step-shortcuts { flex-wrap: wrap; padding-bottom: 10px; margin-bottom: 10px; border-bottom: 1px solid var(--line); }
.pipeline-step-shortcuts > span { max-width: 220px; font-size: 12px; }
.pipelines-page { padding-top: 20px; gap: 14px; }
.pipelines-page .page-heading { flex-wrap: wrap; }
.pipelines-page .page-heading .row-actions { flex-wrap: wrap; }
.pipeline-search { width: 170px; }
.pipelines-page .collection { gap: 8px; }
.pipelines-page .library-grid { grid-template-columns: repeat(auto-fill, minmax(min(100%, 224px), 1fr)); gap: 9px; }
.pipelines-page .library-card { padding: 10px 12px; gap: 6px; min-width: 0; }
.pipelines-page h3 { height: 22px; line-height: 22px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pipelines-page .library-card p {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  min-height: 0;
  height: 36px;
  line-height: 18px;
  overflow: hidden;
  overflow-wrap: anywhere;
}
.pipelines-page .stage-chips { height: 20px; gap: 4px; flex-wrap: nowrap; overflow: hidden; }
.pipelines-page .stage-chips :deep(.ep-tag) { flex: 0 0 auto; max-width: 100%; overflow: hidden; }
.pipelines-page .stage-chips :deep(.ep-tag__content) { overflow: hidden; text-overflow: ellipsis; }
.pipelines-page .library-card :deep(.ep-button) { --ep-component-size: 28px; }
.template-heading { display: flex; align-items: center; justify-content: space-between; gap: 6px; }
.template-heading h3 { min-width: 0; }
.template-heading .pipeline-card-actions { flex-shrink: 0; }
</style>

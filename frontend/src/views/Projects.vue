<script setup lang="ts">
import { computed, onMounted, ref, toRaw } from 'vue'
import { storeToRefs } from 'pinia'
import { useRoute, useRouter } from 'vue-router'
import type { FormInstance } from 'element-plus'
import { FolderGit2, GitBranch, GitFork, GripVertical, Play, Plus, Search, Settings2, Star, Trash2 } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import PipelineTagBadge from '../components/PipelineTagBadge.vue'
import { api, defaultTagID, errorText, kinds, pairText, parsePairs, requiredField, scriptTools, useStudio, type Pipeline, type PipelineTag, type Project, type Tool } from '../studio'

const store = useStudio()
const route = useRoute()
const router = useRouter()
const { projectSearch: filter, projectTagFilter: tagFilter } = storeToRefs(store)
const form = ref<FormInstance>()
const draft = ref<Project>()
const removal = ref<Project>()
const busy = ref(false)
const problem = ref('')
const parameters = ref('')
const tools = ref('')
const toolVersions = ref<Record<string, string | undefined>>({})
const toolchain = ref<Tool[]>([])
const pipelines = ref<Pipeline[]>([])
const catalogLoading = ref(false)
const catalogProblem = ref('')
const pipelinePicker = ref<{ project: Project; mode: 'run' | 'create'; query: string }>()
const pickerPipelines = computed(() => {
  const picker = pipelinePicker.value
  if (!picker) return []
  if (picker.mode === 'run') return pipelines.value
  const query = picker.query.trim().toLowerCase()
  return pipelines.value.filter(pipeline => pipeline.builtin &&
    (!query || pipeline.name.toLowerCase().includes(query) || pipeline.description.toLowerCase().includes(query)))
})
const tags = ref<PipelineTag[]>([])
const tagsByID = computed(() => new Map(tags.value.map(tag => [tag.id, tag])))
const tagIDsByPipeline = computed(() => new Map(pipelines.value.map(p => [p.id, p.tagId ?? defaultTagID])))
const toolDependencies: Partial<Record<string, string[]>> = {
  mvn: ['java'], gradle: ['java'], npm: ['node'], pnpm: ['node'], yarn: ['node'],
  wails: ['go', 'node'], wails3: ['go', 'node'], groovy: ['java'],
}
const versionTools = computed(() => {
  const project = draft.value
  if (!project) return []

  const toolNames = new Set([project.kind === 'maven' ? 'mvn' : project.kind])
  for (const pipeline of pipelines.value) {
    if (pipeline.id !== project.pipelineId && pipeline.id !== project.workflowPipelineId) continue
    if (pipeline.id === 'tauri') toolNames.add('cargo')
    for (const stage of pipeline.stages ?? []) {
      for (const step of stage.steps ?? []) {
        if (step.component === 'process') toolNames.add(step.command)
        else if (step.component === 'docker-build' || step.component === 'docker-push') toolNames.add('docker')
        else if (scriptTools[step.component]) toolNames.add(scriptTools[step.component]!)
      }
    }
  }

  for (const name of [...toolNames]) {
    for (const dependency of toolDependencies[name] ?? []) toolNames.add(dependency)
  }
  return toolchain.value.filter(tool => toolNames.has(tool.name))
})
const projects = computed(() => {
  const query = filter.value.trim().toLowerCase()
  return (store.overview?.projects ?? []).filter(p =>
    (!tagFilter.value || tagIDsByPipeline.value.get(p.pipelineId) === tagFilter.value) &&
    [p.name, p.group, p.path, kinds[p.kind] ?? p.kind].some(value => value.toLowerCase().includes(query)))
})
const draggedProject = ref('')
const dropTarget = ref<{ id: string; after: boolean }>()
const savingOrder = ref(false)

function startProjectDrag(event: DragEvent, id: string) {
  if (savingOrder.value || !event.dataTransfer) {
    event.preventDefault()
    return
  }
  draggedProject.value = id
  event.dataTransfer.effectAllowed = 'move'
  event.dataTransfer.setData('application/x-buildstudio-project', id)
}

function positionProjectDrag(event: DragEvent, id: string) {
  if (!draggedProject.value) return
  if (draggedProject.value === id) {
    dropTarget.value = undefined
    return
  }
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
  const bounds = (event.currentTarget as HTMLElement).getBoundingClientRect()
  dropTarget.value = { id, after: event.clientY >= bounds.top + bounds.height / 2 }
}

function endProjectDrag() {
  draggedProject.value = ''
  dropTarget.value = undefined
}

function dropProject(event: DragEvent, id: string) {
  positionProjectDrag(event, id)
  const source = draggedProject.value
  const target = dropTarget.value
  endProjectDrag()
  if (source && target?.id === id && source !== id) void moveProject(source, id, target.after)
}

function nudgeProject(id: string, offset: -1 | 1) {
  const index = projects.value.findIndex(project => project.id === id)
  const target = projects.value[index + offset]
  if (target) void moveProject(id, target.id, offset === 1)
}

async function moveProject(id: string, anchor: string, after: boolean) {
  if (savingOrder.value) return
  savingOrder.value = true
  problem.value = ''
  try {
    await api.MoveProject(id, anchor, after)
    await store.refresh()
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    savingOrder.value = false
  }
}

onMounted(async () => {
  await loadPipelines()
  if (route.query.project) {
    const found = store.overview?.projects?.find(p => p.id === route.query.project)
    if (found) open(found)
    void router.replace('/projects')
  }
})

async function loadPipelines() {
  catalogLoading.value = true
  catalogProblem.value = ''
  try {
    const [allTags, allPipelines] = await Promise.all([api.PipelineTags(), api.Pipelines()])
    tags.value = allTags ?? []
    pipelines.value = allPipelines ?? []
  } catch (reason) {
    catalogProblem.value = errorText(reason)
  } finally {
    catalogLoading.value = false
  }
}

function choosePipeline(pipeline: Pipeline) {
  const picker = pipelinePicker.value
  if (!picker) return
  if (picker.mode === 'run') {
    pipelinePicker.value = undefined
    store.run(picker.project.id, '', pipeline.id)
    return
  }
  void router.push({ path: '/pipelines', query: { project: picker.project.id, template: pipeline.id } })
}

function open(p: Project) {
  draft.value = { ...structuredClone(toRaw(p)), workflowPipelineId: p.workflowPipelineId ?? '' }
  parameters.value = pairText(p.params)
  tools.value = pairText(p.tools)
  toolVersions.value = { ...p.toolVersions }
  problem.value = ''
  void api.Tools().then(result => { toolchain.value = result ?? [] }).catch(reason => { problem.value = errorText(reason) })
}

async function save() {
  if (!draft.value || busy.value) return
  busy.value = true
  problem.value = ''
  try {
    if (!await form.value?.validate().catch(() => false)) return
    const selectedVersions = Object.fromEntries(Object.entries(toolVersions.value).filter(([, version]) => version))
    await api.SaveProject({ ...draft.value, params: parsePairs(parameters.value), tools: parsePairs(tools.value), toolVersions: selectedVersions })
    await store.refresh()
    draft.value = undefined
    store.tell('已保存项目')
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}

async function favorite(p: Project) {
  try {
    await api.SaveProject({ ...p, favorite: !p.favorite })
    await store.refresh()
  } catch (reason) {
    problem.value = errorText(reason)
  }
}

async function remove() {
  if (!removal.value) return
  busy.value = true
  problem.value = ''
  try {
    await api.DeleteProject(removal.value.id)
    removal.value = undefined
    await store.refresh()
    store.tell('已移除项目')
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="page">
    <header class="page-heading"><div><h1>项目管理</h1><p>导入源码，配置默认流水线并开始构建。</p></div><el-button type="primary" @click="store.importOpen = true"><Plus :size="18" />添加项目</el-button></header>
    <div class="list-toolbar">
      <div class="row-actions">
        <el-input v-model="filter" class="search-box" aria-label="搜索项目" placeholder="搜索项目名称、分组或类型"><template #prefix><Search :size="17" /></template></el-input>
        <el-select v-model="tagFilter" aria-label="筛选环境标签" class="status-filter">
          <el-option value="" label="全部标签" />
          <el-option v-for="tag in tags" :key="tag.id" :value="tag.id" :label="`${tag.name} (${tag.code})`" />
        </el-select>
      </div>
      <span class="muted">{{ projects.length }} 个项目</span>
    </div>
    <div v-if="(problem || catalogProblem) && !draft && !removal && !pipelinePicker" class="inline-error" role="alert">{{ problem || catalogProblem }}</div>
    <section v-if="projects.length" class="project-list">
      <article v-for="p in projects" :key="p.id" class="card project-row"
        :class="{ 'drop-before': dropTarget?.id === p.id && !dropTarget.after, 'drop-after': dropTarget?.id === p.id && dropTarget.after }"
        @dragover="positionProjectDrag($event, p.id)" @drop="dropProject($event, p.id)">
        <button v-if="projects.length > 1" type="button" class="project-grip" :disabled="savingOrder" :draggable="!savingOrder"
          :aria-label="'调整项目顺序 · ' + p.name" title="拖动排序，或按上下方向键"
          @dragstart="startProjectDrag($event, p.id)" @dragend="endProjectDrag"
          @keydown.up.prevent="nudgeProject(p.id, -1)" @keydown.down.prevent="nudgeProject(p.id, 1)"><GripVertical :size="17" /></button>
        <span class="icon-tile purple"><FolderGit2 :size="21" /></span>
        <div class="project-identity">
          <el-button class="name-button" type="primary" link @click="open(p)">{{ p.name }}</el-button>
          <div class="project-meta"><PipelineTagBadge :tag="tagsByID.get(tagIDsByPipeline.get(p.pipelineId) ?? '')" /><span>{{ kinds[p.kind] ?? p.kind }}</span><span v-if="p.group">{{ p.group }}</span><span v-if="p.branch"><GitBranch :size="13" />{{ p.branch }}</span><span v-if="p.dirty" class="warning-text">有未提交修改</span></div>
          <div class="truncate muted path-label" :title="p.path">{{ p.path }}</div>
        </div>
        <div class="row-actions project-row-actions">
          <el-button @click="store.run(p.id)"><Play :size="15" />构建</el-button>
          <el-button @click="pipelinePicker = { project: p, mode: 'run', query: '' }">执行</el-button>
          <RouterLink :to="{ path: '/executions', query: { project: p.id, from: 'projects' } }"
            class="button" :aria-label="'执行明细 · ' + p.name">执行明细</RouterLink>
          <el-button @click="pipelinePicker = { project: p, mode: 'create', query: '' }"><GitFork :size="15" />新建流水线</el-button>
          <el-button class="icon-button" text :class="{ starred: p.favorite }" :aria-pressed="p.favorite" title="收藏项目" aria-label="收藏项目" @click="favorite(p)"><Star :size="18" /></el-button>
          <el-button class="icon-button" text title="项目配置" aria-label="项目配置" @click="open(p)"><Settings2 :size="18" /></el-button>
          <el-button class="icon-button destructive" type="danger" text title="移除项目" aria-label="移除项目" @click="removal = p; problem = ''"><Trash2 :size="17" /></el-button>
        </div>
      </article>
    </section>
    <div v-if="!projects.length" class="card empty-state"><span class="empty-icon"><FolderGit2 :size="24" /></span><strong>{{ filter || tagFilter ? '未找到匹配项目' : '还没有项目' }}</strong><p>{{ filter || tagFilter ? '试试其他搜索词或标签。' : '添加本地目录或克隆 Git 仓库以开始构建。' }}</p><el-button v-if="!filter && !tagFilter" type="primary" @click="store.importOpen = true"><Plus :size="16" />添加项目</el-button></div>
  </div>
  <Modal v-if="pipelinePicker" :title="pipelinePicker.mode === 'run' ? '执行流水线' : '选择流水线模板'"
    wide @close="pipelinePicker = undefined">
    <div class="form-stack">
      <p class="muted">{{ pipelinePicker.project.name }}</p>
      <el-input v-if="pipelinePicker.mode === 'create'" v-model="pipelinePicker.query" clearable
        aria-label="搜索流水线模板" placeholder="搜索模板名称或描述">
        <template #prefix><Search :size="16" /></template>
      </el-input>
      <div v-if="catalogLoading" class="empty-state compact">正在加载流水线…</div>
      <div v-else-if="catalogProblem" class="inline-error" role="alert">
        {{ catalogProblem }} <el-button size="small" @click="loadPipelines">重试</el-button>
      </div>
      <div v-else-if="!pickerPipelines.length" class="empty-state compact">{{ pipelinePicker.query.trim() ? '未找到匹配的模板' : '暂无可选流水线' }}</div>
      <div v-else class="pipeline-picker-grid">
        <button v-for="pipeline in pickerPipelines" :key="pipeline.id" type="button" class="card pipeline-choice"
          @click="choosePipeline(pipeline)">
          <strong>{{ pipeline.name }}</strong>
          <span class="pipeline-choice-meta">
            <span>{{ pipeline.builtin ? '内置模板' : `自定义 · v${pipeline.version}` }}</span>
            <PipelineTagBadge :tag="tagsByID.get(pipeline.tagId ?? defaultTagID)" />
            <el-tag v-if="pipeline.id === pipelinePicker.project.pipelineId" size="small">项目默认</el-tag>
            <el-tag v-else-if="pipeline.projectId === pipelinePicker.project.id" size="small">已关联</el-tag>
          </span>
          <span v-if="pipeline.description" class="muted">{{ pipeline.description }}</span>
        </button>
      </div>
    </div>
  </Modal>
  <Modal v-if="draft" title="项目配置" wide :busy="busy" @close="draft = undefined">
    <el-form ref="form" :model="draft" :disabled="busy" label-position="top" class="form-stack" @submit.prevent="save">
      <div class="form-grid">
        <el-form-item label="名称" prop="name" :rules="requiredField('名称')"><el-input v-model="draft.name" /></el-form-item>
        <el-form-item label="分组"><el-input v-model="draft.group" placeholder="可选" /></el-form-item>
      </div>
      <div class="preview-location"><strong>源码目录</strong><code>{{ draft.path }}</code><code v-if="draft.remote">{{ draft.remote }}</code><code v-if="draft.commit">{{ draft.branch }} · {{ draft.commit }}</code></div>
      <div class="form-grid">
        <el-form-item label="工作目录"><el-input v-model="draft.workDir" placeholder="相对于源码目录" /></el-form-item>
        <el-form-item label="项目类型"><el-select v-model="draft.kind"><el-option v-for="(kind, id) in kinds" :value="id" :key="id" :label="kind" /></el-select></el-form-item>
      </div>
      <div class="form-grid">
        <el-form-item label="默认流水线"><el-select v-model="draft.pipelineId"><el-option v-for="pipeline in pipelines" :key="pipeline.id" :value="pipeline.id" :label="pipeline.name" /></el-select></el-form-item>
        <el-form-item label="执行工作流">
          <el-select v-model="draft.workflowPipelineId" aria-label="执行工作流" filterable>
            <el-option value="" label="不关联" />
            <el-option v-for="pipeline in pipelines" :key="pipeline.id" :value="pipeline.id" :label="pipeline.name" />
          </el-select>
          <small>构建成功后，可从执行详情手动启动。</small>
        </el-form-item>
      </div>
      <div class="form-grid">
        <el-form-item label="参数覆盖">
          <el-input v-model="parameters" type="textarea" :autosize="{ minRows: 3, maxRows: 12 }" resize="none" placeholder="entry=./cmd/app" />
          <small>支持以 # 开头的整行注释。</small>
        </el-form-item>
        <el-form-item label="工具路径覆盖">
          <el-input v-model="tools" type="textarea" :autosize="{ minRows: 3, maxRows: 12 }" resize="none" placeholder="java=JDK 中 java 的绝对路径" />
          <small>支持以 # 开头的整行注释。</small>
        </el-form-item>
      </div>
      <div v-if="versionTools.length" class="form-stack">
        <div class="field">项目工具版本<small>为项目锁定版本。同一工具填有路径覆盖时，优先使用该路径。</small></div>
        <div class="form-grid">
          <el-form-item v-for="tool in versionTools" :key="tool.name" :label="tool.label">
            <el-select :model-value="toolVersions[tool.name] || ''" :aria-label="tool.label" @update:model-value="toolVersions[tool.name] = $event">
              <el-option value="" :label="tool.defaultVersion ? '跟随全局默认 · ' + tool.defaultVersion : '跟随全局默认'" />
              <el-option v-if="toolVersions[tool.name] && !tool.versions?.some(entry => entry.version === toolVersions[tool.name])" :value="toolVersions[tool.name]!" :label="toolVersions[tool.name] + ' · 未配置'" disabled />
              <el-option v-for="entry in tool.versions ?? []" :key="entry.version" :value="entry.version" :label="entry.available ? entry.version : entry.version + ' · 路径不可用'" :disabled="!entry.available" />
            </el-select>
            <small v-if="!tool.versions?.length && !toolVersions[tool.name]">在工具链中登记版本后可选。</small>
          </el-form-item>
        </div>
      </div>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      <div class="dialog-actions"><el-button @click="draft = undefined">取消</el-button><el-button type="primary" native-type="submit" :loading="busy">保存</el-button></div>
    </el-form>
  </Modal>
  <Modal v-if="removal" title="移除项目" :busy="busy" @close="removal = undefined">
    <p class="muted">将「{{ removal.name }}」移出工作区。源码、制品和执行记录将保留。</p>
    <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    <div class="dialog-actions"><el-button :disabled="busy" @click="removal = undefined">取消</el-button><el-button type="danger" plain :disabled="busy" @click="remove">移除</el-button></div>
  </Modal>
</template>

<style scoped>
.project-grip { display: inline-grid; place-items: center; padding: 5px 2px; border: 0; border-radius: 5px; background: transparent; color: var(--muted); cursor: grab; }
.project-grip:active { cursor: grabbing; }
.project-grip:hover, .project-grip:focus-visible { color: var(--accent); }
.project-grip svg { pointer-events: none; }
.drop-before { box-shadow: 0 -3px 0 var(--accent); }
.drop-after { box-shadow: 0 3px 0 var(--accent); }
</style>

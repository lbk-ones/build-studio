<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useRoute, useRouter } from 'vue-router'
import { ArrowLeft, ArrowDownToLine, ChevronsDown, Copy, History, Package, Pause, Play, RotateCcw, Search, Square, TerminalSquare } from 'lucide-vue-next'
import Status from '../components/Status.vue'
import PipelineTagBadge from '../components/PipelineTagBadge.vue'
import ProjectSidebar from '../components/ProjectSidebar.vue'
import { useProjectGroups } from '../projectGroups'
import { useExecutionLog } from '../executionLog'
import { returnToPath } from '../router'
import { activeStatus, api, copyText, duration, errorText, formatBytes, formatTime, statuses, useStudio, type Execution } from '../studio'
import { sourceProgress } from '../sourceProgress'

const route = useRoute()
const router = useRouter()
const store = useStudio()
const {
  overview, executionPage: page, executionStatus: filter, executionSearch, executionProject, groupExecutions, executionCounts,
} = storeToRefs(store)
const keyword = computed(() => executionSearch.value.trim())
const records = ref<Execution[]>([])
const pageSize = 10
const total = ref(0)
const loadingRuns = ref(false)
const run = ref<Execution>()
const problem = ref('')
const loadError = ref('')
const paused = ref(false)
const search = ref('')
const consoleBox = ref<HTMLElement>()
let loadRequest = 0
let searchTimer: ReturnType<typeof setTimeout>
const id = computed(() => typeof route.params.id === 'string' ? route.params.id : '')
const { projects: executionProjects, selected: selectedProject, showProjects } = useProjectGroups(
  overview, groupExecutions, executionProject, executionCounts, '其他执行',
)
const detailFromArtifacts = computed(() => route.query.from === 'artifacts')
const active = computed(() => !!run.value && activeStatus.includes(run.value.status))
const { logs, truncated, error: logError, retry: retryLog } = useExecutionLog(
  computed(() => run.value?.id ?? ''), active, api.ReadLog,
)
const independentRun = computed(() => Boolean(run.value?.projectId.startsWith('pipeline-')))
const workflowProjects = computed(() => new Set(
  (store.overview?.projects ?? []).filter(project => project.workflowPipelineId).map(project => project.id),
))

function canRunWorkflow(status: string, projectId: string, workflowSourceId?: string) {
  return status === 'SUCCEEDED' && !workflowSourceId && workflowProjects.value.has(projectId)
}
const autoScroll = computed(() => active.value && !paused.value && !search.value)
const scrollLabel = computed(() => {
  if (!run.value) return '正在读取构建状态'
  if (!active.value) return '构建已结束，自动滚动已停止'
  if (search.value) return '搜索时暂停滚动'
  return paused.value ? '继续滚动' : '暂停滚动'
})
const steps = computed(() => run.value?.steps ?? [])
const source = computed(() => run.value?.phase ? sourceProgress(run.value) : undefined)
const completed = computed(() => steps.value.filter(step => !activeStatus.includes(step.status)).length)
const cleanLog = computed(() => logs.value.replace(/\x1B\[[0-?]*[ -/]*[@-~]/g, ''))
const matchingLines = computed(() => {
  const query = search.value.toLowerCase()
  return query ? cleanLog.value.split('\n').filter(line => line.toLowerCase().includes(query)) : undefined
})
const visibleLog = computed(() => matchingLines.value?.join('\n') ?? cleanLog.value)

function scrollToEnd() {
  if (consoleBox.value) consoleBox.value.scrollTop = consoleBox.value.scrollHeight
}

watch([logs, autoScroll], () => {
  if (autoScroll.value) scrollToEnd()
}, { flush: 'post' })

function artifactsLink(executionId: string) {
  return { path: '/artifacts', query: { execution: executionId, from: id.value ? 'detail' : 'executions' } }
}

async function load() {
  clearTimeout(searchTimer)
  const selected = id.value
  const current = ++loadRequest
  if (!selected) loadingRuns.value = true
  try {
    if (!selected) {
      if (store.groupExecutions && !store.overview) return
      const result = await api.ExecutionPage(page.value, filter.value, selectedProject.value, keyword.value)
      if (current === loadRequest && !id.value) {
        executionCounts.value = result.projectCounts ?? {}
        records.value = result.items ?? []
        page.value = result.page
        total.value = result.total
        loadError.value = ''
      }
      return
    }
    const detail = await api.Execution(selected)
    if (current === loadRequest && selected === id.value) {
      run.value = detail
      loadError.value = ''
    }
  } catch (reason) {
    if (current === loadRequest && selected === id.value) loadError.value = errorText(reason)
  } finally {
    if (current === loadRequest) loadingRuns.value = false
  }
}

function changePage(value: number) {
  if (page.value === value) return
  page.value = value
  void load()
}

watch(() => route.query.project, project => {
  if (id.value || typeof project !== 'string' || !project) return
  groupExecutions.value = true
  executionProject.value = project
  filter.value = ''
  executionSearch.value = ''
  page.value = 1
  void router.replace({ path: route.path, query: { ...route.query, project: undefined } })
}, { immediate: true })
watch(id, () => {
  run.value = undefined
  search.value = ''
  paused.value = false
  problem.value = ''
  loadError.value = ''
  void load()
}, { immediate: true })
watch([filter, selectedProject, keyword], ([, , term], [, , previous]) => {
  page.value = 1
  records.value = []
  total.value = 0
  if (id.value) return
  problem.value = ''
  loadError.value = ''
  if (term && term !== previous) {
    loadRequest++
    loadingRuns.value = true
    clearTimeout(searchTimer)
    searchTimer = setTimeout(load, 220)
  } else void load()
})
watch(() => store.revision, load)
onUnmounted(() => { clearTimeout(searchTimer); loadRequest++ })

async function action(task: () => Promise<unknown>, success = '') {
  problem.value = ''
  try {
    await task()
    if (success) store.tell(success)
    void load()
  } catch (reason) {
    problem.value = errorText(reason)
  }
}
</script>

<template>
  <div class="page">
    <template v-if="id">
      <div class="row-actions">
        <el-button link type="primary" class="back-link"
          @click="returnToPath(router, detailFromArtifacts ? '/artifacts' : '/executions')">
          <ArrowLeft :size="16" />{{ detailFromArtifacts ? '返回制品管理' : '返回执行中心' }}
        </el-button>
        <RouterLink v-if="run?.workflowSourceId" :to="'/executions/' + run.workflowSourceId" class="text-link back-link">查看来源执行</RouterLink>
      </div>
      <header class="page-heading"><div><h1>{{ run ? run.projectName + ' #' + run.number : '执行详情' }}</h1><p v-if="run"><template v-if="!independentRun">{{ run.pipeline }} · </template>v{{ run.version }} · {{ formatTime(run.startedAt || run.createdAt) }} · {{ run.agentName || '本机' }}</p></div>
        <div v-if="run" class="row-actions execution-actions">
          <el-tag v-if="independentRun" size="small" type="info">独立执行</el-tag>
          <PipelineTagBadge :tag="run.tag" /><Status :status="run.status" />
          <RouterLink :to="artifactsLink(run.id)" class="button"><Package :size="16" />查看制品</RouterLink>
          <el-button v-if="active" type="danger" plain @click="action(() => api.Cancel(id))"><Square :size="14" />取消任务</el-button>
          <el-button v-else @click="store.run(run.projectId, id)"><RotateCcw :size="15" />使用快照重跑</el-button>
          <el-button v-if="canRunWorkflow(run.status, run.projectId, run.workflowSourceId)" type="primary" @click="store.runWorkflow(run.id)"><Play :size="15" />执行工作流</el-button>
        </div>
      </header>
      <div v-if="problem || loadError || run?.error" class="inline-error" role="alert">{{ problem || loadError || run?.error }}</div>
      <div v-if="run?.standaloneDir" class="preview-location"><strong>工作目录</strong><code>{{ run.standaloneDir }}</code></div>
      <section v-if="run && source" class="card source-progress" aria-label="远程构建进度">
        <div class="row-actions">
          <strong>{{ active ? source.label : run.status === 'SUCCEEDED' ? '构建完成' : '结束于 ' + source.label }}</strong>
          <span v-if="run.sourceTotal" class="muted">{{ formatBytes(run.sourceBytes || 0) }} / {{ formatBytes(run.sourceTotal) }} · {{ source.percent }}%</span>
          <code v-if="run.sourceCommit" :title="run.sourceCommit">HEAD {{ run.sourceCommit.slice(0, 12) }}</code>
        </div>
        <el-progress v-if="run.phase === 'uploading'" :percentage="source.percent" :stroke-width="6" :show-text="false" aria-label="源码上传进度" />
        <ol class="source-stages">
          <li v-for="stage in source.stages" :key="stage.label" :class="[stage.state, { stopped: !active }]">{{ stage.label }}</li>
        </ol>
      </section>
      <section v-if="run" class="card steps-card">
        <div class="card-heading"><div><h2>执行步骤</h2><p>{{ completed }} / {{ steps.length }} 个步骤结束</p></div><span class="muted">{{ duration(run.startedAt, run.finishedAt) }}</span></div>
        <el-progress class="build-progress" :percentage="steps.length ? completed / steps.length * 100 : 0" :stroke-width="7" :show-text="false" aria-label="步骤进度" />
        <ul class="step-list">
          <li v-for="(step, i) in steps" :key="i"><span class="step-index">{{ i + 1 }}</span><strong>{{ step.name }}</strong><span class="muted">{{ run.agentId ? (step.local ? '本机 · ' : 'Agent · ') : '' }}{{ step.stage }}</span><Status :status="step.status" /><span class="muted">{{ duration(step.startedAt, step.finishedAt) }}</span><code v-if="step.exitCode != null">退出 {{ step.exitCode }}</code></li>
        </ul>
      </section>
      <section class="card console-card">
        <div class="card-heading"><div><h2>构建日志</h2><p v-if="truncated">当前显示最近日志，导出可查看完整内容。</p></div><div class="row-actions">
          <el-button class="icon-button" text :title="scrollLabel" :aria-label="scrollLabel" :disabled="!active || !!search" @click="paused = !paused"><Pause v-if="autoScroll" :size="16" /><Play v-else :size="16" /></el-button>
          <el-button class="icon-button" text title="跳到末尾" aria-label="跳到末尾" :disabled="!visibleLog" @click="scrollToEnd"><ChevronsDown :size="16" /></el-button>
          <el-button class="icon-button" text title="复制可见日志" aria-label="复制可见日志" :disabled="!visibleLog" @click="action(() => copyText(visibleLog), '已复制日志')"><Copy :size="16" /></el-button>
          <el-button :disabled="!logs" @click="action(() => api.ExportLog(id))"><ArrowDownToLine :size="15" />导出 TXT</el-button>
        </div></div>
        <div class="row-actions console-search">
          <el-input v-model="search" clearable class="search-box" aria-label="搜索日志" placeholder="搜索日志文本" @keydown.esc="search = ''"><template #prefix><Search :size="16" /></template></el-input>
          <span v-if="matchingLines" class="muted">匹配 {{ matchingLines.length }} 行</span>
          <span v-if="logError" role="alert">{{ logError }} <el-button link type="primary" @click="retryLog">重试</el-button></span>
        </div>
        <pre ref="consoleBox" class="console" tabindex="0">{{ visibleLog || (search ? '没有匹配的日志行' : run && !active ? '本次执行暂无日志' : '等待日志输出…') }}</pre>
      </section>
    </template>
    <template v-else>
      <el-button v-if="route.query.from === 'projects'" link type="primary" class="back-link"
        @click="returnToPath(router, '/projects')"><ArrowLeft :size="16" />返回项目管理</el-button>
      <header class="page-heading"><div><h1>执行中心</h1><p>跟踪构建队列，查看步骤状态与历史日志。</p></div></header>
      <div class="list-toolbar execution-toolbar">
        <div class="row-actions execution-filters">
          <el-input v-model="executionSearch" clearable class="search-box" aria-label="搜索执行记录"
            placeholder="项目、流水线、节点、标签或 #编号" @keydown.esc="executionSearch = ''">
            <template #prefix><Search :size="16" /></template>
          </el-input>
          <el-select v-model="filter" class="status-filter" aria-label="筛选执行状态">
            <el-option value="" label="所有状态" />
            <el-option v-for="(label, value) in statuses" :key="value" :value="value" :label="label" />
          </el-select>
          <el-checkbox v-model="store.groupExecutions">按项目分组</el-checkbox>
        </div>
        <span class="muted">{{ total }} 条记录</span>
      </div>
      <div v-if="problem || loadError" class="inline-error" role="alert">{{ problem || loadError }}</div>
      <div class="project-split" :class="{ 'with-projects': showProjects }">
        <ProjectSidebar v-if="showProjects" label="执行项目" count-label="执行数"
          :projects="executionProjects" :selected="selectedProject" @select="executionProject = $event" />
        <section class="card" :aria-busy="loadingRuns">
          <div v-if="!records.length && loadingRuns" class="empty-state compact" role="status">正在加载执行记录…</div>
          <div v-else-if="!records.length && !problem && !loadError" class="empty-state">
            <span class="empty-icon"><History :size="24" /></span><strong>{{ filter || keyword ? '没有符合条件的执行记录' : '暂无执行记录' }}</strong>
            <el-button v-if="filter || keyword" @click="executionSearch = ''; filter = ''">清除筛选</el-button>
            <div v-else class="row-actions"><RouterLink class="button" to="/projects">查看项目</RouterLink><RouterLink class="button" to="/pipelines">查看流水线</RouterLink></div>
          </div>
          <el-table v-else :data="records" row-key="id" class="studio-table">
            <el-table-column label="执行来源" min-width="155">
              <template #default="{ row: item }"><RouterLink :to="'/executions/' + item.id" class="table-link"><TerminalSquare :size="16" />{{ item.projectName }} #{{ item.number }}</RouterLink></template>
            </el-table-column>
            <el-table-column label="流水线" min-width="150" show-overflow-tooltip><template #default="{ row: item }">{{ item.pipeline }} · v{{ item.version }}</template></el-table-column>
            <el-table-column label="执行节点" min-width="100" show-overflow-tooltip><template #default="{ row: item }">{{ item.agentName || '本机' }}<div v-if="item.phase && activeStatus.includes(item.status)" class="muted">{{ sourceProgress(item as Execution).label }}{{ item.phase === 'uploading' ? ' ' + sourceProgress(item as Execution).percent + '%' : '' }}</div></template></el-table-column>
            <el-table-column label="环境标签" min-width="115"><template #default="{ row: item }"><PipelineTagBadge :tag="item.tag" /></template></el-table-column>
            <el-table-column label="状态" width="90"><template #default="{ row: item }"><Status :status="item.status" /></template></el-table-column>
            <el-table-column label="耗时" width="100"><template #default="{ row: item }">{{ duration(item.startedAt, item.finishedAt) }}</template></el-table-column>
            <el-table-column label="创建时间" width="132"><template #default="{ row: item }">{{ formatTime(item.createdAt) }}</template></el-table-column>
            <el-table-column label="操作" width="218" fixed="right">
              <template #default="{ row: item }">
                <div class="row-actions">
                  <RouterLink :to="'/executions/' + item.id" class="text-link">详情</RouterLink>
                  <RouterLink :to="artifactsLink(item.id)" class="text-link" :aria-label="'查看制品 · ' + item.projectName + ' #' + item.number">制品</RouterLink>
                  <el-button v-if="activeStatus.includes(item.status)" link type="danger" @click="action(() => api.Cancel(item.id))">取消</el-button>
                  <el-button v-else link type="primary" @click="store.run(item.projectId, item.id)">重跑</el-button>
                  <el-button v-if="canRunWorkflow(item.status, item.projectId, item.workflowSourceId)" link type="primary" @click="store.runWorkflow(item.id)">执行工作流</el-button>
                </div>
              </template>
            </el-table-column>
          </el-table>
          <div v-if="total > pageSize" class="execution-pagination">
            <el-pagination :current-page="page" :page-size="pageSize" :total="total"
              layout="prev, pager, next" aria-label="执行记录分页" @update:current-page="changePage" />
          </div>
        </section>
      </div>
    </template>
  </div>
</template>

<style scoped>
.source-progress { display: grid; gap: 12px; padding: 16px; }
.source-stages { display: flex; flex-wrap: wrap; gap: 8px; margin: 0; padding: 0; list-style: none; }
.source-stages li { flex: 1 0 auto; border-top: 3px solid var(--ep-border-color); padding-top: 6px; color: var(--ep-text-color-secondary); font-size: 12px; }
.source-stages .done { border-color: var(--ep-color-success); }
.source-stages .current { border-color: currentColor; color: var(--ep-color-primary); font-weight: 600; }
.source-stages .current.stopped { color: var(--ep-color-warning); }
.execution-actions { flex-wrap: wrap; justify-content: flex-end; }
.execution-toolbar, .execution-filters { flex-wrap: wrap; }
.execution-filters { flex: 1; }
.execution-filters .search-box { flex: 1 1 250px; }
.execution-pagination { display: flex; justify-content: flex-end; padding: 12px 16px; }
</style>

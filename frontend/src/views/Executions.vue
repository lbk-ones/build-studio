<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ArrowLeft, ArrowDownToLine, Copy, History, Pause, Play, RotateCcw, Search, Square, TerminalSquare } from 'lucide-vue-next'
import Status from '../components/Status.vue'
import { activeStatus, api, copyText, duration, errorText, formatTime, statuses, useStudio, type Execution } from '../studio'

const route = useRoute()
const store = useStudio()
const records = ref<Execution[]>([])
const run = ref<Execution>()
const problem = ref('')
const logs = ref('')
const truncated = ref(false)
const paused = ref(false)
const search = ref('')
const consoleBox = ref<HTMLElement>()
const filter = ref('')
const limit = 400_000
let offset = 0
let reading = false
let revision = 0
let timer: ReturnType<typeof setInterval>
const id = computed(() => typeof route.params.id === 'string' ? route.params.id : '')
const active = computed(() => !!run.value && activeStatus.includes(run.value.status))
const autoScroll = computed(() => active.value && !paused.value && !search.value)
const scrollLabel = computed(() => {
  if (!run.value) return '正在读取构建状态'
  if (!active.value) return '构建已结束，自动滚动已停止'
  return paused.value ? '继续滚动' : '暂停滚动'
})
const visibleRuns = computed(() => filter.value ? records.value.filter(record => record.status === filter.value) : records.value)
const steps = computed(() => run.value?.steps ?? [])
const completed = computed(() => steps.value.filter(step => !activeStatus.includes(step.status)).length)
const cleanLog = computed(() => logs.value.replace(/\x1B\[[0-?]*[ -/]*[@-~]/g, ''))
const visibleLog = computed(() => {
  const query = search.value.toLowerCase()
  return query ? cleanLog.value.split('\n').filter(line => line.toLowerCase().includes(query)).join('\n') : cleanLog.value
})

async function load() {
  const selected = id.value
  try {
    if (!selected) {
      const rows = await api.Executions()
      if (!id.value) records.value = rows ?? []
      return
    }
    const detail = await api.Execution(selected)
    if (selected === id.value) run.value = detail
  } catch (reason) {
    if (selected === id.value) problem.value = errorText(reason)
  }
}

async function tail() {
  if (!id.value || reading) return
  const current = revision
  const selected = id.value
  reading = true
  try {
    for (let page = 0; page < 8; page++) {
      const result = await api.ReadLog(selected, offset)
      if (current !== revision) return
      if (result.offset === offset) break
      logs.value += result.text
      offset = result.offset
      if (logs.value.length > limit) {
        logs.value = logs.value.slice(-limit)
        truncated.value = true
      }
      if (offset >= result.size) break
    }
    if (autoScroll.value) {
      await nextTick()
      if (current === revision && autoScroll.value && consoleBox.value) {
        consoleBox.value.scrollTop = consoleBox.value.scrollHeight
      }
    }
  } catch (reason) {
    if (current === revision) problem.value = errorText(reason)
  } finally {
    reading = false
  }
}

watch(id, () => {
  revision++
  offset = 0
  run.value = undefined
  logs.value = ''
  truncated.value = false
  search.value = ''
  paused.value = false
  problem.value = ''
  void load()
  void tail()
}, { immediate: true })
watch(() => store.revision, () => { void load(); void tail() })
onMounted(() => { timer = setInterval(() => { if (id.value) void tail() }, 550) })
onUnmounted(() => { clearInterval(timer); revision++ })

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
      <RouterLink to="/executions" class="text-link back-link"><ArrowLeft :size="16" />执行中心</RouterLink>
      <header class="page-heading"><div><h1>{{ run ? run.projectName + ' #' + run.number : '执行详情' }}</h1><p v-if="run">{{ run.pipeline }} · v{{ run.version }} · {{ formatTime(run.startedAt || run.createdAt) }}</p></div>
        <div v-if="run" class="row-actions"><Status :status="run.status" /><el-button v-if="active" type="danger" plain @click="action(() => api.Cancel(id))"><Square :size="14" />取消任务</el-button><el-button v-else @click="store.run(run.projectId, id)"><RotateCcw :size="15" />使用快照重跑</el-button></div>
      </header>
      <div v-if="problem || run?.error" class="inline-error" role="alert">{{ problem || run?.error }}</div>
      <section v-if="run" class="card steps-card">
        <div class="card-heading"><div><h2>执行步骤</h2><p>{{ completed }} / {{ steps.length }} 个步骤结束</p></div><span class="muted">{{ duration(run.startedAt, run.finishedAt) }}</span></div>
        <el-progress class="build-progress" :percentage="steps.length ? completed / steps.length * 100 : 0" :stroke-width="7" :show-text="false" aria-label="步骤进度" />
        <ul class="step-list">
          <li v-for="(step, i) in steps" :key="i"><span class="step-index">{{ i + 1 }}</span><strong>{{ step.name }}</strong><span class="muted">{{ step.stage }}</span><Status :status="step.status" /><span class="muted">{{ duration(step.startedAt, step.finishedAt) }}</span><code v-if="step.exitCode != null">退出 {{ step.exitCode }}</code></li>
        </ul>
      </section>
      <section class="card console-card">
        <div class="card-heading"><div><h2>构建日志</h2><p v-if="truncated">当前显示最近日志，导出可查看完整内容。</p></div><div class="row-actions">
          <el-button class="icon-button" text :title="scrollLabel" :aria-label="scrollLabel" :disabled="!active" @click="paused = !paused"><Pause v-if="active && !paused" :size="16" /><Play v-else :size="16" /></el-button>
          <el-button class="icon-button" text title="复制可见日志" aria-label="复制可见日志" :disabled="!visibleLog" @click="action(() => copyText(visibleLog), '已复制日志')"><Copy :size="16" /></el-button>
          <el-button :disabled="!logs" @click="action(() => api.ExportLog(id))"><ArrowDownToLine :size="15" />导出 TXT</el-button>
        </div></div>
        <el-input v-model="search" class="search-box console-search" aria-label="搜索日志" placeholder="搜索日志文本"><template #prefix><Search :size="16" /></template></el-input>
        <pre ref="consoleBox" class="console" tabindex="0">{{ visibleLog || (search ? '没有匹配的日志行' : '等待日志输出…') }}</pre>
      </section>
    </template>
    <template v-else>
      <header class="page-heading"><div><h1>执行中心</h1><p>跟踪构建队列，查看步骤状态与历史日志。</p></div></header>
      <div class="list-toolbar">
        <el-select v-model="filter" class="status-filter" aria-label="筛选执行状态">
          <el-option value="" label="所有状态" />
          <el-option v-for="(label, value) in statuses" :key="value" :value="value" :label="label" />
        </el-select>
        <span class="muted">{{ visibleRuns.length }} 条记录</span>
      </div>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      <section class="card">
        <div v-if="!visibleRuns.length" class="empty-state"><span class="empty-icon"><History :size="24" /></span><strong>暂无执行记录</strong><p>从项目管理中启动一次构建。</p><RouterLink class="button" to="/projects">查看项目</RouterLink></div>
        <el-table v-else :data="visibleRuns" row-key="id" class="studio-table">
          <el-table-column label="项目" min-width="155">
            <template #default="{ row: item }"><RouterLink :to="'/executions/' + item.id" class="table-link"><TerminalSquare :size="16" />{{ item.projectName }} #{{ item.number }}</RouterLink></template>
          </el-table-column>
          <el-table-column label="流水线" min-width="150" show-overflow-tooltip><template #default="{ row: item }">{{ item.pipeline }} · v{{ item.version }}</template></el-table-column>
          <el-table-column label="状态" width="90"><template #default="{ row: item }"><Status :status="item.status" /></template></el-table-column>
          <el-table-column label="耗时" width="100"><template #default="{ row: item }">{{ duration(item.startedAt, item.finishedAt) }}</template></el-table-column>
          <el-table-column label="创建时间" width="132"><template #default="{ row: item }">{{ formatTime(item.createdAt) }}</template></el-table-column>
        </el-table>
      </section>
    </template>
  </div>
</template>

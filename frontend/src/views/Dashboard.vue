<script setup lang="ts">
import { computed } from 'vue'
import { Activity, ArrowDownRight, ArrowRight, Box, CheckCircle2, FolderGit2, GitBranch,
  GitFork, HardDrive, Play, Plus, Star, TerminalSquare } from 'lucide-vue-next'
import Status from '../components/Status.vue'
import { duration, formatBytes, formatTime, kinds, useStudio } from '../studio'

const store = useStudio()
const trend = computed(() => store.overview?.trend ?? [])
const total = computed(() => trend.value.reduce((acc, day) => acc + day.failed + day.succeeded, 0))
const successes = computed(() => trend.value.reduce((acc, day) => acc + day.succeeded, 0))
const max = computed(() => Math.max(4, Math.ceil(Math.max(...trend.value.flatMap(day => [day.succeeded, day.failed])) / 4) * 4))
const stats = computed(() => [
  { title: '项目总数', value: store.overview?.projects?.length ?? '—', detail: '已导入本地工作区', icon: FolderGit2, color: 'purple', path: '/projects' },
  { title: '正在构建', value: store.overview?.running ?? '—', detail: (store.overview?.queued ?? 0) + ' 个任务排队中', icon: Activity, color: 'blue', path: '/executions' },
  { title: '构建成功率', value: total.value ? Math.round(successes.value / total.value * 100) + '%' : '—', detail: '最近 7 天', icon: CheckCircle2, color: 'green', path: '/executions' },
  { title: '制品占用', value: store.overview ? formatBytes(store.overview.artifactBytes) : '—', detail: (store.overview?.artifactCount ?? 0) + ' 个已归档制品', icon: Box, color: 'amber', path: '/artifacts' },
])
const favorites = computed(() => (store.overview?.projects ?? []).filter(p => p.favorite))

function dayLabel(date: string) {
  return date.slice(5).replace('-', '/').replace(/^0/, '').replace('/0', '/')
}
</script>

<template>
  <div class="page dashboard">
    <header class="page-heading">
      <div><h1>工作台</h1><p>查看本地项目、构建进度和制品概览。</p></div>
      <el-button type="primary" @click="store.importOpen = true"><Plus :size="18" />添加项目</el-button>
    </header>

    <section class="stats" aria-label="工作区统计">
      <RouterLink v-for="stat in stats" :key="stat.title" :to="stat.path" class="card stat-card">
        <div class="stat-top"><span class="icon-tile" :class="stat.color"><component :is="stat.icon" :size="19" /></span><ArrowDownRight :size="15" class="stat-arrow" /></div>
        <span class="stat-label">{{ stat.title }}</span><strong class="stat-value">{{ stat.value }}</strong>
        <small>{{ stat.detail }}</small>
      </RouterLink>
    </section>

    <div class="dashboard-grid">
      <section class="card chart-card">
        <div class="card-heading">
          <div><h2>构建趋势</h2><p>最近 7 天的执行结果</p></div>
          <div class="legend"><span><i></i>成功</span><span><i></i>失败</span></div>
        </div>
        <div class="chart" aria-label="最近七天的成功和失败构建数">
          <div class="chart-axis"><span v-for="n in [4, 3, 2, 1, 0]" :key="n">{{ max * n / 4 }}</span></div>
          <div class="chart-body">
            <div class="gridlines"><i v-for="n in 5" :key="n"></i></div>
            <div class="chart-columns">
              <div v-for="day in trend" :key="day.date" class="chart-day">
                <div class="bar-pair" :title="day.date + ' · 成功 ' + day.succeeded + ' · 失败 ' + day.failed">
                  <i :style="{ height: day.succeeded / max * 100 + '%' }"></i><i :style="{ height: day.failed / max * 100 + '%' }"></i>
                </div>
                <span>{{ dayLabel(day.date) }}</span>
              </div>
            </div>
            <span v-if="!total" class="chart-empty">完成首次构建后，趋势将在这里显示</span>
          </div>
        </div>
      </section>

      <section class="card workspace-card">
        <div class="card-heading"><div><h2>工作区</h2><p>快速访问和本地状态</p></div><span class="online-dot"></span></div>
        <div class="workspace-links">
          <RouterLink to="/projects" class="workspace-link"><span class="icon-tile purple"><Star :size="17" /></span><span><strong>收藏项目</strong><small>{{ favorites.length ? favorites.length + ' 个项目' : '在项目列表中标记常用项目' }}</small></span><ArrowRight :size="16" /></RouterLink>
          <el-button v-for="p in favorites.slice(0, 2)" :key="p.id" text class="workspace-link favorite-link" @click="store.run(p.id)"><span class="icon-tile purple"><Play :size="14" /></span><span><strong>{{ p.name }}</strong><small>{{ kinds[p.kind] ?? p.kind }}</small></span><ArrowRight :size="16" /></el-button>
          <RouterLink to="/pipelines" class="workspace-link"><span class="icon-tile blue"><GitFork :size="17" /></span><span><strong>流水线模板</strong><small>Maven、Gradle、Go、Node.js</small></span><ArrowRight :size="16" /></RouterLink>
          <RouterLink to="/artifacts" class="workspace-link"><span class="icon-tile green"><HardDrive :size="17" /></span><span><strong>本地制品库</strong><small>{{ store.overview?.artifactCount ?? 0 }} 个文件 · {{ formatBytes(store.overview?.artifactBytes ?? 0) }}</small></span><ArrowRight :size="16" /></RouterLink>
        </div>
      </section>
    </div>

    <section class="card activity-card">
      <div class="card-heading"><div><h2>最近执行</h2><p>查看最近的构建任务与结果</p></div><RouterLink class="text-link" to="/executions">执行中心<ArrowRight :size="15" /></RouterLink></div>
      <div v-if="!store.overview?.recent?.length" class="empty-state horizontal">
        <span class="empty-icon"><TerminalSquare :size="22" /></span>
        <div><strong>暂无构建记录</strong><p>导入项目并运行流水线，执行结果会显示在这里。</p></div>
      </div>
      <el-table v-else :data="store.overview.recent" row-key="id" class="studio-table">
        <el-table-column label="执行来源" min-width="155">
          <template #default="{ row: run }"><RouterLink :to="'/executions/' + run.id" class="table-link"><GitBranch :size="15" />{{ run.projectName }} <small>#{{ run.number }}</small></RouterLink></template>
        </el-table-column>
        <el-table-column label="流水线" prop="pipeline" min-width="135" show-overflow-tooltip />
        <el-table-column label="状态" width="90"><template #default="{ row: run }"><Status :status="run.status" /></template></el-table-column>
        <el-table-column label="耗时" width="100"><template #default="{ row: run }">{{ duration(run.startedAt, run.finishedAt) }}</template></el-table-column>
        <el-table-column label="开始时间" width="132"><template #default="{ row: run }">{{ formatTime(run.startedAt || run.createdAt) }}</template></el-table-column>
      </el-table>
    </section>
  </div>
</template>

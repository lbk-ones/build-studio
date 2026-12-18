<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useRoute, useRouter } from 'vue-router'
import { ArrowLeft, Copy, FolderOpen, Hash, Package, Search, TerminalSquare, Trash2 } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import PipelineTagBadge from '../components/PipelineTagBadge.vue'
import ProjectSidebar from '../components/ProjectSidebar.vue'
import { useProjectGroups } from '../projectGroups'
import { filterArtifactGroups } from '../artifactSearch'
import { returnToPath } from '../router'
import { api, copyText, errorText, formatBytes, formatTime, useStudio, type Artifact, type ArtifactGroup } from '../studio'

const route = useRoute()
const router = useRouter()
const store = useStudio()
const { overview, groupArtifacts, artifactProject, artifactSearch } = storeToRefs(store)
const executionId = computed(() => typeof route.query.execution === 'string' ? route.query.execution : '')
const executionSearch = ref('')
const search = computed({
  get: () => executionId.value ? executionSearch.value : artifactSearch.value,
  set(value: string) {
    if (executionId.value) executionSearch.value = value
    else artifactSearch.value = value
  },
})
const keyword = computed(() => search.value.trim())
const groups = ref<ArtifactGroup[]>([])
const grouped = computed(() => !executionId.value && groupArtifacts.value)
const artifactCounts = computed(() => {
  const counts: Record<string, number> = {}
  for (const group of groups.value) {
    counts[group.projectId] = (counts[group.projectId] ?? 0) + (group.items?.length ?? 0)
  }
  return counts
})
const { projects: artifactProjects, selected: selectedProject, showProjects, groupId } = useProjectGroups(
  overview, grouped, artifactProject, artifactCounts, '其他制品',
)
const projectGroups = computed(() => selectedProject.value
  ? groups.value.filter(group => groupId(group.projectId) === selectedProject.value)
  : groups.value)
const visibleGroups = computed(() => filterArtifactGroups(projectGroups.value, keyword.value))
const fileCount = computed(() => visibleGroups.value.reduce((sum, group) => sum + (group.items?.length ?? 0), 0))
const totalSize = computed(() => visibleGroups.value.reduce((sum, group) => sum + group.size, 0))
const expandResults = computed(() => !!executionId.value || (!!keyword.value && visibleGroups.value.length === 1))
const allArtifacts = computed(() => !executionId.value && !selectedProject.value && !keyword.value)
const fromDetail = computed(() => route.query.from === 'detail')
const loading = ref(false)
const problem = ref('')
const removal = ref<Artifact | 'all'>()
const deleting = ref(false)
const removalError = ref('')
let request = 0

async function load() {
  const current = ++request
  loading.value = true
  problem.value = ''
  try {
    const result = await api.ArtifactGroups(executionId.value)
    if (current === request) groups.value = result ?? []
  } catch (reason) {
    if (current === request) problem.value = errorText(reason)
  } finally {
    if (current === request) loading.value = false
  }
}

watch(executionId, () => {
  executionSearch.value = ''
  groups.value = []
  void load()
}, { immediate: true })
watch(() => store.revision, load)

async function action(task: () => Promise<unknown>, success = '') {
  problem.value = ''
  try {
    await task()
    if (success) store.tell(success)
  } catch (reason) {
    problem.value = errorText(reason)
  }
}

function askRemoval(id: string) {
  removalError.value = ''
  removal.value = id === 'all' ? 'all' : groups.value.flatMap(group => group.items ?? []).find(item => item.id === id)
}

async function removeArtifacts() {
  const target = removal.value
  if (deleting.value || !target) return
  deleting.value = true
  removalError.value = ''
  try {
    if (target === 'all') {
      const count = await api.DeleteAllArtifacts()
      store.tell(`已删除 ${count} 项制品及对应记录`)
    } else {
      await api.DeleteArtifact(target.id)
      store.tell('已删除制品')
    }
    removal.value = undefined
  } catch (reason) {
    removalError.value = errorText(reason)
  } finally {
    await load()
    deleting.value = false
  }
}
</script>

<template>
  <div class="page">
    <el-button v-if="executionId" type="primary" link class="back-link"
      @click="returnToPath(router, fromDetail ? '/executions/' + executionId : '/executions')">
      <ArrowLeft :size="16" />{{ fromDetail ? '返回执行详情' : '返回执行中心' }}
    </el-button>
    <header class="page-heading">
      <div>
        <h1>制品管理</h1>
        <p>{{ executionId ? '当前执行的归档制品' : '按执行查看归档制品' }}</p>
      </div>
      <RouterLink v-if="executionId" to="/artifacts" class="button" @click="artifactProject = ''; artifactSearch = ''">查看全部制品</RouterLink>
      <el-button v-else-if="allArtifacts" type="danger" plain :disabled="!groups.length || loading" @click="askRemoval('all')"><Trash2 :size="16" />删除全部</el-button>
    </header>
    <div class="list-toolbar artifact-toolbar">
      <div class="row-actions artifact-filters">
        <el-input v-model="search" clearable class="search-box" aria-label="搜索制品"
          placeholder="文件名、相对路径、SHA-256 或 #编号" @keydown.esc="search = ''">
          <template #prefix><Search :size="16" /></template>
        </el-input>
        <el-checkbox v-if="!executionId" v-model="groupArtifacts">按项目分组</el-checkbox>
      </div>
      <span class="muted">{{ visibleGroups.length }} 次执行 · {{ fileCount }} 个文件 · {{ formatBytes(totalSize) }}</span>
    </div>
    <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    <div class="project-split" :class="{ 'with-projects': showProjects }">
      <ProjectSidebar v-if="showProjects" label="制品项目" count-label="制品数"
        :projects="artifactProjects" :selected="selectedProject" @select="artifactProject = $event" />
      <section class="card">
        <div v-if="loading && !visibleGroups.length" class="empty-state compact" role="status">正在加载制品…</div>
        <div v-else-if="!visibleGroups.length && !problem" class="empty-state">
          <span class="empty-icon"><Package :size="24" /></span>
          <strong>{{ keyword ? '没有符合条件的制品' : executionId ? '本次执行暂无制品' : selectedProject ? '当前项目暂无制品' : '暂无制品' }}</strong>
          <el-button v-if="keyword" @click="search = ''">清除搜索</el-button>
          <template v-else-if="!executionId">
            <p>运行包含归档步骤的流水线以收集构建输出。</p>
            <RouterLink to="/pipelines" class="button">查看流水线</RouterLink>
          </template>
        </div>
        <el-table v-if="visibleGroups.length" :key="executionId + (expandResults ? '-expanded' : '')"
          :data="visibleGroups" row-key="executionId" :default-expand-all="expandResults" class="studio-table">
          <el-table-column type="expand">
            <template #default="{ row: group }">
              <div class="artifact-files">
                <el-table :data="group.items" row-key="id" size="small" aria-label="本次执行的归档文件">
                  <el-table-column label="制品名称" min-width="150" show-overflow-tooltip>
                    <template #default="{ row: item }"><strong :title="item.path">{{ item.name }}</strong></template>
                  </el-table-column>
                  <el-table-column label="相对路径" min-width="190" show-overflow-tooltip>
                    <template #header><span title="相对于 ${runtime.artifactDir}">相对路径</span></template>
                    <template #default="{ row: item }">
                      <button v-if="item.relativePath" type="button" class="relative-path" title="复制相对路径" :aria-label="'复制相对路径 ' + item.relativePath"
                        @click="action(() => copyText(item.relativePath), '已复制相对路径')"><code>{{ item.relativePath }}</code></button>
                      <span v-else>—</span>
                    </template>
                  </el-table-column>
                  <el-table-column label="大小" width="95">
                    <template #default="{ row: item }">{{ formatBytes(item.size) }}</template>
                  </el-table-column>
                  <el-table-column label="归档时间" width="130">
                    <template #default="{ row: item }">{{ formatTime(item.createdAt) }}</template>
                  </el-table-column>
                  <el-table-column label="操作" width="182" fixed="right">
                    <template #default="{ row: item }">
                      <div class="row-actions">
                        <el-button class="icon-button" text title="复制绝对路径" aria-label="复制绝对路径" @click="action(() => copyText(item.path), '已复制绝对路径')"><Copy :size="16" /></el-button>
                        <el-button class="icon-button" text title="复制 SHA-256" aria-label="复制 SHA-256" @click="action(() => copyText(item.sha256), '已复制 SHA-256')"><Hash :size="16" /></el-button>
                        <el-button class="icon-button" text title="打开制品目录" aria-label="打开制品目录" @click="action(() => api.OpenArtifactFolder(item.id))"><FolderOpen :size="17" /></el-button>
                        <el-button class="icon-button" text type="danger" title="删除制品" aria-label="删除制品" @click="askRemoval(item.id)"><Trash2 :size="16" /></el-button>
                      </div>
                    </template>
                  </el-table-column>
                </el-table>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="执行记录" min-width="165" show-overflow-tooltip>
            <template #default="{ row: group }">
              <strong>{{ group.projectName }}<template v-if="group.number"> #{{ group.number }}</template></strong>
              <div v-if="group.pipeline" class="muted">{{ group.pipeline }}<template v-if="group.agentName"> · {{ group.agentName }}</template></div>
            </template>
          </el-table-column>
          <el-table-column label="环境标签" min-width="110">
            <template #default="{ row: group }"><PipelineTagBadge :tag="group.tag" /></template>
          </el-table-column>
          <el-table-column label="制品" width="105">
            <template #default="{ row: group }"><strong>{{ group.items?.length ?? 0 }} 项</strong><div class="muted">{{ formatBytes(group.size) }}</div></template>
          </el-table-column>
          <el-table-column label="最近归档" width="125">
            <template #default="{ row: group }">{{ formatTime(group.createdAt) }}</template>
          </el-table-column>
          <el-table-column label="操作" width="114">
            <template #default="{ row: group }">
              <RouterLink :to="{ path: '/executions/' + group.executionId, query: { from: 'artifacts' } }"
                class="table-link"><TerminalSquare :size="16" />查看执行</RouterLink>
            </template>
          </el-table-column>
        </el-table>
      </section>
    </div>
  </div>
  <Modal v-if="removal" :title="removal === 'all' ? '删除全部制品' : '删除制品'" :busy="deleting" @close="removal = undefined">
    <p v-if="removal === 'all'">将永久删除所有项目和独立执行的全部归档文件及制品记录，当前共 {{ fileCount }} 个文件，{{ formatBytes(totalSize) }}。</p>
    <p v-else class="removal-path">将永久删除归档文件「{{ removal.relativePath || removal.name }}」及其制品记录。</p>
    <p>仍可在执行中心查看构建历史。</p>
    <p v-if="removalError" class="inline-error" role="alert">{{ removalError }}</p>
    <template #footer>
      <div class="row-actions dialog-footer-actions">
        <el-button :disabled="deleting" @click="removal = undefined">取消</el-button>
        <el-button type="danger" :loading="deleting" @click="removeArtifacts">{{ removal === 'all' ? '删除全部' : '删除' }}</el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.artifact-toolbar, .artifact-filters { flex-wrap: wrap; }
.artifact-filters { flex: 1; }
.artifact-filters .search-box { flex: 1 1 260px; }
.relative-path { padding: 0; border: 0; color: var(--accent); background: none; cursor: pointer; }
.relative-path:hover { text-decoration: underline; }
.removal-path { overflow-wrap: anywhere; }
.artifact-files { padding: 6px 16px 10px 36px; background: var(--canvas); }
.artifact-files .row-actions { gap: 6px; }
</style>

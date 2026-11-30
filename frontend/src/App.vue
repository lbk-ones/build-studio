<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { Events, Window } from '@wailsio/runtime'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import { Activity, Box, Braces, CheckCircle2, ChevronRight, CircleAlert, Cpu, FolderGit2, GitFork, KeyRound,
  LayoutDashboard, Minus, Package, Server, Settings, Square, Copy, X } from 'lucide-vue-next'
import { api, errorText, useStudio } from './studio'
import { useUpdate } from './update'
import ImportDialog from './components/ImportDialog.vue'
import RunDialog from './components/RunDialog.vue'
import Modal from './components/Modal.vue'
import UpdateDialog from './components/UpdateDialog.vue'

const store = useStudio()
const update = useUpdate()
const route = useRoute()
const closeRequest = ref(false)
const maximised = ref(false)
const emptyValues = [undefined, null]
const mac = computed(() => store.info ? store.info.platform === 'darwin' : /Mac/.test(navigator.userAgent))
const closeToTray = computed(() => store.info?.tray && !store.info.quitOnClose)
const closeLabel = computed(() => closeToTray.value ? '隐藏到托盘' : '关闭窗口')
const groups = [
  { name: '工作空间', items: [
    { path: '/', name: '工作台', icon: LayoutDashboard },
    { path: '/projects', name: '项目管理', icon: FolderGit2 },
    { path: '/pipelines', name: '流水线', icon: GitFork },
    { path: '/parameters', name: '参数和变量', icon: Braces },
    { path: '/components', name: '组件库', icon: Box },
    { path: '/tools', name: '工具链', icon: Cpu },
    { path: '/agents', name: '远程 Agent', icon: Server },
    { path: '/credentials', name: '凭证管理', icon: KeyRound },
  ] },
  { name: '构建交付', items: [
    { path: '/executions', name: '执行中心', icon: Activity },
    { path: '/artifacts', name: '制品管理', icon: Package },
  ] },
]

function selected(path: string) {
  return path === '/' ? route.path === path : route.path.startsWith(path)
}

function windowState() {
  if (!mac.value) void Window.IsMaximised().then(state => { maximised.value = state }).catch(() => {})
}

async function toggleMaximise() {
  await Window.ToggleMaximise()
  windowState()
}

let refreshTimer: ReturnType<typeof setTimeout>
const off: (() => void)[] = []
onMounted(() => {
  windowState()
  window.addEventListener('resize', windowState)
  off.push(Events.On('studio:changed', () => {
    clearTimeout(refreshTimer)
    refreshTimer = setTimeout(() => { void store.refresh() }, 150)
  }))
  off.push(Events.On('studio:close-request', () => { closeRequest.value = true }))
  void api.Info().then(info => {
    store.info = info
    if (info.updatesEnabled && update.stage === 'idle') void update.check(false)
  }).catch(error => { store.error = errorText(error) })
  void store.refresh()
})
onUnmounted(() => {
  for (const unsubscribe of off) unsubscribe()
  window.removeEventListener('resize', windowState)
  clearTimeout(refreshTimer)
})

async function quit(action: string) {
  try {
    await api.Quit(action)
    closeRequest.value = false
  } catch (reason) {
    store.tell(errorText(reason))
  }
}
</script>

<template>
  <el-config-provider namespace="ep" :locale="zhCn" :empty-values="emptyValues">
    <div class="desktop" :class="{ 'platform-mac': mac }">
      <header class="titlebar">
        <div v-if="!mac" class="title-brand">
          <img src="/mark.svg" alt=""><span>Build Studio</span>
        </div>
        <div class="title-drag" @dblclick="!mac && toggleMaximise()">
          <span v-if="mac" class="mac-title">Build Studio</span>
          <div v-else class="breadcrumb"><span>本地工作区</span><ChevronRight :size="12" /><strong>{{ route.meta.title }}</strong></div>
        </div>
        <div v-if="!mac" class="window-controls">
          <el-button text title="最小化" aria-label="最小化" @click="Window.Minimise()"><Minus :size="15" /></el-button>
          <el-button text :title="maximised ? '还原' : '最大化'" :aria-label="maximised ? '还原' : '最大化'" @click="toggleMaximise">
            <Copy v-if="maximised" :size="13" /><Square v-else :size="12" />
          </el-button>
          <el-button text class="window-close" :title="closeLabel" :aria-label="closeLabel" @click="Window.Close()"><X :size="16" /></el-button>
        </div>
      </header>

      <div class="workspace">
        <aside class="sidebar">
          <div class="sidebar-brand">
            <img src="/mark.svg" alt="">
            <div><strong>Build Studio</strong><small>本地构建工作区</small></div>
          </div>
          <nav class="navigation" aria-label="主导航">
            <section v-for="group in groups" :key="group.name" class="nav-section">
              <div class="nav-heading">{{ group.name }}</div>
              <RouterLink v-for="item in group.items" :key="item.path" :to="item.path" class="nav-item" :class="{ selected: selected(item.path) }">
                <component :is="item.icon" :size="17" :stroke-width="1.8" /><span>{{ item.name }}</span>
                <span v-if="item.path === '/executions' && store.overview?.running" class="nav-count">{{ store.overview.running }}</span>
              </RouterLink>
            </section>
          </nav>
          <div class="sidebar-bottom"><RouterLink to="/settings" class="nav-item" :class="{ selected: selected('/settings') }"><Settings :size="17" />设置</RouterLink></div>
        </aside>
        <main class="main-area">
          <div v-if="store.error" class="inline-error app-error" role="alert"><CircleAlert :size="17" />{{ store.error }}<el-button type="primary" text @click="store.refresh()">重试</el-button></div>
          <RouterView />
        </main>
      </div>

      <footer class="statusbar">
        <div><span class="online-dot" :class="{ unavailable: !store.overview }"></span>{{ store.overview ? '本地引擎就绪' : '连接本地引擎' }}</div>
        <div><Activity :size="13" />运行中 {{ store.overview?.running ?? 0 }}<span class="status-divider"></span>排队 {{ store.overview?.queued ?? 0 }}<span class="status-divider"></span>{{ store.info?.version ? 'v' + store.info.version : '—' }}</div>
      </footer>
    </div>

    <Transition><div v-if="store.notice" class="toast" role="status"><CheckCircle2 :size="18" />{{ store.notice }}</div></Transition>
    <ImportDialog v-if="store.importOpen" />
    <RunDialog v-if="store.runRequest" />
    <UpdateDialog />
    <Modal v-if="closeRequest" title="仍有任务在运行" @close="closeRequest = false">
      <p v-if="closeToTray" class="muted">隐藏到托盘后，构建和工具安装会继续运行。</p>
      <p v-else class="muted">退出会取消本机构建和工具安装。远程任务会继续执行，Agent 重连后会同步日志与状态。</p>
      <div class="dialog-actions">
        <el-button @click="closeRequest = false">返回</el-button>
        <el-button v-if="store.info?.tray" :type="closeToTray ? 'primary' : 'default'" @click="quit('tray')">隐藏到托盘</el-button>
        <el-button v-if="!closeToTray" type="danger" plain @click="quit('exit')">取消任务并退出</el-button>
      </div>
    </Modal>
  </el-config-provider>
</template>

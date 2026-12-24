<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Events, Window } from '@wailsio/runtime'
import { ElTooltip, type ElTooltipProps } from 'element-plus'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import { Activity, Box, Braces, CheckCircle2, ChevronRight, CircleAlert, Cpu, Database, FolderGit2, GitFork, KeyRound,
  LayoutDashboard, Minus, MonitorCheck, Package, PanelLeftClose, PanelLeftOpen, Server, Settings, Square, SquareTerminal,
  Terminal, Copy, X } from 'lucide-vue-next'
import { api, errorText, useStudio } from './studio'
import { useUpdate } from './update'
import { maximised, toggleMaximise, windowState } from './windowControls'
import WindowPin from './components/WindowPin.vue'
import ImportDialog from './components/ImportDialog.vue'
import RunDialog from './components/RunDialog.vue'
import Modal from './components/Modal.vue'
import UpdateDialog from './components/UpdateDialog.vue'
import TerminalSessionBar from './components/TerminalSessionBar.vue'
import ClientSignature from './components/ClientSignature.vue'
import { useTerminalNavigation, useTerminalWorkspace } from './terminalWorkspace'

const store = useStudio()
const update = useUpdate()
const route = useRoute()
const terminals = useTerminalWorkspace()
const { cycle } = useTerminalNavigation(useRouter())
watch(() => route.path, path => {
  if (path !== '/ssh-shell' && path !== '/agent-shell') terminals.expanded = false
})

function terminalShortcut(event: KeyboardEvent) {
  if (!event.ctrlKey || !event.shiftKey || event.metaKey || event.altKey || event.isComposing) return
  if (route.path !== '/ssh-shell' && route.path !== '/agent-shell') return
  const toggle = event.key === 'Enter' && (terminals.expanded || (terminals.current && terminals.current.kind !== 'files'))
  const switchTab = terminals.expanded && (event.key === 'PageUp' || event.key === 'PageDown')
  if (!toggle && !switchTab) return
  // Handle terminal shortcuts before xterm or a command form consumes them.
  event.stopPropagation()
  event.preventDefault()
  if (event.repeat) return
  if (toggle) terminals.expanded = !terminals.expanded
  else void cycle(event.key === 'PageUp' ? -1 : 1)
}
const explicitQuit = computed(() => store.closeRequest === 'quit')
const emptyValues = [undefined, null]
const mac = computed(() => store.info ? store.info.platform === 'darwin' : /Mac/.test(navigator.userAgent))
const closeToTray = computed(() => store.info?.tray && !store.info.quitOnClose)
const closeLabel = computed(() => closeToTray.value ? '隐藏到托盘' : '关闭窗口')
const groups = [
  { id: 'workspace', name: '工作空间', items: [
    { path: '/', name: '工作台', icon: LayoutDashboard },
    { path: '/projects', name: '项目管理', icon: FolderGit2 },
    { path: '/pipelines', name: '流水线', icon: GitFork },
    { path: '/parameters', name: '参数和变量', icon: Braces },
    { path: '/components', name: '组件库', icon: Box },
    { path: '/tools', name: '工具链', icon: Cpu },
    { path: '/credentials', name: '凭证管理', icon: KeyRound },
    { path: '/database', name: '本地数据库', icon: Database },
  ] },
  { id: 'remote', name: '远程运维', items: [
    { path: '/agents', name: '远程 Agent', icon: Server },
    { path: '/agent-monitor', name: '主机监控', icon: MonitorCheck },
    { path: '/agent-shell', name: 'Agent Shell', icon: Terminal },
    { path: '/agent-database', name: 'Agent 数据库', icon: Database },
    { path: '/ssh-shell', name: 'SSH 终端', icon: SquareTerminal },
  ] },
  { id: 'delivery', name: '构建交付', items: [
    { path: '/executions', name: '执行中心', icon: Activity },
    { path: '/artifacts', name: '制品管理', icon: Package },
  ] },
]

const navKey = 'build-studio.navigation'
const compact = ref(false)
const folded = ref<string[]>([])
const toggleLabel = computed(() => compact.value ? '展开侧栏' : '收窄侧栏')
const navTip = {
  placement: 'right', showAfter: 180, hideAfter: 0, trigger: ['hover', 'focus'], triggerKeys: [],
} satisfies Partial<ElTooltipProps>
try {
  const saved = JSON.parse(localStorage.getItem(navKey) || '{}')
  compact.value = saved?.compact === true
  if (Array.isArray(saved?.folded)) folded.value = groups.map(g => g.id).filter(id => saved.folded.includes(id))
} catch { /* Use the defaults when storage is unavailable or invalid. */ }

watch([compact, folded], ([compact, folded]) => {
  try {
    localStorage.setItem(navKey, JSON.stringify({ compact, folded }))
  } catch { /* The navigation remains usable without persistent storage. */ }
})

function toggleGroup(id: string) {
  folded.value = folded.value.includes(id) ? folded.value.filter(key => key !== id) : [...folded.value, id]
}

function selected(path: string) {
  return route.path === path || route.path.startsWith(path + '/')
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
  off.push(Events.On('studio:close-request', () => { store.closeRequest ??= 'window' }))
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

async function quit(action: 'tray' | 'exit' | 'quit') {
  try {
    await api.Quit(action)
    store.closeRequest = undefined
  } catch (reason) {
    store.tell(errorText(reason))
  }
}
</script>

<template>
  <el-config-provider namespace="ep" :locale="zhCn" :empty-values="emptyValues">
    <div class="desktop" :class="{ 'platform-mac': mac, 'compact-nav': compact, 'terminal-expanded': terminals.expanded }">
      <header class="titlebar">
        <div v-if="!mac" class="title-brand">
          <img src="/mark.svg" :alt="compact ? 'Build Studio' : ''"><span v-if="!compact">Build Studio</span>
        </div>
        <div class="title-drag" @dblclick="!mac && toggleMaximise()">
          <span v-if="mac" class="mac-title">Build Studio</span>
          <div v-else class="breadcrumb"><span>本地工作区</span><ChevronRight :size="12" /><strong>{{ route.meta.title }}</strong></div>
        </div>
        <WindowPin />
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
            <template v-if="!compact">
              <img src="/mark.svg" alt="">
              <div><strong>Build Studio</strong><small>本地构建工作区</small></div>
            </template>
            <button type="button" class="nav-toggle" :title="toggleLabel" :aria-label="toggleLabel"
                    aria-controls="navigation" :aria-expanded="!compact" @click="compact = !compact">
              <PanelLeftOpen v-if="compact" :size="18" /><PanelLeftClose v-else :size="18" />
            </button>
          </div>
          <nav id="navigation" class="navigation" aria-label="主导航">
            <section v-for="group in groups" :key="group.id" class="nav-section" :aria-label="group.name">
              <button v-if="!compact" type="button" class="nav-heading" :aria-expanded="!folded.includes(group.id)"
                      :aria-controls="'nav-' + group.id" @click="toggleGroup(group.id)">
                {{ group.name }}<ChevronRight :size="14" />
              </button>
              <div v-show="compact || !folded.includes(group.id)" :id="'nav-' + group.id" class="nav-links">
                <ElTooltip v-for="item in group.items" :key="item.path" v-bind="navTip" :content="item.name" :disabled="!compact">
                  <RouterLink :to="item.path" class="nav-item" :class="{ selected: selected(item.path) }" :aria-label="item.name">
                    <component :is="item.icon" :size="17" :stroke-width="1.8" /><span v-if="!compact">{{ item.name }}</span>
                    <span v-if="item.path === '/executions' && store.overview?.running" class="nav-count">{{ store.overview.running }}</span>
                  </RouterLink>
                </ElTooltip>
              </div>
            </section>
          </nav>
          <div class="sidebar-bottom">
            <ElTooltip v-bind="navTip" content="设置" :disabled="!compact">
              <RouterLink to="/settings" class="nav-item" :class="{ selected: selected('/settings') }" aria-label="设置">
                <Settings :size="17" /><span v-if="!compact">设置</span>
              </RouterLink>
            </ElTooltip>
          </div>
        </aside>
        <main class="main-area" @keydown.capture="terminalShortcut">
          <TerminalSessionBar v-if="terminals.expanded" />
          <div v-if="store.error" class="inline-error app-error" role="alert"><CircleAlert :size="17" />{{ store.error }}<el-button type="primary" text @click="store.refresh()">重试</el-button></div>
          <RouterView v-slot="{ Component }">
            <KeepAlive include="AgentShell,SshShell,AgentDatabase">
              <component :is="Component" :key="route.path === '/database' ? 'local-database' : undefined" />
            </KeepAlive>
          </RouterView>
        </main>
      </div>

      <footer class="statusbar">
        <div v-if="!terminals.expanded"><span class="online-dot" :class="{ unavailable: !store.overview }"></span>{{ store.overview ? '本地引擎就绪' : '连接本地引擎' }}</div>
        <div>
          <template v-if="!terminals.expanded">
            <Activity :size="13" />运行中 {{ store.overview?.running ?? 0 }}<span class="status-divider"></span>排队 {{ store.overview?.queued ?? 0 }}<span class="status-divider"></span>
          </template>
          <ClientSignature />
        </div>
      </footer>
    </div>

    <Transition><div v-if="store.notice" class="toast" role="status"><CheckCircle2 :size="18" />{{ store.notice }}</div></Transition>
    <ImportDialog v-if="store.importOpen" />
    <RunDialog v-if="store.runRequest" />
    <UpdateDialog />
    <Modal v-if="store.closeRequest" :title="explicitQuit ? '退出 Build Studio' : '仍有任务在运行'" @close="store.closeRequest = undefined">
      <p v-if="closeToTray && !explicitQuit" class="muted">隐藏到托盘后，构建、工具安装和远程会话会继续运行。</p>
      <template v-else>
        <p>未保存的 SQL 脚本（含已关闭的草稿）将丢失，未提交的事务可能回滚。</p>
        <p class="muted">退出会取消本机构建和工具安装，停止白名单命令，并断开终端、文件传输和数据库会话。远程构建会继续执行，Agent 重连后会同步日志与状态。</p>
      </template>
      <div class="dialog-actions">
        <el-button @click="store.closeRequest = undefined">返回</el-button>
        <el-button v-if="store.info?.tray" :type="closeToTray && !explicitQuit ? 'primary' : 'default'" @click="quit('tray')">隐藏到托盘</el-button>
        <el-button v-if="explicitQuit" type="danger" @click="quit('quit')">退出程序</el-button>
        <el-button v-else-if="!closeToTray" type="danger" plain @click="quit('exit')">取消任务并退出</el-button>
      </div>
    </Modal>
  </el-config-provider>
</template>

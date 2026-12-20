<script setup lang="ts">
import { computed, defineAsyncComponent, onActivated, onDeactivated, ref, shallowRef, watch, watchEffect } from 'vue'
import { onBeforeRouteLeave, useRoute, useRouter } from 'vue-router'
import { ArrowLeft, ArrowRight, BookOpen, Copy, Server } from 'lucide-vue-next'
import AgentCards from '../components/AgentCards.vue'
import { showNativeSessions } from '../agentShell'
import AgentConsole from '../components/AgentConsole.vue'
import Modal from '../components/Modal.vue'
import TerminalSessionBar from '../components/TerminalSessionBar.vue'
import { returnToPath } from '../router'
import { api, copyText, errorText, useStudio, type AgentNode } from '../studio'
import { useTerminalNavigation, useTerminalWorkspace } from '../terminalWorkspace'

const workspace = useTerminalWorkspace()
const SshShell = defineAsyncComponent(() => import('./SshShell.vue'))
const route = useRoute()
const router = useRouter()
const { resumeAgent } = useTerminalNavigation(router)
const requested = computed(() => route.path === '/agent-shell' && typeof route.query.agent === 'string' ? route.query.agent : '')
const store = useStudio()
const nodes = shallowRef<AgentNode[]>([])
const loading = ref(false)
const problem = ref('')
const guide = ref(false)
const windows = ref(false)
const restricted = ref(false)
const sample = computed(() => JSON.stringify({
  tlsCertFile: windows.value ? 'C:/BuildStudio/tls/server.crt' : '/etc/buildstudio/tls/server.crt',
  tlsKeyFile: windows.value ? 'C:/BuildStudio/tls/server.key' : '/etc/buildstudio/tls/server.key',
  shell: restricted.value ? {
    enabled: true, allowlistEnabled: true,
    allowlist: windows.value
      ? { hostname: ['C:/Windows/System32/hostname.exe'] }
      : { uptime: ['/usr/bin/uptime'], disk: ['/bin/df', '-h'] },
  } : { enabled: true },
}, null, 2))

const active = ref(false)
let version = 0
const connected = ref(new Set<string>())
const consoles = ref(new Set<string>())
const running = ref(new Set<string>())
const node = computed(() => nodes.value.find(item => item.id === requested.value))
const inShell = computed(() => !!node.value)
const interactive = (item: AgentNode) => !running.value.has(item.id) && showNativeSessions(item, connected.value.has(item.id))
const terminalNodes = computed(() => nodes.value.filter(item => interactive(item) &&
  (connected.value.has(item.id) || item.id === requested.value)))
const commandNodes = computed(() => nodes.value.filter(item => consoles.value.has(item.id) && !interactive(item)))
const runningID = computed(() => running.value.values().next().value)

watchEffect(() => {
  if (!node.value) return
  track(consoles.value, node.value.id, !interactive(node.value))
})

function track(set: Set<string>, id: string, open: boolean) {
  if (open) set.add(id)
  else set.delete(id)
}

function closeConsole(id: string) {
  if (running.value.has(id)) return
  consoles.value.delete(id)
  void router.replace('/agent-shell')
}

function openShell(id: string, filesOnly = false) {
  const target = { path: '/agent-shell', query: { agent: id, open: filesOnly ? 'files' : 'terminal' } }
  if (requested.value) void router.replace(target)
  else void router.push(target)
}

async function refresh() {
  const current = ++version
  loading.value = true
  try {
    const items = await api.Agents() ?? []
    if (current !== version) return
    problem.value = ''
    nodes.value = items
    for (const set of [consoles.value, connected.value, running.value]) {
      for (const id of set) {
        if (!items.some(item => item.id === id)) set.delete(id)
      }
    }
  } catch (error) {
    if (current === version) problem.value = errorText(error)
  } finally {
    if (current === version) loading.value = false
  }
}

function openGuide() {
  windows.value = node.value?.capabilities.platform.os === 'windows'
  const policy = inShell.value ? node.value?.capabilities.shell : undefined
  restricted.value = policy?.allowlistEnabled ?? !!policy?.commands?.length
  guide.value = true
}

let previousSession: string | undefined
onBeforeRouteLeave(() => { previousSession = workspace.current?.id })
onActivated(() => {
  active.value = true
  void resumeAgent(previousSession)
  void refresh()
})
onDeactivated(() => { active.value = false })
watch(() => store.revision, () => { if (active.value || connected.value.size || running.value.size) void refresh() })

async function copy(text: string) {
  try {
    await copyText(text)
    store.tell('已复制到剪贴板')
  } catch (error) { store.tell(errorText(error)) }
}
</script>

<template>
  <section class="page shell-page" :class="{ 'session-open': inShell }">
    <header v-if="!workspace.expanded || !inShell" class="page-heading">
      <div><h1>Agent Shell</h1><p v-if="!inShell">打开原生终端后可批量发送命令，也可管理远程文件或运行白名单命令。</p></div>
      <div class="row-actions">
        <el-button @click="openGuide"><BookOpen :size="15" />配置指引</el-button>
        <RouterLink class="button" :to="inShell ? { path: '/agents', query: { agent: requested } } : '/agents'"><Server :size="15" />管理节点</RouterLink>
        <el-button v-if="inShell" @click="returnToPath(router, '/agent-shell')"><ArrowLeft :size="15" />返回列表</el-button>
        <el-button v-else-if="runningID" type="primary" @click="openShell(runningID)">查看运行中的命令</el-button>
      </div>
    </header>
    <TerminalSessionBar v-if="!workspace.expanded && workspace.agentTabs.length" agent-only />
    <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    <AgentCards :hidden="inShell" shell :nodes="nodes" :loading="loading" :failed="!!problem" :running-ids="running"
      @open="openShell" @files="id => openShell(id, true)" @refresh="refresh">
      <template #empty>
        <p>添加节点后，可在这里查看 Shell 模式和连接状态。</p>
        <RouterLink class="button" to="/agents">前往远程 Agent<ArrowRight :size="14" /></RouterLink>
      </template>
    </AgentCards>
    <SshShell v-for="item in terminalNodes" :key="item.id" :agent="item" :shown="requested === item.id"
      :open-mode="route.query.open === 'files' ? 'files' : route.query.open === 'terminal' ? 'terminal' : undefined"
      @sessions-changed="track(connected, item.id, $event)" />
    <AgentConsole v-for="item in commandNodes" :key="item.id" :node="item" :nodes="nodes" :loading="loading"
      :shown="requested === item.id" @open="openShell" @refresh="refresh" @guide="openGuide"
      @running="track(running, item.id, $event)" @close="closeConsole(item.id)" />
    <Modal v-if="guide" title="Agent Shell 配置指引" wide @close="guide = false">
      <div class="guide">
        <p>将以下字段合并到服务器的 <code>agent.json</code>，保留原有节点 ID 和口令。按实际情况修改证书、私钥和程序路径。</p>
        <div class="guide-options">
          <el-radio-group v-model="windows" aria-label="服务器操作系统">
            <el-radio :value="false">Linux / macOS</el-radio><el-radio :value="true">Windows</el-radio>
          </el-radio-group>
          <label>启用命令白名单 <el-switch v-model="restricted" aria-label="启用命令白名单" /></label>
        </div>
        <pre>{{ sample }}</pre>
        <p v-if="restricted">仅运行白名单中的别名，空名单禁止执行。每个别名对应一个程序绝对路径和固定参数。命令最长运行 2 分钟，输出上限 4 MiB。</p>
        <template v-else>
          <p>启用后默认开放交互终端和远程文件管理。若原配置启用了白名单，请将 shell.allowlistEnabled 设为 false 切换到原生终端。要保留命令限制，请保持白名单开启。</p>
          <p>终端和文件传输共用 Agent 的加密 WebSocket 连接。已授权的控制端可以使用 Agent 运行账户的权限执行命令。建议使用专用低权限账户。</p>
          <p>终端和文件面板默认从每个控制端独立的持久目录打开，也可通过 <code>shell.directory</code> 指定初始绝对路径。文件面板可返回上级、查看主机根目录或 Windows 盘符，访问范围取决于 Agent 运行账户的权限。</p>
        </template>
        <p>可在「远程 Agent」中生成证书。将两个文件安全传到服务器并重启 Agent，使用 HTTPS 地址，在编辑节点时选择对应的 server.crt。已受系统信任的证书无需另选。</p>
      </div>
      <template #footer><div class="row-actions dialog-footer-actions">
        <el-button @click="guide = false">关闭</el-button>
        <el-button type="primary" @click="copy(sample)"><Copy :size="15" />复制配置片段</el-button>
      </div></template>
    </Modal>
  </section>
</template>

<style scoped lang="scss">
.shell-page { gap: 14px; grid-template-columns: minmax(0, 1fr); }
.shell-page.session-open { display: flex; flex-direction: column; height: 100%; min-height: 495px; max-width: none; padding-bottom: 22px; }
.guide { display: grid; gap: 10px; line-height: 1.65; }
.guide-options, .guide-options label { display: flex; align-items: center; gap: 10px; }
.guide-options { justify-content: space-between; flex-wrap: wrap; font-size: 13px; }
.guide pre { margin: 0; border-radius: 9px; color: #dbe1f5; background: #171b2d; padding: 14px; font-size: 12px; max-height: 36vh; overflow: auto; }
</style>

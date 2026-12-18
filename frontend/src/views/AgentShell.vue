<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onActivated, onBeforeUnmount, onDeactivated, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ArrowDown, ArrowLeft, ArrowRight, BookOpen, ChevronRight, Copy, Eraser, List, LockKeyhole, Play, RefreshCw,
  Server, ShieldCheck, Square, Terminal, WifiOff } from 'lucide-vue-next'
import AgentCards, { shellUnavailable, usesInteractiveSSH } from '../components/AgentCards.vue'
import Modal from '../components/Modal.vue'
import TerminalExpandButton from '../components/TerminalExpandButton.vue'
import { returnToPath } from '../router'
import { api, copyText, errorText, statuses, useStudio, type AgentNode } from '../studio'

const SshShell = defineAsyncComponent(() => import('./SshShell.vue'))
const route = useRoute()
const router = useRouter()
const requested = computed(() => route.path === '/agent-shell' && typeof route.query.agent === 'string' ? route.query.agent : '')
const store = useStudio()
const nodes = shallowRef<AgentNode[]>([])
const selectedID = ref('')
const node = computed(() => nodes.value.find(item => item.id === selectedID.value))
const commands = computed(() => node.value?.capabilities.shell?.commands ?? [])
const loading = ref(false)
const problem = ref('')
const guide = ref(false)
const windows = ref(false)
const restricted = ref(false)
const sample = computed(() => JSON.stringify({
  tlsCertFile: windows.value ? 'C:/BuildStudio/tls/server.crt' : '/etc/buildstudio/tls/server.crt',
  tlsKeyFile: windows.value ? 'C:/BuildStudio/tls/server.key' : '/etc/buildstudio/tls/server.key',
  shell: { enabled: true, allowlistEnabled: restricted.value,
    allowlist: !restricted.value ? {} : windows.value
      ? { hostname: ['C:/Windows/System32/hostname.exe'] }
      : { uptime: ['/usr/bin/uptime'], disk: ['/bin/df', '-h'] } },
}, null, 2))
const blocked = computed(() => {
  const item = node.value
  if (!item) return loading.value ? '正在读取节点…' : '还没有远程节点'
  return shellUnavailable(item)
})
const guidance = computed(() => {
  const item = node.value
  if (!item) return loading.value ? '' : '请在远程 Agent 中添加节点。'
  if (item.management !== 'ENABLED') return '前往远程 Agent 检查节点地址和启用状态。'
  if (item.connection !== 'ONLINE') return item.connectionError || '请检查节点服务和网络，连接恢复后将自动刷新。'
  if (item.capabilities.shell?.enabled && item.address.startsWith('https://') && !item.capabilities.shell.commands?.length)
    return '白名单已开启且没有可用命令。请在 agent.json 中配置允许的命令并重启 Agent。'
  return '在服务器上配置 agent.json 并重启 Agent，使用 HTTPS 地址连接。'
})
const input = ref('')
const prompt = ref<HTMLInputElement>()
const expanded = ref(false)
const showCommands = ref(false)
const valid = computed(() => !blocked.value && commands.value.includes(input.value.trim()))
const matches = computed(() => valid.value ? commands.value : commands.value.filter(name => name.toLowerCase().includes(input.value.trim().toLowerCase())))
const running = ref(false)
const stopping = ref(false)
const runID = ref('')
const output = ref<HTMLElement>()
const history = ref<string[]>([])
const follow = ref(true)
const active = ref(false)
let disposed = false
let historyIndex = 0
let version = 0

const inShell = computed(() => !!requested.value && requested.value === selectedID.value && (!!node.value || running.value))
const interactive = computed(() => !!node.value && usesInteractiveSSH(node.value) && !running.value)
// 返回列表后只保留有会话的终端，无需为其他节点加载凭证或终端组件。
const connected = ref(new Set<string>())
const sshNodes = computed(() => nodes.value.filter(item => usesInteractiveSSH(item) &&
  (connected.value.has(item.id) || (inShell.value && interactive.value && item.id === selectedID.value))))
function retainSession(id: string, open: boolean) {
  if (open) connected.value.add(id)
  else connected.value.delete(id)
}

function openShell(id: string) {
  if (running.value && selectedID.value !== id) return
  const target = { path: '/agent-shell', query: { agent: id } }
  if (requested.value) void router.replace(target)
  else void router.push(target)
}

function chooseRequested() {
  if (!requested.value) return
  if (running.value && requested.value !== selectedID.value) {
    store.tell('请先结束当前命令，再切换节点')
    openShell(selectedID.value)
    return
  }
  if (nodes.value.some(item => item.id === requested.value)) selectedID.value = requested.value
  if (follow.value) bottom()
}

async function refresh() {
  const current = ++version
  loading.value = true
  try {
    const items = await api.Agents() ?? []
    if (current !== version) return
    problem.value = ''
    nodes.value = items
    if (!node.value && !running.value) selectedID.value = ''
    if (active.value && !inShell.value) chooseRequested()
  } catch (error) {
    if (current === version) problem.value = errorText(error)
  } finally {
    if (current === version) loading.value = false
  }
}

function openGuide() {
  windows.value = node.value?.capabilities.platform.os === 'windows'
  const policy = inShell.value ? node.value?.capabilities.shell : undefined
  restricted.value = policy?.allowlistEnabled ?? !!policy?.enabled
  guide.value = true
}

onActivated(() => {
  active.value = true
  chooseRequested()
  void refresh()
})
onDeactivated(() => { active.value = false })
watch(requested, () => { if (active.value) chooseRequested() })
watch([inShell, interactive, selectedID], () => { expanded.value = false })
watch(() => store.revision, () => { if (active.value || connected.value.size) void refresh() })
watch(selectedID, () => {
  history.value = []
  input.value = ''
  historyIndex = 0
  clear()
})
onBeforeUnmount(() => {
  disposed = true
  if (running.value && runID.value) void stop()
})

const last = ref('')
const result = ref('')
const exitCode = ref<number | null>()
const failure = ref('')
const elapsed = ref('')
const chunks = ref<string[]>([])
const trimmed = ref(false)
const allOutput: string[] = []
let visibleSize = 0

function clear() {
  allOutput.length = 0
  chunks.value = []
  visibleSize = 0
  follow.value = true
  trimmed.value = false
  last.value = result.value = failure.value = elapsed.value = ''
  exitCode.value = undefined
}

function bottom() {
  follow.value = true
  void nextTick(() => {
    if (output.value && follow.value) output.value.scrollTop = output.value.scrollHeight
  })
}

function checkScroll() {
  const el = output.value
  if (active.value && el) follow.value = el.scrollHeight - el.scrollTop - el.clientHeight < 20
}

function append(text: string) {
  allOutput.push(text)
  // 限制可见文本大小和 DOM 节点数。复制时仍使用这次命令的完整输出。
  const list = chunks.value
  for (let i = 0; i < text.length; i += 16384) {
    const part = text.slice(i, i + 16384)
    if (list.length && list[list.length - 1].length < 16384) list[list.length - 1] += part
    else list.push(part)
    visibleSize += part.length
  }
  while (visibleSize > 512 * 1024) {
    visibleSize -= list.shift()!.length
    trimmed.value = true
  }
  if (follow.value && active.value && inShell.value) bottom()
}

function pick(name: string) {
  showCommands.value = false
  input.value = name
  historyIndex = history.value.length
  prompt.value?.focus()
}

async function toggleExpanded() {
  expanded.value = !expanded.value
  showCommands.value = false
  await nextTick()
  if (follow.value) bottom()
  if (!running.value && !blocked.value) prompt.value?.focus()
  else output.value?.focus()
}

function recall(delta: number) {
  historyIndex = Math.max(0, Math.min(historyIndex + delta, history.value.length))
  input.value = history.value[historyIndex] ?? ''
}

function complete(event: KeyboardEvent) {
  if (matches.value.length !== 1 || !input.value || event.shiftKey) return
  if (matches.value[0] === input.value) return
  event.preventDefault()
  pick(matches.value[0])
}

async function copy(text: string) {
  try {
    await copyText(text)
    store.tell('已复制到剪贴板')
  } catch (error) { store.tell(errorText(error)) }
}

async function run() {
  if (!valid.value || running.value) return
  const id = selectedID.value
  const name = input.value.trim()
  clear()
  last.value = name
  history.value = [...history.value.filter(item => item !== name), name].slice(-50)
  historyIndex = history.value.length
  input.value = ''
  running.value = true
  const start = performance.now()
  try {
    runID.value = await api.StartAgentShell(id, name)
    if (disposed) return await stop()
    while (!disposed) {
      const event = await api.ReadAgentShell(id, runID.value)
      if (event.data) append(event.data)
      if (event.state !== 'RUNNING') {
        result.value = event.state
        exitCode.value = event.exitCode
        failure.value = event.error ?? ''
        break
      }
    }
  } catch (error) {
    result.value = 'INTERRUPTED'
    failure.value = errorText(error)
    if (runID.value && !disposed) await stop()
  } finally {
    running.value = stopping.value = false
    runID.value = ''
    elapsed.value = ((performance.now() - start) / 1000).toFixed(2) + ' s'
    if (active.value) void nextTick(() => prompt.value?.focus())
    if (follow.value && active.value) bottom()
  }
}

async function stop() {
  if (!runID.value || stopping.value) return
  stopping.value = true
  try { await api.StopAgentShell(selectedID.value, runID.value) }
  catch (error) {
    store.tell(errorText(error))
    stopping.value = false
  }
}
</script>

<template>
  <section class="page shell-page" :class="{ 'session-open': inShell }">
    <header class="page-heading">
      <div><h1>Agent Shell</h1><p v-if="!inShell">选择节点，按节点配置登录 SSH 终端或运行白名单命令。</p></div>
      <div class="row-actions">
        <el-button @click="openGuide"><BookOpen :size="15" />配置指引</el-button>
        <RouterLink class="button" :to="inShell ? { path: '/agents', query: { agent: selectedID } } : '/agents'"><Server :size="15" />管理节点</RouterLink>
        <el-button v-if="inShell" @click="returnToPath(router, '/agent-shell')"><ArrowLeft :size="15" />返回列表</el-button>
        <el-button v-else-if="running" type="primary" @click="openShell(selectedID)">查看运行中的命令</el-button>
      </div>
    </header>
    <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    <AgentCards :hidden="inShell" shell :nodes="nodes" :loading="loading" :failed="!!problem" :running-id="running ? selectedID : undefined"
      @open="openShell" @refresh="refresh">
      <template #empty>
        <p>添加节点后，可在这里查看 Shell 模式和连接状态。</p>
        <RouterLink class="button" to="/agents">前往远程 Agent<ArrowRight :size="14" /></RouterLink>
      </template>
    </AgentCards>
    <SshShell v-for="item in sshNodes" :key="item.id" :agent="item" :shown="inShell && interactive && selectedID === item.id"
      @sessions-changed="retainSession(item.id, $event)" />
    <div v-if="inShell && !interactive" class="console-layout" :class="{ 'commands-hidden': expanded && !showCommands }"
      @keydown.capture.ctrl.shift.enter.exact.stop.prevent="!$event.repeat && toggleExpanded()">
      <aside v-show="!expanded || showCommands" class="card sources">
        <div class="list-toolbar">
          <strong>目标节点</strong>
          <el-button text class="icon-button" title="刷新节点" aria-label="刷新节点" :loading="loading" @click="refresh()">
            <RefreshCw v-if="!loading" :size="15" />
          </el-button>
        </div>
        <el-select :model-value="selectedID" filterable placeholder="选择远程 Agent" aria-label="目标节点" :disabled="running || !nodes.length" @change="openShell">
          <el-option v-for="item in nodes" :key="item.id" :label="item.name" :value="item.id">
            {{ item.name }} · {{ item.connection === 'ONLINE' ? '在线' : '离线' }}
          </el-option>
        </el-select>
        <div v-if="node" class="machine">
          <i :class="{ live: node.connection === 'ONLINE' }" />
          {{ node.connection === 'ONLINE' ? '在线' : '离线' }}
          <span class="truncate">{{ node.capabilities.platform.os }} {{ node.capabilities.platform.arch }}</span>
        </div>
        <div class="shelf">
          <strong>白名单命令</strong><small>{{ blocked ? 0 : commands.length }}</small>
        </div>
        <div class="command-list">
          <template v-if="!blocked">
            <button v-for="name in matches" :key="name" :title="name" :aria-pressed="input === name" :disabled="running" @click="pick(name)">
              <Terminal :size="15" /><code class="truncate">{{ name }}</code><ChevronRight :size="14" />
            </button>
            <p v-if="!matches.length">没有匹配的命令</p>
          </template>
          <p v-else>节点就绪后显示命令白名单</p>
        </div>
        <div class="aside-note"><ShieldCheck :size="15" />命令由节点管理员配置</div>
      </aside>
      <section class="agent-console" :class="{ 'terminal-expanded': expanded }" aria-label="命令终端">
        <header>
          <Terminal :size="16" /><code class="truncate" :title="node?.address">{{ node?.address || 'Agent Shell' }}</code>
          <button v-if="expanded" title="白名单命令" aria-label="白名单命令" :aria-expanded="showCommands"
            @click="showCommands = !showCommands"><List :size="15" />白名单命令</button>
          <button :disabled="!chunks.length" title="复制完整输出" aria-label="复制完整输出" @click="copy(allOutput.join(''))"><Copy :size="15" /></button>
          <button :disabled="running || !last" title="清屏" aria-label="清屏" @click="clear"><Eraser :size="15" /></button>
          <TerminalExpandButton :expanded="expanded" @toggle="toggleExpanded" />
        </header>
        <div v-if="!last" class="welcome">
          <span class="mark"><component :is="!node ? Server : node.connection !== 'ONLINE' ? WifiOff : blocked ? LockKeyhole : Terminal" :size="27" /></span>
          <h2>{{ blocked || '终端已就绪' }}</h2>
          <p v-if="blocked">{{ guidance }}</p>
          <p v-else>{{ expanded && !showCommands ? '从右上角「白名单命令」中选择' : '点击左侧命令' }}，或输入命令名后按 Enter 执行。</p>
          <RouterLink v-if="!node && !loading" class="button" to="/agents">添加节点<ArrowRight :size="15" /></RouterLink>
          <el-button v-else-if="blocked && node" type="primary" @click="openGuide">查看配置指引</el-button>
        </div>
        <div v-else class="results">
          <div ref="output" class="scroll" tabindex="0" @scroll="checkScroll">
            <code class="last">$ {{ last }}</code>
            <p v-if="trimmed">仅显示最近输出，可点击上方复制按钮获取全部内容。</p>
            <pre><span v-for="(text, index) in chunks" :key="index">{{ text }}</span></pre>
            <p v-if="failure" class="failure" role="alert">{{ failure }}</p>
            <p class="status" role="status" :class="{ ok: result === 'SUCCEEDED' }">
              {{ stopping ? '正在停止…' : running ? '执行中…' : statuses[result] }}
              <span v-if="exitCode != null"> · 退出码 {{ exitCode }}</span>
              <span v-if="elapsed"> · {{ elapsed }}</span>
            </p>
          </div>
          <button v-if="!follow" class="bottom" @click="bottom"><ArrowDown :size="14" />回到底部</button>
        </div>
        <form @submit.prevent="run">
          <ChevronRight :size="17" />
          <input ref="prompt" v-model="input" aria-label="命令名" spellcheck="false" autocomplete="off" maxlength="80"
            :placeholder="blocked ? '等待节点就绪' : '输入白名单命令名'" :disabled="running || !!blocked"
            @keydown.up.prevent="recall(-1)" @keydown.down.prevent="recall(1)" @keydown.tab="complete" @keydown.esc="pick('')">
          <el-button v-if="running" type="danger" :loading="stopping" :disabled="!runID" @click="stop"><Square :size="13" />停止</el-button>
          <el-button v-else type="primary" native-type="submit" :disabled="!valid"><Play :size="14" />执行</el-button>
        </form>
        <footer>
          <span v-if="blocked">{{ blocked }}</span>
          <span v-else class="ok"><LockKeyhole :size="12" />TLS 加密</span>
          <span v-if="input && !matches.length" class="failure">命令不在白名单中</span>
          <span v-else>Tab 补全 · ↑ ↓ 历史</span>
        </footer>
      </section>
    </div>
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
        <p v-else>默认不启用白名单。请确保服务器提供 SSH 服务，在凭证管理中为同一主机添加 SSH / SFTP 凭证。使用该账户登录后即可交互执行命令。</p>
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
.shell-page:has(.terminal-expanded) > .page-heading { display: none; }
.console-layout {
  flex: 1; min-height: 0; display: grid; gap: 14px;
  grid-template-columns: clamp(212px, 24%, 320px) minmax(0, 1fr); grid-template-rows: minmax(0, 1fr);
  &.commands-hidden { grid-template-columns: minmax(0, 1fr); }
}
.sources, .agent-console { display: flex; flex-direction: column; }
.sources { padding: 10px 14px 14px; gap: 9px; }
.machine, .aside-note, .shelf, .agent-console header, form, .agent-console footer, .agent-console button, .agent-console footer span, .command-list button {
  display: flex; align-items: center; gap: 8px;
}
.machine, .aside-note, .command-list p { font-size: 12px; color: var(--muted); }
.machine {
  padding: 2px;
  i { width: 7px; height: 7px; border-radius: 50%; background: #a2aac2; }
  .live { background: #199567; }
  span { margin-left: auto; }
}
.shelf { border-top: 1px solid var(--line); margin-top: 6px; padding-top: 16px; }
.shelf small { background: var(--canvas); padding: 2px 6px; border-radius: 5px; }
.command-list {
  flex: 1; min-height: 0; overflow: auto; margin: 0 -4px;
  p { padding: 14px 4px; line-height: 1.6; }
  button {
    width: 100%; border: 1px solid transparent; border-radius: 8px; background: none; color: var(--text); padding: 10px; font-size: 13px;
    svg:last-child { margin-left: auto; }
    svg { flex: none; color: var(--muted); }
    &:hover { background: var(--canvas); }
    &[aria-pressed=true] { background: #f3f1ff; border-color: #dcd6fc; color: var(--accent-dark); svg { color: inherit; } }
  }
}
.aside-note { border-top: 1px solid var(--line); padding-top: 14px; }
.agent-console {
  overflow: hidden; background: #171b2d; color: #dce1ef; border-radius: 12px;
  header { padding: 7px 12px 7px 17px; font-size: 13px; background: #23283f; gap: 5px; }
  header svg { flex: none; }
  header code { margin: 0 auto 0 6px; }
  header button, .bottom {
    border: 0; padding: 7px; background: transparent; color: inherit; border-radius: 6px;
    &:not(:disabled):hover, &[aria-expanded=true] { color: white; background: #484e6d; }
  }
  button:disabled { opacity: .45; cursor: default; }
  footer { justify-content: space-between; color: #abb3cf; font-size: 11px; padding: 11px 19px 13px; }
  .ok { color: #77e0ae; }
  .failure { color: #ffa6b4; }
}
.welcome {
  flex: 1; display: flex; flex-direction: column; align-items: center; justify-content: center;
  padding: 14px; gap: 12px; text-align: center; overflow: auto;
  background: radial-gradient(ellipse at 50% 0, #2d2c54, transparent 75%);
  h2 { font-size: 21px; color: #f4f6ff; }
  p { line-height: 1.7; font-size: 13px; color: #b6bdd6; max-width: 420px; overflow-wrap: anywhere; margin-bottom: 6px; }
}
.mark { display: grid; place-items: center; padding: 13px; color: #c6bfff; background: #383763; border: 1px solid #514f82; border-radius: 15px; margin-bottom: 5px; }
.results { flex: 1; min-height: 0; position: relative; }
.scroll { height: 100%; overflow: auto; padding: 16px 18px; overflow-wrap: anywhere; }
.last { color: #c6bfff; font-size: 14px; }
.scroll p { color: #abb3cf; font-size: 12px; margin-top: 10px; }
.scroll pre { font-size: 13px; line-height: 1.6; white-space: pre-wrap; }
.agent-console .bottom { position: absolute; right: 18px; bottom: 10px; padding: 7px 10px; font-size: 12px; background: #363959; }
form {
  margin: 0 14px; padding: 6px 7px 6px 10px; border-radius: 9px; border: 1px solid #383e5e; background: #20253b;
  svg { color: #bcb1ff; }
  &:focus-within { border-color: #988af6; }
  input { min-width: 0; flex: 1; padding: 0; font-family: "Cascadia Mono", Consolas, monospace; color: #f5f6ff; border: 0; outline: none; background: transparent; }
  input::placeholder { color: #a0a9c3; }
  button svg { color: inherit; }
}
.guide { display: grid; gap: 10px; line-height: 1.65; }
.guide-options, .guide-options label { display: flex; align-items: center; gap: 10px; }
.guide-options { justify-content: space-between; flex-wrap: wrap; font-size: 13px; }
.guide pre { margin: 0; border-radius: 9px; color: #dbe1f5; background: #171b2d; padding: 14px; font-size: 12px; max-height: 36vh; overflow: auto; }
</style>

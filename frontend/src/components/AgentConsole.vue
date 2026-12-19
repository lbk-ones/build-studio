<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { ArrowDown, ChevronRight, Copy, Eraser, List, LockKeyhole, Play, RefreshCw, ShieldCheck, Square, Terminal, WifiOff } from 'lucide-vue-next'
import { shellUnavailable } from '../agentShell'
import TerminalExpandButton from './TerminalExpandButton.vue'
import { api, copyText, errorText, statuses, useStudio, type AgentNode } from '../studio'
import { registerTerminalTabs, useTerminalWorkspace } from '../terminalWorkspace'

const props = defineProps<{ node: AgentNode; nodes: AgentNode[]; shown: boolean; loading: boolean }>()
const emit = defineEmits<{ refresh: []; open: [id: string]; guide: []; running: [value: boolean]; close: [] }>()
const store = useStudio()
const { expanded } = storeToRefs(useTerminalWorkspace())
const commands = computed(() => props.node.capabilities.shell?.commands ?? [])
const blocked = computed(() => shellUnavailable(props.node))
const guidance = computed(() => {
  const item = props.node
  if (item.management !== 'ENABLED') return '前往远程 Agent 检查节点地址和启用状态。'
  if (item.connection !== 'ONLINE') return item.connectionError || '请检查节点服务和网络，连接恢复后将自动刷新。'
  if (!item.address.startsWith('https://')) return '请在服务器配置 TLS 证书和私钥，并在「远程 Agent」中改用 HTTPS 地址。'
  const policy = item.capabilities.shell
  if (!policy || policy.enabled && !policy.native && !policy.allowlistEnabled)
    return '请先更新并重启远程 Agent。要保留白名单限制，请在升级前将 shell.allowlistEnabled 设为 true。'
  if (policy?.enabled && policy.allowlistEnabled && !policy.commands?.length)
    return '白名单已开启且没有可用命令。请在 agent.json 中配置允许的命令并重启 Agent。'
  return '请在 agent.json 中启用 shell.enabled 并重启 Agent。需要限制命令时同时启用 shell.allowlistEnabled。'
})
const input = ref('')
const prompt = ref<HTMLInputElement>()
const showCommands = ref(false)
const valid = computed(() => !blocked.value && commands.value.includes(input.value.trim()))
const matches = computed(() => valid.value ? commands.value : commands.value.filter(name => name.toLowerCase().includes(input.value.trim().toLowerCase())))
const running = ref(false)
const stopping = ref(false)
const runID = ref('')
const output = ref<HTMLElement>()
const history = ref<string[]>([])
const follow = ref(true)
let disposed = false
let historyIndex = 0

registerTerminalTabs(() => [{
  id: 'command-' + props.node.id, agentID: props.node.id, kind: 'command',
  name: props.node.name, target: props.node.address, active: props.shown,
  status: running.value ? '执行中' : '',
  close: running.value ? undefined : () => emit('close'),
}])
watch(running, value => emit('running', value))
watch([() => props.shown, expanded], ([shown]) => {
  showCommands.value = false
  if (!shown) return
  if (follow.value && output.value) output.value.scrollTop = output.value.scrollHeight
  if (!running.value && !blocked.value) prompt.value?.focus()
  else output.value?.focus()
}, { flush: 'post' })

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
  if (props.shown && el) follow.value = el.scrollHeight - el.scrollTop - el.clientHeight < 20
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
  if (follow.value && props.shown) bottom()
}

function pick(name: string) {
  showCommands.value = false
  input.value = name
  historyIndex = history.value.length
  prompt.value?.focus()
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
  const id = props.node.id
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
    if (props.shown) void nextTick(() => prompt.value?.focus())
    if (follow.value && props.shown) bottom()
  }
}

async function stop() {
  if (!runID.value || stopping.value) return
  stopping.value = true
  try { await api.StopAgentShell(props.node.id, runID.value) }
  catch (error) {
    store.tell(errorText(error))
    stopping.value = false
  }
}
</script>

<template>
  <div v-show="shown" class="console-layout" :class="{ 'commands-hidden': expanded && !showCommands }">
    <aside v-show="!expanded || showCommands" class="card sources">
      <div class="list-toolbar">
        <strong>目标节点</strong>
        <el-button text class="icon-button" title="刷新节点" aria-label="刷新节点" :loading="loading" @click="emit('refresh')">
          <RefreshCw v-if="!loading" :size="15" />
        </el-button>
      </div>
      <el-select :model-value="node.id" filterable placeholder="选择远程 Agent" aria-label="目标节点" @change="emit('open', $event)">
        <el-option v-for="item in nodes" :key="item.id" :label="item.name" :value="item.id">
          {{ item.name }} · {{ item.connection === 'ONLINE' ? '在线' : '离线' }}
        </el-option>
      </el-select>
      <div class="machine">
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
    <section class="agent-console" aria-label="命令终端">
      <header>
        <Terminal :size="16" /><code class="truncate" :title="node.address">{{ node.address }}</code>
        <button v-if="expanded" title="白名单命令" aria-label="白名单命令" :aria-expanded="showCommands"
          @click="showCommands = !showCommands"><List :size="15" />白名单命令</button>
        <button :disabled="!chunks.length" title="复制完整输出" aria-label="复制完整输出" @click="copy(allOutput.join(''))"><Copy :size="15" /></button>
        <button :disabled="running || !last" title="清屏" aria-label="清屏" @click="clear"><Eraser :size="15" /></button>
        <TerminalExpandButton v-if="!expanded" :expanded="false" @toggle="expanded = true" />
      </header>
      <div v-if="!last" class="welcome">
        <span class="mark"><component :is="node.connection !== 'ONLINE' ? WifiOff : blocked ? LockKeyhole : Terminal" :size="27" /></span>
        <h2>{{ blocked || '终端已就绪' }}</h2>
        <p v-if="blocked">{{ guidance }}</p>
        <p v-else>{{ expanded && !showCommands ? '从右上角「白名单命令」中选择' : '点击左侧命令' }}，或输入命令名后按 Enter 执行。</p>
        <el-button v-if="blocked" type="primary" @click="emit('guide')">查看配置指引</el-button>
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
</template>

<style scoped lang="scss">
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
</style>

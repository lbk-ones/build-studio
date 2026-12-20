<script setup lang="ts">
import { nextTick, onActivated, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useTerminalWorkspace } from '../terminalWorkspace'
import { Clipboard } from '@wailsio/runtime'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { SearchAddon } from '@xterm/addon-search'
import '@xterm/xterm/css/xterm.css'
import { ChevronDown, ChevronUp, ClipboardPaste, Copy, Eraser, FolderOpen, Minus, Plus, Search, ShieldCheck, X } from 'lucide-vue-next'
import Modal from './Modal.vue'
import TerminalExpandButton from './TerminalExpandButton.vue'
import { api, copyText, errorText, useStudio } from '../studio'

const props = defineProps<{ id: string; target: string; fingerprint: string; visible: boolean; filesOpen: boolean; native?: boolean }>()
const emit = defineEmits<{ ended: []; files: []; reconnect: []; ready: [sendInput: (input: string) => Promise<void>] }>()
const store = useStudio()
const screen = ref<HTMLElement>()
const finder = ref<HTMLInputElement>()
const query = ref('')
const searching = ref(false)
const noMatches = ref(false)
const pendingPaste = ref('')
const disconnected = ref('')
const dimensions = ref('')
const { expanded } = storeToRefs(useTerminalWorkspace())
const fontSize = ref(14)
const terminal = new Terminal({
  cols: 100, rows: 30, scrollback: 5000, cursorBlink: true, fontSize: fontSize.value, lineHeight: 1.18,
  fontFamily: '"Cascadia Mono", "SF Mono", Consolas, monospace',
  theme: {
    background: '#171b2d', foreground: '#e0e5f4', cursor: '#b9afff', selectionBackground: '#454373',
    black: '#252a3f', blue: '#8babff', cyan: '#62d7e5', green: '#71dba8', magenta: '#d99aec',
    red: '#ff8f9f', yellow: '#fac97f', white: '#e0e5f4', brightBlack: '#8993af',
  },
})
const fit = new FitAddon()
const search = new SearchAddon()
let observer: ResizeObserver
let resizeTimer: ReturnType<typeof setTimeout>
let disposed = false
let sending = false
let input = ''

function end(message: string) {
  if (disposed || disconnected.value) return
  disconnected.value = message || '远程会话已结束'
  terminal.options.disableStdin = true
  pendingPaste.value = ''
  input = ''
  emit('ended')
}

async function read() {
  try {
    while (!disposed && !disconnected.value) {
      const output = await api.SSHRead(props.id)
      if (disposed || disconnected.value) return
      if (output.data) {
        const raw = atob(output.data)
        const bytes = new Uint8Array(raw.length)
        for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i)
        // Keep UTF-8 decoding in xterm across packets and bound the render queue.
        await new Promise<void>(done => terminal.write(bytes, done))
      }
      if (output.closed) end(output.error)
    }
  } catch (error) { end(errorText(error)) }
}

async function write(data: string) {
  if (disposed || disconnected.value) return
  input += data
  if (input.length > 512 * 1024) return end('输入积压过多，已断开连接')
  if (sending) return
  sending = true
  try {
    // Wails calls may run concurrently. Serialize writes, coalescing keystrokes
    // while a call is in flight. Never split a surrogate pair between packets.
    while (input && !disposed && !disconnected.value) {
      let n = Math.min(input.length, 64 * 1024)
      if (n < input.length && /[\uD800-\uDBFF]/.test(input[n - 1])) n--
      const packet = input.slice(0, n)
      input = input.slice(n)
      await api.SSHWrite(props.id, packet)
    }
  } catch (error) { end(errorText(error)) }
  finally { sending = false }
}

async function sendInput(data: string) {
  if (disposed || disconnected.value) throw new Error('终端已断开')
  if (sending || pendingPaste.value) throw new Error('终端仍有待处理的输入，请稍后再试')
  await write(data)
  if (disconnected.value) throw new Error(disconnected.value)
}

function resize() {
  if (disposed || !screen.value?.clientWidth || !screen.value.clientHeight) return
  fit.fit()
  const { cols, rows } = terminal
  if (dimensions.value === cols + ' × ' + rows) return
  dimensions.value = cols + ' × ' + rows
  clearTimeout(resizeTimer)
  resizeTimer = setTimeout(() => {
    if (!disconnected.value) void api.SSHResize(props.id, cols, rows).catch(error => end(errorText(error)))
  }, 80)
}

function focus() {
  if (!disposed && props.visible && screen.value?.clientWidth && !pendingPaste.value) {
    resize()
    if (finder.value) finder.value.focus()
    else terminal.focus()
  }
}

function zoom(delta: number) {
  fontSize.value += delta
  terminal.options.fontSize = fontSize.value
  focus()
}

async function toggleSearch() {
  searching.value = !searching.value
  if (!searching.value) search.clearDecorations()
  await nextTick()
  focus()
  finder.value?.select()
}

function find(previous = false, incremental = false) {
  if (!query.value) search.clearDecorations()
  noMatches.value = !!query.value && !(previous ? search.findPrevious(query.value) : search.findNext(query.value, { incremental }))
}

async function copy() {
  if (!terminal.hasSelection()) return store.tell('请先选中要复制的终端文本')
  try { await copyText(terminal.getSelection()) }
  catch (error) { store.tell(errorText(error)) }
  focus()
}

function paste(text: string, confirmed = false) {
  if (disposed || disconnected.value || !props.visible || !text) return
  if (text.length > 256 * 1024) return store.tell('单次粘贴请控制在 256K 字符内')
  if (!confirmed && /[\r\n\x1b]/.test(text)) {
    pendingPaste.value = text
    return
  }
  pendingPaste.value = ''
  terminal.paste(text)
  focus()
}

async function pasteClipboard() {
  try { paste(await Clipboard.Text()) }
  catch (error) { store.tell(errorText(error)) }
}

onMounted(() => {
  terminal.loadAddon(fit)
  terminal.loadAddon(search)
  terminal.open(screen.value!)
  terminal.onData(write)
  if (props.native) emit('ready', sendInput)
  terminal.attachCustomKeyEventHandler(event => {
    const key = event.key.toLowerCase()
    if (!(event.ctrlKey && event.shiftKey || event.metaKey) || !['c', 'v', 'f'].includes(key)) return true
    event.preventDefault()
    if (event.type === 'keydown') {
      if (key === 'c') void copy()
      if (key === 'v') void pasteClipboard()
      if (key === 'f') void toggleSearch()
    }
    return false
  })
  observer = new ResizeObserver(resize)
  observer.observe(screen.value!)
  focus()
  void read()
})
onActivated(focus)
// 等同级的文件面板也完成显隐，再测量终端，避免按中间布局重排行列。
watch([() => props.visible, () => props.filesOpen, expanded], () => { void nextTick(focus) })
onBeforeUnmount(() => {
  disposed = true
  observer.disconnect()
  clearTimeout(resizeTimer)
  terminal.dispose()
})
</script>

<template>
  <section class="terminal">
    <header>
      <ShieldCheck :size="16" :class="{ offline: disconnected }" />
      <code class="truncate" :title="native ? target : target + ' · ' + fingerprint">{{ target }}</code>
      <button title="查找文本 (Ctrl+Shift+F)" aria-label="查找文本" :aria-pressed="searching" @click="toggleSearch"><Search :size="15" /></button>
      <button title="复制选区 (Ctrl+Shift+C)" aria-label="复制选区" @click="copy"><Copy :size="15" /></button>
      <button title="粘贴 (Ctrl+Shift+V)" aria-label="粘贴" :disabled="!!disconnected" @click="pasteClipboard"><ClipboardPaste :size="15" /></button>
      <button title="清屏" aria-label="清屏" @click="terminal.clear(); focus()"><Eraser :size="15" /></button>
      <button class="files-button" :aria-pressed="filesOpen" :disabled="!!disconnected" @click="emit('files')"><FolderOpen :size="16" />文件</button>
      <TerminalExpandButton v-if="!expanded" :expanded="false" @toggle="expanded = true" />
    </header>
    <div v-if="searching" class="find">
      <input ref="finder" v-model="query" placeholder="查找终端文本" aria-label="查找终端文本"
        @input="find(false, true)" @keydown.enter.prevent="find($event.shiftKey)" @keydown.esc="toggleSearch">
      <small v-if="noMatches">无匹配</small>
      <button title="上一个" aria-label="上一个" @click="find(true)"><ChevronUp :size="16" /></button>
      <button title="下一个" aria-label="下一个" @click="find()"><ChevronDown :size="16" /></button>
      <button title="关闭查找" aria-label="关闭查找" @click="toggleSearch"><X :size="15" /></button>
    </div>
    <div ref="screen" class="screen" @paste.capture.prevent.stop="paste($event.clipboardData?.getData('text/plain') ?? '')"></div>
    <footer>
      <template v-if="disconnected">
        <span class="truncate" :title="disconnected" role="status">{{ disconnected }}</span>
        <button @click="emit('reconnect')">重新连接</button>
      </template>
      <template v-else>
        <span :title="native ? '复用 Agent 加密 WebSocket 连接' : fingerprint">{{ native ? 'Agent · WSS' : 'SSH' }} · 已连接</span>
        <span>{{ dimensions }}</span>
        <button title="减小字号" aria-label="减小字号" :disabled="fontSize <= 10" @click="zoom(-1)"><Minus :size="13" /></button>
        {{ fontSize }}
        <button title="增大字号" aria-label="增大字号" :disabled="fontSize >= 28" @click="zoom(1)"><Plus :size="13" /></button>
      </template>
    </footer>
    <Modal v-if="pendingPaste" title="确认粘贴到远程终端" @close="pendingPaste = ''; focus()">
      <p>内容包含换行或转义字符，粘贴后可能立即执行。</p>
      <pre class="paste-preview">{{ pendingPaste }}</pre>
      <template #footer><div class="row-actions dialog-footer-actions">
        <el-button @click="pendingPaste = ''; focus()">取消</el-button>
        <el-button type="primary" @click="paste(pendingPaste, true)">确认粘贴</el-button>
      </div></template>
    </Modal>
  </section>
</template>

<style scoped lang="scss">
.terminal { background: #171b2d; color: #dce1ef; border-radius: 12px; display: flex; flex-direction: column; min-width: 0; overflow: hidden; }
header, footer, .find { display: flex; align-items: center; gap: 4px; font-size: 12px; padding: 7px 10px 7px 15px; background: #23283f; }
header > svg { color: #77e0ae; flex: none; &.offline { color: #afb5c6; } }
header code { margin: 0 auto 0 4px; }
header .files-button { margin-inline: 4px; background: #383e59; }
.terminal button { display: inline-flex; align-items: center; flex-shrink: 0; gap: 6px; padding: 7px; border-radius: 6px; color: inherit; background: transparent; border: 0; }
.terminal button:is(:hover, [aria-pressed=true]) { color: #fff; background: #484e6d; }
.terminal button:disabled { opacity: .4; cursor: default; }
.screen { flex: 1; min-height: 0; margin: 13px 5px 9px 14px; overflow: hidden; }
.screen :deep(.xterm-viewport) { background-color: #171b2d; scrollbar-color: #444963 #171b2d; scrollbar-width: thin; }
.find { background: #20253b; }
.find input { min-width: 0; flex: 1; color: white; background: transparent; border: 0; outline: 0; }
.find small { color: #f0ba84; }
footer { color: #b2bcd5; font-size: 11px; padding-block: 3px; gap: 6px; }
footer span:first-child { margin-right: auto; }
.paste-preview { background: var(--canvas); white-space: pre-wrap; overflow-wrap: anywhere; max-height: 35vh; overflow: auto; padding: 12px; border-radius: 8px; }
</style>

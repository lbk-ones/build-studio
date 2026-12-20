<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { Events } from '@wailsio/runtime'
import { ArrowDown, ArrowUp, ChevronLeft, ChevronRight, Copy, Download, Eye, EyeOff, File, Folder, FolderPlus,
  HardDrive, Home, Link2, Pencil, RefreshCw, Search, Trash2, Upload, X } from 'lucide-vue-next'
import Modal from './Modal.vue'
import { api, copyText, errorText, formatBytes, useStudio, type SSHEntry } from '../studio'
import { remoteDirectory, remotePathText } from '../remotePath'

const props = defineProps<{ id: string; standalone: boolean; fingerprint: string; host: string; native?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const store = useStudio()
const directory = ref('')
const address = ref('')
const hostFiles = ref(false)
const windows = ref(false)
const drives = computed(() => windows.value && directory.value === '/')
const rootLabel = computed(() => windows.value ? '查看所有磁盘' : '主机根目录')
const currentPath = computed(() => remotePathText(directory.value, windows.value))
const entries = shallowRef<SSHEntry[]>([])
const loading = ref(false)
const error = ref('')
const filter = ref('')
const hidden = ref(false)
const page = ref(1)
const pageSize = 100
const list = ref<HTMLElement>()
const collator = new Intl.Collator('zh-CN', { numeric: true })
const dates = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' })
const order = ref<'name' | 'modified' | 'size'>('name')
const descending = ref(false)
const columns = { name: '名称', size: '大小', modified: '修改时间' } as const
const ordered = computed(() => {
  const column = order.value
  const sign = descending.value ? -1 : 1
  return entries.value.slice().sort((a, b) => {
    if (a.directory !== b.directory) return a.directory ? -1 : 1
    const difference = column === 'name' ? 0 : a[column] - b[column]
    return sign * (difference || collator.compare(a.name, b.name))
  })
})
const filtered = computed(() => {
  const search = filter.value.trim().toLowerCase()
  return ordered.value.filter(entry => (hidden.value || !entry.name.startsWith('.')) && (!search || entry.name.toLowerCase().includes(search)))
})
const pages = computed(() => Math.ceil(filtered.value.length / pageSize))
const visible = computed(() => filtered.value.slice((page.value - 1) * pageSize, page.value * pageSize))
const parent = computed(() => directory.value.slice(0, directory.value.lastIndexOf('/')) || '/')
const titles = { mkdir: '新建目录', rename: '重命名', remove: '删除远程项目' }
const edit = ref<{ kind: keyof typeof titles; name: string; original: string }>()
const editError = ref('')
const saving = ref(false)
const transfer = ref<{ action: string; name: string; transferred: number; total: number; cancelling: boolean }>()
const busy = computed(() => loading.value || !!transfer.value || saving.value)
let unsubscribe: () => void
let disposed = false

function pathOf(name: string) {
  return directory.value === '/' ? '/' + name : directory.value + '/' + name
}

function navigate() {
  if (busy.value) return
  try {
    return load(remoteDirectory(address.value, directory.value, windows.value))
  } catch (reason) { error.value = errorText(reason) }
}

function sort(column: keyof typeof columns) {
  descending.value = order.value === column ? !descending.value : column !== 'name'
  order.value = column
}

watch([hidden, filter, order, descending], () => { page.value = 1 })
watch(visible, () => { if (list.value) list.value.scrollTop = 0 })

async function load(path: string) {
  if (loading.value || disposed) return
  error.value = ''
  loading.value = true
  try {
    const data = await api.SSHList(props.id, path || '.')
    if (disposed) return
    if (data.path !== directory.value) {
      filter.value = ''
      page.value = 1
    }
    hostFiles.value = !!data.hostFiles
    windows.value = !!data.windows
    directory.value = data.path
    address.value = currentPath.value
    entries.value = data.entries ?? []
    page.value = Math.min(page.value, pages.value || 1)
  } catch (reason) {
    address.value = currentPath.value
    error.value = errorText(reason)
  } finally {
    loading.value = false
  }
}

async function copyPath(path: string) {
  try {
    await copyText(remotePathText(path, windows.value))
    store.tell('已复制远程路径')
  } catch (reason) { error.value = errorText(reason) }
}

function startEdit(kind: keyof typeof titles, name = '') {
  editError.value = ''
  edit.value = { kind, original: name, name }
}

async function save() {
  if (!edit.value || busy.value) return
  const { kind, name, original } = edit.value
  if (kind === 'rename' && name === original) return
  if (kind !== 'remove' && (!name.trim() || name === '.' || name === '..' || /[\/\r\n\0]/.test(name))) {
    editError.value = '请输入有效名称，不能包含路径分隔符或换行'
    return
  }
  saving.value = true
  try {
    if (kind === 'mkdir') await api.SSHMkdir(props.id, pathOf(name))
    else if (kind === 'rename') await api.SSHRename(props.id, pathOf(original), pathOf(name))
    else await api.SSHRemove(props.id, pathOf(original))
    edit.value = undefined
    await load(directory.value)
  } catch (reason) {
    editError.value = errorText(reason)
  } finally {
    saving.value = false
  }
}

async function send(name = '') {
  if (busy.value) return
  error.value = ''
  const action = name ? '下载' : '上传'
  transfer.value = { action, name, total: 0, transferred: 0, cancelling: false }
  try {
    const ok = name ? await api.SSHDownload(props.id, pathOf(name)) : await api.SSHUpload(props.id, directory.value)
    if (!ok || disposed) return
    store.tell(action + '完成' + (transfer.value.name ? ' · ' + transfer.value.name : ''))
    if (!name) await load(directory.value)
  } catch (reason) {
    error.value = errorText(reason)
  } finally {
    transfer.value = undefined
  }
}

async function cancelTransfer() {
  const job = transfer.value
  if (!job) return
  job.cancelling = true
  try { await api.SSHCancelTransfer(props.id) }
  catch (reason) {
    job.cancelling = false
    error.value = errorText(reason)
  }
}

onMounted(() => {
  unsubscribe = Events.On('ssh:progress', ({ data }) => {
    if (data?.id !== props.id || !transfer.value) return
    transfer.value.name = data.name
    transfer.value.total = data.total
    transfer.value.transferred = data.transferred
  })
  void load('.')
})
onBeforeUnmount(() => {
  disposed = true
  unsubscribe()
})
</script>

<template>
  <section class="card sftp">
    <header>
      <strong class="truncate" :title="native ? host : host + ' · ' + fingerprint">{{ standalone ? host : '远程文件' }}</strong>
      <small :title="native ? '通过 Agent 加密连接管理文件' : undefined">{{ native ? 'WSS' : 'SFTP' }}</small>
      <button title="新建目录" aria-label="新建目录" :disabled="busy || !directory || drives" @click="startEdit('mkdir')"><FolderPlus :size="16" /></button>
      <button class="upload" :disabled="busy || !directory || drives" @click="send()"><Upload :size="15" />上传</button>
      <button v-if="!standalone" title="收起文件面板" aria-label="收起文件面板" @click="emit('close')"><X :size="16" /></button>
    </header>
    <form class="navigation-row" @submit.prevent="navigate">
      <button type="button" :title="native ? 'Agent 工作目录' : '主目录'" :aria-label="native ? 'Agent 工作目录' : '主目录'" :disabled="busy" @click="load('.')"><Home :size="15" /></button>
      <button v-if="hostFiles" type="button" :title="rootLabel" :aria-label="rootLabel" :disabled="busy || directory === '/'" @click="load('/')"><HardDrive :size="15" /></button>
      <button type="button" title="上级目录" aria-label="上级目录" :disabled="busy || !directory || directory === '/'" @click="load(parent)"><ArrowUp :size="16" /></button>
      <el-input v-model="address" size="small" aria-label="远程目录" :disabled="busy" placeholder="输入目录后回车"
        :title="currentPath" @blur="address = currentPath" @keydown.esc="address = currentPath" />
      <button type="button" title="复制当前目录" aria-label="复制当前目录" :disabled="!directory || drives" @click="copyPath(directory)"><Copy :size="14" /></button>
      <button type="button" title="刷新" aria-label="刷新" :disabled="busy" @click="load(directory)"><RefreshCw :size="14" /></button>
    </form>
    <div v-if="native && directory && !hostFiles" class="legacy">当前会话仅支持工作目录。请确认 Agent 已升级并重新连接。</div>
    <div class="filter-row">
      <el-input v-model="filter" size="small" :prefix-icon="Search" clearable placeholder="筛选当前目录" />
      <button :aria-pressed="hidden" @click="hidden = !hidden"><component :is="hidden ? Eye : EyeOff" :size="14" />隐藏文件</button>
    </div>
    <div v-if="error" class="issue" role="alert">
      <span>{{ error }}</span>
      <button aria-label="关闭提示" @click="error = ''"><X :size="14" /></button>
    </div>
    <div v-if="transfer" class="transfer">
      <div role="status">
        <span class="truncate">{{ transfer.action }} {{ transfer.name }}</span>
        <small>{{ formatBytes(transfer.transferred) }}{{ transfer.total ? ' / ' + formatBytes(transfer.total) : '' }}</small>
        <button :disabled="transfer.cancelling" @click="cancelTransfer">{{ transfer.cancelling ? '取消中' : '取消' }}</button>
      </div>
      <progress :value="transfer.total ? transfer.transferred : undefined" :max="transfer.total || 1"></progress>
    </div>
    <div class="file-row headings">
      <button v-for="(text, key) in columns" :key="key" :class="key" @click="sort(key)">
        {{ text }}<component v-if="order === key" :is="descending ? ArrowDown : ArrowUp" :size="12" />
      </button>
      <span class="mode">权限</span>
      <span>操作</span>
    </div>
    <div ref="list" class="listing">
      <div v-if="loading || !visible.length" class="empty-state compact" role="status">
        <p>{{ loading ? '正在读取目录…' : !directory ? '目录不可用' : !entries.length ? '空目录' : '没有符合条件的项目' }}</p>
      </div>
      <div v-for="entry in visible" v-else :key="entry.name" class="file-row">
        <div class="name" :title="drives ? entry.name : [entry.name, entry.mode, dates.format(entry.modified)].join(' · ')">
          <component :is="drives ? HardDrive : entry.link ? Link2 : entry.directory ? Folder : File" :size="15" :class="{ folder: entry.directory && !drives }" />
          <button v-if="entry.directory || entry.link" :disabled="busy" @click="load(pathOf(entry.name))">
            <bdi class="truncate">{{ entry.name }}</bdi>
          </button>
          <bdi v-else class="truncate">{{ entry.name }}</bdi>
        </div>
        <span class="size">{{ entry.directory ? '—' : formatBytes(entry.size) }}</span>
        <span class="modified">{{ drives ? '—' : dates.format(entry.modified) }}</span>
        <code class="mode">{{ entry.mode }}</code>
        <div class="file-actions">
          <button v-if="!entry.directory" title="下载文件" aria-label="下载文件" :disabled="busy" @click="send(entry.name)"><Download :size="14" /></button>
          <button title="复制路径" aria-label="复制路径" @click="copyPath(pathOf(entry.name))"><Copy :size="13" /></button>
          <button v-if="!drives" title="重命名" aria-label="重命名" :disabled="busy" @click="startEdit('rename', entry.name)"><Pencil :size="13" /></button>
          <button v-if="!drives" class="remove" title="删除" aria-label="删除" :disabled="busy" @click="startEdit('remove', entry.name)"><Trash2 :size="13" /></button>
        </div>
      </div>
    </div>
    <footer>
      <span>{{ filtered.length }} 项</span>
      <template v-if="pages > 1">
        <button title="上一页" aria-label="上一页" :disabled="page <= 1" @click="page--"><ChevronLeft :size="15" /></button>
        {{ page }} / {{ pages }}
        <button title="下一页" aria-label="下一页" :disabled="page >= pages" @click="page++"><ChevronRight :size="15" /></button>
      </template>
    </footer>
    <Modal v-if="edit" :title="titles[edit.kind]" :busy="saving" @close="edit = undefined">
      <form class="edit-remote" @submit.prevent="save">
        <p v-if="edit.kind === 'remove'">永久删除以下文件、链接或空目录？此操作无法撤销。</p>
        <code>{{ host }} · {{ edit.original ? remotePathText(pathOf(edit.original), windows) : currentPath }}</code>
        <el-input v-if="edit.kind !== 'remove'" v-model="edit.name" autofocus :disabled="saving" placeholder="输入名称" />
        <div v-if="editError" role="alert" class="inline-error">{{ editError }}</div>
      </form>
      <template #footer><div class="row-actions dialog-footer-actions">
        <el-button :disabled="saving" @click="edit = undefined">取消</el-button>
        <el-button :type="edit.kind === 'remove' ? 'danger' : 'primary'" :loading="saving"
          :disabled="edit.kind === 'rename' && edit.name === edit.original" @click="save">{{ edit.kind === 'remove' ? '删除' : '保存' }}</el-button>
      </div></template>
    </Modal>
  </section>
</template>

<style scoped lang="scss">
.sftp { display: flex; flex-direction: column; overflow: hidden; font-size: 12px; container-type: inline-size; }
header, footer, .navigation-row, .filter-row, .name, .file-actions, .transfer > div, .issue { display: flex; gap: 4px; align-items: center; }
header { padding: 8px 10px 8px 14px; border-bottom: 1px solid var(--line); }
header strong { font-size: 13px; }
header small { background: #e4f6ee; color: #177454; padding: 3px 6px; border-radius: 5px; margin: 0 auto 0 4px; font-weight: 650; }
.sftp button {
  display: inline-flex; align-items: center; justify-content: center; gap: 5px; padding: 6px;
  background: transparent; border: 0; color: var(--muted); border-radius: 5px; flex: none;
  &:is(:hover, [aria-pressed=true], .upload) { background: #efebff; color: var(--accent-dark); }
  &:disabled { cursor: default; opacity: .45; }
  &.remove:hover { background: #fcecef; color: #a8223b; }
}
.navigation-row, .filter-row { padding: 9px 9px 0; }
.legacy { color: var(--muted); padding: 6px 12px 0; }
.filter-row { gap: 8px; padding: 6px 11px 9px; }
.navigation-row :deep(input) { font-family: "Cascadia Mono", Consolas, monospace; }
.issue { justify-content: space-between; padding: 6px 12px; background: #fcecef; color: #a8223b; }
.issue span { overflow-wrap: anywhere; max-height: 4em; overflow: auto; }
.transfer { padding: 0 12px 6px; }
.transfer span { margin-right: auto; }
.transfer small { white-space: nowrap; }
progress { accent-color: var(--accent); width: 100%; height: 6px; }
.listing { flex: 1; overflow: auto; min-height: 0; scrollbar-width: thin; }
.file-row {
  display: grid; align-items: center; column-gap: 8px; min-height: 36px;
  grid-template-columns: minmax(0, 1fr) 74px 130px 90px 100px;
  border-bottom: 1px solid var(--line); padding: 0 8px 0 13px;
  color: var(--muted); font-size: 11px;
  &:hover { background: #f9f8ff; }
  button { padding: 5px; }
  .size { justify-self: end; white-space: nowrap; }
}
.file-row.headings {
  min-height: 30px; background: var(--canvas); flex-shrink: 0;
  button { justify-content: flex-start; padding: 0; font-size: 11px; color: inherit; }
  span:last-child { text-align: right; padding-right: 8px; }
}
.file-row .name {
  color: var(--text); font-size: 12px; gap: 7px;
  svg { flex: none; color: #8590ab; }
  svg.folder { color: #d18b30; fill: #ffda86; }
  button { min-width: 0; flex: 0 1 auto; padding: 0; color: var(--accent-dark); &:hover { text-decoration: underline; } }
}
.file-actions { gap: 1px; justify-content: flex-end; }
footer { border-top: 1px solid var(--line); min-height: 34px; padding: 0 10px 0 14px; font-size: 11px; color: var(--muted); }
footer span { margin-right: auto; }
.edit-remote { display: grid; gap: 14px; overflow-wrap: anywhere; }
@container (width < 675px) {
  .file-row { grid-template-columns: minmax(0, 1fr) 74px 130px 100px; }
  .file-row .mode { display: none; }
}
@container (width < 520px) {
  .file-row { grid-template-columns: minmax(0, 1fr) 65px 100px; }
  .file-row .modified { display: none; }
}
</style>

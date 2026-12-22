<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
import {
  Check, ChevronLeft, ChevronRight, Copy, DatabaseZap, FileCode2, Folder, FolderOpen, ListTree, LoaderCircle, Code2,
  FoldVertical, LocateFixed, MousePointer2, RefreshCw, Search, SquareSigma, Table2, TableProperties, View, X,
} from 'lucide-vue-next'
import { copyText, errorText } from '../studio'
import { ElDropdown, ElDropdownItem, ElDropdownMenu } from 'element-plus'
import type { DBObject, Request, Response } from './api'
import { baseTable, dialect, objectKey, qualified, sqlEngine, tableSQL, viewKind } from './dialect'
import type { Detail, Session } from './workspace'
import { browserScope, objectFolders, relationFolder } from './objectFolders'
import ScopePicker from './ScopePicker.vue'
import TableDesigner from './TableDesigner.vue'

const props = defineProps<{
  session: Session
  revision: number
  request: (req: Request) => Promise<Response>
  disabled: boolean
  busy: boolean
  canLocate?: boolean
}>()
const emit = defineEmits<{
  update: [tables: DBObject[]]
  locate: []
  preview: [table: DBObject]
  open: [table: DBObject, detail: Detail | 'data']
  query: [sql: string]
  insert: [text: string]
  refresh: []
  refreshFolder: [kind: string]
  mock: [table: DBObject]
  tableMenu: [event: MouseEvent | KeyboardEvent, table: DBObject]
  error: [message: string]
}>()
const engine = sqlEngine(props.session.profile, props.session.connection.compatibility)
const { namespace } = dialect(engine)
const hasCatalog = namespace !== 'schema'
const hasSchema = namespace !== 'catalog'
const catalog = ref(props.session.connection.catalog || (engine === 'sqlite' ? 'main' : ''))
const schema = ref(props.session.connection.schema || '')
const folders = reactive(objectFolders(engine).map(folder => ({
  ...folder, open: folder.kind === 'TABLE', loading: false, loaded: false, problem: '',
  entries: [] as DBObject[], offset: 0, previous: [] as number[], more: false,
})))
type FolderState = typeof folders[number]
const list = ref<HTMLElement>()
const selected = shallowRef<DBObject>()
let selectionSerial = 0
function select(table: DBObject) {
  selectionSerial++
  selected.value = table
}
const hover = shallowRef<{ item: DBObject, left: number, top: number }>()
function preview(event: Event, item: DBObject) {
  const box = (event.currentTarget as HTMLElement).getBoundingClientRect()
  hover.value = {
    item, left: Math.max(8, Math.min(box.right + 8, window.innerWidth - 330)),
    top: Math.max(8, Math.min(box.top, window.innerHeight - 144)),
  }
}
const isRelation = computed(() => folders.some(f => f.relation && selected.value && f.entries.includes(selected.value)))
const search = ref('')
const exactName = ref('')
const loading = computed(() => folders.some(f => f.loading))
const canCollapse = computed(() => folders.some(f => f.open))
const designing = ref(false)
const pageSize = 100
const hints = new Map<string, DBObject>()
const copied = ref(false)
let serial = 0
const completions = new Map<string, Promise<DBObject[]>>()
let searchTimer: ReturnType<typeof setTimeout>
let copyTimer: ReturnType<typeof setTimeout>
const titles = { data: '表数据', columns: '表结构', ddl: 'DDL' } as const
const title = computed(() => [catalog.value, schema.value].filter(Boolean).join(' / ') || '默认命名空间')
const sqlName = computed(() => selected.value ? qualified(engine, selected.value) : '')
const defaultName = computed(() => {
  const { catalog, schema } = props.session.connection
  return [catalog, schema].filter(Boolean).join(' / ') || '由驱动决定'
})
const differentScope = computed(() => {
  const info = props.session.connection
  return (hasCatalog && !!catalog.value && catalog.value !== info.catalog) ||
    (hasSchema && !!schema.value && schema.value !== info.schema)
})

function publishHints(objects: DBObject[]) {
  // Filtering the explorer must not remove previously available completions.
  for (const table of objects) {
    const key = objectKey(table)
    hints.delete(key)
    hints.set(key, table.comment?.length > 512 ? { ...table, comment: table.comment.slice(0, 512) } : table)
  }
  while (hints.size > 600) hints.delete(hints.keys().next().value!)
  emit('update', [...hints.values()])
}

// Object pages are intentionally small. Complete names outside the current
// page via a bounded server-side search rather than fetching the whole catalog.
async function lookup(path: string[], exact = false) {
  if (props.busy || !path.length) return []
  const search = path.at(-1)!
  const owner = path.at(-2)
  const request = {
    action: 'tables', search, table: exact ? search : undefined, limit: 80,
    catalog: (hasCatalog && (hasSchema ? path.at(-3) : owner)) || catalog.value,
    schema: (hasSchema && owner) || schema.value,
  }
  const key = JSON.stringify(request)
  if (completions.has(key)) return completions.get(key)!
  if (completions.size >= 32) completions.delete(completions.keys().next().value!)
  const pending = props.request(request).then(result => result.objects).catch(() => {
    completions.delete(key)
    return []
  })
  completions.set(key, pending)
  return pending
}
defineExpose({ lookup, locate })

async function load(folder: FolderState, start = 0) {
  if (props.busy || folder.loading) return
  const token = serial
  folder.loading = true
  folder.problem = ''
  try {
    const response = await props.request({
      action: folder.relation ? 'tables' : 'objects', objectType: folder.kind,
      catalog: catalog.value, schema: schema.value, limit: pageSize, offset: start,
      search: folder.relation && exactName.value ? '' : search.value.trim(),
      table: (folder.relation && exactName.value) || undefined,
    })
    if (token !== serial) return
    if (selected.value && folder.entries.includes(selected.value)) selected.value = undefined
    if (!start) folder.previous = []
    else if (start > folder.offset) folder.previous.push(folder.offset)
    else folder.previous.pop()
    folder.offset = start
    folder.more = response.more
    folder.entries = response.objects
    folder.loaded = true
    if (folder.relation) publishHints(folder.entries)
  } catch (error) {
    if (token === serial) folder.problem = errorText(error)
  } finally {
    if (token === serial) folder.loading = false
  }
}
async function loadOpen() {
  const token = serial
  for (const folder of folders) {
    if (token !== serial || props.busy) return
    if (folder.open && !folder.loaded && !folder.loading && !folder.problem) await load(folder)
  }
}
function toggle(folder: FolderState) {
  folder.open = !folder.open
  if (folder.open && !folder.loaded) void load(folder)
}
function collapseAll() {
  // Supersede pending location requests without discarding folder pages or SQL hints.
  selectionSerial++
  hover.value = undefined
  for (const folder of folders) folder.open = false
  if (list.value) list.value.scrollTop = 0
}
async function reloadFolder(folder: FolderState) {
  if (props.busy || folder.loading) return
  const revision = serial
  hover.value = undefined
  folder.open = true
  if (folder.relation) {
    completions.clear()
    for (const [key, item] of hints) {
      if (item.type === folder.kind || (folder.kind === 'TABLE' && baseTable(item))) hints.delete(key)
    }
    emit('update', [...hints.values()])
  }
  await load(folder)
  if (revision === serial && !folder.problem) emit('refreshFolder', folder.kind)
}
function resetFolders() {
  serial++
  hover.value = undefined
  selected.value = undefined
  for (const folder of folders) {
    folder.entries = []
    folder.previous = []
    folder.offset = 0
    folder.more = folder.loading = folder.loaded = false
    folder.problem = ''
  }
}
function resetScope(catalogChanged = false) {
  clearTimeout(searchTimer)
  if (catalogChanged) schema.value = ''
  resetFolders()
  hints.clear()
  completions.clear()
  emit('update', [])
}
function refreshScope(catalogChanged = false) {
  resetScope(catalogChanged)
  void loadOpen()
}
async function locate(table: DBObject) {
  if (props.disabled || props.busy) return false
  const kind = relationFolder(table)
  const folder = folders.find(f => f.kind === kind && f.relation)
  if (!folder || !table.name) {
    emit('error', '找不到该对象的目录')
    return false
  }
  const scope = browserScope(engine, table, props.session.connection)
  const changed = scope.catalog !== catalog.value || scope.schema !== schema.value
  if (changed) {
    catalog.value = scope.catalog
    schema.value = scope.schema
    search.value = ''
    resetScope()
    for (const f of folders) f.open = f === folder
  }
  hover.value = undefined
  folder.open = true
  // A later click or another locate can supersede this request even if
  // the catalog and schema didn't change.
  const selection = ++selectionSerial
  const loadTarget = async () => {
    const token = serial
    await load(folder)
    return token === serial && selection === selectionSerial && folder.open && !folder.problem
  }
  const find = () => folder.entries.find(item => item.name === table.name &&
    (!hasCatalog || !table.catalog || item.catalog === table.catalog) &&
    (!hasSchema || !table.schema || item.schema === table.schema))
  // Preserve the current page when possible. A distant match uses one
  // exact-name request, never a walk through every page of a large schema.
  if (!folder.loaded && !folder.loading && !search.value) {
    if (!await loadTarget()) return false
  }
  if (folder.loading || !find()) {
    clearTimeout(searchTimer)
    resetFolders()
    exactName.value = table.name
    search.value = table.name
    for (const f of folders) f.open = f === folder
    if (!await loadTarget()) return false
  }
  const match = find()
  if (!match) {
    emit('error', '未找到对象 ' + qualified(engine, table) + '，请检查名称和访问权限')
    return false
  }
  selected.value = match
  await nextTick()
  if (selection !== selectionSerial || selected.value !== match) return false
  list.value?.querySelector('.object-row[aria-selected="true"]')?.scrollIntoView({ block: 'center', inline: 'nearest' })
  return true
}
function activate(table: DBObject, target: keyof typeof titles) {
  if (props.disabled) return
  select(table)
  emit('open', table, target)
}
function selectItem(event: MouseEvent, folder: FolderState, table: DBObject) {
  select(table)
  if (event.altKey && event.detail <= 1 && folder.relation && !props.disabled && !props.busy)
    emit('preview', table)
}
function tableMenu(event: MouseEvent | KeyboardEvent, folder: FolderState, table: DBObject) {
  if (!folder.relation) return
  event.preventDefault()
  if (props.disabled) return
  hover.value = undefined
  select(table)
  emit('tableMenu', event, table)
}
async function copyName() {
  try {
    await copyText(sqlName.value)
    copied.value = true
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => { copied.value = false }, 1400)
  } catch (error) { emit('error', errorText(error)) }
}
function selectRelative(event: KeyboardEvent, folder: FolderState, index: number) {
  const next = index + (event.key === 'ArrowDown' ? 1 : -1)
  if (!folder.entries[next]) return
  select(folder.entries[next])
  const el = event.currentTarget as HTMLElement
  ;(el.parentElement?.children[next] as HTMLElement)?.focus()
}

watch(search, () => {
  if (exactName.value && exactName.value === search.value) return
  exactName.value = ''
  clearTimeout(searchTimer)
  resetFolders()
  if (search.value.trim()) for (const folder of folders) if (folder.relation) folder.open = true
  searchTimer = setTimeout(loadOpen, 260)
}, { flush: 'sync' })
watch(() => props.session.connection, () => {
  catalog.value = props.session.connection.catalog || (engine === 'sqlite' ? 'main' : '')
  schema.value = props.session.connection.schema || ''
  search.value = ''
})
watch(() => props.revision, () => refreshScope(), { immediate: true })
watch(() => props.busy, busy => { if (!busy) void loadOpen() })
onBeforeUnmount(() => { serial++; clearTimeout(searchTimer); clearTimeout(copyTimer) })
</script>

<template>
  <aside class="db-objects" aria-label="对象浏览器">
    <div class="object-top">
      <div class="object-head">
        <ListTree :size="15" /><b class="truncate">对象浏览器</b>
        <button title="折叠所有文件夹" aria-label="折叠所有文件夹" class="db-btn"
          :disabled="!canCollapse" @click="collapseAll"><FoldVertical :size="14" /></button>
        <button title="定位当前结果表" aria-label="定位当前结果表" class="db-btn"
          :disabled="!canLocate || disabled || busy" @click="emit('locate')"><LocateFixed :size="14" /></button>
        <button v-if="!session.connection.readOnly && !session.profile.readOnly" title="新建表，生成 SQL 预览" aria-label="新建表" class="db-btn" :disabled="disabled" @click="designing = true">
          <TableProperties :size="14" />
        </button>
        <button title="刷新对象和结构缓存" aria-label="刷新对象" class="db-btn" :disabled="busy || loading" @click="emit('refresh')">
          <LoaderCircle v-if="loading" class="db-spin" :size="14" /><RefreshCw v-else :size="14" />
        </button>
      </div>
      <div class="namespace" :title="'仅切换对象范围。SQL 默认使用 ' + defaultName">
        <ScopePicker v-if="hasCatalog" v-model="catalog" action="catalogs" :request="request"
          :revision="revision" :disabled="busy || loading" @change="refreshScope(true)" />
        <ScopePicker v-if="hasSchema" v-model="schema" action="schemas" :catalog="catalog" :request="request"
          :revision="revision" :disabled="busy || loading" @change="refreshScope()" />
        <small v-if="differentScope" class="scope-note">未限定的 SQL 表名仍使用 {{ defaultName }}</small>
      </div>
      <label class="db-search"><Search :size="13" />
        <small v-if="exactName">精确</small>
        <input v-model="search" aria-label="搜索对象" placeholder="搜索对象，展开分类查看" :disabled="disabled" @keydown.enter="loadOpen" />
        <button v-if="search" class="db-btn" aria-label="清空搜索" @click="search = ''"><X :size="12" /></button>
      </label>
    </div>
    <div ref="list" class="object-list" :aria-label="title" :aria-busy="loading" @scroll="hover = undefined" @keydown.esc="hover = undefined">
      <section v-for="folder in folders" :key="folder.kind">
        <el-dropdown class="folder-menu" trigger="contextmenu" placement="bottom-start" :tabindex="-1">
          <!-- The menu sets aria-expanded on its trigger. The folder has its own independent open state. -->
          <div class="folder-trigger">
            <button class="folder" :aria-expanded="folder.open" title="单击展开或收起，右键刷新此目录" @click="toggle(folder)">
              <ChevronRight :size="13" class="caret" /><component :is="folder.open ? FolderOpen : Folder" :size="15" />
              {{ folder.label }}
              <LoaderCircle v-if="folder.loading" class="db-spin" :size="12" />
              <small v-else-if="folder.loaded">{{ folder.offset + folder.entries.length }}{{ folder.more ? '+' : '' }}</small>
            </button>
          </div>
          <template #dropdown>
            <el-dropdown-menu>
              <el-dropdown-item :disabled="busy || folder.loading" @click="reloadFolder(folder)">
                <RefreshCw :size="14" /> 刷新「{{ folder.label }}」
              </el-dropdown-item>
            </el-dropdown-menu>
          </template>
        </el-dropdown>
        <template v-if="folder.open">
          <div v-if="folder.problem" class="browser-error" role="alert">{{ folder.problem }}
            <button class="db-btn" :disabled="busy" @click="load(folder)">重试</button>
          </div>
          <div role="listbox" :aria-label="folder.label">
            <div v-for="(item, i) in folder.entries" :key="objectKey(item) + i" class="object-row" role="option"
              :aria-label="[item.name, item.comment].filter(Boolean).join(' · ')"
              @mouseenter="preview($event, item)" @mouseleave="hover = undefined"
              @focus.self="preview($event, item)" @blur.capture="hover = undefined" @pointerdown="hover = undefined"
              :tabindex="selected === item || (i === 0 && (!selected || !folder.entries.includes(selected))) ? 0 : -1"
              :aria-selected="selected === item" @click="selectItem($event, folder, item)"
              :aria-haspopup="folder.relation ? 'menu' : undefined"
              @contextmenu="tableMenu($event, folder, item)" @keydown.shift.f10="tableMenu($event, folder, item)"
              @dblclick="folder.relation ? !$event.altKey && activate(item, 'data') : emit('insert', item.name)"
              @keydown.enter.self="folder.relation ? activate(item, 'data') : emit('insert', item.name)"
              @keydown.up.self.prevent="selectRelative($event, folder, i)" @keydown.down.self.prevent="selectRelative($event, folder, i)">
              <Code2 v-if="!folder.relation" :size="14" class="code-icon" />
              <View v-else-if="viewKind(item)" :size="14" class="view-icon" />
              <Table2 v-else :size="14" class="table-icon" />
              <span class="truncate">{{ item.name }}<small v-if="!schema && item.schema"> · {{ item.schema }}</small>
                <small v-if="!folder.relation && item.comment && item.comment !== item.name"> · {{ item.comment }}</small>
              </span>
              <template v-if="folder.relation">
                <button class="db-btn quick" :disabled="disabled" title="查看结构" :aria-label="item.name + ' 表结构'" @dblclick.stop @click.stop="activate(item, 'columns')"><ListTree :size="13" /></button>
                <button class="db-btn quick" :disabled="disabled" title="浏览数据" :aria-label="item.name + ' 数据'" @dblclick.stop @click.stop="activate(item, 'data')"><ChevronRight :size="14" /></button>
              </template>
            </div>
          </div>
          <p v-if="!folder.entries.length && !folder.problem" class="browser-empty">{{ !folder.loaded ? (folder.loading ? '正在加载…' : '等待读取…') : '暂无匹配对象' }}</p>
          <div v-if="folder.offset || folder.more" class="objects-count">
            <span>{{ folder.offset + 1 }} – {{ folder.offset + folder.entries.length }}{{ folder.more ? '+' : '' }}</span>
            <button class="db-btn" :disabled="!folder.offset || folder.loading || busy" aria-label="上一页对象" @click="load(folder, folder.previous.at(-1))"><ChevronLeft :size="13" /></button>
            <button class="db-btn" :disabled="!folder.more || folder.loading || busy" aria-label="下一页对象" @click="load(folder, folder.offset + folder.entries.length)"><ChevronRight :size="13" /></button>
          </div>
        </template>
      </section>
    </div>
    <div v-if="hover" role="tooltip" class="object-preview" :style="{ left: hover.left + 'px', top: hover.top + 'px' }">
      <strong>{{ hover.item.comment?.trim() || hover.item.name }}</strong>
      <small>{{ hover.item.type }} · {{ qualified(engine, hover.item) }}</small>
    </div>
    <div v-if="selected" class="selected-object">
      <div class="object-identity">
        <b class="truncate" :title="sqlName">{{ selected.name }}</b>
        <button v-if="baseTable(selected) && !session.connection.readOnly && !session.profile.readOnly" class="db-btn"
          :disabled="busy" title="插入 Mock 数据" aria-label="为选中表生成模拟数据" @click="emit('mock', selected)"><DatabaseZap :size="14" /></button>
        <button class="db-btn" title="复制限定名称" aria-label="复制限定名称" @click="copyName"><Check v-if="copied" :size="13" /><Copy v-else :size="13" /></button>
        <button class="db-btn" title="插入到 SQL 编辑器" aria-label="插入对象名" @click="emit('insert', selected.name)"><MousePointer2 :size="13" /></button>
        <button v-if="isRelation" class="db-btn" title="生成 SELECT" aria-label="生成查询" @click="emit('query', tableSQL(engine, selected))"><FileCode2 :size="13" /></button>
        <button v-if="isRelation" class="db-btn" title="生成 COUNT" aria-label="统计行数" @click="emit('query', 'SELECT COUNT(*) FROM ' + sqlName)"><SquareSigma :size="13" /></button>
      </div>
      <small class="truncate" :title="selected.comment">{{ [viewKind(selected) || selected.type, selected.comment].filter(Boolean).join(' · ') }}</small>
      <div v-if="isRelation" class="object-actions">
        <button v-for="(label, key) in titles" :key="key" class="db-btn" :disabled="disabled" @click="activate(selected, key)">{{ label }}</button>
      </div>
    </div>
    <small v-else class="object-tip">双击浏览数据，Alt + 单击快速预览</small>
    <TableDesigner v-if="designing" :engine="engine" :catalog="catalog" :schema="schema" @close="designing = false"
      @sql="text => { designing = false; emit('query', text) }" />
  </aside>
</template>

<style scoped>
.db-objects { min-width: 0; min-height: 0; display: flex; flex-direction: column; background: #fbfcff; }
.object-top { padding: 4px 10px 10px; display: grid; gap: 7px; }
.object-head, .object-row, .objects-count, .object-identity { display: flex; align-items: center; gap: 6px; }
.object-head { height: 30px; gap: 2px; color: #454b68; }
.object-head b { margin-left: 4px; }
.object-head .db-btn { width: 24px; padding: 0; }
.object-head b, .object-identity b, .objects-count span { flex: 1; min-width: 0; }
.namespace { display: grid; gap: 5px; }
.scope-note { font-size: 11px; color: #8a621a; line-height: 1.4; overflow-wrap: anywhere; }
.namespace :deep(.ep-select__wrapper) { min-height: 28px; }
.object-list { flex: 1; overflow-y: auto; padding: 2px 6px; min-height: 60px; border-top: 1px solid var(--line); }
.folder { display: flex; align-items: center; gap: 6px; width: 100%; border: 0; border-radius: 5px; background: transparent; color: #454b68; padding: 0 7px; height: 29px; font-weight: 600; }
.folder:hover { background: #eff1f9; }
.folder-menu, .folder-trigger { display: flex; width: 100%; font-size: inherit; }
.folder svg { color: #8376cf; }
.folder .caret { color: #7c86a2; }
.folder[aria-expanded=true] .caret { transform: rotate(90deg); }
.folder small { font-weight: 500; margin-left: auto; }
.code-icon { color: #956039; }
.object-row { padding: 0 3px 0 27px; height: 28px; border-radius: 5px; cursor: pointer; outline-offset: -2px; gap: 3px; }
.object-row:hover { background: #eff1f9; }
.object-row[aria-selected=true] { color: #4b3db3; background: #eae7fd; box-shadow: inset 3px 0 var(--accent); font-weight: 600; }
.object-row span { flex: 1; padding-left: 4px; }
.object-preview { position: fixed; z-index: 20; pointer-events: none; max-width: min(320px, 92vw); padding: 9px 12px; color: #383758;
  background: white; border: 1px solid #dcdfef; border-radius: 7px; box-shadow: 0 4px 18px #27304d20; line-height: 1.55; overflow-wrap: anywhere; }
.object-preview strong, .object-preview small { display: -webkit-box; -webkit-box-orient: vertical; overflow: hidden; }
.object-preview strong { white-space: pre-line; font-weight: 600; -webkit-line-clamp: 4; }
.object-preview small { margin-top: 3px; -webkit-line-clamp: 2; color: var(--muted); font: 11px/1.5 Consolas, monospace; }
.table-icon { color: #397cb7; }
.view-icon { color: #27866f; }
.object-row:not(:hover, :focus-within, [aria-selected=true]) .quick { display: none; }
.objects-count { padding: 2px 8px 2px 12px; font-size: 11px; color: var(--muted); }
.objects-count, .selected-object, .object-tip { border-top: 1px solid var(--line); }
.selected-object { padding: 7px 10px 10px; }
.object-identity { gap: 1px; }
.selected-object small { display: block; margin-top: 2px; }
.object-actions { display: flex; gap: 4px; margin-top: 7px; }
.object-actions .db-btn { flex: 1; border: 1px solid #dce0ee; background: white; }
.object-actions .db-btn:hover { background: #efedff; }
.object-tip { padding: 10px; text-align: center; font-size: 11px; }
.browser-empty, .browser-error { padding: 13px 8px; font-size: 12px; text-align: center; color: var(--muted); }
.browser-error { color: #9c2942; max-height: 96px; overflow: auto; overflow-wrap: anywhere; }
</style>

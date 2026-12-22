<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
import {
  Check, ChevronLeft, ChevronRight, Copy, DatabaseZap, FileCode2, Folder, FolderOpen, ListTree, LoaderCircle, Code2,
  FoldVertical, Info, LocateFixed, MousePointer2, RefreshCw, Search, Server, SquareSigma, Table2, TableProperties, View, X,
} from 'lucide-vue-next'
import { copyText, errorText } from '../studio'
import { ElDropdown, ElDropdownItem, ElDropdownMenu } from 'element-plus'
import type { DBObject, Request, Response } from './api'
import { baseTable, objectKey, qualified, sqlEngine, tableSQL, viewKind } from './dialect'
import type { Detail, Session } from './workspace'
import { browserScope, lookupScope, objectFolders, relationFolder } from './objectFolders'
import { capabilities, catalogObject, changeLevel, contextFor, namespacePath, type CatalogObject, type Scope } from './metadata'
import ObjectMembers from './ObjectMembers.vue'
import NamespaceBranch from './NamespaceBranch.vue'
import ScopePicker from './ScopePicker.vue'
import { scopeSelection } from './scopeSelection'
import { scrollStrip } from './scrollStrip'
import TableDesigner from './TableDesigner.vue'

const props = defineProps<{
  session: Session
  revision: number
  request: (req: Request) => Promise<Response>
  loadDescription: (table: DBObject, force?: boolean) => Promise<Response>
  descriptionFor: (table: DBObject) => Response | undefined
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
  refreshFolder: [kind: string, scope: Scope]
  mock: [table: DBObject]
  tableMenu: [event: MouseEvent | KeyboardEvent, table: DBObject]
  error: [message: string]
}>()
const engine = sqlEngine(props.session.profile, props.session.connection.compatibility)
const catalog = computed(() => capabilities(engine, props.session.connection.metadata, props.session.profile.database))
const levels = computed(() => catalog.value.namespaces)
const defaults = () => contextFor(engine, props.session.connection)
const selection = computed(() => scopeSelection(props.session.profile, engine, levels.value, defaults()))
// The active branch supplies completion and the new-table target. Each
// displayed branch keeps its own pages, including when another one is added.
const scope = ref(defaults())
const scopes = ref<Scope[]>([scope.value])
const primaryIndex = computed(() => levels.value.findIndex(level => level.selectable && level.field))
const primary = computed(() => levels.value[primaryIndex.value])
const scopeLabel = computed(() => primary.value?.kind === 'SCHEMA' ? '模式' : primary.value?.kind === 'CATALOG' ? '目录' : '数据库')
const nameOf = (value: Scope) => primary.value?.field ? value[primary.value.field] : ''
const chosen = computed(() => scopes.value.map(nameOf).filter(Boolean))
function nodesFor(value: Scope) {
  return namespacePath(levels.value, value).map((level, index) => ({
    ...level, index, id: JSON.stringify([index, level.kind, level.id]),
    // The first selectable level is managed by the connection's multi-picker.
    selectable: level.selectable && index !== primaryIndex.value,
  })).filter(level => level.name || level.selectable || level.index === primaryIndex.value)
}
const connectionName = computed(() => props.session.profile.name || props.session.connection.product || engine)
const rootOpen = ref(true)
const collapsed = reactive(new Set<string>())
function revealPath(target?: Scope) {
  rootOpen.value = true
  if (target) {
    scope.value = target
    for (const node of nodesFor(target)) collapsed.delete(node.id)
  } else collapsed.clear()
}
function toggleLevel(id: string) {
  if (collapsed.delete(id)) void loadOpen()
  else {
    selectionSerial++
    hover.value = undefined
    collapsed.add(id)
  }
}
function toggleRoot() {
  rootOpen.value = !rootOpen.value
  hover.value = undefined
  if (rootOpen.value) void loadOpen()
  else selectionSerial++
}
function createFolders(owner?: Scope) {
  return objectFolders(engine, props.session.connection.metadata).filter(folder => owner ? !folder.global : folder.global).map(folder => ({
    ...folder, owner, open: folder.kind === 'TABLE', loading: false, loaded: false, problem: '',
    entries: [] as CatalogObject[], offset: 0, end: 0, previous: [] as number[], more: false, exact: '', requestId: 0,
  }))
}
const folders = reactive<ReturnType<typeof createFolders>>([])
type FolderState = typeof folders[number]
const groups = computed(() => {
  const shared = (index: number) => primaryIndex.value < 0 || index < primaryIndex.value
  const byOwner = new Map<Scope | undefined, FolderState[]>()
  for (const folder of folders) {
    const items = byOwner.get(folder.owner)
    if (items) items.push(folder)
    else byOwner.set(folder.owner, [folder])
  }
  const locals = scopes.value.map(owner => ({
    id: JSON.stringify([owner.catalog, owner.schema]), owner,
    nodes: nodesFor(owner).filter(n => !shared(n.index)),
    folders: byOwner.get(owner) ?? [],
  }))
  return [
    { id: 'local', nodes: nodesFor(scope.value).filter(n => shared(n.index)), branches: locals },
    { id: 'global', nodes: [], branches: [{ id: 'server', owner: undefined, nodes: [], folders: byOwner.get(undefined) ?? [] }] },
  ].filter(group => group.branches.some(branch => branch.folders.length))
})
const relations = computed(() => [...new Set(folders.filter(f => f.relation).map(f => f.kind))])
const directory = (item: DBObject) => relationFolder(item, relations.value)
const expanded = reactive(new Set<string>())
function toggleMembers(entry: CatalogObject) {
  hover.value = undefined
  if (!expanded.delete(entry.id)) expanded.add(entry.id)
}
const list = ref<HTMLElement>()
const chips = ref<HTMLElement>()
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
const isRelation = computed(() => selected.value && !!directory(selected.value))
const search = ref('')
const loading = computed(() => folders.some(f => f.loading))
const canCollapse = computed(() => folders.some(f => f.open))
const designing = ref(false)
const pageSize = 100
const hints = new Map<string, { owner: Scope, table: DBObject }>()
const copied = ref(false)
let serial = 0
const completions = new Map<string, Promise<DBObject[]>>()
let searchTimer: ReturnType<typeof setTimeout>
let copyTimer: ReturnType<typeof setTimeout>
const titles = { data: '表数据', columns: '表结构', ddl: 'DDL' } as const
const title = computed(() => nodesFor(scope.value).map(level => level.name).filter(Boolean).join(' / ') || '默认命名空间')
const sqlName = computed(() => selected.value ? qualified(engine, selected.value) : '')
const defaultName = computed(() => {
  const { catalog, schema } = props.session.connection
  return [catalog, schema].filter(Boolean).join(' / ')
})
const differentScope = computed(() => {
  const info = defaults()
  return scopes.value.some(value => levels.value.some(({ field, selectable }) =>
    selectable && field && value[field] && value[field] !== info[field]))
})

function sendHints() {
  emit('update', Array.from(hints.values(), hint => hint.table))
}
function publishHints(owner: Scope, objects: DBObject[]) {
  // Filtering the explorer must not remove previously available completions.
  for (const table of objects) {
    const key = objectKey(table)
    hints.delete(key)
    hints.set(key, { owner, table: table.comment?.length > 512 ? { ...table, comment: table.comment.slice(0, 512) } : table })
  }
  while (hints.size > 600) hints.delete(hints.keys().next().value!)
  sendHints()
}

// Object pages are intentionally small. Complete names outside the current
// page via a bounded server-side search rather than fetching the whole catalog.
async function lookup(path: string[], exact = false) {
  if (props.busy || !path.length || !relations.value.length) return []
  const search = path.at(-1)!
  const request = {
    action: 'tables', search, table: exact ? search : undefined, limit: 80,
    ...lookupScope(levels.value, path, scope.value),
  }
  const key = JSON.stringify(request)
  if (completions.has(key)) return completions.get(key)!
  if (completions.size >= 32) completions.delete(completions.keys().next().value!)
  const pending: Promise<DBObject[]> = props.request(request).then(result =>
    completions.get(key) === pending ? result.objects.filter(item => relations.value.includes(directory(item) ?? '')) : []).catch(() => {
    if (completions.get(key) === pending) completions.delete(key)
    return []
  })
  completions.set(key, pending)
  return pending
}
defineExpose({ lookup, locate })

async function load(folder: FolderState, start = 0) {
  if (props.busy || folder.loading) return
  const token = serial
  const requestId = ++folder.requestId
  const current = () => token === serial && requestId === folder.requestId && folders.includes(folder)
  folder.loading = true
  folder.problem = ''
  try {
    const response = await props.request({
      action: folder.relation ? 'tables' : 'objects', objectType: folder.kind,
      ...folder.owner, limit: pageSize, offset: start,
      search: folder.exact ? '' : search.value.trim(),
      table: folder.exact || undefined,
    })
    if (!current()) return
    for (const entry of folder.entries) {
      expanded.delete(entry.id)
      if (entry.object === selected.value) selected.value = undefined
    }
    if (!start) folder.previous = []
    else if (start > folder.offset) folder.previous.push(folder.offset)
    else folder.previous.pop()
    folder.offset = start
    // Older drivers may mix non-relations into getTables. Advance by the
    // server's page length even when some records must be hidden.
    folder.end = start + response.objects.length
    folder.more = response.more && folder.end > start
    const objects = folder.relation ? response.objects.filter(item => directory(item) === folder.kind) : response.objects
    folder.entries = objects.map(item => catalogObject(levels.value, item, catalog.value.globalCategory(item.type)))
    folder.loaded = true
    if (folder.relation && folder.owner) publishHints(folder.owner, objects)
  } catch (error) {
    if (!current()) return
    // Older Agents may only discover an unsupported JDBC method when used.
    // Permission and transient failures keep their retry control.
    folder.problem = errorText(error)
    if ((error as { result?: Response })?.result?.sqlState === '0A000') {
      if (folder.entries.some(e => e.object === selected.value)) selected.value = undefined
      const index = folders.indexOf(folder)
      if (index >= 0) folders.splice(index, 1)
    }
  } finally {
    if (current()) folder.loading = false
  }
}
async function loadOpen() {
  const token = serial
  for (const group of groups.value) {
    for (const branch of group.branches) {
      for (const folder of branch.folders) {
        if (token !== serial || props.busy || !rootOpen.value) return
        if (group.nodes.some(n => collapsed.has(n.id)) || branch.nodes.some(n => collapsed.has(n.id))) break
        if (folder.open && !folder.loaded && !folder.loading && !folder.problem && folders.includes(folder)) await load(folder)
      }
    }
  }
}
function toggle(folder: FolderState) {
  folder.open = !folder.open
  if (folder.open && !folder.loaded) void load(folder)
}
function collapseAll() {
  // Supersede pending location requests without discarding folder pages or SQL hints.
  selectionSerial++
  expanded.clear()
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
    for (const [key, hint] of hints) {
      if (hint.owner === folder.owner && directory(hint.table) === folder.kind) hints.delete(key)
    }
    sendHints()
  }
  await load(folder)
  if (revision === serial && folders.includes(folder) && !folder.problem) {
    if (folder.kind === 'INDEX') {
      for (const other of folders) if (other.owner === folder.owner)
        for (const entry of other.entries) expanded.delete(entry.id)
    }
    emit('refreshFolder', folder.kind, folder.owner ?? defaults())
  }
}
function resetFolders() {
  serial++
  expanded.clear()
  hover.value = undefined
  selected.value = undefined
  for (const folder of folders) {
    folder.exact = ''
    folder.entries = []
    folder.previous = []
    folder.offset = folder.end = 0
    folder.more = folder.loading = folder.loaded = false
    folder.problem = ''
  }
}
function resetScope() {
  clearTimeout(searchTimer)
  resetFolders()
  hints.clear()
  completions.clear()
  emit('update', [])
}
function setScopes(values: Scope[]) {
  selectionSerial++
  hover.value = undefined
  const previous = new Set(scopes.value)
  scopes.value = values
  const kept = new Set(scopes.value)
  if (!kept.has(scope.value)) scope.value = scopes.value[0]
  for (const folder of [...folders]) {
    if (!folder.owner || kept.has(folder.owner)) continue
    for (const entry of folder.entries) {
      expanded.delete(entry.id)
      if (selected.value === entry.object) selected.value = undefined
    }
    folders.splice(folders.indexOf(folder), 1)
  }
  for (const owner of scopes.value) {
    if (previous.has(owner)) continue
    const next = createFolders(owner)
    if (search.value.trim()) for (const folder of next) if (folder.relation) folder.open = true
    folders.push(...next)
  }
  const visible = new Set(scopes.value.flatMap(value => nodesFor(value).map(node => node.id)))
  for (const id of collapsed) if (!visible.has(id)) collapsed.delete(id)
  for (const [key, hint] of hints) if (!kept.has(hint.owner)) hints.delete(key)
  completions.clear()
  sendHints()
}
function chooseScopes(names: string[]) {
  const base = defaults()
  const existing = new Map(scopes.value.map(item => [nameOf(item), item]))
  const next = names.length ? names.map(name => existing.get(name)
    ?? (nameOf(base) === name ? base : changeLevel(levels.value, base, primaryIndex.value, name))) : [base]
  setScopes(next)
  selection.value.save(names.length ? next : [])
  rootOpen.value = true
  for (const node of nodesFor(scope.value)) if (node.index < primaryIndex.value) collapsed.delete(node.id)
  void loadOpen()
}
function chooseLevel(owner: Scope, index: number, value: string) {
  const next = changeLevel(levels.value, owner, index, value)
  setScopes(scopes.value.map(item => item === owner ? next : item))
  selection.value.save(scopes.value)
  revealPath(scopes.value.find(item => nameOf(item) === nameOf(next)))
  void loadOpen()
}
async function jump(value: Scope) {
  revealPath(value)
  void loadOpen()
  await nextTick()
  list.value?.querySelector<HTMLElement>('.current-scope')?.scrollIntoView({ block: 'start' })
}
async function locate(table: DBObject) {
  if (props.disabled || props.busy) return false
  const kind = directory(table)
  if (!kind || !table.name) {
    emit('error', '找不到该对象的目录')
    return false
  }
  const target = browserScope(engine, table, props.session.connection, levels.value)
  let owner = scopes.value.find(item => item.catalog === target.catalog && item.schema === target.schema)
  if (!owner) {
    const same = scopes.value.find(item => nameOf(item) === nameOf(target))
    const next = same ? scopes.value.map(item => item === same ? target : item)
      : [...scopes.value.filter(item => nameOf(item)), target]
    setScopes(next)
    owner = scopes.value[next.indexOf(target)]
    for (const f of folders) if (f.owner === owner) f.open = f.kind === kind
  }
  revealPath(owner)
  const folder = folders.find(f => f.owner === owner && f.kind === kind && f.relation)
  if (!folder) {
    emit('error', '找不到该对象的目录')
    return false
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
  const find = () => folder.entries.find(({ object }) => object.name === table.name &&
    levels.value.every(({ selectable, field }) =>
      !selectable || !field || !table[field] || object[field] === table[field]))?.object
  // Preserve the current page when possible. A distant match uses one
  // exact-name request, never a walk through every page of a large schema.
  if (!folder.loaded && !folder.loading && !search.value) {
    if (!await loadTarget()) return false
  }
  if (folder.loading || !find()) {
    // Only replace the target page. Other databases retain their filters,
    // expanded members and current page even when table names coincide.
    folder.exact = table.name
    folder.loading = false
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
  select(folder.entries[next].object)
  const el = event.currentTarget as HTMLElement
  el.parentElement?.querySelectorAll<HTMLElement>('.object-row')[next]?.focus()
}

watch(search, () => {
  clearTimeout(searchTimer)
  resetFolders()
  if (search.value.trim()) {
    revealPath()
    for (const folder of folders) if (folder.relation) folder.open = true
  }
  searchTimer = setTimeout(loadOpen, 260)
}, { flush: 'sync' })
watch(scope, () => {
  chips.value?.querySelector('.current')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
}, { flush: 'post' })
watch([() => props.session.connection, () => props.revision], ([info], old) => {
  if (info !== old?.[0]) {
    revealPath()
    search.value = ''
    scopes.value = selection.value.restore()
    scope.value = scopes.value[0]
    folders.splice(0, folders.length, ...scopes.value.flatMap(createFolders), ...createFolders())
  }
  resetScope()
  void loadOpen()
}, { immediate: true })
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
      <label class="db-search"><Search :size="13" />
        <input v-model="search" aria-label="搜索对象" placeholder="搜索对象，展开分类查看" :disabled="disabled" @keydown.enter="loadOpen" />
        <button v-if="search" class="db-btn" aria-label="清空搜索" @click="search = ''"><X :size="12" /></button>
      </label>
      <small v-if="differentScope" class="scope-note" title="切换浏览范围不会改变未限定表名使用的默认库或模式">
        <Info :size="12" />{{ defaultName ? 'SQL 默认范围仍为 ' + defaultName : '仅切换浏览范围，SQL 仍使用连接默认值' }}
      </small>
    </div>
    <div ref="list" class="object-list" :aria-label="title" :aria-busy="loading" @scroll="hover = undefined" @keydown.esc="hover = undefined">
      <div class="connection-bar">
        <div class="connection-head">
          <button class="connection-node" :title="connectionName" :aria-label="'连接 ' + connectionName" :aria-expanded="rootOpen"
            @click="toggleRoot" @keydown.left.prevent="rootOpen && toggleRoot()" @keydown.right.prevent="!rootOpen && toggleRoot()">
            <ChevronRight :size="13" class="caret" /><Server :size="15" /><b class="truncate">{{ connectionName }}</b>
            <small v-if="session.connection.product && !connectionName.toLowerCase().includes(session.connection.product.toLowerCase())"
              class="truncate">{{ session.connection.product }}</small>
          </button>
          <ScopePicker v-if="primary?.field" :key="session.connection.sessionId" multiple :model-value="chosen"
            :action="primary.field === 'catalog' ? 'catalogs' : 'schemas'" :label="scopeLabel"
            :catalog="primary.field === 'schema' ? scope.catalog : undefined" :request="request"
            :revision="revision" :disabled="busy || disabled" @update:model-value="chooseScopes" />
        </div>
        <div v-if="rootOpen && scopes.length > 1" ref="chips" class="scope-chips" :aria-label="'已选' + scopeLabel"
          @wheel="scrollStrip(chips, $event)">
          <div v-for="item in scopes" :key="nameOf(item)" class="scope-chip" :class="{ current: scope === item }">
            <button type="button" class="truncate" :title="'定位到 ' + nameOf(item)" :aria-pressed="scope === item"
              @click="jump(item)">{{ nameOf(item) }}</button>
            <button type="button" :aria-label="'移除' + scopeLabel + ' ' + nameOf(item)" title="从对象树移除"
              @click="chooseScopes(chosen.filter(name => name !== nameOf(item)))"><X :size="12" /></button>
          </div>
        </div>
      </div>
      <div v-if="rootOpen" class="connection-children" role="group" :aria-label="connectionName">
        <p v-if="!folders.length" class="browser-empty">当前连接没有可浏览的对象类型</p>
        <NamespaceBranch v-for="group in groups" :key="group.id" :nodes="group.nodes" :depth="0"
          :collapsed="collapsed" :catalog="scope.catalog" :request="request" :revision="revision" :disabled="busy" @toggle="toggleLevel">
          <div v-for="branch in group.branches" :key="branch.id" :data-scope="branch.owner && nameOf(branch.owner)"
            :class="{ 'current-scope': scopes.length > 1 && branch.owner === scope }"
            @click.capture="branch.owner && (scope = branch.owner)" @focusin="branch.owner && (scope = branch.owner)">
            <NamespaceBranch :nodes="branch.nodes" :depth="0" :collapsed="collapsed" :catalog="branch.owner?.catalog || ''"
              :request="request" :revision="revision" :disabled="busy || disabled" @toggle="toggleLevel"
              @choose="(index, value) => branch.owner && chooseLevel(branch.owner, index, value)">
              <section v-for="folder in branch.folders" :key="folder.id">
                <el-dropdown class="folder-menu" trigger="contextmenu" placement="bottom-start" :tabindex="-1">
                  <!-- The menu sets aria-expanded on its trigger. The folder has its own independent open state. -->
                  <div class="folder-trigger">
                    <button class="folder" :aria-expanded="folder.open" title="单击展开或收起，右键刷新此目录" @click="toggle(folder)">
                      <ChevronRight :size="13" class="caret" /><component :is="folder.open ? FolderOpen : Folder" :size="15" />
                      {{ folder.label }}<span v-if="folder.global" class="folder-scope">{{ folder.global === 'server' ? '管理' : '存储' }}</span>
                      <LoaderCircle v-if="folder.loading" class="db-spin" :size="12" />
                      <small v-else-if="folder.loaded">{{ folder.end }}{{ folder.more ? '+' : '' }}</small>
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
                  <button v-if="folder.exact" class="db-btn exact-filter" :disabled="busy || folder.loading"
                    :title="'清除精确定位 ' + folder.exact" @click="folder.exact = ''; load(folder)">
                    <span class="truncate">精确定位 · {{ folder.exact }}</span><X :size="12" />
                  </button>
                  <div v-if="folder.problem" class="browser-error" role="alert">{{ folder.problem }}
                    <button class="db-btn" :disabled="busy" @click="folder.loaded ? reloadFolder(folder) : load(folder)">重试</button>
                  </div>
                  <div role="tree" :aria-label="folder.label">
                    <template v-for="({ object: item, id }, i) in folder.entries" :key="folder.relation ? id : id + ':' + i">
                      <div class="object-row" role="treeitem" :aria-expanded="folder.relation ? expanded.has(id) : undefined"
                        :aria-label="[item.name, item.comment].filter(Boolean).join(' · ')"
                        @mouseenter="preview($event, item)" @mouseleave="hover = undefined"
                        @focus.self="preview($event, item)" @blur.capture="hover = undefined" @pointerdown="hover = undefined"
                        :tabindex="selected === item || (i === 0 && !folder.entries.some(e => e.object === selected)) ? 0 : -1"
                        :aria-selected="selected === item" @click="selectItem($event, folder, item)"
                        :aria-haspopup="folder.relation ? 'menu' : undefined"
                        @contextmenu="tableMenu($event, folder, item)" @keydown.shift.f10="tableMenu($event, folder, item)"
                        @dblclick="folder.relation ? !$event.altKey && activate(item, 'data') : emit('insert', item.name)"
                        @keydown.enter.self="folder.relation ? activate(item, 'data') : emit('insert', item.name)"
                        @keydown.right.self.prevent="folder.relation && expanded.add(id)" @keydown.left.self.prevent="expanded.delete(id)"
                        @keydown.up.self.prevent="selectRelative($event, folder, i)" @keydown.down.self.prevent="selectRelative($event, folder, i)">
                        <button v-if="folder.relation" class="db-btn member-toggle" :aria-expanded="expanded.has(id)"
                          :aria-label="(expanded.has(id) ? '收起' : '展开') + item.name + ' 的成员'" title="列、索引、外键和直接依赖"
                          @click.stop="toggleMembers(folder.entries[i])" @dblclick.stop><ChevronRight :size="13" /></button>
                        <Code2 v-if="!folder.relation" :size="14" class="code-icon" />
                        <View v-else-if="viewKind(item)" :size="14" class="view-icon" />
                        <Table2 v-else :size="14" class="table-icon" />
                        <span class="truncate">{{ item.name }}<small v-if="!folder.owner?.schema && item.schema"> · {{ item.schema }}</small>
                          <small v-if="item.ownerTable && item.ownerTable !== item.comment"> · {{ item.ownerTable }}</small>
                          <small v-if="item.specificName && item.specificName !== item.name && item.specificName !== item.comment"> · {{ item.specificName }}</small>
                          <small v-if="!folder.relation && item.comment && item.comment !== item.name"> · {{ item.comment }}</small>
                        </span>
                        <template v-if="folder.relation">
                          <button class="db-btn quick" :disabled="disabled" title="查看结构" :aria-label="item.name + ' 表结构'" @dblclick.stop @click.stop="activate(item, 'columns')"><ListTree :size="13" /></button>
                          <button class="db-btn quick" :disabled="disabled" title="浏览数据" :aria-label="item.name + ' 数据'" @dblclick.stop @click.stop="activate(item, 'data')"><ChevronRight :size="14" /></button>
                        </template>
                      </div>
                      <ObjectMembers v-if="expanded.has(id)" :entry="folder.entries[i]" :levels="levels"
                        :engine="engine" :busy="busy || disabled" :load-description="loadDescription" :description-for="descriptionFor"
                        @insert="emit('insert', $event)" @locate="locate" />
                    </template>
                  </div>
                  <p v-if="!folder.entries.length && !folder.problem" class="browser-empty">{{ !folder.loaded ? (folder.loading ? '正在加载…' : '等待读取…') : '暂无匹配对象' }}</p>
                  <div v-if="folder.offset || folder.more" class="objects-count">
                    <span>{{ Math.min(folder.offset + 1, folder.end) }} – {{ folder.end }}{{ folder.more ? '+' : '' }}</span>
                    <button class="db-btn" :disabled="!folder.offset || folder.loading || busy" aria-label="上一页对象" @click="load(folder, folder.previous.at(-1))"><ChevronLeft :size="13" /></button>
                    <button class="db-btn" :disabled="!folder.more || folder.loading || busy" aria-label="下一页对象" @click="load(folder, folder.end)"><ChevronRight :size="13" /></button>
                  </div>
                </template>
              </section>
            </NamespaceBranch>
          </div>
        </NamespaceBranch>
      </div>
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
    <TableDesigner v-if="designing" :engine="engine" :catalog="scope.catalog" :schema="scope.schema" @close="designing = false"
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
.connection-bar { position: sticky; top: -2px; z-index: 2; padding: 2px 3px 2px 0; background: #fbfcff; }
.connection-head { display: flex; align-items: center; gap: 5px; }
.connection-node { flex: 1; min-width: 0; display: flex; gap: 6px; align-items: center; height: 31px; padding: 0 5px;
  border: 0; background: transparent; border-radius: 5px; color: #363d5b; cursor: pointer; }
.connection-node:hover { background: #eff1f9; }
.connection-node svg { color: #6254bb; flex: none; }
.connection-node .caret { color: #7c86a2; }
.connection-node[aria-expanded=true] .caret { transform: rotate(90deg); }
.connection-children { margin-left: 11px; padding-left: 2px; border-left: 1px solid #e2e6f0; }
.connection-node small, .folder-scope { color: var(--muted); font-size: 11px; font-weight: 400; }
.scope-note { display: flex; align-items: center; gap: 5px; font-size: 11px; color: var(--muted); line-height: 1.4; overflow-wrap: anywhere; }
.scope-note svg { flex: none; }
.scope-chips { display: flex; gap: 5px; padding: 2px 1px 6px 6px; overflow-x: auto; scrollbar-width: thin; }
.scope-chip { flex: none; max-width: min(150px, 70%); display: inline-flex; align-items: center; height: 24px; background: white;
  border-radius: 6px; color: #555f7a; border: 1px solid #dfe3ef; }
.scope-chip.current { color: var(--accent-dark); background: #f0effe; border-color: #cfc9fa; }
.scope-chip button { height: 100%; border: 0; border-radius: 5px; color: inherit; font-size: 11px; background: transparent; padding: 0 2px 0 8px; }
.scope-chip button:last-child { display: grid; place-items: center; flex: none; width: 20px; padding: 0; }
.scope-chip button:hover { background: #6657cb13; }
[data-scope] { scroll-margin-top: 72px; }
.current-scope > :deep(.namespace-branch > .namespace-row) { background: #f1f0fd; }
.object-list { flex: 1; overflow-y: auto; padding: 2px 6px; min-height: 60px; border-top: 1px solid var(--line); }
.folder { display: flex; align-items: center; gap: 6px; width: 100%; border: 0; border-radius: 5px; background: transparent; color: #454b68; padding: 0 7px; height: 29px; font-weight: 600; }
.folder:hover { background: #eff1f9; }
.folder-menu, .folder-trigger { display: flex; width: 100%; font-size: inherit; }
.folder svg { color: #8376cf; }
.folder .caret { color: #7c86a2; }
.folder[aria-expanded=true] .caret { transform: rotate(90deg); }
.folder small { font-weight: 500; margin-left: auto; }
.db-objects .exact-filter { max-width: calc(100% - 18px); margin-left: 18px; color: var(--accent-dark); background: #f0effe; }
.code-icon { color: #956039; }
.object-row { padding: 0 3px 0 27px; height: 28px; border-radius: 5px; cursor: pointer; outline-offset: -2px; gap: 3px; }
.member-toggle { margin-left: -15px; padding: 0; width: 14px; height: 22px; color: #7c86a2; }
.member-toggle[aria-expanded=true] svg { transform: rotate(90deg); }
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

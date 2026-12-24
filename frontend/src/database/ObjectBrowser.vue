<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
import {
  Activity, Check, ChevronLeft, ChevronRight, Copy, DatabaseZap, FileCode2, Folder, FolderOpen, KeyRound, ListTree, LoaderCircle, Code2,
  FoldVertical, Info, LocateFixed, MousePointer2, Plus, RefreshCw, Search, Server, SquareSigma, Table2, TableProperties, View, X,
} from 'lucide-vue-next'
import { copyText, errorText } from '../studio'
import { ElDropdown, ElDropdownItem, ElDropdownMenu } from 'element-plus'
import type { DBObject, Request, Response } from './api'
import { previewCommand } from './nativeCommands'
import type { NativeCreate, NativeCreateTarget } from './nativeCreate'
import { nativeEngine } from './engineTemplate'
import { baseTable, objectKey, qualified, scopeNames, sqlEngine, tableSQL, viewKind } from './dialect'
import type { Detail, Session } from './workspace'
import { browserScope, lookupScope, relationFolder } from './objectFolders'
import { capabilities, catalogObject, changeLevel, contextFor, scopedObject, scopeKey, type Scope } from './metadata'
import ObjectMembers from './ObjectMembers.vue'
import NamespaceBranch from './NamespaceBranch.vue'
import ScopePicker from './ScopePicker.vue'
import DbEngineIcon from './DbEngineIcon.vue'
import { browserLevels, scopeSelection } from './scopeSelection'
import { createFolders, dorisInspections, listCatalogs, objectTree, scopePath, type Branch, type FolderState } from './objectTree'
import { redisKeyRows, type ObjectRow } from './redisKeyTree'

const TableDesigner = defineAsyncComponent(() => import('./TableDesigner.vue'))
const NativeCreateDialog = defineAsyncComponent(() => import('./NativeCreateDialog.vue'))
const props = withDefaults(defineProps<{
  visible?: boolean
  initiallyCollapsed?: boolean
  session: Session
  revision: number
  request: (req: Request) => Promise<Response>
  createNative?: (op: NativeCreate) => Promise<void>
  loadDescription: (table: DBObject, force?: boolean) => Promise<Response>
  descriptionFor: (table: DBObject) => Response | undefined
  disabled: boolean
  busy: boolean
  canLocate?: boolean
}>(), { visible: true })
const emit = defineEmits<{
  update: [tables: DBObject[]]
  locate: []
  preview: [table: DBObject]
  open: [table: DBObject, detail: Detail | 'data']
  query: [sql: string]
  monitor: []
  inspectServer: [sql: string, label: string]
  command: [text: string, name: string]
  insert: [text: string, relation?: DBObject]
  refresh: []
  refreshFolder: [kind: string, scope: Scope]
  mock: [table: DBObject]
  tableMenu: [event: MouseEvent | KeyboardEvent, table: DBObject]
  connectionMenu: [event: MouseEvent | KeyboardEvent]
  error: [message: string]
}>()
const engine = sqlEngine(props.session.profile, props.session.connection.compatibility)
const native = nativeEngine(engine)
const hasDefinition = (item: DBObject) => props.session.connection.metadata?.definitions?.includes(item.type)
const commandFor = (item: DBObject) => previewCommand(item, props.session.connection.version || '')
const catalog = computed(() => capabilities(engine, props.session.connection.metadata, props.session.profile.database))
const levels = computed(() => catalog.value.namespaces)
const defaults = () => contextFor(engine, props.session.connection)
// A new response instance alone must not close expanded views or drop pages.
// Track the negotiated shape of the tree alongside the physical context.
const contextId = computed(() => {
  const { namespaces, kinds, globalCategory, databaseScoped } = catalog.value
  return JSON.stringify([props.session.profile.id, props.session.profile.agentId, props.session.connection.sessionId, scopeKey(defaults()), namespaces,
    kinds.map(kind => [kind, globalCategory(kind), databaseScoped(kind)])])
})
const selection = computed(() => scopeSelection(props.session.profile, engine, levels.value, defaults()))
// The active branch supplies completion and the new-table target. Each
// displayed branch keeps its own pages, including when another one is added.
const scope = ref(defaults())
const scopes = ref<Scope[]>([scope.value])
const layout = computed(() => browserLevels(levels.value))
const parent = computed(() => layout.value.parent)
const catalogField = computed(() => layout.value.catalogField)
const primaryIndex = computed(() => layout.value.primaryIndex)
const primary = computed(() => levels.value[primaryIndex.value])
const scopeLabel = computed(() => primary.value?.kind === 'BUCKET' ? 'Bucket' : primary.value?.kind === 'SCHEMA' ? '模式' : primary.value?.kind === 'CATALOG' ? '目录' : '数据库')
const nameOf = (value: Scope) => primary.value?.field ? value[primary.value.field] : ''
const sameParent = (a: Scope, b: Scope) => !catalogField.value || a[catalogField.value] === b[catalogField.value]
const chosen = computed(() => scopes.value.map(nameOf).filter(Boolean))
const catalogs = shallowRef<string[]>([])
const catalogLoading = ref(false)
const catalogProblem = ref('')
let catalogsLoaded = false
let catalogRevision = 0
const connectionName = computed(() => props.session.profile.name || props.session.connection.product || engine)
const rootOpen = ref(true)
const collapsed = reactive(new Set<string>())
const openGroups = reactive(new Set<string>())
function revealPath(target?: Scope) {
  rootOpen.value = true
  if (target) {
    scope.value = target
    for (const node of scopePath(levels.value, target)) collapsed.delete(node.id)
  } else collapsed.clear()
}
function toggleLevel(node: Branch) {
  const group = node.kind === 'GROUP'
  const entries = group ? openGroups : collapsed
  const opening = group ? !entries.has(node.id) : entries.has(node.id)
  if (!entries.delete(node.id)) entries.add(node.id)
  if (opening) void loadOpen()
  else {
    selectionSerial++
    hover.value = undefined
  }
}
function toggleRoot() {
  rootOpen.value = !rootOpen.value
  hover.value = undefined
  if (rootOpen.value) void loadOpen()
  else selectionSerial++
}
const folders = reactive<FolderState[]>([])
const tree = computed(() => objectTree(levels.value, scopes.value, catalogs.value, defaults(), folders,
  engine === 'doris' || engine === 'redis'))
const relations = computed(() => catalog.value.kinds.filter(kind => relationFolder({ type: kind })))
const directory = (item: DBObject) => relationFolder(item, relations.value)
const expanded = reactive(new Set<string>())
function toggleExpanded(id: string) {
  hover.value = undefined
  if (!expanded.delete(id)) expanded.add(id)
}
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
const isRelation = computed(() => selected.value && !!directory(selected.value))
const search = ref('')
const isKeyFolder = (folder: FolderState) => engine === 'redis' && folder.kind === 'KEY'
const keyRows = computed(() => new Map(folders.filter(folder => isKeyFolder(folder) && folder.open)
  .map(folder => [folder, redisKeyRows(folder.entries, expanded, !!search.value.trim())])))
const visibleRows = (folder: FolderState): ObjectRow[] => isKeyFolder(folder) ? keyRows.value.get(folder)! : folder.entries
function rowTabIndex(folder: FolderState, index: number, item?: DBObject) {
  if (item && item === selected.value) return 0
  return index === 0 && (!selected.value || !visibleRows(folder).some(row => row.object === selected.value)) ? 0 : -1
}
const loading = computed(() => catalogLoading.value || folders.some(f => f.loading))
const canCollapse = computed(() => !!openGroups.size || folders.some(f => f.open))
const designing = ref(false)
const creating = shallowRef<{ folder: FolderState, target: NativeCreateTarget }>()
const createKind = computed(() => {
  if (!props.createNative || props.session.connection.readOnly || props.session.profile.readOnly) return
  if (engine === 'mongodb') return 'COLLECTION'
  if (engine === 'elasticsearch') return 'ES INDEX'
})
const createLabel = engine === 'mongodb' ? '创建集合' : '创建索引'
const createFolder = computed(() => folders.find(f => f.kind === createKind.value && f.owner === scope.value))

function startCreate(folder: FolderState) {
  if (props.disabled || props.busy || folder.loading || folder.kind !== createKind.value ||
      (engine !== 'mongodb' && engine !== 'elasticsearch')) return
  const { sessionId, catalog } = props.session.connection
  creating.value = { folder, target: { engine, sessionId, catalog: folder.owner?.catalog || catalog || '' } }
}

async function created(name: string) {
  const location = creating.value
  creating.value = undefined
  // Let the command job release the connection before refreshing this folder.
  await nextTick()
  if (!location || location.target.sessionId !== props.session.connection.sessionId) return
  const { folder } = location
  if (!folders.includes(folder)) return
  revealPath(folder.owner)
  for (const node of tree.value.nodes.values()) {
    if (node.kind === 'GROUP' && node.folders.includes(folder)) openGroups.add(node.id)
  }
  folder.exact = ''
  await reloadFolder(folder)
  const match = () => folder.entries.find(entry => entry.object.name === name)
  // Locate a new object beyond page one without clearing another branch's search.
  if (!folder.problem && !match() && folders.includes(folder) && (folder.more || search.value.trim())) {
    folder.exact = name
    await load(folder)
  }
  const item = match()
  if (!item || !folders.includes(folder)) return
  select(item.object)
  await nextTick()
  list.value?.querySelector('.object-row[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' })
}
const pageSize = 100
const hints = new Map<string, { owner: Scope, table: DBObject }>()
const copied = ref(false)
let serial = 0
const completions = new Map<string, Promise<DBObject[]>>()
let searchTimer: ReturnType<typeof setTimeout>
let copyTimer: ReturnType<typeof setTimeout>
const titles = { data: '表数据', columns: '表结构', ddl: 'DDL' } as const
const title = computed(() => scopePath(levels.value, scope.value).map(level => level.name).filter(Boolean).join(' / ') || '默认命名空间')
const sqlName = computed(() => selected.value ? (native ? selected.value.name : qualified(engine, selected.value)) : '')
const defaultName = computed(() => scopeNames(engine, props.session.connection).join(' / '))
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
async function lookup(path: string[], exact = false, source = scope.value) {
  if (props.busy || !path.length || !relations.value.length) return []
  const search = path.at(-1)!
  const request = {
    action: 'tables', search, table: exact ? search : undefined, limit: 80,
    ...lookupScope(levels.value, path, source),
  }
  const key = JSON.stringify(request)
  const context = contextId.value
  if (completions.has(key)) return completions.get(key)!
  if (completions.size >= 32) completions.delete(completions.keys().next().value!)
  const pending: Promise<DBObject[]> = props.request(request).then(result =>
    contextId.value === context && completions.get(key) === pending ? result.objects.filter(item => relations.value.includes(directory(item) ?? ''))
      .map(item => scopedObject(levels.value, item, request)) : []).catch(() => {
    if (completions.get(key) === pending) completions.delete(key)
    return []
  })
  completions.set(key, pending)
  return pending
}
defineExpose({ lookup, locate })

async function load(folder: FolderState, start = 0, refresh = false) {
  if (props.busy || folder.loading) return
  const token = serial
  const context = contextId.value
  const requestId = ++folder.requestId
  const current = () => context === contextId.value && token === serial && requestId === folder.requestId && folders.includes(folder)
  folder.loading = true
  folder.problem = ''
  try {
    const owner = folder.databaseScoped && folder.owner ? { ...folder.owner, schema: '' } : folder.owner
    const request = {
      action: folder.relation ? 'tables' : 'objects', objectType: folder.kind,
      ...owner, limit: pageSize, offset: start,
      search: folder.exact ? '' : search.value.trim(),
      table: folder.exact || undefined,
    }
    let response = await props.request(request)
    if (!current()) return
    // A transient empty listing shouldn't blank a populated relation
    // directory. Confirm once, only for an unfiltered first-page refresh.
    if (folder.relation && !start && !request.search && !request.table && folder.entries.length &&
        !response.objects.length && !response.more && canRead()) {
      response = await props.request(request)
    }
    if (!current()) return
    const objects = response.objects.filter(item => !folder.relation || directory(item) === folder.kind)
      .map(item => scopedObject(levels.value, item, owner))
    const entries = objects.map(item => catalogObject(levels.value, item, folder.global))
    const appendKeys = isKeyFolder(folder) && start > 0
    if (!start || appendKeys) folder.previous = []
    else if (start > folder.offset) folder.previous.push(folder.offset)
    else folder.previous.pop()
    folder.offset = start
    // Older drivers may mix non-relations into getTables. Advance by the
    // server's page length even when some records must be hidden.
    folder.end = start + response.objects.length
    folder.more = response.more && folder.end > start
    if (appendKeys) {
      // SCAN may repeat keys. Advance by the raw page length above, but
      // merge the visible tree by identity without replacing selected rows.
      const seen = new Set(folder.entries.map(entry => entry.id))
      for (const entry of entries) if (!seen.has(entry.id)) {
        seen.add(entry.id)
        folder.entries.push(entry)
      }
    } else {
      const selectedId = folder.entries.find(entry => entry.object === selected.value)?.id
      for (const entry of folder.entries) expanded.delete(entry.id)
      folder.entries = entries
      // Rebind to the reactive row used by the template.
      if (selectedId) selected.value = folder.entries.find(next => next.id === selectedId)?.object
    }
    folder.loaded = true
    if (folder.owner && (folder.relation || native)) {
      if (refresh) for (const [key, hint] of hints) {
        if (hint.owner === folder.owner && (native ? hint.table.type : directory(hint.table)) === folder.kind) hints.delete(key)
      }
      publishHints(folder.owner, objects)
    }
  } catch (error) {
    if (!current()) return
    // Older Agents may only discover an unsupported JDBC method when used.
    // Permission and transient failures keep their retry control.
    folder.problem = errorText(error)
    if (!folder.relation && !folder.entries.length && (error as { result?: Response })?.result?.sqlState === '0A000') {
      const index = folders.indexOf(folder)
      if (index >= 0) folders.splice(index, 1)
    }
  } finally {
    if (current()) folder.loading = false
  }
}
const canRead = () => props.visible && !props.busy && rootOpen.value
async function discoverCatalogs() {
  const field = catalogField.value
  if (!field || catalogsLoaded || catalogProblem.value || catalogLoading.value || !canRead()) return
  const token = catalogRevision
  catalogLoading.value = true
  try {
    const names = await listCatalogs(props.request, field, () => token === catalogRevision && canRead())
    if (token !== catalogRevision || !canRead()) return
    // Listing permissions may be narrower than direct access. Explicit
    // selections stay in the tree until the user removes them.
    catalogs.value = names
    catalogsLoaded = true
  } catch (error) {
    if (token === catalogRevision) catalogProblem.value = errorText(error)
  } finally {
    if (token === catalogRevision) catalogLoading.value = false
  }
}
async function loadOpen() {
  const token = serial
  await discoverCatalogs()
  async function visit(node: Branch) {
    if (node.kind === 'GROUP' ? !openGroups.has(node.id) : collapsed.has(node.id)) return
    for (const folder of node.folders) {
      if (!canRead() || token !== serial) return
      if (folder.open && !folder.loaded && !folder.loading && !folder.problem && folders.includes(folder)) await load(folder)
    }
    for (const child of node.children) {
      if (!canRead() || token !== serial) return
      await visit(child)
    }
  }
  if (canRead() && token === serial) await visit(tree.value.root)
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
  openGroups.clear()
  for (const folder of folders) folder.open = false
  if (list.value) list.value.scrollTop = 0
}
async function reloadFolder(folder: FolderState) {
  if (props.busy || folder.loading) return
  const revision = serial
  hover.value = undefined
  if (!folder.relation) folder.open = true
  if (folder.relation || native) completions.clear()
  const requestId = folder.requestId + 1
  await load(folder, 0, true)
  if (revision === serial && folder.requestId === requestId && folders.includes(folder) && !folder.problem) {
    if (folder.kind === 'INDEX') {
      for (const other of folders) if (other.owner === folder.owner)
        for (const entry of other.entries) expanded.delete(entry.id)
    }
    emit('refreshFolder', folder.kind, folder.owner ?? defaults())
  }
}
function resetFolders(keepPage = false) {
  serial++
  selectionSerial++
  expanded.clear()
  hover.value = undefined
  if (!keepPage) selected.value = undefined
  for (const folder of folders) {
    folder.loading = folder.loaded = false
    folder.problem = ''
    if (keepPage) continue
    folder.exact = ''
    folder.entries = []
    folder.previous = []
    folder.offset = folder.end = 0
    folder.more = false
  }
}
function setScopes(values: Scope[]) {
  selectionSerial++
  hover.value = undefined
  const previous = new Map(scopes.value.map(item => [scopeKey(item), item]))
  const nextScopes = new Map((values.length ? values : [defaults()]).map(item => [scopeKey(item), item]))
  scopes.value = Array.from(nextScopes, ([id, item]) => previous.get(id) ?? item)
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
    if (previous.has(scopeKey(owner))) continue
    const next = createFolders(engine, props.session.connection, owner)
    folders.push(...next)
  }
  if (search.value.trim()) openSearchFolders()
  const { nodes } = tree.value
  for (const id of collapsed) if (!nodes.has(id)) collapsed.delete(id)
  for (const id of openGroups) if (!nodes.has(id)) openGroups.delete(id)
  for (const [key, hint] of hints) if (!kept.has(hint.owner)) hints.delete(key)
  completions.clear()
  sendHints()
}
function chooseScopes(names: string[], target = defaults()) {
  const base = defaults()
  const siblings = scopes.value.filter(item => sameParent(item, target))
  const existing = new Map(siblings.map(item => [nameOf(item), item]))
  const atDefault = sameParent(target, base)
  const next = names.length ? names.map(name => existing.get(name)
    ?? (atDefault && nameOf(base) === name ? base : changeLevel(levels.value, target, primaryIndex.value, name)))
    : atDefault ? [base] : []
  const other = scopes.value.filter(item => !sameParent(item, target))
  setScopes([...other, ...next])
  selection.value.save(names.length ? next : [], target)
  const active = scopes.value.find(item => sameParent(item, target) && nameOf(item) === nameOf(scope.value))
    ?? scopes.value.find(item => sameParent(item, target))
  if (active) revealPath(active)
  else rootOpen.value = true
  void loadOpen()
}
function chooseLevel(owner: Scope, index: number, value: string) {
  const next = changeLevel(levels.value, owner, index, value)
  setScopes(scopes.value.map(item => item === owner ? next : item))
  selection.value.save(scopes.value)
  revealPath(scopes.value.find(item => sameParent(item, next) && nameOf(item) === nameOf(next)))
  void loadOpen()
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
    const same = scopes.value.find(item => sameParent(item, target) && nameOf(item) === nameOf(target))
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
function openEntry(item: DBObject, relation: boolean) {
  if (props.disabled) return
  if (relation) return activate(item, 'data')
  if (hasDefinition(item)) return activate(item, 'ddl')
  if (native && commandFor(item)) return emit('command', commandFor(item), item.name)
  emit('insert', item.name)
}
function selectItem(event: MouseEvent, folder: FolderState, table: DBObject) {
  select(table)
  if (event.altKey && event.detail <= 1 && folder.relation && !props.disabled && !props.busy)
    emit('preview', table)
}
function tableMenu(event: MouseEvent | KeyboardEvent, folder: FolderState, table: DBObject) {
  event.preventDefault()
  if (props.disabled) return
  hover.value = undefined
  select(table)
  if (folder.relation) emit('tableMenu', event, table)
  else emit('connectionMenu', event)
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
  const rows = visibleRows(folder)
  const row = rows[index]
  let next = index + (event.key === 'ArrowDown' ? 1 : -1)
  if (event.key === 'ArrowRight') {
    if (!row.open) return toggleExpanded(row.id)
    next = index + 1
  } else if (event.key === 'ArrowLeft') {
    if (row.open) return toggleExpanded(row.id)
    next = row.parent ?? -1
  }
  const target = rows[next]
  if (!target) return
  if (target.object) select(target.object)
  const el = event.currentTarget as HTMLElement
  el.parentElement?.querySelectorAll<HTMLElement>(':scope > .object-row')[next]?.focus()
}

function openSearchFolders() {
  if (native) for (const node of tree.value.nodes.values()) {
    if (node.kind === 'GROUP' && node.folders.some(f => !f.global)) openGroups.add(node.id)
  }
  for (const folder of folders) if (folder.relation || (native && !folder.global)) folder.open = true
}
watch(search, () => {
  clearTimeout(searchTimer)
  resetFolders()
  if (search.value.trim()) {
    revealPath()
    openSearchFolders()
  }
  searchTimer = setTimeout(loadOpen, 260)
}, { flush: 'sync' })
watch([() => props.session.connection.sessionId, contextId, () => props.revision], ([sessionId, id], old) => {
  catalogRevision++
  catalogLoading.value = catalogsLoaded = false
  catalogProblem.value = ''
  const changed = id !== old?.[1]
  if (changed) {
    const info = props.session.connection
    creating.value = undefined
    revealPath()
    openGroups.clear()
    catalogs.value = []
    search.value = ''
    scopes.value = selection.value.restore()
    const base = defaults()
    scope.value = scopes.value.find(item => sameParent(item, base)) ?? scopes.value[0]
    folders.splice(0, folders.length, ...scopes.value.flatMap(owner => createFolders(engine, info, owner)), ...createFolders(engine, info))
    if (props.initiallyCollapsed && sessionId !== old?.[0]) collapseAll()
  }
  clearTimeout(searchTimer)
  resetFolders(!changed)
  hints.clear()
  completions.clear()
  emit('update', [])
  void loadOpen()
}, { immediate: true })
watch([() => props.busy, () => props.visible], () => {
  if (canRead()) void loadOpen()
  else hover.value = undefined
})
onBeforeUnmount(() => {
  serial++
  catalogRevision++
  selectionSerial++
  completions.clear()
  clearTimeout(searchTimer)
  clearTimeout(copyTimer)
})
</script>

<template>
  <aside class="db-objects" aria-label="对象浏览器">
    <div class="object-top">
      <div class="object-head">
        <ListTree :size="15" /><b class="truncate">对象浏览器</b>
        <button v-if="engine === 'redis'" title="Redis 监控面板" aria-label="Redis 监控面板" :disabled="disabled"
          @click="emit('monitor')"><Activity :size="15" /></button>
        <button title="折叠所有文件夹" aria-label="折叠所有文件夹" class="db-btn"
          :disabled="!canCollapse" @click="collapseAll"><FoldVertical :size="14" /></button>
        <button v-if="!native" title="定位当前结果表" aria-label="定位当前结果表" class="db-btn"
          :disabled="!canLocate || disabled || busy" @click="emit('locate')"><LocateFixed :size="14" /></button>
        <button v-if="!native && !session.connection.readOnly && !session.profile.readOnly" title="新建表，生成 SQL 预览" aria-label="新建表" class="db-btn" :disabled="disabled || (!!parent && !nameOf(scope))" @click="designing = true">
          <TableProperties :size="14" />
        </button>
        <button v-if="createFolder" class="db-btn" :title="createLabel" :aria-label="createLabel"
          :disabled="disabled || busy || createFolder.loading" @click="startCreate(createFolder)"><Plus :size="15" /></button>
        <button title="刷新对象和结构缓存" aria-label="刷新对象" class="db-btn" :disabled="busy || loading" @click="emit('refresh')">
          <LoaderCircle v-if="loading" class="db-spin" :size="14" /><RefreshCw v-else :size="14" />
        </button>
      </div>
      <label class="db-search"><Search :size="13" />
        <input v-model="search" aria-label="搜索对象" placeholder="搜索对象，展开分类查看" :disabled="disabled" @keydown.enter="loadOpen" />
        <button v-if="search" class="db-btn" aria-label="清空搜索" @click="search = ''"><X :size="12" /></button>
      </label>
      <small v-if="differentScope && !native" class="scope-note" title="切换浏览范围不会改变未限定表名使用的默认库或模式">
        <Info :size="12" />{{ defaultName ? 'SQL 默认范围仍为 ' + defaultName : '仅切换浏览范围，SQL 仍使用连接默认值' }}
      </small>
    </div>
    <div class="connection-head">
      <button class="connection-node" :title="connectionName" :aria-label="'连接 ' + connectionName" :aria-expanded="rootOpen"
        aria-haspopup="menu" @contextmenu.prevent="emit('connectionMenu', $event)" @keydown.shift.f10.prevent="emit('connectionMenu', $event)"
        @click="toggleRoot" @keydown.left.prevent="rootOpen && toggleRoot()" @keydown.right.prevent="!rootOpen && toggleRoot()">
        <ChevronRight :size="13" class="caret" /><DbEngineIcon :engine="engine" :size="16"><Server :size="15" /></DbEngineIcon><b class="truncate">{{ connectionName }}</b>
        <small v-if="session.connection.product && !connectionName.toLowerCase().includes(session.connection.product.toLowerCase())"
          class="truncate">{{ session.connection.product }}</small>
      </button>
      <ScopePicker v-if="!parent && primary?.field" :key="session.connection.sessionId" multiple :model-value="chosen"
        :action="primary.field === 'catalog' ? 'catalogs' : 'schemas'" :label="scopeLabel"
        :catalog="primary.field === 'schema' ? scope.catalog : undefined" :request="request"
        :revision="revision" :disabled="busy || disabled" @update:model-value="chooseScopes" />
    </div>
    <div ref="list" class="object-list" :aria-label="title" :aria-busy="loading" @scroll="hover = undefined" @keydown.esc="hover = undefined"
      @contextmenu.self.prevent="emit('connectionMenu', $event)">
      <div v-if="rootOpen" class="connection-children" role="group" :aria-label="connectionName">
        <p v-if="catalogLoading" class="browser-empty">正在读取 Catalog…</p>
        <div v-if="catalogProblem" class="browser-error" role="alert">无法列出 Catalog · {{ catalogProblem }}
          <button class="db-btn" :disabled="busy" @click="catalogProblem = ''; loadOpen()">重试</button>
        </div>
        <NamespaceBranch :node="tree.root" :current="scopes.length > 1 ? scope : undefined" :collapsed="collapsed" :groups="openGroups"
          :request="request" :revision="revision" :disabled="busy || disabled" @toggle="toggleLevel" @activate="scope = $event"
          @databases="chooseScopes" @choose="chooseLevel" @menu="emit('connectionMenu', $event)">
          <template #default="{ node }">
            <div v-if="node.serverTools" class="server-tools">
              <strong><Activity :size="14" />监控管理</strong>
              <button v-if="engine === 'redis'" class="db-btn" :disabled="disabled" @click="emit('monitor')">监控面板</button>
              <template v-else-if="engine === 'doris'">
                <button v-for="tool in dorisInspections" :key="tool.sql" class="db-btn" :title="tool.sql" :disabled="disabled || busy"
                  @click="emit('inspectServer', tool.sql, tool.label)">{{ tool.label }}<ChevronRight :size="13" /></button>
              </template>
            </div>
            <section v-for="folder in node.folders" :key="folder.id"
              @click.capture="folder.owner && (scope = folder.owner)" @focusin="folder.owner && (scope = folder.owner)">
              <el-dropdown class="folder-menu" trigger="contextmenu" placement="bottom-start" :tabindex="-1">
                <!-- The menu sets aria-expanded on its trigger. The folder has its own independent open state. -->
                <div class="folder-trigger">
                  <button class="folder" :aria-expanded="folder.open" title="单击展开或收起，右键新建查询或刷新" @click="toggle(folder)">
                    <ChevronRight :size="13" class="caret" /><component :is="folder.open ? FolderOpen : Folder" :size="15" />
                    {{ folder.label }}<span v-if="folder.global" class="folder-scope">{{ folder.global === 'server' ? '管理' : '存储' }}</span>
                    <small v-if="folder.loaded">{{ isKeyFolder(folder) ? folder.entries.length : folder.end }}{{ folder.more ? '+' : '' }}</small>
                  </button>
                  <button v-if="folder.kind === createKind" class="db-btn create-object" :title="createLabel"
                    :aria-label="[createLabel, folder.owner?.catalog].filter(Boolean).join(' · ')"
                    :disabled="disabled || busy || folder.loading" @click.stop="startCreate(folder)"><Plus :size="14" /></button>
                  <button class="db-btn refresh-folder" :title="'刷新「' + folder.label + '」'" :aria-label="'刷新「' + folder.label + '」'"
                    :disabled="busy || folder.loading" :aria-busy="folder.loading" @click.stop="reloadFolder(folder)">
                    <LoaderCircle v-if="folder.loading" class="db-spin" :size="13" /><RefreshCw v-else :size="13" />
                  </button>
                </div>
                <template #dropdown>
                  <el-dropdown-menu>
                    <el-dropdown-item :disabled="disabled" @click="emit('query', '')"><Plus :size="14" /> 新建查询</el-dropdown-item>
                    <el-dropdown-item v-if="folder.kind === createKind" :disabled="disabled || busy || folder.loading" @click="startCreate(folder)">
                      <Plus :size="14" /> {{ createLabel }}
                    </el-dropdown-item>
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
                  <template v-for="({ object: item, id, label, depth, prefix, open, count }, i) in visibleRows(folder)"
                    :key="folder.relation || isKeyFolder(folder) ? id : id + ':' + i">
                    <div v-if="!item" class="object-row key-prefix" role="treeitem" :aria-expanded="open"
                      :aria-level="(depth ?? 0) + 1" :style="{ '--key-depth': depth }"
                      :aria-label="'键前缀 ' + prefix" :title="prefix + ' · 已加载 ' + count + ' 个键'"
                      :tabindex="rowTabIndex(folder, i)"
                      @click="toggleExpanded(id)" @keydown.enter.space.self.prevent="toggleExpanded(id)"
                      @keydown.up.down.left.right.self.prevent="selectRelative($event, folder, i)">
                      <ChevronRight class="caret" :size="13" /><component :is="open ? FolderOpen : Folder" :size="14" />
                      <span class="truncate">{{ label }}</span><small>{{ count }}</small>
                    </div>
                    <div v-else class="object-row" role="treeitem" :aria-expanded="folder.relation ? expanded.has(id) : undefined"
                      :aria-level="depth !== undefined ? depth + 1 : undefined" :style="depth !== undefined ? { '--key-depth': depth } : undefined"
                      :aria-label="[item.name, item.comment].filter(Boolean).join(' · ')"
                      @mouseenter="preview($event, item)" @mouseleave="hover = undefined"
                      @focus.self="preview($event, item)" @blur.capture="hover = undefined" @pointerdown="hover = undefined"
                      :tabindex="rowTabIndex(folder, i, item)"
                      :aria-selected="selected === item" @click="selectItem($event, folder, item)"
                      aria-haspopup="menu"
                      @contextmenu="tableMenu($event, folder, item)" @keydown.shift.f10="tableMenu($event, folder, item)"
                      @dblclick="!$event.altKey && openEntry(item, folder.relation)"
                      @keydown.enter.self="openEntry(item, folder.relation)"
                      @keydown.right.self.prevent="folder.relation && expanded.add(id)"
                      @keydown.left.self.prevent="isKeyFolder(folder) ? selectRelative($event, folder, i) : expanded.delete(id)"
                      @keydown.up.self.prevent="selectRelative($event, folder, i)" @keydown.down.self.prevent="selectRelative($event, folder, i)">
                      <button v-if="folder.relation" class="db-btn member-toggle" :aria-expanded="expanded.has(id)"
                        :aria-label="(expanded.has(id) ? '收起' : '展开') + item.name + ' 的成员'" title="列、索引、外键和直接依赖"
                        @click.stop="toggleExpanded(id)" @dblclick.stop><ChevronRight :size="13" /></button>
                      <KeyRound v-if="isKeyFolder(folder)" :size="14" class="key-icon" />
                      <Code2 v-else-if="!folder.relation" :size="14" class="code-icon" />
                      <View v-else-if="viewKind(item)" :size="14" class="view-icon" />
                      <Table2 v-else :size="14" class="table-icon" />
                      <span class="truncate">{{ label ?? item.name }}<small v-if="!folder.owner?.schema && item.schema"> · {{ item.schema }}</small>
                        <small v-if="item.ownerTable && item.ownerTable !== item.comment"> · {{ item.ownerTable }}</small>
                        <small v-if="item.specificName && item.specificName !== item.name && item.specificName !== item.comment"> · {{ item.specificName }}</small>
                        <small v-if="!folder.relation && item.comment && item.comment !== item.name"> · {{ item.comment }}</small>
                      </span>
                      <template v-if="folder.relation">
                        <button class="db-btn quick" :disabled="disabled" title="查看结构" :aria-label="item.name + ' 表结构'" @dblclick.stop @click.stop="activate(item, 'columns')"><ListTree :size="13" /></button>
                        <button class="db-btn quick" :disabled="disabled" title="浏览数据" :aria-label="item.name + ' 数据'" @dblclick.stop @click.stop="activate(item, 'data')"><ChevronRight :size="14" /></button>
                      </template>
                      <button v-else-if="hasDefinition(item)" class="db-btn quick" :disabled="disabled" title="查看创建语句"
                        :aria-label="item.name + ' 创建语句'" @dblclick.stop @click.stop="activate(item, 'ddl')"><FileCode2 :size="14" /></button>
                      <button v-else-if="native" class="db-btn quick" :disabled="disabled" title="生成查询命令"
                        :aria-label="item.name + ' 生成查询'" @dblclick.stop @click.stop="emit('query', commandFor(item))"><FileCode2 :size="14" /></button>
                    </div>
                    <ObjectMembers v-if="folder.relation && expanded.has(id)" :entry="folder.entries[i]" :levels="levels"
                      :engine="engine" :busy="busy || disabled" :load-description="loadDescription" :description-for="descriptionFor"
                      @insert="emit('insert', $event)" @locate="locate" />
                  </template>
                </div>
                <p v-if="!folder.entries.length && !folder.problem" class="browser-empty">{{ !folder.loaded ? (folder.loading ? '正在加载…' : '等待读取…') : '暂无匹配对象' }}</p>
                <div v-if="isKeyFolder(folder) && folder.more" class="objects-count">
                  <span>已加载 {{ folder.entries.length }} 个键</span>
                  <button class="db-btn" :disabled="folder.loading || busy" @click="load(folder, folder.end)">
                    <LoaderCircle v-if="folder.loading" class="db-spin" :size="13" />加载更多键
                  </button>
                </div>
                <div v-else-if="!isKeyFolder(folder) && (folder.offset || folder.more)" class="objects-count">
                  <span>{{ Math.min(folder.offset + 1, folder.end) }} – {{ folder.end }}{{ folder.more ? '+' : '' }}</span>
                  <button class="db-btn" :disabled="!folder.offset || folder.loading || busy" aria-label="上一页对象" @click="load(folder, folder.previous.at(-1))"><ChevronLeft :size="13" /></button>
                  <button class="db-btn" :disabled="!folder.more || folder.loading || busy" aria-label="下一页对象" @click="load(folder, folder.end)"><ChevronRight :size="13" /></button>
                </div>
              </template>
            </section>
          </template>
        </NamespaceBranch>
      </div>
    </div>
    <div v-if="hover" role="tooltip" class="object-preview" :style="{ left: hover.left + 'px', top: hover.top + 'px' }">
      <strong>{{ hover.item.comment?.trim() || hover.item.name }}</strong>
      <small>{{ hover.item.type }} · {{ native ? hover.item.name : qualified(engine, hover.item) }}</small>
    </div>
    <div v-if="selected" class="selected-object">
      <div class="object-identity">
        <b class="truncate" :title="sqlName">{{ selected.name }}</b>
        <button v-if="baseTable(selected) && !session.connection.readOnly && !session.profile.readOnly" class="db-btn"
          :disabled="busy" title="插入 Mock 数据" aria-label="为选中表生成模拟数据" @click="emit('mock', selected)"><DatabaseZap :size="14" /></button>
        <button class="db-btn" :title="native ? '复制名称' : '复制限定名称'" :aria-label="native ? '复制名称' : '复制限定名称'" @click="copyName"><Check v-if="copied" :size="13" /><Copy v-else :size="13" /></button>
        <button class="db-btn" title="插入到编辑器" aria-label="插入对象名" @click="emit('insert', selected.name, isRelation ? selected : undefined)"><MousePointer2 :size="13" /></button>
        <button v-if="isRelation" class="db-btn" title="生成 SELECT" aria-label="生成查询" @click="emit('query', tableSQL(engine, selected))"><FileCode2 :size="13" /></button>
        <button v-if="isRelation" class="db-btn" title="生成 COUNT" aria-label="统计行数" @click="emit('query', 'SELECT COUNT(*) FROM ' + sqlName)"><SquareSigma :size="13" /></button>
      </div>
      <small class="truncate" :title="selected.comment">{{ [viewKind(selected) || selected.type, selected.comment].filter(Boolean).join(' · ') }}</small>
      <div v-if="!isRelation && hasDefinition(selected)" class="object-actions">
        <button class="db-btn" :disabled="disabled" @click="activate(selected, 'ddl')"><FileCode2 :size="14" />查看创建语句</button>
      </div>
      <div v-if="isRelation" class="object-actions">
        <button v-for="(label, key) in titles" :key="key" class="db-btn" :disabled="disabled" @click="activate(selected, key)">{{ label }}</button>
      </div>
    </div>
    <small v-else class="object-tip">{{ native ? '双击查询对象，点击代码图标生成命令' : '双击浏览数据或查看创建语句' }}</small>
    <TableDesigner v-if="designing" :engine="engine" :catalog="scope.catalog" :schema="scope.schema" @close="designing = false"
      @sql="text => { designing = false; emit('query', text) }" />
    <NativeCreateDialog v-if="creating && createNative && visible" :target="creating.target" :connection="connectionName"
      :disabled="!!(disabled || busy || !createKind || !folders.includes(creating.folder))" :run="createNative"
      @close="creating = undefined" @created="created" @editor="text => { creating = undefined; emit('query', text) }" />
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
.connection-head { display: flex; align-items: center; gap: 5px; flex: none; padding: 4px 9px 2px 6px; border-top: 1px solid var(--line); }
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
.object-list { flex: 1; overflow-y: auto; scrollbar-gutter: stable; padding: 0 6px 2px; min-height: 0; }
.server-tools { display: grid; padding: 3px 5px 6px; border-bottom: 1px solid var(--line); }
.server-tools strong { display: flex; align-items: center; gap: 6px; padding: 6px; color: #454b68; }
.server-tools strong svg { color: #268373; }
.server-tools .db-btn { justify-content: space-between; padding-left: 25px; }
.folder { display: flex; align-items: center; gap: 6px; width: 100%; border: 0; border-radius: 5px; background: transparent; color: #454b68; padding: 0 7px; height: 29px; font-weight: 600; }
.folder:hover { background: #eff1f9; }
.folder-menu, .folder-trigger { display: flex; align-items: center; width: 100%; min-width: 0; font-size: inherit; }
.folder-trigger .folder { flex: 1; min-width: 0; white-space: nowrap; overflow: hidden; }
.folder-trigger .refresh-folder { min-width: 22px; height: 23px; padding: 0 3px; color: #75809d; }
.folder-trigger .refresh-folder:hover { color: var(--accent-dark); }
.folder-trigger .create-object { min-width: 22px; height: 23px; padding: 0 3px; color: var(--accent-dark); }
.folder svg { color: #8376cf; }
.folder .caret { color: #7c86a2; }
.folder[aria-expanded=true] .caret { transform: rotate(90deg); }
.folder small { font-weight: 500; margin-left: auto; }
.db-objects .exact-filter { max-width: calc(100% - 18px); margin-left: 18px; color: var(--accent-dark); background: #f0effe; }
.code-icon { color: #956039; }
.key-icon { color: #b06c21; flex: none; }
.object-row { padding: 0 3px 0 27px; height: 28px; border-radius: 5px; cursor: pointer; outline-offset: -2px; gap: 3px; }
.object-row[aria-level] { margin-left: min(calc(var(--key-depth) * 14px), 40%); }
.object-row[aria-level] span { white-space: pre; }
.key-prefix { padding: 0 8px 0 11px; color: #454b68; font-weight: 500; }
.key-prefix svg { flex: none; color: #8376cf; }
.key-prefix .caret, .key-prefix small { color: #7c86a2; }
.key-prefix[aria-expanded=true] .caret { transform: rotate(90deg); }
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

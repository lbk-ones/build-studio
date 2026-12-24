<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onMounted, provide, ref, shallowRef, watch, watchEffect } from 'vue'
import { ElDropdown, ElDropdownItem, ElDropdownMenu, type InputInstance } from 'element-plus'
import {
  AlignLeft, BadgeCheck, BookOpen, ChevronDown, CircleAlert, Columns2, Copy, CopyPlus, Download, Eraser, FileCode2, FilePlus2,
  FolderOpen, GitBranch, History, ListTree, Pencil, LoaderCircle, LockKeyhole, PanelLeftClose, PanelLeftOpen, PanelsTopLeft, Play, Plus, Save,
  PanelRightClose, PanelRightOpen, RefreshCcw, RotateCcw, Rows3, Search, Settings2, Square, Star, Table2, TableProperties, Trash2,
  Unplug, View, X, Zap,
} from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { api, errorText, useStudio } from '../studio'
import { db, localDatabaseID, type Column, type DBObject, type Script } from './api'
import { analytical, baseTable, objectKey, qualified, quote, scopeNames, viewKind } from './dialect'
import { parseOrder } from './gridSql'
import SortChoice from './SortChoice.vue'
import PageSizeSelect from './PageSizeSelect.vue'
import StructurePreview from './StructurePreview.vue'
import { refreshTasks } from './refreshTasks'
import { isView, type TableAction } from './tableActions'
import ConnectionManager from './ConnectionManager.vue'
import TransactionButtons from './TransactionButtons.vue'
import { type ConnectionMode, closeTargets, completeColumns, type CloseMode, hasDraft, objectRequest, sessionScope, useWorkspace, type Session, type Tab } from './workspace'
import { splitSQL, type RunMode, type Statement } from './sqlScript'
import { resolveTable } from './sqlCompletion'
import { templatesFor, type SQLTemplate } from './sqlTemplates'
import { alt, shortcutTitle } from './sqlShortcuts'
import ObjectBrowser from './ObjectBrowser.vue'
import TabStrip from './TabStrip.vue'
import DbEngineIcon from './DbEngineIcon.vue'
import { nativeEngine, profileEngine } from './engineTemplate'
import { nativeStatement } from './nativeCommands'
import ObjectDetails from './ObjectDetails.vue'
import SqlEditor from './SqlEditor.vue'
import SqlCleanupButtons from './SqlCleanupButtons.vue'
import ResultPane from './ResultPane.vue'
import ResultTablePicker from './ResultTablePicker.vue'
import ResizeHandle from './ResizeHandle.vue'
import ScriptLibrary from './ScriptLibrary.vue'
import ScriptSidebar from './ScriptSidebar.vue'
import ClauseInput from './ClauseInput.vue'

const TableTools = defineAsyncComponent(() => import('./TableTools.vue'))
const MockDialog = defineAsyncComponent(() => import('./MockDialog.vue'))
const ConnectionProperties = defineAsyncComponent(() => import('./ConnectionProperties.vue'))
const RedisMonitor = defineAsyncComponent(() => import('./RedisMonitor.vue'))
const monitoring = ref(false)
const Notebook = defineAsyncComponent(() => import('./Notebook.vue'))
const props = defineProps<{ session: Session, active: boolean, agent: string }>()
const databaseActive = computed(() => props.active && !props.session.expired && !props.session.closing)
provide('databaseActive', databaseActive)
const emit = defineEmits<{ reconnect: [], disconnect: [] }>()
const {
  activateTab, navigationBlocked, waiting, engine, tabs, tab, current, editor, result, history, pageSize, timeout, busy, readOnly, gridBusy, metadataBusy,
  jobs, mainBusy, currentJob, metadataLocked, metadataBlocked, pooled, parallel, transactionLost, transactionBlocked,
  inTransaction, cancelJob, stopping, checkConnections, changeMode, resetLane, contextFor,
  scripts, closedScripts, forgetScript, backTarget, goBack,
  savedScripts, hiddenScripts, availableScripts, scriptTab,
  issue, objectsRevision, cancelled, newTab, closeTab, closeResult, execute, inspect, openObject, browse, reloadColumns, runTableOperation, createNative,
  metadata, describe, loadDescription, descriptionFor, flip, transaction, transactionChanged, setGridBusy, stop, resetMetadata,
  refreshing, refreshResult, resizeResult, invalidateFolder,
} = useWorkspace(props.session, () => databaseActive.value)
const profile = computed(() => props.session.profile)
const native = computed(() => nativeEngine(engine.value))
function previewNative(command: string, name: string) {
  if (busy.value || gridBusy.value || !command) return
  const statement = nativeStatement(engine.value, command)
  if (statement.write) return
  createQuery(command, name)
  run('statement', [statement])
}
function inspectServer(sql: string, label: string) {
  if (engine.value !== 'doris' || busy.value || gridBusy.value || !databaseActive.value) return
  const statements = splitSQL(sql, 'doris')
  createQuery(sql, label)
  if (statements.length === 1 && !statements[0].write && statements[0].verb === 'SHOW') run('statement', statements)
}
const templates = computed(() => templatesFor(engine.value, props.session.connection.version, props.session.connection.catalog))
const sqlEditor = ref<InstanceType<typeof SqlEditor>>()
const resultPane = ref<InstanceType<typeof ResultPane>>()
const browser = ref<InstanceType<typeof ObjectBrowser>>()
const strip = ref<{ reveal: (focus?: boolean) => void, show: () => void }>()
const tabLabel = (item: Tab) => item.table ? qualified(engine.value, item.table) : item.title
function tabDescription(item: Tab) {
  if (item.kind === 'query') return ['SQL 脚本', item.origin].filter(Boolean).join(' · ')
  return (item.kind === 'table' ? '表数据' : '对象结构') + ' · ' + tabLabel(item)
}
function matchesTab(item: Tab, needle: string) {
  return [item.title, tabDescription(item), item.table && [...scopeNames(engine.value, item.table), item.table.name].join('.')]
    .some(value => value?.toLowerCase().includes(needle))
}
const filterInput = ref<InstanceType<typeof ClauseInput>>()
const filterColumns = computed(() => tab.value?.description?.columns ?? result.value?.pages[result.value.page]?.response.columns ?? [])
const modal = shallowRef<{ title: string, body: string, code?: string, action: string, run: () => void }>()
const notebook = ref<'history' | 'favorites' | 'new'>()
const settings = ref(false)
const studio = useStudio()
const choosingScript = ref(false)
const library = ref(false)
const saveTarget = shallowRef<Tab>()
const saving = ref(false)
const closeBlocked = computed(() => saving.value || gridBusy.value)
const canClose = (item: Tab) => !closeBlocked.value && !item.transaction && (!jobs.has(item.id) || (item.mode !== 'independent' && jobs.get(item.id)?.refreshing))
const scriptName = ref('')
const renameTarget = shallowRef<Tab>()
const renameInput = ref<InputInstance>()
const showScripts = ref(true)
const scriptsWidth = ref(144)
const preview = ref<InstanceType<typeof StructurePreview>>()
const previewOpen = ref(false)
const previewWidth = ref(320)
const sortChoice = shallowRef<{ item: Tab, fields: string[] }>()
const locating = ref<string[][]>()
// Keep CodeMirror's per-document undo history alive while every script is
// closed. Only an open editor can receive inserts from the object browser.
const editorDocument = computed(() => editor.value ?? closedScripts.value[0])
let scriptRequest = 0
async function listScripts(visible: boolean) {
  if (!visible) return
  const request = ++scriptRequest
  try {
    const items = await db.scripts(profile.value.id)
    if (request === scriptRequest) savedScripts.value = items
  } catch (reason) { if (request === scriptRequest) issue.value = errorText(reason) }
}
watch(() => props.active && showScripts.value && !library.value, listScripts, { immediate: true })
async function loadScript(id: string) {
  if (choosingScript.value || gridBusy.value) return
  choosingScript.value = true
  try {
    const script = await db.readScript(profile.value.id, id)
    if (props.active) openScript(script)
  } catch (reason) { issue.value = errorText(reason) }
  finally { choosingScript.value = false }
}
const tableTool = shallowRef<{ kind: TableAction, table: DBObject, selected: string[] }>()
const properties = ref(false)
const contextMenu = shallowRef<{ item: Tab | DBObject | null, x: number, y: number }>()
const tabTarget = computed(() => contextMenu.value?.item && 'kind' in contextMenu.value.item ? contextMenu.value.item : undefined)
const tableTarget = computed(() => contextMenu.value?.item && 'type' in contextMenu.value.item ? contextMenu.value.item : undefined)
const viewTarget = computed(() => {
  const target = tableTarget.value ?? tabTarget.value?.table
  return isView(target) ? target : undefined
})
const menu = ref<HTMLDivElement>()
const closeModes: Record<CloseMode, string> = {
  current: '关闭当前标签', left: '关闭左侧标签', right: '关闭右侧标签', others: '关闭其他标签',
  nonScripts: '关闭所有非脚本标签', all: '关闭所有标签',
}
const saveError = ref('')
const searchSide = ref(true)
const sidebar = ref(245)
const defaultEditorPercent = 75
const split = ref(defaultEditorPercent)
const collapse = computed(() => !!tab.value?.resultsCollapsed)
const fullscreen = ref(false)
const objects = shallowRef<DBObject[]>([])
const position = ref({ line: 1, column: 1, selection: 0 })
const first = computed(() => tab.value?.kind === 'query')
const query = computed(() => first.value && !fullscreen.value)
const showPreview = computed(() => previewOpen.value && query.value)
const showList = computed(() => showScripts.value && !fullscreen.value && !showPreview.value)
const scope = computed(() => {
  return scopeNames(engine.value, contextFor(tab.value)).join(' / ') || sessionScope(props.session)
})
const contextLabel = computed(() => [profile.value.name, scope.value].filter(Boolean).join(' · '))
const differentScope = computed(() => first.value && !!tab.value?.origin && tab.value.origin !== scope.value)
const mainRows = computed(() => {
  if (!first.value || fullscreen.value) return 'minmax(0,1fr)'
  if (collapse.value) return 'minmax(0,1fr) 34px'
  // Compact results need 28px for the header, 76px for the grid and 30px for paging.
  return `clamp(88px, calc((100% - 4px) * ${split.value / 100}), calc(100% - 138px)) 4px minmax(0,1fr)`
})
function focus() { void nextTick(() => { if (props.active) sqlEditor.value?.focus() }) }
async function openPreview(table?: DBObject) {
  contextMenu.value = undefined
  if (native.value || gridBusy.value || !databaseActive.value) return
  if (!first.value) {
    if (editor.value) select(editor.value)
    else createQuery()
  }
  fullscreen.value = false
  previewOpen.value = true
  await nextTick()
  preview.value?.open(table)
}
function closePreview() {
  previewOpen.value = false
  focus()
}
function toggleList() {
  if (showPreview.value) { showScripts.value = true; closePreview() }
  else showScripts.value = !showScripts.value
}
function createQuery(sql = '', title = '', origin = '') {
  if (gridBusy.value) return
  notebook.value = undefined
  fullscreen.value = false
  newTab('query', sql, undefined, title, origin)
  focus()
}
function askClear() {
  const target = tab.value
  if (!query.value || !target?.sql) return
  const before = target.sql
  modal.value = {
    title: '清空编辑器', body: '确定清空「' + target.title + '」的全部内容？可撤销，已保存的脚本和查询结果会保留。',
    action: '清空', run: () => {
      if (query.value && target === tab.value && target.sql === before) sqlEditor.value?.clear()
    },
  }
}
async function useTemplate(item: SQLTemplate) {
  if (gridBusy.value || !databaseActive.value) return
  // Preserve any previous query, its caret and results.
  if (tab.value?.kind !== 'query' || tab.value.sql.trim() || tab.value.results.length) createQuery('', item.detail)
  fullscreen.value = false
  const target = tab.value
  await nextTick()
  if (databaseActive.value && target === tab.value) sqlEditor.value?.insertTemplate(item.text)
}
function changeSQL(value: string) {
  if (!editor.value) return
  if (!value.trim()) editor.value.origin = ''
  else if (!editor.value.origin) editor.value.origin = scope.value
  editor.value.sql = value
}
async function scriptFile(save: boolean) {
  if (choosingScript.value || gridBusy.value) return
  choosingScript.value = true
  try {
    if (save) {
      const item = tab.value
      if (item?.kind !== 'query' || !item.sql.trim()) return
      const name = await api.DatabaseSaveScript({ name: item.title, sql: item.sql })
      if (name) {
        if (!item.script) item.title = name
        studio.tell('已保存 ' + name)
      }
    } else {
      const script = await api.DatabaseOpenScript()
      if (script) createQuery(script.sql, script.name)
    }
  } catch (error) { issue.value = errorText(error) }
  finally { choosingScript.value = false }
}
function openScript(script: Script) {
  if (gridBusy.value) return
  library.value = fullscreen.value = false
  select(scriptTab(script))
}
function saveScript() {
  const item = tab.value
  if (saving.value || item?.kind !== 'query') return
  if (!item.script) return rename(item)
  if (!item.sql.trim()) { issue.value = '请输入要保存的 SQL'; return }
  void persist(item, item.script.name, item.script)
}
async function persist(item: Tab, name: string, previous?: Script) {
  if (saving.value || !name.trim()) return
  saving.value = true
  saveError.value = ''
  try {
    const saved = await db.storeScript({
      profileId: profile.value.id, id: previous?.id ?? '', revision: previous?.revision ?? '', updatedAt: 0,
      name, sql: item.sql, scope: item.origin || scope.value,
    })
    item.script = saved
    item.title = saved.name
    saveTarget.value = undefined
    renameTarget.value = undefined
    void listScripts(true)
    studio.tell('已保存脚本「' + saved.name + '」')
  } catch (reason) {
    if (previous && !renameTarget.value) {
      scriptName.value = previous.name + ' 副本'
      saveTarget.value = item
    }
    saveError.value = errorText(reason)
  } finally {
    saving.value = false
    if (renameTarget.value) selectScriptName()
  }
}
function insert(name: string, relation?: DBObject) {
  if (gridBusy.value) return
  const text = native.value ? name : relation ? qualified(engine.value, relation) : quote(engine.value, name)
  if (!editor.value) return createQuery(text)
  current.value = editor.value.id
  fullscreen.value = false
  void nextTick(() => { sqlEditor.value?.insert(text) })
}
function run(mode: RunMode, statements: Statement[], started = performance.now()) {
  const target = tab.value
  if (busy.value || transactionLost.value || target?.kind !== 'query') return
  const originalSession = props.session.connection.sessionId
  const originalTransaction = inTransaction.value
  const go = () => {
    if (target !== tab.value || originalSession !== props.session.connection.sessionId || originalTransaction !== inTransaction.value) {
      issue.value = '连接或事务状态已改变，请重新确认后执行'
      return
    }
    fullscreen.value = false
    target.origin = scope.value
    void execute(target, statements, mode, undefined, started)
  }
  const writes = statements.filter(stmt => stmt.write)
  if (readOnly.value && engine.value === 'dm' && writes.some(stmt => stmt.verb === 'EXPLAIN')) {
    issue.value = '达梦只读连接请使用 EXPLAIN SELECT …，EXPLAIN FOR 和 EXPLAIN AS … FOR 需要可写连接'
    return
  }
  if (!writes.length || mode === 'explain') return go()
  if (readOnly.value) { issue.value = '当前连接为只读模式，无法提交可能写入数据的语句'; return }
  modal.value = {
    title: native.value ? '确认执行命令' : '确认执行 SQL',
    body: (differentScope.value ? `这段 SQL 来自 ${target.origin}。` : '') +
      `将在 ${contextLabel.value} 执行 ${statements.length} 条语句，其中 ${writes.length} 条可能修改数据或结构。` +
      (inTransaction.value ? '当前已开启事务，部分数据库可能自动提交 DDL。' : '当前为自动提交模式，已执行的修改可能无法撤销。'),
    code: writes.map(stmt => stmt.sql).join(';\n\n'), action: '执行',
    run: () => { started = performance.now(); go() },
  }
}
function tableAction(kind: TableAction, table = tableTarget.value, selected: string[] = []) {
  contextMenu.value = undefined
  if (!table || (kind === 'dropView' ? !isView(table) : !baseTable(table)) || !databaseActive.value || busy.value || (kind !== 'view' && readOnly.value)) return
  tableTool.value = { kind, table: { ...table }, selected }
}
watch(() => props.session.connection, () => {
  monitoring.value = false
  contextMenu.value = undefined
  tableTool.value = undefined
})
function showMenu(event: MouseEvent | KeyboardEvent, item: Tab | DBObject | null) {
  event.preventDefault()
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
  const pointer = event instanceof MouseEvent && (event.clientX || event.clientY)
  contextMenu.value = { item, x: pointer ? event.clientX : rect.left, y: pointer ? event.clientY : rect.bottom }
  void nextTick(() => {
    if (!menu.value || !contextMenu.value) return
    const { width, height } = menu.value.getBoundingClientRect()
    menu.value.style.left = Math.max(4, Math.min(contextMenu.value.x, window.innerWidth - width - 6)) + 'px'
    menu.value.style.top = Math.max(4, Math.min(contextMenu.value.y, window.innerHeight - height - 6)) + 'px'
    menu.value.querySelector<HTMLButtonElement>('button:enabled')?.focus()
  })
}
watchEffect(cleanup => {
  if (!contextMenu.value) return
  const dismiss = (e: Event) => { if (!menu.value?.contains(e.target as Node)) contextMenu.value = undefined }
  document.addEventListener('pointerdown', dismiss, true)
  document.addEventListener('focusin', dismiss, true)
  cleanup(() => {
    document.removeEventListener('pointerdown', dismiss, true)
    document.removeEventListener('focusin', dismiss, true)
  })
})
function askClose(item: Tab, mode: CloseMode = 'current') {
  contextMenu.value = undefined
  if (closeBlocked.value) return
  const targets = closeTargets(tabs.value, item, mode)
  if (targets.some(t => !canClose(t))) {
    issue.value = '请先停止目标标签中的操作，并提交或回滚独立事务'
    return
  }
  const pinned = targets.filter(t => t.mode === 'independent')
  const run = () => { if (targets.every(canClose)) targets.forEach(closeTab) }
  if (!pinned.length) return run()
  modal.value = { title: '关闭独立连接', body: '将释放这些脚本的独立连接，临时表和会话变量会丢失。',
    code: pinned.map(t => t.title).join('\n'), action: '关闭', run }
}
function removeClosed() {
  const items = closedScripts.value
  if (!items.length || saving.value || gridBusy.value) return
  const drafts = items.filter(hasDraft)
  const remove = () => { closedScripts.value = [] }
  if (!drafts.length) return remove()
  modal.value = {
    title: '关闭所有已关闭脚本',
    body: `将移除本次连接的全部 ${items.length} 条已关闭记录，其中 ${drafts.length} 条有未保存的修改。已打开的标签和脚本库不受影响。`,
    code: drafts.map(item => item.title).join('\n'), action: '丢弃修改并关闭所有', run: remove,
  }
}
function removeRecord(item: Tab) {
  const remove = () => forgetScript(item)
  if (!hasDraft(item)) return remove()
  modal.value = { title: '移除编辑记录', body: '将丢弃「' + item.title + '」未保存的修改。脚本库中的内容会保留。',
    action: '丢弃修改', run: remove }
}
function toggleSplit(item: Tab) {
  contextMenu.value = undefined
  if (item.kind !== 'query' || gridBusy.value) return
  fullscreen.value = false
  item.split = !item.split
  select(item)
}
function rename(item: Tab) {
  contextMenu.value = undefined
  if (item.kind !== 'query' || saving.value) return
  scriptName.value = item.title
  saveError.value = ''
  renameTarget.value = item
}
function selectScriptName() {
  // Element Plus focuses the dialog container on its next tick. Select the
  // text just after that focus transfer, before the first visible frame.
  const input = renameInput.value
  requestAnimationFrame(() => {
    if (!input || renameInput.value !== input || saving.value) return
    input.focus()
    input.select()
  })
}
function applyRename() {
  const item = renameTarget.value
  if (item) void persist(item, scriptName.value.trim(), item.script)
}
const connectionModes = [
  { key: 'auto', label: '自动分配', detail: '普通读查询可并行，写入和事务使用共享连接' },
  { key: 'shared', label: '共享连接', detail: '固定使用共享连接，保留临时表和会话变量' },
  { key: 'independent', label: '独立连接', detail: '仅供本脚本使用，事务与其他标签隔离' },
] as const
const mode = computed(() => connectionModes.find(m => m.key === tab.value?.mode) ?? connectionModes[0])
const independent = computed(() => mode.value.key === 'independent')
function chooseMode(next: ConnectionMode) {
  const item = tab.value
  if (!item || item.kind !== 'query' || next === mode.value.key || busy.value || item.transaction || transactionLost.value) return
  const run = () => { if (item === tab.value && !busy.value && !item.transaction && !transactionLost.value) changeMode(item, next) }
  if (independent.value || props.session.transaction || item.results.some(r => r.cursor)) {
    modal.value = { title: '切换脚本连接',
      body: (independent.value ? '将释放此脚本的独立连接，临时表和会话变量会丢失。' :
        props.session.transaction ? '共享事务尚未结束。独立连接不会加入该事务。' : '') +
        '保留已加载的结果，继续翻页需要重新查询。', action: '切换', run }
  } else run()
}
function forceStop() {
  const job = currentJob.value
  if (!job?.operationId) return
  const target = job.operationId
  modal.value = {
    title: '强制终止当前操作',
    body: '将关闭执行当前操作的物理连接，原事务和游标将失效。已发送的写入可能已生效，请核对执行结果。',
    action: '强制终止', run: () => {
      if (job === currentJob.value && target === job.operationId) void cancelJob(job, true)
    },
  }
}
function restore() {
  const item = tab.value
  modal.value = {
    title: '恢复连接', body: '请先核对原事务和写入结果。恢复后使用新的连接，临时表和会话变量将重置，不会重新执行之前的 SQL。',
    action: '已核对，恢复连接', run: () => { if (item === tab.value) void resetLane() },
  }
}
function confirmTransaction(action: 'commit' | 'rollback') {
  const label = action === 'commit' ? '提交事务' : '回滚事务'
  const target = tab.value
  const sessionId = props.session.connection.sessionId
  modal.value = { title: label,
    body: (independent.value ? '仅针对「' + target?.title + '」的独立连接。' : contextLabel.value + ' 的共享事务包含其他共享标签中的修改。') + (action === 'commit'
      ? '本次提交将保存此连接中所有尚未提交的修改。' : '本次回滚将撤销此连接中所有尚未提交的修改。'),
    action: label, run: () => {
      if (target === tab.value && props.session.connection.sessionId === sessionId) void transaction(action)
    } }
}
function confirm() {
  const next = modal.value?.run
  modal.value = undefined
  next?.()
}
function favorite() {
  if (!sqlEditor.value?.selected().trim()) { issue.value = '请输入或选中要收藏的 SQL'; return }
  notebook.value = 'new'
}
function refresh(allFields = false) {
  if (tab.value?.kind === 'table') {
    void browse(tab.value, result.value?.appliedFilter ?? '', result.value?.appliedOrder ?? '', allFields ? [] : result.value?.appliedFields)
    return
  }
  if (result.value?.sql) createQuery(result.value.sql)
}
async function showStructure(path?: string[], source: { catalog: string, schema: string } = contextFor(tab.value), action: 'result' | 'locate' = 'result') {
  const connection = props.session.connection
  const origin = tab.value
  const entry = result.value
  const fromResult = action === 'result' ? { fullscreen: fullscreen.value } : undefined
  if (!origin || navigationBlocked.value) return
  try {
    const table = origin.table ?? (path && await resolveTable(engine.value, {
      tables: () => objects.value, connection: () => source, lookup: browser.value?.lookup,
    }, path))
    if (!table || tab.value !== origin || connection !== props.session.connection || !databaseActive.value) return
    if (result.value !== entry) return
    if (action !== 'locate') return await openObject(table, 'columns', fromResult)
    searchSide.value = true
    await nextTick()
    if (connection === props.session.connection) await browser.value?.locate(table)
  } catch (reason) { if (tab.value === origin && connection === props.session.connection) issue.value = errorText(reason) }
}
function locateResult(path?: string[]) {
  locating.value = undefined
  const refs = [...new Map((result.value?.references ?? []).map(p => [JSON.stringify(p), p])).values()]
  if (!path && !tab.value?.table && refs.length > 1) { locating.value = refs; return }
  void showStructure(path ?? refs[0], result.value?.scope, 'locate')
}
function resetFilter() {
  if (tab.value?.kind !== 'table') return
  tab.value.filter = tab.value.order = ''
  void browse(tab.value)
}
function applyConditions() {
  const item = tab.value
  if (item?.kind !== 'table' || busy.value) return
  const order = item.order.trim()
  if (order && order === result.value?.appliedOrder?.trim()) {
    void browse(item, item.filter, order, result.value.appliedFields)
    return
  }
  const terms = parseOrder(engine.value, order, filterColumns.value)
  if (terms?.length) {
    sortChoice.value = { item, fields: terms.map(t => filterColumns.value[t.index].name) }
  } else void browse(item)
}
function applySort(only: boolean) {
  const choice = sortChoice.value
  sortChoice.value = undefined
  if (!choice || choice.item !== tab.value || !databaseActive.value || busy.value) return
  void browse(choice.item, choice.item.filter, choice.item.order, only ? choice.fields : [])
}
const mock = shallowRef<{ table: DBObject, columns: Column[] }>()
async function startMock(table?: DBObject) {
  if (!table || !baseTable(table) || readOnly.value || busy.value || props.session.busy || metadataBusy.value) return
  const owner = tab.value
  const connection = props.session.connection.sessionId
  if (result.value) {
    const job = refreshTasks.current(result.value.id)
    if (job) refreshTasks.stop(job, '已打开模拟数据工具')
  }
  try {
    const info = await metadata({ action: 'describe', ...objectRequest(table) })
    if (!databaseActive.value || connection !== props.session.connection.sessionId || tab.value !== owner || busy.value) return
    if (!completeColumns(info)) { issue.value = '未取得完整列定义，请先刷新表结构'; return }
    mock.value = { table, columns: info.columns }
  } catch (error) { issue.value = errorText(error) }
}
function mockFinished(table: DBObject) {
  const item = tab.value
  if (databaseActive.value && item?.kind === 'table' && item.table && objectKey(item.table) === objectKey(table))
    refresh()
}
function draftClause(field: 'order' | 'filter', clause: string) {
  const item = tab.value
  if (item?.kind !== 'table' || busy.value) return
  item[field] = field === 'filter' && item.filter.trim() ? '(' + item.filter.trim() + ') AND ' + clause : clause
  if (field === 'order') return
  void nextTick(() => {
    filterInput.value?.focusEnd()
  })
  studio.tell('条件已填入，按 Enter 或点击应用后执行')
}
function returnFromView() {
  if (gridBusy.value) return
  if (first.value && fullscreen.value) {
    fullscreen.value = false
    focus()
    return
  }
  const target = goBack()
  if (!target) return
  if (target.kind === 'script') return focus()
  fullscreen.value = target.origin.fullscreen
  void nextTick(() => {
    if (props.active && tab.value === target.tab) resultPane.value?.focusResult()
  })
}
// A structure or result tab can have focus outside the session panel.
watchEffect(cleanup => {
  if (!props.active || (!backTarget.value && !(first.value && fullscreen.value))) return
  const back = (event: KeyboardEvent) => {
    if (!event.altKey || event.key !== 'ArrowLeft' || event.isComposing || event.defaultPrevented || event.repeat ||
        event.ctrlKey || event.metaKey || event.shiftKey || contextMenu.value ||
        (event.target instanceof HTMLElement && event.target.closest('input, textarea, [contenteditable=true]')) ||
        document.querySelector('[role="dialog"]')) return
    event.preventDefault()
    returnFromView()
  }
  window.addEventListener('keydown', back)
  cleanup(() => window.removeEventListener('keydown', back))
})
function key(event: KeyboardEvent) {
  if (event.isComposing || event.defaultPrevented || !(event.ctrlKey || event.metaKey) || gridBusy.value) return
  if (!event.shiftKey && !event.altKey && event.key.toLowerCase() === 'p' && tab.value) {
    strip.value?.show()
  } else if (event.key === 'PageUp' || event.key === 'PageDown') {
    if (!tab.value) return
    const index = tabs.value.indexOf(tab.value) + (event.key === 'PageDown' ? 1 : -1)
    select(tabs.value[(index + tabs.value.length) % tabs.value.length])
    if (!first.value) void nextTick(() => strip.value?.reveal(true))
  } else if (event.altKey && event.key.toLowerCase() === 't') createQuery()
  else if (!event.altKey && event.shiftKey && event.key.toLowerCase() === 'o') void openPreview()
  else if (!event.altKey && event.key.toLowerCase() === 'o') void scriptFile(false)
  else if (event.shiftKey && event.key.toLowerCase() === 's') void scriptFile(true)
  else if (event.altKey || !first.value || (event.target as HTMLElement)?.closest('input, textarea, [contenteditable=true], .db-grid')) return
  else if (event.key === 'Enter') sqlEditor.value?.run(event.shiftKey ? 'script' : 'statement')
  else if (event.key.toLowerCase() === 's') saveScript()
  else if (event.shiftKey && event.key.toLowerCase() === 'f') void sqlEditor.value?.format()
  else return
  event.preventDefault()
}
function select(item: Tab) {
  if (gridBusy.value) return
  if (item === tab.value) strip.value?.reveal()
  void activateTab(item)
  if (item.kind === 'query') focus()
}
watch(current, () => { fullscreen.value = false }, { flush: 'sync' })
watch(() => result.value?.id, () => { locating.value = undefined })
watch(current, () => { sortChoice.value = undefined }, { flush: 'post' })
onMounted(focus)
watch(databaseActive, active => {
  if (!active) { sortChoice.value = undefined; locating.value = undefined; previewOpen.value = false }
  if (!active) { tableTool.value = undefined; contextMenu.value = undefined; settings.value = false; modal.value = undefined; notebook.value = undefined }
  else if (query.value) focus()
})
</script>

<template>
  <div class="session-shell" @keydown="key">
    <div v-if="session.expired" class="session-banner" role="alert">
      <Unplug :size="15" /><span>会话已断开，编辑内容已保留。{{ session.transaction || session.independentTransaction || session.unconfirmed ? '请核对原事务和写入结果，重新连接后无法继续原事务。' : '' }}</span>
      <button class="db-btn" :disabled="session.closing || !!session.busy || session.reconnecting" @click="emit('reconnect')">
        <RefreshCcw :size="13" :class="{ 'db-spin': session.reconnecting }" />{{ session.reconnecting ? '正在重连' : '重新连接' }}
      </button>
    </div>
    <div v-else-if="transactionLost" class="session-banner" role="alert">
      <Unplug :size="15" /><span>{{ independent ? '脚本独立连接' : '共享连接' }}已失效，原事务无法继续，请核对执行结果。</span>
      <button class="db-btn" :disabled="busy" @click="restore"><RefreshCcw :size="13" />恢复连接</button>
    </div>
    <div v-if="issue" class="session-banner" role="alert">
      <CircleAlert :size="15" /><span>{{ issue }}</span><button class="db-btn" aria-label="关闭提示" @click="issue = ''"><X :size="14" /></button>
    </div>
    <div v-if="tab && differentScope" class="session-banner" role="status">
      <CircleAlert :size="15" /><span>这段 SQL 来自 {{ tab.origin }}，当前默认范围为 {{ scope || '数据库默认值' }}。执行前请核对未限定的表名。</span>
      <button class="db-btn" @click="tab.origin = scope">使用当前范围</button>
    </div>
    <div class="session-body" :style="{ gridTemplateColumns: searchSide ? 'min(' + sidebar + 'px, 38%) 4px minmax(0, 1fr)' : 'minmax(0, 1fr)' }">
      <ObjectBrowser ref="browser" :key="engine" v-show="searchSide" initially-collapsed :session="session" :revision="objectsRevision" :request="metadata" :disabled="navigationBlocked" :busy="metadataBlocked"
        :visible="searchSide && databaseActive" :load-description="loadDescription" :description-for="descriptionFor" :create-native="createNative"
        :can-locate="!!tab?.table || !!result?.references?.length" @locate="locateResult()" @preview="openPreview"
        @refresh="resetMetadata" @update="items => objects = items" @open="openObject" @query="createQuery" @command="previewNative" @insert="insert" @error="issue = $event"
        @monitor="monitoring = true" @inspect-server="inspectServer"
        @table-menu="showMenu" @connection-menu="showMenu($event, null)" @mock="startMock" @refresh-folder="invalidateFolder" />
      <ResizeHandle v-if="searchSide" v-model="sidebar" :min="210" :max="490" :reset="245" />
      <section class="workbench">
        <header class="tabs-head">
          <button class="db-btn" :title="searchSide ? '收起对象浏览器' : '展开对象浏览器'" aria-label="切换对象浏览器" :aria-expanded="searchSide" @click="searchSide = !searchSide">
            <PanelLeftClose v-if="searchSide" :size="15" /><PanelLeftOpen v-else :size="15" />
          </button>
          <TabStrip ref="strip" workspace :items="tabs" :current="tab" :active="active" :disabled="gridBusy"
            :id-of="item => item.id" :title-of="tabLabel" :matches-text="matchesTab" @select="select">
            <template #default="{ choose, tabKey }">
              <div v-for="(item, index) in tabs" :key="item.id" role="tab" class="work-tab" :tabindex="item === tab ? 0 : -1"
                :title="tabLabel(item)" :aria-selected="item === tab"
                @contextmenu.prevent="showMenu($event, item)" @keydown.shift.f10.prevent="showMenu($event, item)" @dblclick.self="rename(item)"
                @click="choose(item)" @keydown.self="tabKey($event, index)" @auxclick.middle="askClose(item)">
                <LoaderCircle v-if="jobs.has(item.id)" :size="14" class="db-spin" :aria-label="jobs.get(item.id)?.label" />
                <GitBranch v-else-if="item.transaction" :size="14" class="rollback" aria-label="独立事务中" />
                <FileCode2 v-else-if="item.kind === 'query'" :size="14" />
                <ListTree v-else-if="item.kind === 'object'" :size="14" /><Table2 v-else :size="14" />
                <span class="truncate" @dblclick="rename(item)">{{ item.title }}</span>
                <span v-if="hasDraft(item)" title="有未保存的修改">●</span>
                <button class="db-btn" :tabindex="item === tab ? 0 : -1" :disabled="!canClose(item)" :aria-label="'关闭 ' + item.title" title="关闭标签" @dblclick.stop @click.stop="askClose(item)"><X :size="12" /></button>
              </div>
            </template>
            <template #option="{ item }">
              <FileCode2 v-if="item.kind === 'query'" :size="15" />
              <ListTree v-else-if="item.kind === 'object'" :size="15" /><Table2 v-else :size="15" />
              <span class="identity">
                <b class="truncate">{{ item.title }}{{ hasDraft(item) ? ' ●' : '' }}</b>
                <small class="truncate">{{ tabDescription(item) }}</small>
              </span>
              <LoaderCircle v-if="jobs.has(item.id)" :size="13" class="db-spin" aria-label="执行中" />
              <GitBranch v-else-if="item.transaction" :size="13" class="rollback" aria-label="事务中" />
            </template>
          </TabStrip>
          <button class="db-btn" :title="shortcutTitle('新建查询', alt, 'T')" aria-label="新建查询" :disabled="gridBusy" @click="createQuery()"><Plus :size="16" /></button>
          <span v-if="pooled || !first" class="db-divider" />
          <el-dropdown v-if="tab && first && databaseActive && parallel && !native" trigger="click" placement="bottom-end" :disabled="busy || !!tab.transaction || transactionLost">
            <button class="db-btn script-mode" :class="{ picked: mode.key !== 'auto' }" :title="mode.detail" aria-label="脚本连接模式" :disabled="busy || !!tab.transaction || transactionLost">
              <GitBranch :size="14" />{{ mode.label }}<ChevronDown :size="12" />
            </button>
            <template #dropdown>
              <el-dropdown-menu>
                <el-dropdown-item v-for="m in connectionModes" :key="m.key" :disabled="m.key === mode.key" @click="chooseMode(m.key)">
                  <div class="mode-option"><b>{{ m.label }}</b><small>{{ m.detail }}</small></div>
                </el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
          <ConnectionManager v-if="pooled && databaseActive" :session-id="session.connection.sessionId" @changed="checkConnections" @stopping="stopping" />
          <TransactionButtons v-if="!first && !analytical.has(engine)" :active="inTransaction" :disabled="transactionBlocked"
            :independent="independent" @begin="transaction('begin')" @confirm="confirmTransaction" />
        </header>
        <div v-if="tab && first" class="action-bar">
          <button class="db-btn run" :disabled="busy || transactionLost || !tab.sql.trim()" :title="shortcutTitle('运行选中内容或当前语句', 'Enter')" @click="sqlEditor?.run()">
            <Play :size="13" fill="currentColor" />{{ position.selection ? '运行选区' : '运行' }}
          </button>
          <button v-if="!native" class="db-btn" :disabled="busy || transactionLost || !tab.sql.trim()" :title="shortcutTitle('按顺序执行整个脚本', 'Shift', 'Enter')" @click="sqlEditor?.run('script')">
            <Rows3 :size="14" />运行脚本
          </button>
          <button class="db-btn stop" title="停止当前执行" aria-label="停止" :disabled="!currentJob || cancelled || gridBusy" @click="stop"><Square :size="12" fill="currentColor" /></button>
          <TransactionButtons v-if="!analytical.has(engine)" :active="inTransaction" :disabled="transactionBlocked"
            :independent="independent" @begin="transaction('begin')" @confirm="confirmTransaction" />
          <span class="db-divider" />
          <button v-if="!native" class="db-btn" :disabled="busy || transactionLost || !tab.sql.trim()" title="查看执行计划" aria-label="执行计划" @click="sqlEditor?.run('explain')"><Zap :size="14" /><span class="label">计划</span></button>
          <button v-if="!native" class="db-btn" :title="shortcutTitle('格式化 SQL', 'Shift', 'F')" aria-label="格式化" @click="sqlEditor?.format()"><AlignLeft :size="15" /><span class="label">格式化</span></button>
          <SqlCleanupButtons :native="native" :disabled="!query || !tab.sql" :clean="sqlEditor?.cleanup" @clear="askClear" />
          <el-dropdown v-if="databaseActive && templates.length" trigger="click" placement="bottom-start" :max-height="336" :disabled="gridBusy">
            <button class="db-btn" :disabled="gridBusy" :title="(native ? '命令' : 'SQL ') + '模板，插入后用 Tab 依次填写'" :aria-label="native ? '命令模板' : 'SQL 模板'">
              <PanelsTopLeft :size="14" /><span class="label">模板</span>
            </button>
            <template #dropdown>
              <el-dropdown-menu>
                <el-dropdown-item v-for="(item, index) in templates" :key="item.label" :divided="index > 0 && item.label === 'sel'"
                  @click="useTemplate(item)">
                  <span class="template-label">{{ item.detail }}</span><code class="template-key">{{ item.label }}</code>
                </el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
          <button class="db-btn" :title="shortcutTitle('查找与替换', 'F')" aria-label="查找与替换" @click="sqlEditor?.find()"><Search :size="14" /></button>
          <button class="db-btn" title="复制查询到新标签" aria-label="复制查询" :disabled="gridBusy" @click="createQuery(tab.sql)"><Copy :size="14" /></button>
          <button class="db-btn" :class="{ picked: tab.split }" :title="tab.split ? '合并编辑窗口' : '左右拆分同一脚本'"
            :aria-label="tab.split ? '合并编辑窗口' : '拆分脚本'" :aria-pressed="!!tab.split" :disabled="gridBusy" @click="toggleSplit(tab)">
            <Columns2 :size="14" /><span class="label">{{ tab.split ? '合并' : '拆分' }}</span>
          </button>
          <button class="db-btn" :title="shortcutTitle('打开本地 SQL 文件', 'O')" aria-label="打开 SQL 文件" :disabled="choosingScript || gridBusy" @click="scriptFile(false)"><FolderOpen :size="14" /></button>
          <button class="db-btn" :title="shortcutTitle('另存为本地 SQL 文件', 'Shift', 'S')" aria-label="保存 SQL 文件" :disabled="choosingScript || gridBusy || !tab.sql.trim()" @click="scriptFile(true)"><Download :size="14" /></button>
          <button class="db-btn" :title="shortcutTitle('保存完整脚本', 'S')" aria-label="保存脚本" :disabled="saving || (!!tab.script && !tab.sql.trim())" @click="saveScript"><Save :size="14" /><span class="label">保存脚本</span></button>
          <span class="spacer" />
          <button class="db-btn" title="收藏当前 SQL 或选区" aria-label="收藏当前 SQL" @click="favorite"><Star :size="14" /></button>
          <button class="db-btn" title="收藏夹" aria-label="收藏夹" @click="notebook = 'favorites'"><BookOpen :size="14" /><span class="label">收藏</span></button>
          <button class="db-btn" title="执行历史" aria-label="执行历史" @click="notebook = 'history'"><History :size="14" /><span class="label">历史</span></button>
          <button v-if="!native" class="db-btn" :class="{ picked: showPreview }" :title="shortcutTitle('结构预览', 'Shift', 'O')" aria-label="结构预览"
            :aria-expanded="showPreview" :disabled="gridBusy" @click="showPreview ? closePreview() : openPreview()">
            <TableProperties :size="15" /><span class="label">结构预览</span>
          </button>
          <button class="db-btn" title="查询设置" aria-label="查询设置" @click="settings = true"><Settings2 :size="14" /></button>
          <button class="db-btn" :title="showList ? '收起脚本侧栏' : '展开脚本侧栏'" aria-label="切换脚本侧栏"
            :aria-expanded="showList" @click="toggleList">
            <PanelRightClose v-if="showList" :size="15" /><PanelRightOpen v-else :size="15" />
          </button>
        </div>
        <form v-if="tab?.kind === 'table'" :key="tab.id" class="filter-bar" @submit.prevent="applyConditions">
          <ClauseInput ref="filterInput" v-model="tab.filter" :columns="filterColumns" />
          <ClauseInput v-model="tab.order" :columns="filterColumns" order />
          <button class="db-btn run" type="submit" :disabled="busy || transactionLost">应用</button>
          <button type="button" class="db-btn" title="清空条件" aria-label="清空条件" :disabled="busy || transactionLost" @click="resetFilter"><RotateCcw :size="14" /></button>
          <button type="button" class="db-btn" title="在编辑器打开当前查询" aria-label="生成查询" :disabled="gridBusy" @click="createQuery(tab.sql)"><FilePlus2 :size="14" /></button>
          <button type="button" class="db-btn" title="查询设置" aria-label="查询设置" @click="settings = true"><Settings2 :size="14" /></button>
          <button type="button" class="db-btn" :title="showScripts ? '收起脚本侧栏' : '展开脚本侧栏'" aria-label="切换脚本侧栏"
            :aria-expanded="showScripts" @click="showScripts = !showScripts">
            <PanelRightClose v-if="showScripts" :size="15" /><PanelRightOpen v-else :size="15" />
          </button>
        </form>
        <div class="query-area" :class="{ editing: query, previewing: showPreview }" :style="{ gridTemplateRows: mainRows,
          gridTemplateColumns: showPreview ? 'minmax(0,1fr) 4px min(' + previewWidth + 'px, 48%)' :
            showList ? 'minmax(0,1fr) 4px min(' + scriptsWidth + 'px, 35%)' : 'minmax(0,1fr)' }">
          <SqlEditor v-if="editorDocument" v-show="query" ref="sqlEditor" :key="engine" :engine="engine" :version="session.connection.version" :doc="editorDocument" :split="!!editorDocument.split" :connection="contextFor(editorDocument)"
            :tables="objects" :describe="describe" :lookup="browser?.lookup" @focusin="strip?.reveal()" @pointerdown="strip?.reveal()"
            @change="changeSQL" @run="run" @save="saveScript" @structure="(table, column) => openObject(table, 'columns', undefined, column)" @error="issue = $event"
            @position="(line,column,selection) => position = { line, column, selection }" />
          <ResizeHandle v-if="showPreview" class="scripts-handle" reverse v-model="previewWidth" :min="210" :max="570" :reset="320" aria-label="调整结构预览宽度" />
          <StructurePreview v-if="showPreview" ref="preview" :engine="engine" :tables="objects" :lookup="browser?.lookup"
            :load-description="loadDescription" :description-for="descriptionFor" :busy="metadataBlocked"
            :revision="objectsRevision" @insert="insert" @close="closePreview" />
          <ResizeHandle v-if="showList" class="scripts-handle" reverse v-model="scriptsWidth" :min="100" :max="340" :reset="144" aria-label="调整脚本列表宽度" />
          <ScriptSidebar v-show="showList" :opened="scripts" :closed="closedScripts" :saved="availableScripts" :current="current"
            :disabled="gridBusy" :loading="saving || choosingScript" :close-disabled="closeBlocked"
            @select="select" @load="loadScript" @forget="removeRecord" @forget-all="removeClosed" @close="askClose" @dismiss="hiddenScripts.add($event)"
            @library="library = true" />
          <ResizeHandle v-if="query && !collapse" horizontal v-model="split" :min="18" :max="80" :reset="defaultEditorPercent" />
          <div v-if="!tab" class="query-empty">
            <FileCode2 :size="32" :stroke-width="1.4" />
            <h3>暂无打开的标签</h3>
            <p>从脚本列表恢复编辑，或在对象浏览器中选择表和视图。</p>
            <div>
              <button class="db-btn" @click="createQuery()"><Plus :size="14" />新建查询</button>
              <button v-if="closedScripts.length" class="db-btn" :title="closedScripts[0].title" @click="select(closedScripts[0])">
                <History :size="14" />恢复上次关闭的脚本
              </button>
              <button v-else class="db-btn" @click="library = true"><BookOpen :size="14" />打开脚本库</button>
            </div>
          </div>
          <ResultPane v-else-if="tab.kind !== 'object'" ref="resultPane" :tab="tab" :session="session" :busy="busy || metadataLocked" :grid-busy="gridBusy"
            :editor-title="first && fullscreen ? tab.title : backTarget?.tab.title" @back="returnFromView"
            :running-label="currentJob?.label" :main-busy="mainBusy || transactionLost"
            :active="databaseActive" :cancelled="cancelled" :refreshing="refreshing" :refresh-result="refreshResult" @reload-columns="tab && reloadColumns(tab)" @mock="startMock(tab?.table)"
            @page-size="result && resizeResult(result, $event)" @all-fields="refresh(true)" @locate="locateResult"
            @table-menu="tab?.table && showMenu($event, tab.table)" @drop-view="tableAction('dropView', tab?.table)"
            :waiting="waiting === tab" :fullscreen="fullscreen" :collapsed="collapse" @fullscreen="fullscreen = !fullscreen; tab.resultsCollapsed = false"
            @structure="path => showStructure(path, result?.scope, 'result')"
            @collapse="tab.resultsCollapsed = !collapse; fullscreen = false" @close="closeResult(tab, $event)" @flip="flip" @refresh="refresh"
            @sort="draftClause('order', $event)" @filter="draftClause('filter', $event)"
            @sql="createQuery" @running="setGridBusy" @transaction="transactionChanged" />
          <ObjectDetails v-else :key="'object-' + engine" :engine="engine" :version="session.connection.version" :tab="tab" :busy="busy"
            :source-title="backTarget?.tab.title" :from-result="backTarget?.kind === 'result'" @back="returnFromView"
            :read-only="readOnly" @alter="tableAction('alter', tab?.table, $event)" @inspect="(detail, force) => tab && inspect(tab, detail, force)"
            @browse="openObject(tab.table!, 'data')" @query="createQuery" @reference="table => openObject(table, 'columns')" @error="issue = $event" />
        </div>
      </section>
    </div>
    <footer class="db-status">
      <DbEngineIcon :engine="profileEngine(profile)" :size="15" /><b class="truncate" :title="profile.driverId">{{ session.connection.product || profile.engine }} {{ session.connection.version }}</b>
      <span v-if="session.connection.compatibility" :title="session.connection.compatibility === 'B' ? '标识符使用反引号，双引号表示字符串' : '数据库兼容模式'">
        {{ session.connection.compatibility }} 兼容模式
      </span>
      <span v-if="scope" class="truncate" :title="'默认数据库和模式 ' + scope">{{ scope }}</span>
      <span class="truncate" :title="agent">{{ profile.agentId === localDatabaseID ? '本机直连' : '经 ' + agent }}</span>
      <span class="spacer" />
      <span v-if="session.busy || metadataBusy" class="status-busy"><LoaderCircle class="db-spin" :size="12" />{{ cancelled ? '正在停止' : currentJob?.label || session.busy || '读取对象' }}</span>
      <button v-if="currentJob && !gridBusy && (!first || cancelled) && (!cancelled || pooled)" class="db-btn stop"
        :disabled="cancelled && !currentJob.operationId" @click="cancelled ? forceStop() : stop()">
        <Square :size="11" />{{ cancelled ? '强制终止' : '停止' }}
      </button>
      <span v-if="query" class="cursor-status">行 {{ position.line }}，列 {{ position.column }}{{ position.selection ? ' · 选中 ' + position.selection : '' }}</span>
      <span v-if="readOnly" class="read-only"><LockKeyhole :size="12" />只读</span>
      <span v-if="analytical.has(engine)" title="此引擎无法保证事务回滚，批量写入可能部分生效">不支持事务</span>
      <span v-else :class="{ manual: inTransaction }"><BadgeCheck :size="12" />{{ transactionLost ? '连接已失效' : inTransaction ? (independent ? '独立事务中' : '共享事务中') : '自动提交' }}</span>
      <button class="db-btn" :disabled="!!session.busy" @click="emit('disconnect')"><Unplug :size="12" />断开</button>
      <slot name="signature" />
    </footer>

    <Teleport to="body">
      <div v-if="contextMenu && active" ref="menu" class="work-menu" role="menu" :aria-label="tableTarget ? '表操作' : tabTarget ? '标签操作' : '连接操作'"
        @keydown.esc.stop.prevent="contextMenu = undefined" @contextmenu.prevent>
        <button v-if="!tabTarget" role="menuitem" :disabled="navigationBlocked" @click="contextMenu = undefined; createQuery()">
          <Plus :size="14" />新建查询
        </button>
        <button v-if="!contextMenu.item" role="menuitem" @click="contextMenu = undefined; properties = true">
          <Settings2 :size="14" />查看连接属性
        </button>
        <template v-if="tableTarget">
          <strong class="truncate" :title="qualified(engine, tableTarget)">{{ tableTarget.name }}</strong>
          <button role="menuitem" :disabled="gridBusy" @click="openPreview(tableTarget)"><ListTree :size="14" />结构预览</button>
        </template>
        <template v-if="tableTarget && baseTable(tableTarget)">
          <button role="menuitem" :disabled="busy" @click="tableAction('view')"><View :size="14" />转为视图</button>
          <button role="menuitem" :disabled="busy || readOnly" @click="tableAction('alter')"><TableProperties :size="14" />结构变更</button>
          <button role="menuitem" :disabled="busy || readOnly" @click="tableAction('copy')"><CopyPlus :size="14" />复制表</button>
          <hr />
          <button role="menuitem" class="danger" :disabled="busy || readOnly" @click="tableAction('truncate')">
            <Eraser :size="14" />清空表 <small>TRUNCATE</small>
          </button>
          <button role="menuitem" class="danger" :disabled="busy || readOnly" @click="tableAction('drop')">
            <Trash2 :size="14" />删除表 <small>DROP</small>
          </button>
        </template>
        <button v-if="viewTarget" role="menuitem" class="danger" :disabled="busy || readOnly"
          @click="tableAction('dropView', viewTarget)">
          <Trash2 :size="14" />删除{{ viewKind(viewTarget) }} <small>DROP</small>
        </button>
        <template v-if="tabTarget">
          <button v-if="tabTarget.kind === 'query'" role="menuitem" :disabled="saving" @click="rename(tabTarget)">
            <Pencil :size="13" />重命名脚本
          </button>
          <button v-if="tabTarget.kind === 'query'" role="menuitem" :disabled="gridBusy" @click="toggleSplit(tabTarget)">
            <Columns2 :size="13" />{{ tabTarget.split ? '合并编辑窗口' : '拆分脚本' }}
          </button>
          <button v-for="(label, mode) in closeModes" :key="mode" role="menuitem"
            v-show="mode !== 'nonScripts' || tabTarget.kind === 'query'"
            :disabled="closeBlocked || !closeTargets(tabs, tabTarget, mode).length" @click="askClose(tabTarget, mode)">
            <X v-if="mode === 'current'" :size="14" />{{ label }}
          </button>
        </template>
      </div>
    </Teleport>
    <ConnectionProperties v-if="properties && active" :session="session" :agent="agent" @close="properties = false" />
    <RedisMonitor v-if="monitoring && databaseActive && engine === 'redis'" :key="session.connection.sessionId"
      :name="profile.name" :mode="profile.options?.redisMode" :request="metadata" :busy="metadataBlocked" @close="monitoring = false" />
    <SortChoice v-if="sortChoice && active" :names="sortChoice.fields" @cancel="sortChoice = undefined" @apply="applySort" />
    <ResultTablePicker v-if="locating && active" :paths="locating" @select="locateResult" @close="locating = undefined" />
    <TableTools v-if="tableTool && databaseActive" v-bind="tableTool" :engine="engine" :session="session"
      :busy="!!session.busy || busy || !!metadataBusy" :request="metadata" :run="runTableOperation" @sql="createQuery" @stop="stop" @close="tableTool = undefined" />
    <Modal v-if="renameTarget && active" title="重命名脚本" :busy="saving" @open-auto-focus="selectScriptName" @close="renameTarget = undefined">
      <form @submit.prevent="applyRename">
        <el-input ref="renameInput" v-model="scriptName" maxlength="100" aria-label="脚本名称" :disabled="saving" />
        <p v-if="saveError" role="alert" class="db-warning">{{ saveError }}</p>
        <small>按回车或点击确定，将名称和当前标签的全部内容保存到脚本库。</small>
      </form>
      <template #footer>
        <el-button :disabled="saving" @click="renameTarget = undefined">取消</el-button>
        <el-button type="primary" :loading="saving" :disabled="!scriptName.trim()" @click="applyRename">确定</el-button>
      </template>
    </Modal>
    <Modal v-if="modal && active" :title="modal.title" @close="modal = undefined">
      <p class="confirm-copy">{{ modal.body }}</p>
      <pre v-if="modal.code" class="confirm-code">{{ modal.code }}</pre>
      <template #footer>
        <div class="dialog-footer-actions db-modal-actions">
          <el-button @click="modal = undefined">取消</el-button>
          <el-button type="primary" @click="confirm">{{ modal.action }}</el-button>
        </div>
      </template>
    </Modal>
    <Notebook v-if="notebook && active && tab" :profile="profile" :history="history" :initial="notebook" :scope="scope" :origin="tab.origin"
      :sql="sqlEditor?.selected() || ''" @query="createQuery" @clear="history = []" @close="notebook = undefined" />
    <ScriptLibrary v-if="library && active" :profile="profile" :scope="scope" :version="session.connection.version" can-open @open="openScript" @close="library = false" />
    <Modal v-if="saveTarget && active" :busy="saving" :title="'另存为新脚本 · ' + profile.name" @close="saveTarget = undefined">
      <form @submit.prevent="persist(saveTarget, scriptName)">
        <el-input v-model="scriptName" autofocus maxlength="100" aria-label="脚本名称" placeholder="输入脚本名称" :disabled="saving" />
        <p v-if="saveError" role="alert" class="db-warning">{{ saveError }}</p>
        <small>保存当前标签的全部 SQL。脚本正文将加密保存在本机，可在此连接的脚本库中查看。</small>
      </form>
      <template #footer>
        <el-button :disabled="saving" @click="saveTarget = undefined">取消</el-button>
        <el-button type="primary" :loading="saving" :disabled="!scriptName.trim()" @click="persist(saveTarget, scriptName)">保存</el-button>
      </template>
    </Modal>
    <MockDialog v-if="mock" :table="mock.table" :columns="mock.columns" :engine="engine" :session="session"
      @running="setGridBusy" @transaction="transactionChanged" @saved="mockFinished" @close="mock = undefined" />
    <Modal v-if="settings && active" title="当前连接的查询设置" @close="settings = false">
      <div class="query-settings">
        <label>每页行数
          <PageSizeSelect global :size="pageSize" @change="pageSize = $event" />
        </label>
        <label>超时秒数
          <el-select v-model="timeout" aria-label="超时秒数">
            <el-option v-for="seconds in [10,30,60,120,300,600]" :key="seconds" :value="seconds" :label="String(seconds)" />
          </el-select>
        </label>
        <small>每次请求还受数据包大小限制。大字段结果可能少于设置的行数。脚本按顺序执行，遇到错误立即停止。</small>
      </div>
      <template #footer><el-button type="primary" @click="settings = false">完成</el-button></template>
    </Modal>
  </div>
</template>

<style scoped src="./session.css"></style>

<script setup lang="ts">
import { computed, nextTick, onMounted, provide, ref, shallowRef, watch } from 'vue'
import { ElDropdown, ElDropdownItem, ElDropdownMenu } from 'element-plus'
import {
  AlignLeft, BadgeCheck, BookOpen, CheckCheck, CircleAlert, Copy, Database, Download, FileCode2, FilePlus2, Filter,
  FolderOpen, GitBranch, History, ListTree, LoaderCircle, LockKeyhole, PanelLeftClose, PanelLeftOpen, PanelsTopLeft, Play, Plus, Save,
  RefreshCcw, RotateCcw, Rows3, Search, Settings2, Square, Star, Table2, Undo2, Unplug, X, Zap,
} from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { api, errorText, useStudio } from '../studio'
import { db, localDatabaseID, type DBObject, type Script } from './api'
import { analytical, qualified } from './dialect'
import { hasDraft, sessionScope, useWorkspace, type Session, type Tab } from './workspace'
import type { RunMode, Statement } from './sqlScript'
import { templatesFor, type SQLTemplate } from './sqlTemplates'
import ObjectBrowser from './ObjectBrowser.vue'
import ObjectDetails from './ObjectDetails.vue'
import SqlEditor from './SqlEditor.vue'
import ResultPane from './ResultPane.vue'
import ResizeHandle from './ResizeHandle.vue'
import Notebook from './Notebook.vue'
import ScriptLibrary from './ScriptLibrary.vue'

const props = defineProps<{ session: Session, active: boolean, agent: string }>()
const databaseActive = computed(() => props.active && !props.session.expired && !props.session.closing)
provide('databaseActive', databaseActive)
const emit = defineEmits<{ reconnect: [], disconnect: [] }>()
const {
  engine, tabs, tab, current, editor, result, history, pageSize, timeout, busy, readOnly, gridBusy, metadataBusy,
  issue, objectsRevision, cancelled, newTab, closeTab, closeResult, execute, inspect, openObject, browse,
  metadata, describe, flip, transaction, transactionChanged, setGridBusy, stop, resetMetadata,
} = useWorkspace(props.session)
const profile = computed(() => props.session.profile)
const templates = computed(() => templatesFor(engine.value))
const sqlEditor = ref<InstanceType<typeof SqlEditor>>()
const browser = ref<InstanceType<typeof ObjectBrowser>>()
const strip = ref<HTMLElement>()
const filterInput = ref<HTMLInputElement>()
const orderInput = ref<HTMLInputElement>()
const modal = shallowRef<{ title: string, body: string, code?: string, action: string, run: () => void }>()
const notebook = ref<'history' | 'favorites' | 'new'>()
const settings = ref(false)
const studio = useStudio()
const choosingScript = ref(false)
const library = ref(false)
const saveTarget = shallowRef<Tab>()
const saving = ref(false)
const scriptName = ref('')
const saveError = ref('')
const searchSide = ref(true)
const sidebar = ref(245)
const split = ref(47)
const collapse = ref(false)
const fullscreen = ref(false)
const objects = shallowRef<DBObject[]>([])
const position = ref({ line: 1, column: 1, selection: 0 })
const first = computed(() => tab.value.kind === 'query')
const query = computed(() => first.value && !fullscreen.value)
const scope = computed(() => sessionScope(props.session))
const contextLabel = computed(() => [profile.value.name, scope.value].filter(Boolean).join(' · '))
const differentScope = computed(() => first.value && !!tab.value.origin && tab.value.origin !== scope.value)
const mainRows = computed(() => {
  if (!first.value || fullscreen.value) return 'minmax(0,1fr)'
  if (collapse.value) return 'minmax(0,1fr) 34px'
  return `clamp(88px, ${split.value}%, calc(100% - 112px)) 4px minmax(0,1fr)`
})
function focus() { void nextTick(() => { if (props.active) sqlEditor.value?.focus() }) }
function createQuery(sql = '', title = '', origin = '') {
  if (gridBusy.value) return
  notebook.value = undefined
  fullscreen.value = false
  newTab('query', sql, undefined, title, origin)
  focus()
}
async function useTemplate(item: SQLTemplate) {
  if (gridBusy.value || !databaseActive.value) return
  // Preserve any previous query, its caret and results.
  if (tab.value.sql.trim() || tab.value.results.length || !first.value) createQuery('', item.detail)
  fullscreen.value = false
  const target = tab.value
  await nextTick()
  if (databaseActive.value && target === tab.value) sqlEditor.value?.insertTemplate(item.text)
}
function changeSQL(value: string) {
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
      if (item.kind !== 'query' || !item.sql.trim()) return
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
  const item = newTab('query', script.sql, undefined, script.name, script.scope)
  item.script = script
  focus()
}
function saveScript() {
  const item = tab.value
  if (saving.value || item.kind !== 'query') return
  if (!item.sql.trim()) { issue.value = '请输入要保存的 SQL'; return }
  if (item.script) { void persist(item, item.script.name, item.script); return }
  scriptName.value = item.title
  saveError.value = ''
  saveTarget.value = item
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
    studio.tell('已保存脚本「' + saved.name + '」')
  } catch (reason) {
    if (previous) {
      scriptName.value = previous.name + ' 副本'
      saveTarget.value = item
    }
    saveError.value = errorText(reason)
  } finally { saving.value = false }
}
function insert(text: string) {
  if (gridBusy.value) return
  if (editor.value.kind !== 'query') return createQuery(text)
  current.value = editor.value.id
  fullscreen.value = false
  void nextTick(() => { sqlEditor.value?.insert(text) })
}
function run(mode: RunMode, statements: Statement[]) {
  if (busy.value || !first.value) return
  const target = tab.value
  const go = () => {
    collapse.value = fullscreen.value = false
    target.origin = scope.value
    void execute(target, statements, mode)
  }
  const writes = statements.filter(stmt => stmt.write)
  if (readOnly.value && engine.value === 'dm' && writes.some(stmt => stmt.verb === 'EXPLAIN')) {
    issue.value = '达梦只读连接请使用 EXPLAIN SELECT …，EXPLAIN FOR 和 EXPLAIN AS … FOR 需要可写连接'
    return
  }
  if (!writes.length || mode === 'explain') return go()
  if (readOnly.value) { issue.value = '当前连接为只读模式，无法提交可能写入数据的语句'; return }
  modal.value = {
    title: '确认执行 SQL',
    body: (differentScope.value ? `这段 SQL 来自 ${target.origin}。` : '') +
      `将在 ${contextLabel.value} 执行 ${statements.length} 条语句，其中 ${writes.length} 条可能修改数据或结构。` +
      (props.session.transaction ? '当前已开启事务，部分数据库可能自动提交 DDL。' : '当前为自动提交模式，已执行的修改可能无法撤销。'),
    code: writes.map(stmt => stmt.sql).join(';\n\n'), action: '执行', run: go,
  }
}
function askClose(item: Tab) {
  if (busy.value && !props.session.expired) return
  if (!hasDraft(item)) return closeTab(item)
  modal.value = { title: '关闭查询', body: `“${item.title}”中尚未保存的修改会丢失。已保存的脚本和收藏不受影响。`,
    action: '关闭查询', run: () => closeTab(item) }
}
function confirmTransaction(action: 'commit' | 'rollback') {
  const label = action === 'commit' ? '提交事务' : '回滚事务'
  modal.value = { title: label,
    body: `${contextLabel.value} 的所有标签共用一个事务。` + (action === 'commit'
      ? '本次提交将保存此连接中所有尚未提交的修改。' : '本次回滚将撤销此连接中所有尚未提交的修改。'),
    action: label, run: () => { void transaction(action) } }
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
function refresh() {
  if (tab.value.kind === 'table') { void browse(tab.value); return }
  if (result.value?.sql) createQuery(result.value.sql)
}
function resetFilter() {
  tab.value.filter = tab.value.order = ''
  void browse(tab.value)
}
function draftClause(field: 'order' | 'filter', clause: string) {
  const item = tab.value
  if (item.kind !== 'table' || busy.value) return
  item[field] = field === 'filter' && item.filter.trim() ? '(' + item.filter.trim() + ') AND ' + clause : clause
  void nextTick(() => {
    const input = field === 'filter' ? filterInput.value : orderInput.value
    input?.focus()
    input?.setSelectionRange(item[field].length, item[field].length)
  })
  studio.tell('条件已填入，按 Enter 或点击应用后执行')
}
function key(event: KeyboardEvent) {
  if (event.isComposing || event.defaultPrevented || !(event.ctrlKey || event.metaKey) || gridBusy.value) return
  if (event.key === 'PageUp' || event.key === 'PageDown') {
    const index = tabs.value.indexOf(tab.value) + (event.key === 'PageDown' ? 1 : -1)
    select(tabs.value[(index + tabs.value.length) % tabs.value.length])
    if (!first.value) void nextTick(() => strip.value?.querySelector<HTMLElement>('[aria-selected=true]')?.focus())
  } else if (event.altKey && event.key.toLowerCase() === 't') createQuery()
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
  current.value = item.id
  if (item.kind === 'object') void inspect(item)
  if (item.kind === 'query') focus()
}
function scrollTabs(event: WheelEvent) {
  if (!strip.value || event.deltaX || !event.deltaY) return
  strip.value.scrollLeft += event.deltaY
}
watch(current, () => {
  fullscreen.value = false
  collapse.value = false
  strip.value?.querySelector('[aria-selected=true]')?.scrollIntoView({ inline: 'nearest', block: 'nearest' })
}, { flush: 'post' })
onMounted(focus)
watch(databaseActive, active => {
  if (!active) { settings.value = false; modal.value = undefined; notebook.value = undefined }
  else if (query.value) focus()
})
</script>

<template>
  <div class="session-shell" @keydown="key">
    <div v-if="session.expired" class="session-banner" role="alert">
      <Unplug :size="15" />会话已断开，编辑内容已保留。{{ session.transaction ? '请核对原事务状态。' : '' }}
      <button class="db-btn" :disabled="session.closing || !!session.busy" @click="emit('reconnect')"><RefreshCcw :size="13" />重新连接</button>
    </div>
    <div v-if="issue" class="session-banner" role="alert">
      <CircleAlert :size="15" /><span>{{ issue }}</span><button class="db-btn" aria-label="关闭提示" @click="issue = ''"><X :size="14" /></button>
    </div>
    <div v-if="differentScope" class="session-banner" role="status">
      <CircleAlert :size="15" /><span>这段 SQL 来自 {{ tab.origin }}，当前默认范围为 {{ scope || '数据库默认值' }}。执行前请核对未限定的表名。</span>
      <button class="db-btn" @click="tab.origin = scope">使用当前范围</button>
    </div>
    <div class="session-body" :style="{ gridTemplateColumns: searchSide ? 'min(' + sidebar + 'px, 38%) 4px minmax(0, 1fr)' : 'minmax(0, 1fr)' }">
      <ObjectBrowser ref="browser" :key="engine" v-show="searchSide" :session="session" :revision="objectsRevision" :request="metadata" :disabled="busy"
        @refresh="resetMetadata" @update="items => objects = items" @open="openObject" @query="createQuery" @insert="insert" @error="issue = $event" />
      <ResizeHandle v-if="searchSide" v-model="sidebar" :min="210" :max="490" :reset="245" />
      <section class="workbench">
        <header class="tabs-head">
          <button class="db-btn" :title="searchSide ? '收起对象浏览器' : '展开对象浏览器'" aria-label="切换对象浏览器" @click="searchSide = !searchSide">
            <PanelLeftClose v-if="searchSide" :size="15" /><PanelLeftOpen v-else :size="15" />
          </button>
          <div ref="strip" class="tab-strip" role="tablist" aria-label="工作区标签" @wheel="scrollTabs">
            <div v-for="item in tabs" :key="item.id" role="tab" class="work-tab" :tabindex="item === tab ? 0 : -1"
              :title="item.table ? qualified(engine, item.table) : item.title" :aria-selected="item === tab"
              @click="select(item)" @keydown.enter.self="select(item)" @auxclick.middle="askClose(item)">
              <FileCode2 v-if="item.kind === 'query'" :size="14" />
              <ListTree v-else-if="item.kind === 'object'" :size="14" /><Table2 v-else :size="14" />
              <span class="truncate">{{ item.title }}</span>
              <span v-if="item.script && hasDraft(item)" title="有未保存的修改">●</span>
              <button class="db-btn" :disabled="!!session.busy" :aria-label="'关闭 ' + item.title" title="关闭标签" @click.stop="askClose(item)"><X :size="12" /></button>
            </div>
          </div>
          <button class="db-btn" title="新建查询 (Ctrl + Alt + T)" aria-label="新建查询" :disabled="gridBusy" @click="createQuery()"><Plus :size="16" /></button>
          <span class="db-divider" />
          <button v-if="analytical.has(profile.engine)" class="db-btn" disabled title="此引擎无法保证事务回滚，批量写入可能部分生效"><GitBranch :size="14" />不支持事务</button>
          <button v-else-if="!session.transaction" class="db-btn" :disabled="busy" title="关闭自动提交，所有标签共用当前连接" @click="transaction('begin')">
            <GitBranch :size="14" />开启事务
          </button>
          <template v-else>
            <button class="db-btn commit" :disabled="busy" title="提交当前连接中的全部修改" @click="confirmTransaction('commit')"><CheckCheck :size="14" />提交</button>
            <button class="db-btn rollback" :disabled="busy" title="回滚当前连接中的全部修改" @click="confirmTransaction('rollback')"><Undo2 :size="14" />回滚</button>
          </template>
        </header>
        <div v-if="first" class="action-bar">
          <button class="db-btn run" :disabled="busy || !tab.sql.trim()" title="运行选中内容或当前语句 (Ctrl + Enter)" @click="sqlEditor?.run()">
            <Play :size="13" fill="currentColor" />{{ position.selection ? '运行选区' : '运行' }}
          </button>
          <button class="db-btn" :disabled="busy || !tab.sql.trim()" title="按顺序执行整个脚本 (Ctrl + Shift + Enter)" @click="sqlEditor?.run('script')">
            <Rows3 :size="14" />运行脚本
          </button>
          <button class="db-btn stop" title="停止当前执行" aria-label="停止" :disabled="!session.busy || cancelled || gridBusy" @click="stop"><Square :size="12" fill="currentColor" /></button>
          <span class="db-divider" />
          <button class="db-btn" :disabled="busy || !tab.sql.trim()" title="查看执行计划" aria-label="执行计划" @click="sqlEditor?.run('explain')"><Zap :size="14" /><span class="label">计划</span></button>
          <button class="db-btn" title="格式化 SQL (Ctrl + Shift + F)" aria-label="格式化" @click="sqlEditor?.format()"><AlignLeft :size="15" /><span class="label">格式化</span></button>
          <el-dropdown v-if="databaseActive" trigger="click" placement="bottom-start" :max-height="336" :disabled="gridBusy">
            <button class="db-btn" :disabled="gridBusy" title="SQL 模板，插入后用 Tab 依次填写" aria-label="SQL 模板">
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
          <button class="db-btn" title="查找与替换 (Ctrl + F)" aria-label="查找与替换" @click="sqlEditor?.find()"><Search :size="14" /></button>
          <button class="db-btn" title="复制查询到新标签" aria-label="复制查询" :disabled="gridBusy" @click="createQuery(tab.sql)"><Copy :size="14" /></button>
          <button class="db-btn" title="打开本地 SQL 文件 (Ctrl + O)" aria-label="打开 SQL 文件" :disabled="choosingScript || gridBusy" @click="scriptFile(false)"><FolderOpen :size="14" /></button>
          <button class="db-btn" title="另存为本地 SQL 文件 (Ctrl + Shift + S)" aria-label="保存 SQL 文件" :disabled="choosingScript || gridBusy || !tab.sql.trim()" @click="scriptFile(true)"><Download :size="14" /></button>
          <button class="db-btn" title="保存完整脚本 (Ctrl + S)" aria-label="保存脚本" :disabled="saving || !tab.sql.trim()" @click="saveScript"><Save :size="14" /><span class="label">保存脚本</span></button>
          <button class="db-btn" title="脚本库" aria-label="脚本库" :disabled="gridBusy || saving" @click="library = true"><FileCode2 :size="14" /><span class="label">脚本库</span></button>
          <span class="spacer" />
          <button class="db-btn" title="收藏当前 SQL 或选区" aria-label="收藏当前 SQL" @click="favorite"><Star :size="14" /></button>
          <button class="db-btn" title="收藏夹" aria-label="收藏夹" @click="notebook = 'favorites'"><BookOpen :size="14" /><span class="label">收藏</span></button>
          <button class="db-btn" title="执行历史" aria-label="执行历史" @click="notebook = 'history'"><History :size="14" /><span class="label">历史</span></button>
          <button class="db-btn" title="查询设置" aria-label="查询设置" @click="settings = true"><Settings2 :size="14" /></button>
        </div>
        <form v-if="tab.kind === 'table'" class="filter-bar" @submit.prevent="browse(tab)">
          <label class="db-search"><Filter :size="13" /> WHERE <input ref="filterInput" v-model="tab.filter" placeholder="例如 id > 10" aria-label="WHERE 条件" /></label>
          <label class="db-search">ORDER BY <input ref="orderInput" v-model="tab.order" placeholder="例如 id DESC" aria-label="排序字段" /></label>
          <button class="db-btn run" type="submit" :disabled="busy">应用</button>
          <button type="button" class="db-btn" title="清空条件" aria-label="清空条件" :disabled="busy" @click="resetFilter"><RotateCcw :size="14" /></button>
          <button type="button" class="db-btn" title="在编辑器打开当前查询" aria-label="生成查询" :disabled="gridBusy" @click="createQuery(tab.sql)"><FilePlus2 :size="14" /></button>
          <button type="button" class="db-btn" title="表结构" aria-label="表结构" :disabled="busy" @click="openObject(tab.table!, 'columns')"><ListTree :size="14" /></button>
          <button type="button" class="db-btn" title="查询设置" aria-label="查询设置" @click="settings = true"><Settings2 :size="14" /></button>
        </form>
        <div class="query-area" :style="{ gridTemplateRows: mainRows }">
          <SqlEditor v-show="query" ref="sqlEditor" :key="engine" :engine="engine" :doc="editor" :connection="session.connection"
            :tables="objects" :describe="describe" :lookup="browser?.lookup"
            @change="changeSQL" @run="run" @save="saveScript" @error="issue = $event"
            @position="(line,column,selection) => position = { line, column, selection }" />
          <ResizeHandle v-if="query && !collapse" horizontal v-model="split" :min="18" :max="80" :reset="47" />
          <ResultPane v-if="tab.kind !== 'object'" :tab="tab" :session="session" :busy="busy || !!metadataBusy" :grid-busy="gridBusy"
            :fullscreen="fullscreen" :collapsed="collapse" @fullscreen="fullscreen = !fullscreen; collapse = false"
            @collapse="collapse = !collapse; fullscreen = false" @close="closeResult(tab, $event)" @flip="flip" @refresh="refresh"
            @sort="draftClause('order', $event)" @filter="draftClause('filter', $event)"
            @sql="createQuery" @running="setGridBusy" @transaction="transactionChanged" />
          <ObjectDetails v-else :key="'object-' + engine" :engine="engine" :version="session.connection.version" :tab="tab" :busy="busy"
            :read-only="readOnly" @inspect="(detail, force) => inspect(tab, detail, force)"
            @browse="openObject(tab.table!, 'data')" @query="createQuery" @reference="table => openObject(table, 'columns')" @error="issue = $event" />
        </div>
      </section>
    </div>
    <footer class="db-status">
      <Database :size="13" /><b class="truncate" :title="profile.driverId">{{ session.connection.product || profile.engine }} {{ session.connection.version }}</b>
      <span v-if="session.connection.compatibility" :title="session.connection.compatibility === 'B' ? '标识符使用反引号，双引号表示字符串' : '数据库兼容模式'">
        {{ session.connection.compatibility }} 兼容模式
      </span>
      <span v-if="scope" class="truncate" :title="'默认数据库和模式 ' + scope">{{ scope }}</span>
      <span class="truncate" :title="agent">{{ profile.agentId === localDatabaseID ? '本机直连' : '经 ' + agent }}</span>
      <span class="spacer" />
      <span v-if="session.busy || metadataBusy" class="status-busy"><LoaderCircle class="db-spin" :size="12" />{{ session.busy || '读取对象' }}</span>
      <button v-if="session.busy && !gridBusy && !first" class="db-btn" :disabled="cancelled" @click="stop"><Square :size="11" />停止</button>
      <span v-if="query" class="cursor-status">行 {{ position.line }}，列 {{ position.column }}{{ position.selection ? ' · 选中 ' + position.selection : '' }}</span>
      <span v-if="readOnly" class="read-only"><LockKeyhole :size="12" />只读</span>
      <span :class="{ manual: session.transaction }"><BadgeCheck :size="12" />{{ session.transaction ? '事务中' : '自动提交' }}</span>
      <button class="db-btn" :disabled="!!session.busy" @click="emit('disconnect')"><Unplug :size="12" />断开</button>
    </footer>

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
    <Notebook v-if="notebook && active" :profile="profile" :history="history" :initial="notebook" :scope="scope" :origin="tab.origin"
      :sql="sqlEditor?.selected() || ''" @query="createQuery" @clear="history = []" @close="notebook = undefined" />
    <ScriptLibrary v-if="library && active" :profile="profile" :scope="scope" can-open @open="openScript" @close="library = false" />
    <Modal v-if="saveTarget && active" :busy="saving" :title="(saveTarget.script ? '另存为新脚本' : '保存脚本') + ' · ' + profile.name" @close="saveTarget = undefined">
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
    <Modal v-if="settings && active" title="当前连接的查询设置" @close="settings = false">
      <div class="query-settings">
        <label>每页行数
          <el-select v-model="pageSize" aria-label="每页行数">
            <el-option v-for="size in [50,100,200,500,1000]" :key="size" :value="size" :label="String(size)" />
          </el-select>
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

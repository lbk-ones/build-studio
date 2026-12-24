<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ArrowLeft, CheckCircle2, ChevronDown, ChevronUp, CircleAlert, Clock3, DatabaseZap, ListTree, LoaderCircle, LocateFixed, Maximize2, Minimize2, Table2, X } from 'lucide-vue-next'
import { ElDropdown, ElDropdownItem, ElDropdownMenu } from 'element-plus'
import type { RefreshResult, Session, Tab } from './workspace'
import { completeColumns } from './descriptionCache'
import { baseTable, sqlEngine } from './dialect'
import { touch } from './paging'
import { alt, mod } from './sqlShortcuts'
import RefreshControl from './RefreshControl.vue'
import QueryTiming from './QueryTiming.vue'
import DataGrid from './DataGrid.vue'

const props = defineProps<{
  tab: Tab
  editorTitle?: string
  session: Session
  busy: boolean
  gridBusy: boolean
  mainBusy?: boolean
  runningLabel?: string
  fullscreen: boolean
  collapsed: boolean
  waiting?: boolean
  active?: boolean
  cancelled?: boolean
  refreshing?: boolean
  refreshResult?: RefreshResult
}>()
const emit = defineEmits<{
  back: []
  close: [index: number]
  flip: [step: 1 | -1]
  refresh: []
  reloadColumns: []
  mock: []
  sql: [text: string]
  sort: [clause: string]
  pageSize: [size: number]
  allFields: []
  locate: []
  dropView: []
  tableMenu: [event: MouseEvent]
  filter: [clause: string]
  running: [active: boolean]
  transaction: [active: boolean]
  collapse: []
  fullscreen: []
  structure: [path?: string[]]
}>()
const strip = ref<HTMLElement>()
const pane = ref<HTMLElement>()
const short = ref(false)
const compact = computed(() => props.tab.kind === 'query' && short.value)
// A size query spanning the grid made Chromium lay out every visible cell
// on each busy/idle transition. Only switch layouts when the pane resizes.
let observer: ResizeObserver | undefined
onMounted(() => {
  const el = pane.value
  if (!el) return
  observer = new ResizeObserver(() => { short.value = el.clientHeight < 180 })
  observer.observe(el)
})
onBeforeUnmount(() => observer?.disconnect())
const grid = ref<InstanceType<typeof DataGrid>>()
const refreshControl = ref<InstanceType<typeof RefreshControl>>()
defineExpose({ focusResult: () => grid.value?.focusGrid() })
const result = computed(() => props.tab.results[props.tab.selected])
const page = computed(() => result.value?.pages[result.value.page])
const data = computed(() => page.value?.response)
const references = computed(() => [...new Map((result.value?.references ?? []).map(path => [JSON.stringify(path), path])).values()])
const blocked = computed(() => props.gridBusy || props.session.expired || props.session.closing || changedDialect.value)
const resizable = computed(() => {
  const source = result.value?.refresh
  const { sessionId } = props.session.connection
  const { catalog, schema } = props.tab.context ?? props.session.connection
  return !blocked.value && (!source || (source.sessionId === sessionId && source.catalog === catalog && source.schema === schema))
})
// After reconnecting in another compatibility mode a quoted identifier may
// have become a string. Keep the cached rows, but do not rerun the old SQL.
const changedDialect = computed(() => {
  const { profile, connection } = props.session
  return data.value && sqlEngine(profile, data.value.compatibility) !== sqlEngine(profile, connection.compatibility)
})
function refreshTable(source?: 'toolbar') {
  // Reuse the result's refresh job and viewport for repeated reads. After
  // edits, reconnects or schema changes, rebuild the browse request as usual.
  const { tab, session } = props
  if (source === 'toolbar' && refreshControl.value && resizable.value && !grid.value?.editing &&
      tab.tableSessionId === session.connection.sessionId && !tab.columnsError && !tab.loadingColumns &&
      completeColumns(tab.description, data.value)) {
    void refreshControl.value.refreshNow()
    return
  }
  emit('refresh')
}
function activate(index: number) {
  if (props.gridBusy) return
  props.tab.selected = index
  touch(props.tab.results[index])
  if (props.collapsed) emit('collapse')
}
watch(() => result.value?.id, () => {
  strip.value?.querySelector('[aria-selected=true]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}, { flush: 'post' })
</script>

<template>
  <section ref="pane" class="results" :class="{ contracted: collapsed, compact }">
    <div class="result-head">
      <button v-if="editorTitle" class="db-btn back-editor" :disabled="gridBusy"
        :title="'返回编辑器「' + editorTitle + '」 (' + alt + ' + ←)'" :aria-label="'返回编辑器 ' + editorTitle"
        @click="emit('back')"><ArrowLeft :size="14" />返回编辑器</button>
      <div v-if="result" ref="strip" class="result-strip" role="tablist" aria-label="执行结果">
        <div v-for="(item, i) in tab.results" :key="item.id" role="tab" tabindex="0"
          :class="{ failed: item.error }" :title="item.sql.slice(0, 600)" :aria-selected="i === tab.selected"
          @click="activate(i)" @keydown.enter.self="activate(i)" @contextmenu="tab.table && !blocked && emit('tableMenu', $event)">
          <CircleAlert v-if="item.error" :size="13" />
          <Table2 v-else-if="item.pages[item.page]?.response.columns.length" :size="13" />
          <CheckCircle2 v-else :size="13" />
          {{ item.title }}
          <button v-if="tab.kind === 'query'" class="db-btn" :disabled="busy && !refreshing" title="关闭此结果并释放游标" aria-label="关闭结果" @click.stop="emit('close', i)"><X :size="12" /></button>
        </div>
      </div>
      <span v-else class="result-label"><Table2 :size="14" />查询结果</span>
      <el-dropdown v-if="references.length > 1" trigger="click" :disabled="blocked">
        <button class="db-btn" :disabled="blocked"><ListTree :size="14" />查看结构<ChevronDown :size="12" /></button>
        <template #dropdown>
          <el-dropdown-menu>
            <el-dropdown-item v-for="path in references" :key="JSON.stringify(path)" @click="emit('structure', path)">{{ path.join('.') }}</el-dropdown-item>
          </el-dropdown-menu>
        </template>
      </el-dropdown>
      <button v-else-if="tab.table || references.length" class="db-btn" :disabled="blocked" title="查看结构"
        @click="emit('structure', references[0])"><ListTree :size="14" />查看结构</button>
      <button v-if="tab.table || references.length" class="db-btn" :disabled="blocked || busy" title="在对象浏览器中定位" aria-label="定位结果表"
        @click="emit('locate')"><LocateFixed :size="14" /></button>
      <span class="fill" />
      <div v-if="result" class="timing">
        <span v-if="result.pages[0]?.number > 1" title="较早的结果页已从缓存中清理">缓存自第 {{ result.pages[0].number }} 页</span>
        <span v-if="data?.columns.length">{{ data.columns.length }} 列</span>
        <template v-if="!tab.timings?.length"><Clock3 :size="12" />{{ result.duration.toLocaleString() }} ms</template>
      </div>
      <QueryTiming v-if="result && tab.timings?.length" :key="tab.id" :samples="tab.timings" :result-id="result.id" :duration="result.duration" />
      <RefreshControl v-if="refreshResult && result?.refresh && data?.columns.length && !changedDialect && !collapsed && active"
        ref="refreshControl" :key="result.id" :active="active" :result="result" :tab="tab" :session="session" :refresh="refreshResult"
        :busy="busy" :cancelled="cancelled" :editing="!!grid?.editing" />
      <button v-if="tab.kind === 'table' && baseTable(tab.table) && !session.profile.readOnly && !session.connection.readOnly"
        class="db-btn" :disabled="blocked || busy" title="批量生成模拟数据，预览后确认写入" aria-label="插入 Mock 数据" @click="emit('mock')">
        <DatabaseZap :size="14" />Mock 数据
      </button>
      <template v-if="tab.kind === 'query'">
        <button class="db-btn" :title="fullscreen ? '还原布局' : '最大化结果'" aria-label="切换最大化结果" @click="emit('fullscreen')">
          <Minimize2 v-if="fullscreen" :size="13" /><Maximize2 v-else :size="13" />
        </button>
          <button class="db-btn" :title="collapsed ? '展开结果' : '收起结果'" aria-label="切换展开结果" :aria-expanded="!collapsed" @click="emit('collapse')">
          <ChevronUp v-if="collapsed" :size="14" /><ChevronDown v-else :size="14" />
        </button>
      </template>
    </div>

    <div v-if="changedDialect" class="result-warning" role="status">兼容模式已切换。当前为缓存数据，请核对查询条件并重新执行后再编辑或全量导出。</div>
    <div v-else-if="result?.warning" class="result-warning" role="status">{{ result.warning }}</div>
    <div v-else-if="data?.columns.length && data.message" class="result-warning" role="status">{{ data.message }}</div>
    <div v-if="waiting" class="result-info" role="status">
      <LoaderCircle :size="20" class="db-spin" /><span>等待当前操作完成后读取「{{ tab.title }}」</span>
    </div>
    <div v-else-if="result?.error" class="result-error" role="alert">
      <div><CircleAlert :size="16" /><b>语句执行失败</b></div>
      <pre>{{ result.error }}</pre>
      <details><summary>查看提交的 SQL</summary><pre>{{ result.sql }}</pre></details>
    </div>
    <div v-else-if="data?.columns.length && page" class="grid-host">
      <DataGrid ref="grid" :key="result.id" :class="{ compact }" :view-owner="tab.kind === 'table' ? tab : result"
        :result="data" :profile="session.profile" :session-id="session.connection.sessionId" :main-busy="mainBusy" :transfer-busy="!!session.busy"
        :table="tab.kind === 'table' && !changedDialect ? tab.table : undefined" :description="tab.description"
        :loading-columns="tab.loadingColumns" :columns-error="tab.columnsError"
        :previous-session="!!tab.tableSessionId && tab.tableSessionId !== session.connection.sessionId"
        @reload-columns="emit('reloadColumns')"
        :source-sql="result.title === '执行计划' || changedDialect ? '' : result.sql" :busy="busy" :references="references"
        :page="page.number" :can-previous="result.page > 0" :in-transaction="tab.mode === 'independent' ? !!tab.transaction : session.transaction"
        @refresh="refreshTable" @next="emit('flip', 1)" @previous="emit('flip', -1)"
        @sql="text => emit('sql', text)" @running="active => emit('running', active)"
        @sort="clause => emit('sort', clause)" @filter="clause => emit('filter', clause)"
        :order="tab.order" :applied-order="result.appliedOrder ?? ''" :projected="!!result.appliedFields?.length"
        :page-size="resizable ? result.pageSize : undefined" :cached-only="!result.refresh" @page-size="emit('pageSize', $event)"
        @all-fields="emit('allFields')" @drop-view="emit('dropView')"
        @transaction="active => emit('transaction', active)" />
    </div>
    <div v-else-if="data" class="result-info">
      <CheckCircle2 class="succeeded" :size="24" />
      <b>{{ data.affected >= 0 ? '影响 ' + data.affected.toLocaleString() + ' 行' : '执行成功' }}</b>
      <small>{{ data.message || ((tab.mode === 'independent' ? tab.transaction : session.transaction) ? '当前事务尚未提交' : '语句未返回结果集') }}</small>
    </div>
    <div v-else-if="runningLabel" class="result-info">
      <LoaderCircle :size="20" class="db-spin" /><span>{{ runningLabel }}…</span>
    </div>
    <div v-else class="result-info">
      <Table2 :size="23" />
      <b>运行 SQL 后在这里查看结果</b>
      <small><kbd>{{ mod }}</kbd> + <kbd>Enter</kbd> 运行当前语句或选区　 <kbd>{{ mod }}</kbd> + <kbd>Shift</kbd> + <kbd>Enter</kbd> 运行脚本</small>
    </div>
  </section>
</template>

<style scoped>
.results { display: flex; flex-direction: column; min-height: 0; min-width: 0; overflow: hidden; }
.results.contracted > :not(.result-head) { display: none; }
.result-head { height: 34px; flex-shrink: 0; display: flex; align-items: center; gap: 4px; padding: 0 7px; border-bottom: 1px solid var(--line); background: #f9fafe; }
.result-label, .timing, .result-strip, .result-strip > div { display: flex; align-items: center; gap: 5px; white-space: nowrap; }
.result-label, .result-strip { min-width: 0; }
.result-strip { min-width: 56px; }
.result-head .back-editor { background: #efecfe; color: var(--accent-dark); height: 24px; margin-right: 2px; }
.fill { flex: 1; }
.result-head { overflow-x: auto; scrollbar-width: none; }
.result-head > :not(.result-strip, .fill) { flex: none; }
.results { container-type: inline-size; }
@container (max-width: 620px) {
  .result-head .timing { display: none; }
}
.result-label { padding-left: 6px; color: var(--muted); font-weight: 600; }
.result-strip { height: 100%; overflow-x: auto; scrollbar-width: none; gap: 1px; }
.result-strip > div { padding: 0 8px; height: 100%; color: var(--muted); cursor: pointer; border-bottom: 2px solid transparent; }
.result-strip > div[aria-selected=true] { background: white; color: var(--accent); border-bottom-color: var(--accent); font-weight: 600; }
.result-strip > div.failed { color: var(--ep-color-danger); }
.result-strip .db-btn { width: 18px; min-width: 18px; height: 18px; padding: 0; }
.timing { flex-shrink: 0; color: var(--muted); font-size: 11px; padding-right: 5px; }
.timing span { padding-right: 8px; margin-right: 4px; border-right: 1px solid #d8dbe8; }
.grid-host { flex: 1; min-width: 0; min-height: 0; display: grid; grid-template-rows: minmax(0, 1fr); grid-template-columns: minmax(0, 1fr); overflow: hidden; }
.compact .result-head { height: 28px; }
.compact .grid-host { overflow-y: auto; }
.result-warning { white-space: pre-wrap; overflow: auto; max-height: 30%; padding: 5px 11px; color: #9c6715; background: #fff7e5; font-size: 11px; }
.result-info { flex: 1; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 9px; padding: 10px 18px; text-align: center; color: #8a93ae; overflow: auto; }
.result-info b { font-size: 13px; color: #606984; }
.result-info small { white-space: pre-wrap; overflow-wrap: anywhere; max-width: 100%; text-align: left; line-height: 1.65; overflow: auto; color: #768098; font-size: 11px; }
.result-info .succeeded { color: var(--ep-color-success); }
kbd { background: #f8f9fc; border: 1px solid #e3e5ef; border-radius: 4px; font: 11px "Segoe UI", sans-serif; padding: 1px 4px; }
.result-error { padding: 14px 19px; color: var(--ep-color-danger); overflow: auto; }
.result-error > div { display: flex; gap: 7px; align-items: center; }
.result-error pre { white-space: pre-wrap; overflow-wrap: anywhere; font-size: 12px; line-height: 1.6; }
.result-error details { color: var(--muted); cursor: pointer; }
</style>

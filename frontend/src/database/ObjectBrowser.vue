<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import {
  Check, ChevronLeft, ChevronRight, Copy, FileCode2, ListTree, LoaderCircle,
  MousePointer2, RefreshCw, Search, SquareSigma, Table2, TableProperties, View, X,
} from 'lucide-vue-next'
import { copyText, errorText } from '../studio'
import type { DBObject, Request, Response } from './api'
import { dialect, objectKey, qualified, sqlEngine, tableSQL, viewKind } from './dialect'
import type { Detail, Session } from './workspace'
import ScopePicker from './ScopePicker.vue'
import TableDesigner from './TableDesigner.vue'

const props = defineProps<{
  session: Session
  revision: number
  request: (req: Request) => Promise<Response>
  disabled: boolean
}>()
const emit = defineEmits<{
  update: [tables: DBObject[]]
  open: [table: DBObject, detail: Detail | 'data']
  query: [sql: string]
  insert: [text: string]
  refresh: []
  error: [message: string]
}>()
const engine = sqlEngine(props.session.profile.engine, props.session.connection.compatibility)
const { namespace } = dialect(engine)
const hasCatalog = namespace !== 'schema'
const hasSchema = namespace !== 'catalog'
const catalog = ref(props.session.connection.catalog || (engine === 'sqlite' ? 'main' : ''))
const schema = ref(props.session.connection.schema || '')
const entries = shallowRef<DBObject[]>([])
const selected = shallowRef<DBObject>()
const search = ref('')
const loading = ref(false)
const designing = ref(false)
const problem = ref('')
const offset = ref(0)
const more = ref(false)
const pageSize = 200
const previousOffsets: number[] = []
const hints = new Map<string, DBObject>()
const copied = ref(false)
let serial = 0
let deferred = false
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
async function lookup(path: string[]) {
  if (props.disabled || !path.length) return []
  const search = path.at(-1)!
  const owner = path.at(-2)
  const request = {
    action: 'tables', search, limit: 80,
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
defineExpose({ lookup })

async function load(start = 0) {
  clearTimeout(searchTimer)
  if (props.disabled) { deferred = true; return }
  deferred = false
  const token = ++serial
  loading.value = true
  problem.value = ''
  try {
    const response = await props.request({ action: 'tables', catalog: catalog.value, schema: schema.value,
      search: search.value.trim(), limit: pageSize, offset: start })
    if (token !== serial) return
    if (!start) previousOffsets.length = 0
    else if (start > offset.value) previousOffsets.push(offset.value)
    else if (start === previousOffsets.at(-1)) previousOffsets.pop()
    offset.value = start
    more.value = response.more
    entries.value = response.objects
    publishHints(entries.value)
    selected.value = selected.value
      ? entries.value.find(item => objectKey(item) === objectKey(selected.value!)) : undefined
  } catch (error) {
    if (token !== serial) return
    entries.value = []
    selected.value = undefined
    more.value = false
    problem.value = errorText(error)
  } finally {
    if (token === serial) loading.value = false
  }
}
function refreshScope(catalogChanged = false) {
  if (catalogChanged) schema.value = ''
  entries.value = []
  selected.value = undefined
  hints.clear()
  completions.clear()
  emit('update', [])
  void load()
}
function activate(table: DBObject, target: keyof typeof titles) {
  if (props.disabled) return
  selected.value = table
  emit('open', table, target)
}
async function copyName() {
  try {
    await copyText(sqlName.value)
    copied.value = true
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => { copied.value = false }, 1400)
  } catch (error) { emit('error', errorText(error)) }
}
function selectRelative(event: KeyboardEvent, index: number) {
  const next = index + (event.key === 'ArrowDown' ? 1 : -1)
  if (!entries.value[next]) return
  selected.value = entries.value[next]
  const el = event.currentTarget as HTMLElement
  ;(el.parentElement?.children[next] as HTMLElement)?.focus()
}

watch(search, () => {
  clearTimeout(searchTimer)
  serial++
  loading.value = true
  entries.value = []
  selected.value = undefined
  searchTimer = setTimeout(() => { void load() }, 260)
}, { flush: 'sync' })
watch(() => props.session.connection, () => {
  catalog.value = props.session.connection.catalog || (engine === 'sqlite' ? 'main' : '')
  schema.value = props.session.connection.schema || ''
  search.value = ''
})
watch(() => props.revision, () => refreshScope(), { immediate: true })
watch(() => props.disabled, disabled => { if (!disabled && deferred) void load() })
onBeforeUnmount(() => { serial++; clearTimeout(searchTimer); clearTimeout(copyTimer) })
</script>

<template>
  <aside class="db-objects" aria-label="对象浏览器">
    <div class="object-top">
      <div class="object-head">
        <ListTree :size="15" /><b>对象浏览器</b>
        <button v-if="!session.connection.readOnly && !session.profile.readOnly" title="新建表，生成 SQL 预览" aria-label="新建表" class="db-btn" :disabled="disabled" @click="designing = true">
          <TableProperties :size="14" />
        </button>
        <button title="刷新对象和结构缓存" aria-label="刷新对象" class="db-btn" :disabled="disabled || loading" @click="emit('refresh')">
          <LoaderCircle v-if="loading" class="db-spin" :size="14" /><RefreshCw v-else :size="14" />
        </button>
      </div>
      <div class="namespace" :title="'仅切换对象范围。SQL 默认使用 ' + defaultName">
        <ScopePicker v-if="hasCatalog" v-model="catalog" action="catalogs" :request="request"
          :revision="revision" :disabled="disabled || loading" @change="refreshScope(true)" />
        <ScopePicker v-if="hasSchema" v-model="schema" action="schemas" :catalog="catalog" :request="request"
          :revision="revision" :disabled="disabled || loading" @change="refreshScope()" />
        <small v-if="differentScope" class="scope-note">未限定的 SQL 表名仍使用 {{ defaultName }}</small>
      </div>
      <label class="db-search"><Search :size="13" />
        <input v-model="search" aria-label="搜索表或视图" placeholder="搜索表或视图" :disabled="disabled" @keydown.enter="load()" />
        <button v-if="search" class="db-btn" aria-label="清空搜索" @click="search = ''"><X :size="12" /></button>
      </label>
    </div>
    <div v-if="problem" class="browser-error" role="alert">{{ problem }} <button class="db-btn" @click="load()">重试</button></div>
    <div class="object-list" role="listbox" :aria-label="title" :aria-busy="loading" :key="offset + ':' + title">
      <div v-for="(item, i) in entries" :key="objectKey(item)" class="object-row" role="option"
        :title="[qualified(engine, item), item.type, item.comment].filter(Boolean).join('\n')"
        :tabindex="selected === item || (!selected && i === 0) ? 0 : -1" :aria-selected="selected === item"
        @click="selected = item" @dblclick="activate(item, 'data')" @keydown.enter.self="activate(item, 'data')"
        @keydown.up.self.prevent="selectRelative($event, i)" @keydown.down.self.prevent="selectRelative($event, i)">
        <View v-if="viewKind(item)" :size="14" class="view-icon" />
        <Table2 v-else :size="14" class="table-icon" />
        <span class="truncate">{{ item.name }}<small v-if="!schema && item.schema"> · {{ item.schema }}</small><small v-if="viewKind(item)"> · {{ viewKind(item) }}</small></span>
        <button class="db-btn quick" :disabled="disabled" title="查看结构" :aria-label="item.name + ' 表结构'" @click.stop="activate(item, 'columns')"><ListTree :size="13" /></button>
        <button class="db-btn quick" :disabled="disabled" title="浏览数据" :aria-label="item.name + ' 数据'" @click.stop="activate(item, 'data')"><ChevronRight :size="14" /></button>
      </div>
      <p v-if="!entries.length" class="browser-empty">{{ loading ? '正在加载对象…' : search ? '未找到匹配的表或视图' : '当前范围暂无对象' }}</p>
    </div>
    <div class="objects-count">
      <span v-if="entries.length">{{ offset + 1 }} – {{ offset + entries.length }}{{ more ? '+' : '' }} 个对象</span>
      <span v-else>0 个对象</span>
      <button class="db-btn" :disabled="!offset || loading || disabled" title="上一页对象" aria-label="上一页对象" @click="load(previousOffsets.at(-1) ?? 0)"><ChevronLeft :size="13" /></button>
      <button class="db-btn" :disabled="!more || !entries.length || loading || disabled" title="下一页对象" aria-label="下一页对象" @click="load(offset + entries.length)"><ChevronRight :size="13" /></button>
    </div>
    <div v-if="selected" class="selected-object">
      <div class="object-identity">
        <b class="truncate" :title="sqlName">{{ selected.name }}</b>
        <button class="db-btn" title="复制限定名称" aria-label="复制限定名称" @click="copyName"><Check v-if="copied" :size="13" /><Copy v-else :size="13" /></button>
        <button class="db-btn" title="插入到 SQL 编辑器" aria-label="插入表名" @click="emit('insert', sqlName)"><MousePointer2 :size="13" /></button>
        <button class="db-btn" title="生成 SELECT" aria-label="生成查询" @click="emit('query', tableSQL(engine, selected))"><FileCode2 :size="13" /></button>
        <button class="db-btn" title="生成 COUNT" aria-label="统计行数" @click="emit('query', 'SELECT COUNT(*) FROM ' + sqlName)"><SquareSigma :size="13" /></button>
      </div>
      <small class="truncate" :title="selected.comment">{{ [viewKind(selected) || selected.type, selected.comment].filter(Boolean).join(' · ') }}</small>
      <div class="object-actions">
        <button v-for="(label, key) in titles" :key="key" class="db-btn" :disabled="disabled" @click="activate(selected, key)">{{ label }}</button>
      </div>
    </div>
    <small v-else class="object-tip">双击浏览数据，单击选择更多操作</small>
    <TableDesigner v-if="designing" :engine="engine" :catalog="catalog" :schema="schema" @close="designing = false"
      @sql="text => { designing = false; emit('query', text) }" />
  </aside>
</template>

<style scoped>
.db-objects { min-width: 0; min-height: 0; display: flex; flex-direction: column; background: #fbfcff; }
.object-top { padding: 4px 10px 10px; display: grid; gap: 7px; }
.object-head, .object-row, .objects-count, .object-identity { display: flex; align-items: center; gap: 6px; }
.object-head { height: 30px; color: #454b68; }
.object-head b, .object-identity b, .objects-count span { flex: 1; min-width: 0; }
.namespace { display: grid; gap: 5px; }
.scope-note { font-size: 11px; color: #8a621a; line-height: 1.4; overflow-wrap: anywhere; }
.namespace :deep(.ep-select__wrapper) { min-height: 28px; }
.object-list { flex: 1; overflow-y: auto; padding: 2px 6px; min-height: 60px; border-top: 1px solid var(--line); }
.object-row { padding: 0 3px 0 6px; height: 28px; border-radius: 5px; cursor: pointer; outline-offset: -2px; gap: 3px; }
.object-row:hover { background: #eff1f9; }
.object-row[aria-selected=true] { color: #4b3db3; background: #eae7fd; font-weight: 600; }
.object-row span { flex: 1; padding-left: 4px; }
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

<script setup lang="ts">
import { computed, inject, nextTick, ref, shallowRef, watch } from 'vue'
import { ArrowLeft, ChevronRight, KeyRound, LoaderCircle, MousePointer2, RefreshCw, Search, Table2, TableProperties, View, X } from 'lucide-vue-next'
import { errorText } from '../studio'
import type { DBObject, Response } from './api'
import { objectKey, qualified, viewKind } from './dialect'
import { previewColumns, previewTables, previewType } from './structurePreview'

const props = defineProps<{
  engine: string
  tables: DBObject[]
  lookup?: (path: string[]) => Promise<DBObject[]>
  loadDescription: (table: DBObject, force?: boolean) => Promise<Response>
  descriptionFor: (table: DBObject) => Response | undefined
  busy: boolean
  revision: number
}>()
const emit = defineEmits<{ insert: [text: string], close: [] }>()
const active = inject('databaseActive', ref(true))
const selected = shallowRef<DBObject>()
const input = ref<HTMLInputElement>()
const list = ref<HTMLElement>()
const search = ref('')
const filter = ref('')
const text = computed({
  get: () => selected.value ? filter.value : search.value,
  set: value => { if (selected.value) filter.value = value; else search.value = value },
})
const remote = shallowRef<DBObject[]>([])
const searching = ref(false)
const tables = computed(() => previewTables(props.tables, remote.value, search.value))
const description = shallowRef<Response>()
const columns = computed(() => previewColumns(description.value?.columns ?? [], filter.value))
const loading = ref(false)
const error = ref('')
const refresh = ref(0)
const limit = ref(80)
const count = computed(() => selected.value ? columns.value.length : tables.value.length)
const prompt = computed(() => selected.value ? '筛选字段、类型或备注' : '搜索表、视图或已加载的备注')

// An explicit search can reach objects beyond the browser's loaded page.
// Never issue a description request for each result or while typing a name.
watch([search, selected, active, () => props.lookup, () => props.busy, () => props.revision, () => props.tables],
  ([name, table, visible, lookup, busy], _, invalidate) => {
    remote.value = []
    searching.value = false
    if (table || !visible || !lookup || busy) return
    searching.value = true
    let stale = false
    const timer = setTimeout(async () => {
      try {
        const items = await lookup([name.trim()])
        if (!stale) remote.value = items
      } catch { /* The browser's cached objects remain available offline. */ }
      finally { if (!stale) searching.value = false }
    }, 220)
    invalidate(() => { stale = true; clearTimeout(timer) })
  }, { immediate: true })

// Wait for an idle session once. Running SQL after a preview has loaded
// should neither clear the columns nor trigger more metadata requests.
const ready = computed(() => active.value && !props.busy)
const cached = computed(() => selected.value && props.descriptionFor(selected.value))
watch([selected, refresh, () => props.revision, cached], ([table, serial, , info], [, previous], invalidate) => {
  const force = serial !== previous
  description.value = force ? undefined : info
  error.value = ''
  loading.value = !!table && !description.value
  if (!table || description.value) return
  let stale = false
  async function describe(item: DBObject) {
    try {
      const response = await props.loadDescription(item, force)
      if (!stale) description.value = response
    } catch (e) { if (!stale) error.value = errorText(e) }
    finally { if (!stale) loading.value = false }
  }
  const stop = !ready.value ? watch(ready, () => { void describe(table) }, { once: true }) : undefined
  if (!stop) void describe(table)
  invalidate(() => { stale = true; stop?.() })
})

function open(table?: DBObject) {
  selected.value = table
  filter.value = ''
  void nextTick(() => { input.value?.focus({ preventScroll: true }); input.value?.select() })
}
defineExpose({ open })
watch([text, selected], () => {
  limit.value = 80
  if (list.value) list.value.scrollTop = 0
})
function key(event: KeyboardEvent) {
  if (event.isComposing || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return
  if (event.key === 'Escape') emit('close')
  else if (event.key === 'Enter' && event.target === input.value && !selected.value && tables.value.length) open(tables.value[0])
  else if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
    const buttons = Array.from(list.value?.querySelectorAll<HTMLButtonElement>('button:enabled') ?? [])
    const index = buttons.indexOf(event.target as HTMLButtonElement)
    if (index < 0 && event.target !== input.value) return
    if (event.key === 'ArrowUp' && index <= 0) input.value?.focus()
    else buttons[index + (event.key === 'ArrowDown' ? 1 : -1)]?.focus()
  } else return
  event.preventDefault()
  event.stopPropagation()
}
</script>

<template>
  <aside class="structure-preview" aria-label="结构预览" @keydown="key">
    <header>
      <button v-if="selected" class="db-btn" type="button" title="返回表和视图" aria-label="返回表和视图" @click="open()"><ArrowLeft :size="15" /></button>
      <TableProperties v-else :size="15" />
      <b class="truncate" :title="selected && qualified(engine, selected)">{{ selected?.name || '结构预览' }}</b>
      <button v-if="selected" class="db-btn" type="button" :disabled="busy || loading" title="刷新结构" aria-label="刷新结构" @click="refresh++"><RefreshCw :size="13" /></button>
      <button class="db-btn" type="button" title="关闭结构预览 (Esc)" aria-label="关闭结构预览" @click="emit('close')"><X :size="15" /></button>
    </header>
    <div v-if="selected" class="summary">
      <div>
        <span class="truncate" :title="qualified(engine, selected)">{{ [viewKind(selected) || '表', selected.catalog, selected.schema].filter(Boolean).join(' · ') }}</span>
        <button class="db-btn" type="button" title="在编辑器插入对象名" @click="emit('insert', selected.name)">
          <MousePointer2 :size="12" />{{ viewKind(selected) ? '插入视图名' : '插入表名' }}
        </button>
      </div>
      <p v-if="selected.comment" class="truncate" :title="selected.comment">{{ selected.comment }}</p>
    </div>
    <label class="db-search">
      <Search :size="14" />
      <input ref="input" v-model="text" :aria-label="prompt" :placeholder="prompt" autocomplete="off" />
      <LoaderCircle v-if="searching || loading" class="db-spin" :size="13" />
      <small v-else>{{ count }}{{ selected ? ' 列' : '' }}</small>
      <button v-if="text" class="db-btn" type="button" aria-label="清空筛选" @click="text = ''; input?.focus()"><X :size="12" /></button>
    </label>
    <div ref="list" class="entries">
      <template v-if="!selected">
        <button v-for="table in tables.slice(0, limit)" :key="objectKey(table)" type="button" class="relation"
          :title="[qualified(engine, table), table.comment].filter(Boolean).join(' · ')" @click="open(table)">
          <View v-if="viewKind(table)" :size="15" /><Table2 v-else :size="15" />
          <span>
            <b class="truncate">{{ table.name }}</b>
            <small class="truncate">{{ [viewKind(table) || '表', table.catalog, table.schema, table.comment].filter(Boolean).join(' · ') }}</small>
          </span>
          <ChevronRight :size="14" />
        </button>
        <p v-if="!count" role="status">{{ searching ? '正在查找…' : busy ? '会话空闲后继续查找' : '没有匹配的表或视图' }}</p>
      </template>
      <p v-else-if="loading" role="status">{{ busy ? '会话空闲后读取结构' : '正在读取结构…' }}</p>
      <p v-else-if="error" role="alert">{{ error }}</p>
      <template v-else>
        <p v-if="description?.message || description?.truncated || description?.more" role="status">{{ description?.message || '驱动仅返回部分字段' }}</p>
        <p v-if="!count" role="status">{{ filter ? '没有匹配的字段' : '未获取到字段，请刷新或检查权限' }}</p>
        <div v-for="(column, index) in columns.slice(0, limit)" :key="index" class="field">
          <div>
            <div class="field-name">
              <KeyRound v-if="column.primaryKey" :size="12" aria-label="主键" />
              <b class="truncate" :title="column.name">{{ column.name }}</b>
              <code class="truncate" :title="previewType(column)">{{ previewType(column) }}</code>
            </div>
            <small class="truncate" :title="column.comment">
              {{ [column.nullable ? '可空' : '非空', column.generated ? '生成列' : column.autoIncrement ? '自增' : '', column.comment].filter(Boolean).join(' · ') }}
            </small>
          </div>
          <button type="button" class="db-btn" :aria-label="'插入字段 ' + column.name" title="在编辑器插入字段名" @click="emit('insert', column.name)"><MousePointer2 :size="14" /></button>
        </div>
      </template>
      <button v-if="count > limit" class="db-btn more" type="button" @click="limit += 80">显示更多（剩余 {{ count - limit }}）</button>
    </div>
  </aside>
</template>

<style scoped>
.structure-preview { min-height: 0; min-width: 0; display: flex; flex-direction: column; overflow: hidden; color: #414967; background: #fbfcff; container-type: inline-size; }
header, .summary > div, .relation, .field, .field-name { display: flex; align-items: center; gap: 7px; }
header { height: 32px; flex: none; padding: 0 6px 0 10px; border-bottom: 1px solid var(--line); }
header b, .summary span, .relation > span, .field > div { min-width: 0; flex: 1; }
.structure-preview .db-btn { padding-inline: 4px; height: 22px; }
.summary { padding: 5px 8px 0 10px; color: var(--muted); }
.summary .db-btn, .relation > svg:first-child { color: var(--accent-dark); }
.summary p { margin-top: 3px; }
.db-search { margin: 7px 8px; flex: none; }
.entries { flex: 1; min-height: 0; overflow: auto; overscroll-behavior: contain; background: white; border-top: 1px solid var(--line); }
.entries p { color: var(--muted); padding: 12px; overflow-wrap: anywhere; }
.entries [role=alert] { color: #b23753; }
.relation, .field { width: 100%; text-align: left; background: none; padding: 7px 8px 7px 10px; border: 0; border-bottom: 1px solid #eff1f8; color: inherit; }
.relation:hover, .field:hover, .field:focus-within { background: #f5f5fd; }
.relation:focus-visible { outline-offset: -2px; background: #f2f1fe; }
small { color: var(--muted); font-size: 11px; }
.entries small, .relation b { display: block; }
.entries small { margin-top: 3px; }
.field-name svg { flex: none; color: #b77509; }
.field-name b { flex: 1; min-width: 0; }
code { color: #176f68; font-size: 11px; max-width: 47%; }
.more { width: 100%; margin-block: 5px; }
@container (max-width: 245px) {
  .field-name { flex-wrap: wrap; row-gap: 3px; }
  .field-name code { flex: 0 0 100%; max-width: 100%; }
}
</style>

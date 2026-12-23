<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { ArrowLeft, ArrowUpRight, ChevronLeft, ChevronRight, Copy, FileCode2, KeyRound, ListTree, PencilLine, RefreshCw, Search, Table2, TableProperties } from 'lucide-vue-next'
import { copyText, errorText, useStudio } from '../studio'
import type { Column, DBObject } from './api'
import { definitionDraft, displayDefinition } from './objectDefinition'
import { relationKind } from './metadata'
import { objectKey, qualified, referencedTable, scopeNames, tableSQL } from './dialect'
import type { Tab, Detail } from './workspace'
import { alt } from './sqlShortcuts'
import SqlEditor from './SqlEditor.vue'
import { changeTargetIssue, needsStandardTemplate } from './tableDesigner'

const props = defineProps<{ engine: string, tab: Tab, busy: boolean, readOnly: boolean, version?: string, sourceTitle?: string, fromResult?: boolean }>()
const backLabel = computed(() => props.fromResult ? '返回结果' : '返回脚本')
const emit = defineEmits<{
  inspect: [detail: Detail, force?: boolean]
  browse: []
  back: []
  reference: [table: DBObject]
  query: [sql: string, title?: string, origin?: string]
  alter: [selected: string[]]
  error: [message: string]
}>()
const store = useStudio()
const search = ref('')
const showOriginal = ref(false)
watch(() => props.tab.id, () => { showOriginal.value = false })
const original = computed(() => props.tab.ddl?.ddl ?? '')
const simplified = computed(() => displayDefinition(props.engine, original.value))
const ddl = computed(() => ({ sql: showOriginal.value ? original.value : simplified.value }))
const table = computed(() => props.tab.table!)
const relation = computed(() => !!relationKind(table.value))
function editDefinition() {
  const item = table.value
  emit('query', definitionDraft(props.engine, item, ddl.value.sql, props.version),
    '修改 ' + item.name, scopeNames(props.engine, item).join(' / '))
}
const blocked = computed(() => changeTargetIssue({
  standardTemplate: needsStandardTemplate(props.engine),
  engine: props.engine.toLowerCase(), table: table.value, description: props.tab.description, ddl: props.tab.ddl,
  readOnly: props.readOnly, busy: props.busy, error: props.tab.error, version: props.version,
}))
const columns = computed(() => props.tab.description?.columns ?? [])
const indexes = computed(() => props.tab.description?.indexes ?? [])
const foreignKeys = computed(() => (props.tab.description?.foreignKeys ?? []).map(key => ({
  ...key, target: referencedTable(table.value, key),
})))
const filtered = computed(() => columns.value.filter(c =>
  [c.name, c.type, c.comment].some(field => field?.toLowerCase().includes(search.value.trim().toLowerCase()))))
const offset = ref(0)
const pageSize = 150
const shown = computed(() => filtered.value.slice(offset.value, offset.value + pageSize))
function columnLength({ type, size, scale }: Column) {
  if (/^(DECIMAL(?:V[23])?|NUMERIC|NUMBER|DEC|FIXED)$/i.test(type?.trim()) &&
      Number.isInteger(size) && size > 0 && scale != null && Number.isInteger(scale) && scale >= 0 && scale <= size)
    return `${size},${scale}`
  return size || '—'
}
function typeHint(column: Column) {
  const length = columnLength(column)
  return typeof length === 'string' && length.includes(',') ? `${column.type}(${length})` : undefined
}
const columnList = ref<HTMLElement>()
// The requested field may be on a later page, including when opening a
// previously cached structure. Leave the checkboxes for manual selection.
watch([filtered, () => props.tab.focusColumn], ([rows, name]) => {
  const index = name && !search.value ? rows.findIndex(row => row.name === name) : -1
  offset.value = index < 0 ? 0 : Math.floor(index / pageSize) * pageSize
  if (index >= 0) void nextTick(() => {
    columnList.value?.querySelector('tr[aria-current="true"]')?.scrollIntoView({ block: 'center', inline: 'nearest' })
  })
}, { immediate: true })
const groups = computed(() => ({
  columns: '列' + (props.tab.description ? ` (${columns.value.length})` : ''),
  indexes: '索引' + (props.tab.description ? ` (${indexes.value.length})` : ''),
  foreignKeys: '外键' + (props.tab.description ? ` (${foreignKeys.value.length})` : ''),
  ddl: 'DDL',
}))
const selected = ref(new Set<string>())
const listed = computed(() => columns.value.filter(col => !selected.value.size || selected.value.has(col.name)).map(c => c.name))
const allFiltered = computed(() => !!filtered.value.length && filtered.value.every(c => selected.value.has(c.name)))
function toggleSelected() {
  const remove = allFiltered.value
  for (const col of filtered.value) {
    if (remove) selected.value.delete(col.name)
    else selected.value.add(col.name)
  }
}
async function copy(text: string) {
  try { await copyText(text); store.tell('已复制到剪贴板') }
  catch (error) { emit('error', errorText(error)) }
}
watch([() => props.tab.id, () => props.engine, () => objectKey(table.value)], () => {
  search.value = ''
  selected.value.clear()
})
</script>

<template>
  <section class="object-detail">
    <div class="detail-title">
      <button v-if="sourceTitle" class="db-btn return-script" :title="backLabel + '「' + sourceTitle + '」 (' + alt + ' + ←)'"
        :aria-label="backLabel + ' ' + sourceTitle" @click="$emit('back')">
        <ArrowLeft :size="14" />{{ backLabel }}<span class="truncate">{{ sourceTitle }}</span>
      </button>
      <Table2 :size="17" />
      <b class="truncate" :title="table.comment">{{ qualified(engine, table) }}</b>
      <span>{{ table.type }}</span>
      <small class="truncate">{{ table.comment }}</small>
      <button v-if="relation" class="db-btn" :disabled="!!blocked" :title="blocked || '修改表属性、字段或索引，预览变更 SQL'" @click="emit('alter', [...selected])">
        <TableProperties :size="14" />结构变更
      </button>
      <button v-if="relation" class="db-btn" :disabled="busy" @click="emit('browse')"><Table2 :size="14" />浏览数据</button>
      <button class="db-btn" :disabled="busy" @click="emit('inspect', tab.detail, true)"><RefreshCw :size="14" />刷新</button>
    </div>
    <div class="detail-tools">
      <button v-for="(label, detail) in (relation ? groups : { ddl: '创建语句' })" :key="detail" class="db-btn" :class="{ picked: tab.detail === detail }"
        :disabled="busy" @click="emit('inspect', detail)">{{ label }}</button>
      <template v-if="tab.detail === 'columns' && columns.length">
        <label class="db-search"><Search :size="13" /><input v-model="search" placeholder="搜索列、类型或注释" aria-label="搜索列、类型或注释" /></label>
        <button class="db-btn" title="复制选中列名，未勾选时复制全部列" @click="copy(listed.join(', '))"><Copy :size="13" />复制列名{{ selected.size ? ' · ' + selected.size : '' }}</button>
        <button class="db-btn" title="使用勾选的列生成查询" @click="emit('query', tableSQL(engine, table, listed))"><FileCode2 :size="13" />生成查询</button>
      </template>
      <template v-if="tab.detail === 'ddl' && tab.ddl && !tab.error">
        <span class="ddl-source" :class="{ native: tab.ddl.nativeDdl }">{{ tab.ddl.nativeDdl ? '原生 DDL' : '依据元数据生成' }}</span>
        <button v-if="original !== simplified" class="db-btn" :aria-pressed="showOriginal" @click="showOriginal = !showOriginal">{{ showOriginal ? '精简引号' : '查看原文' }}</button>
        <button class="db-btn" @click="copy(ddl.sql)"><Copy :size="13" />复制 DDL</button>
        <button v-if="!relation && !readOnly && tab.ddl.nativeDdl" class="db-btn" :disabled="busy" title="在新脚本中修改，核对后运行" @click="editDefinition"><PencilLine :size="14" />修改定义</button>
        <button v-else class="db-btn" @click="emit('query', ddl.sql)"><ArrowUpRight :size="14" />在编辑器打开</button>
      </template>
    </div>
    <p v-if="tab.detail !== 'ddl' && tab.description?.message" class="ddl-note">{{ tab.description.message }}</p>
    <p v-if="tab.error" class="detail-error">{{ tab.error }}</p>
    <template v-else-if="tab.detail === 'ddl' && tab.ddl">
      <p v-if="!tab.ddl.nativeDdl || tab.ddl.message" class="ddl-note">{{ tab.ddl.message || '元数据可能不含分区、约束或引擎选项，请在使用前核对。' }}</p>
      <SqlEditor :engine="engine" :doc="ddl" readonly />
    </template>
    <div v-else-if="tab.detail === 'columns' && tab.description" ref="columnList" :key="offset + ':' + search" class="detail-scroll">
      <table>
        <thead><tr>
          <th><input type="checkbox" :checked="allFiltered" aria-label="勾选当前筛选全部列" @change="toggleSelected" /></th>
          <th>列名</th><th>数据类型</th><th title="精确小数显示总位数和小数位数">长度 / 精度</th><th>允许空值</th><th>生成方式</th><th>默认值</th><th>注释</th><th>操作</th>
        </tr></thead>
        <tbody><tr v-for="column in shown" :key="column.name" :aria-current="column.name === tab.focusColumn || undefined">
          <td><input type="checkbox" v-model="selected" :value="column.name" :aria-label="'选择 ' + column.name" /></td>
          <td>
            <button class="db-btn name" title="复制列名" @click="copy(column.name)">
              <KeyRound v-if="column.primaryKey" :size="13" aria-label="主键" />{{ column.name }}
            </button>
          </td>
          <td>{{ column.type }}</td><td :title="typeHint(column)">{{ columnLength(column) }}</td>
          <td>{{ column.nullable ? '是' : '否' }}</td><td>{{ column.generated ? '生成列' : column.autoIncrement ? '自增' : '—' }}</td>
          <td :title="column.default">{{ column.default || '—' }}</td><td :title="column.comment">{{ column.comment || '—' }}</td>
          <td><button class="db-btn reference" :disabled="!!blocked" :title="blocked || '修改字段 ' + column.name"
            :aria-label="'修改字段 ' + column.name" @click="emit('alter', [column.name])"><PencilLine :size="13" />修改</button></td>
        </tr></tbody>
      </table>
      <p v-if="!filtered.length" class="detail-empty">未找到列</p>
    </div>
    <div v-else-if="tab.detail === 'indexes' && tab.description" class="detail-scroll">
      <table v-if="indexes.length">
        <thead><tr><th>索引名</th><th>唯一约束</th><th>关联列</th></tr></thead>
        <tbody><tr v-for="index in indexes" :key="index.name">
          <td><button class="db-btn name" title="复制索引名" @click="copy(index.name)"><ListTree :size="13" />{{ index.name }}</button></td>
          <td>{{ index.unique ? '是' : '否' }}</td><td>{{ index.columns?.join(', ') }}</td>
        </tr></tbody>
      </table>
      <p v-else class="detail-empty">驱动未返回索引</p>
    </div>
    <div v-else-if="tab.detail === 'foreignKeys' && tab.description" class="detail-scroll">
      <table v-if="foreignKeys.length">
        <thead><tr><th>外键名</th><th>当前列</th><th>引用表</th><th>引用列</th><th>更新行为</th><th>删除行为</th></tr></thead>
        <tbody>
          <tr v-for="(fk, n) in foreignKeys" :key="n">
            <td>
              <button v-if="fk.name" class="db-btn name" title="复制外键名" @click="copy(fk.name)"><KeyRound :size="13" />{{ fk.name }}</button>
              <span v-else class="muted">外键 {{ n + 1 }}</span>
            </td>
            <td><div v-for="(column, i) in fk.columns" :key="i" class="foreign-column">{{ column }}</div></td>
            <td>
              <button v-if="fk.table" class="db-btn reference" :disabled="busy" :title="'打开引用表结构 ' + qualified(engine, fk.target)"
                @click="emit('reference', fk.target)">{{ qualified(engine, fk.target) }}<ArrowUpRight :size="13" /></button>
              <span v-else>—</span>
            </td>
            <td>
              <div v-for="(column, i) in fk.referencedColumns" :key="i" class="foreign-column">{{ column || '默认主键' }}</div>
              <span v-if="!fk.referencedColumns.length" class="muted">默认主键</span>
            </td>
            <td>{{ fk.onUpdate || '—' }}</td><td>{{ fk.onDelete || '—' }}</td>
          </tr>
        </tbody>
      </table>
      <p v-else class="detail-empty">驱动未返回外键关系</p>
    </div>
    <p v-else class="detail-empty">{{ busy ? '读取对象信息…' : '点击刷新获取对象信息' }}</p>
    <div v-if="tab.detail === 'columns' && filtered.length > pageSize" class="column-pages">
      <span>第 {{ offset + 1 }} – {{ offset + shown.length }} 列，共 {{ filtered.length }} 列</span>
      <button class="db-btn" :disabled="!offset" aria-label="上一页列" @click="offset -= pageSize"><ChevronLeft :size="14" /></button>
      <button class="db-btn" :disabled="offset + pageSize >= filtered.length" aria-label="下一页列" @click="offset += pageSize"><ChevronRight :size="14" /></button>
    </div>
  </section>
</template>

<style scoped>
.object-detail { min-height: 0; display: flex; flex-direction: column; overflow: hidden; }
.detail-title, .detail-tools { display: flex; gap: 7px; align-items: center; padding: 5px 10px; border-bottom: 1px solid var(--line); }
.detail-title { padding-block: 9px; flex-wrap: wrap; }
.detail-title .return-script { background: #efecfe; color: var(--accent-dark); }
.detail-title .return-script span { max-width: min(13cqw, 130px); color: inherit; }
.detail-title > svg { color: var(--accent); }
.detail-title b { font-family: "Cascadia Mono", Consolas, monospace; font-size: 14px; }
.detail-title small, .detail-title span { color: var(--muted); }
.detail-title small { flex: 1; }
.detail-tools { flex-wrap: wrap; }
.detail-tools .db-search { max-width: 250px; min-width: 120px; flex: 1; margin-left: auto; }
.detail-scroll { flex: 1; overflow: auto; }
.column-pages { display: flex; align-items: center; justify-content: flex-end; gap: 5px; padding: 4px 12px; border-top: 1px solid var(--line); color: var(--muted); }
.detail-scroll table { width: 100%; border-spacing: 0; text-align: left; font-size: 12px; white-space: nowrap; }
.detail-scroll th, .detail-scroll td { padding: 4px 11px; border-bottom: 1px solid var(--line); max-width: 420px; text-overflow: ellipsis; overflow: hidden; }
.detail-scroll th { position: sticky; top: 0; z-index: 1; padding-block: 8px; color: #565f7c; background: #f6f7fc; }
.detail-scroll tbody tr:hover { background: #f4f3ff; }
.detail-scroll tbody tr[aria-current="true"] { background: #eeebff; box-shadow: inset 3px 0 var(--accent); }
.detail-scroll tr[aria-current="true"] .name { color: var(--accent-dark); font-weight: 700; }
.detail-scroll input { accent-color: var(--accent); }
.detail-scroll .name { padding: 1px; font: 12px "Cascadia Mono", Consolas, monospace; }
.detail-scroll .name svg { color: #b97711; }
.detail-scroll .reference { color: var(--accent-dark); padding-inline: 2px; }
.foreign-column { line-height: 1.8; font-family: "Cascadia Mono", Consolas, monospace; }
.ddl-source { color: #976018; margin-left: auto; font-size: 11px; }
.ddl-source.native { color: #168360; }
.detail-empty, .detail-error { text-align: center; color: var(--muted); padding: 24px; }
.ddl-note, .detail-error { background: #fff9ea; color: #98611b; padding: 8px 14px; overflow-wrap: anywhere; }
</style>

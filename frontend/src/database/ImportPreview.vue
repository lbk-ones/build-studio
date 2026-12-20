<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { AlertCircle, ArrowRight, ChevronLeft, ChevronRight, Search, X } from 'lucide-vue-next'
import type { Column } from './api'
import { importMapping } from './grid'
import type { DataSlice, MappingReport } from './transfer'

const props = defineProps<{
  source: DataSlice, columns: Column[], mapping: string[], report: MappingReport, disabled: boolean
}>()
const emit = defineEmits<{ 'update:mapping': [mapping: string[]] }>()
const preview = ref(false)
const search = ref('')
const filter = ref<'all' | 'skipped' | 'errors'>('all')
const offset = ref(0)
const size = 16
const targets = ref('')
const indexes = computed(() => {
  const needle = search.value.trim().toLowerCase()
  return props.source.columns.map((_, i) => i).filter(i =>
    (filter.value === 'all' || (filter.value === 'skipped' ? !props.mapping[i] : props.report.errors.has(i))) &&
    (!needle || props.source.columns[i].toLowerCase().includes(needle) || props.mapping[i]?.toLowerCase().includes(needle)))
})
const visible = computed(() => indexes.value.slice(offset.value, offset.value + size))
const columns = computed(() => new Map(props.columns.map(col => [col.name, col])))
const matches = computed(() => {
  const needle = targets.value.trim().toLowerCase()
  return needle ? props.columns.filter(c => c.name.toLowerCase().includes(needle)) : props.columns
})
const choices = computed(() => matches.value.slice(0, 60))
function options(index: number) {
  const selected = columns.value.get(props.mapping[index])
  return selected && !choices.value.includes(selected) ? [selected, ...choices.value] : choices.value
}
function change(index: number, value: string) {
  const next = props.mapping.slice()
  next[index] = value || ''
  emit('update:mapping', next)
  targets.value = ''
}
function reset(by: 'name' | 'position' | 'skip') {
  const values = by === 'skip' ? props.source.columns.map(() => '') : importMapping(props.source.columns, props.columns, by === 'position')
  emit('update:mapping', values)
  filter.value = 'all'
}
function sample(value: string | null) { return value === null ? 'NULL' : value === '' ? "''" : value }
watch([filter, search], () => { offset.value = 0 })
watch(indexes, items => {
  if (offset.value >= items.length) offset.value = Math.max(0, Math.floor((items.length - 1) / size) * size)
})
</script>

<template>
  <section class="import-preview">
    <div class="preview-controls">
      <button type="button" :class="{ selected: !preview }" @click="preview = false">列映射</button>
      <button type="button" :class="{ selected: preview }" @click="preview = true">预览前 {{ source.rows.length }} 行</button>
      <span class="preview-space" />
      <template v-if="!preview">
        <button type="button" :disabled="disabled" @click="reset('name')">按名称</button>
        <button type="button" :disabled="disabled" @click="reset('position')">按顺序</button>
        <button type="button" :disabled="disabled" @click="reset('skip')">全部跳过</button>
      </template>
      <small v-else>预览只显示长字段的前缀，导入时读取完整值</small>
    </div>
    <div class="preview-controls">
      <label><Search :size="13" /><input v-model="search" placeholder="搜索源列或目标列" aria-label="搜索导入列" />
        <button v-if="search" type="button" aria-label="清空列搜索" @click="search = ''"><X :size="13" /></button>
      </label>
      <button type="button" :class="{ selected: filter === 'all' }" @click="filter = 'all'">已映射 {{ report.mapped }} / {{ mapping.length }}</button>
      <button type="button" :class="{ selected: filter === 'skipped' }" @click="filter = 'skipped'">跳过 {{ report.skipped }}</button>
      <button v-if="report.errors.size" type="button" class="map-error" :class="{ selected: filter === 'errors' }" @click="filter = 'errors'">异常 {{ report.errors.size }}</button>
      <span class="preview-space" />
      <template v-if="indexes.length > size">
        <button type="button" :disabled="offset === 0" aria-label="上一页导入列" @click="offset -= size"><ChevronLeft :size="14" /></button>
        {{ offset + 1 }}–{{ offset + visible.length }}
        <button type="button" :disabled="offset + size >= indexes.length" aria-label="下一页导入列" @click="offset += size"><ChevronRight :size="14" /></button>
      </template>
    </div>
    <div class="preview-scroll" :key="offset + ':' + filter + ':' + preview">
      <p v-if="!visible.length" class="preview-empty">没有匹配的源列</p>
      <table v-else-if="preview" class="sample-table">
        <thead><tr><th>#</th><th v-for="i in visible" :key="i">{{ source.columns[i] || '列 ' + (i + 1) }}<small>{{ mapping[i] || '跳过' }}</small></th></tr></thead>
        <tbody><tr v-for="(row, n) in source.rows" :key="n">
          <td>{{ n + 1 }}</td><td v-for="i in visible" :key="i" :class="{ muted: !mapping[i], null: row[i] === null }" :title="sample(row[i])">{{ sample(row[i]) }}</td>
        </tr></tbody>
      </table>
      <table v-else class="mapping-table">
        <thead><tr><th>源列</th><th>第一行数据</th><th /><th>目标列</th><th>类型与检查</th></tr></thead>
        <tbody>
          <tr v-for="i in visible" :key="i" :class="{ skipped: !mapping[i] }">
            <td :title="source.columns[i]">{{ source.columns[i] || '列 ' + (i + 1) }}</td>
            <td :title="sample(source.rows[0]?.[i])">{{ sample(source.rows[0]?.[i]) }}</td>
            <td><ArrowRight :size="12" /></td>
            <td>
              <el-select :model-value="mapping[i] || undefined" size="small" :aria-label="'映射 ' + source.columns[i]"
                clearable filterable :disabled="disabled" placeholder="跳过" :filter-method="value => targets = value"
                @visible-change="open => { if (!open) targets = '' }" @update:model-value="value => change(i, value)">
                <el-option v-for="column in options(i)" :key="column.name" :label="column.name" :value="column.name"
                  :disabled="report.used.has(column.name) && report.used.get(column.name) !== i" />
                <template v-if="matches.length > choices.length" #footer><small>显示前 60 列，输入名称继续筛选</small></template>
              </el-select>
            </td>
            <td v-if="report.errors.has(i)" class="map-error" :title="report.errors.get(i)"><AlertCircle :size="12" /> {{ report.errors.get(i) }}</td>
            <td v-else :title="mapping[i]">{{ columns.get(mapping[i])?.type || '跳过' }}{{ columns.get(mapping[i])?.autoIncrement ? ' · 自增' : '' }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <small v-if="report.missing.length" class="required-warning" :title="report.missing.join(', ')">
      尚未映射可能必填的列　{{ report.missing.slice(0, 6).join('、') }}{{ report.missing.length > 6 ? ' 等 ' + report.missing.length + ' 列' : '' }}
    </small>
  </section>
</template>

<style scoped>
.import-preview { display: flex; min-height: 0; flex-direction: column; gap: 7px; }
.preview-controls, .preview-controls label { display: flex; align-items: center; gap: 6px; }
.preview-space { flex: 1; }
.preview-controls button { display: inline-flex; align-items: center; background: transparent; border: none; padding: 4px 7px; white-space: nowrap; border-radius: 5px; color: #555e77; }
.preview-controls button:hover, .preview-controls button.selected { background: #efecff; color: var(--accent-dark); }
.preview-controls button:disabled { opacity: .5; cursor: default; }
.preview-controls label { width: min(255px, 35%); gap: 6px; height: 28px; padding: 0 8px; border: 1px solid #dce0ed; border-radius: 6px; }
.preview-controls label:focus-within { border-color: var(--accent); }
.preview-controls input { flex: 1; min-width: 0; outline: none; border: none; }
.preview-scroll { overflow: auto; min-height: 98px; height: min(255px, 30dvh); border: 1px solid var(--line); border-radius: 7px; }
table { width: 100%; border-spacing: 0; font-size: 12px; text-align: left; }
th, td { padding: 5px 9px; max-width: 220px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; border-bottom: 1px solid var(--line); }
th { position: sticky; top: 0; background: #f6f7fc; z-index: 1; color: #565e77; font-weight: 600; }
th small { display: block; color: var(--accent); font-weight: 400; margin-top: 3px; }
.mapping-table { table-layout: fixed; }
.mapping-table th:nth-child(3) { width: 32px; }
.mapping-table th:nth-child(4) { width: 27%; }
.mapping-table td:last-child { white-space: normal; overflow-wrap: anywhere; }
.skipped, .null { color: #8a93ac; }
.preview-controls .map-error, .map-error { color: #ae2544; }
.preview-empty { padding: 20px; text-align: center; color: var(--muted); }
.required-warning { color: #a16a21; font-size: 11px; overflow-wrap: anywhere; }
</style>

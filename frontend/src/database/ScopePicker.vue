<script setup lang="ts">
import { inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { BookOpenText, ChevronLeft, ChevronRight, Database } from 'lucide-vue-next'
import { errorText } from '../studio'
import type { Request, Response } from './api'

const props = defineProps<{
  modelValue: string
  action: 'catalogs' | 'schemas'
  catalog?: string
  request: (req: Request) => Promise<Response>
  revision: number
  disabled: boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [value: string], change: [] }>()
const databaseActive = inject('databaseActive', ref(true))
const names = shallowRef<string[]>([])
const more = ref(false)
const loading = ref(false)
const problem = ref('')
const offset = ref(0)
const search = ref('')
const pageSize = 150
let version = 0
let loaded = false

function reset() {
  version++
  names.value = []
  search.value = ''
  loaded = loading.value = more.value = false
  problem.value = ''
}
async function load(term: string, start = 0) {
  if (!databaseActive.value || props.disabled || ((loaded || loading.value) && term === search.value && start === offset.value)) return
  const token = ++version
  loading.value = true
  problem.value = ''
  search.value = term
  offset.value = start
  try {
    const response = await props.request({ action: props.action, catalog: props.catalog,
      search: term, limit: pageSize, offset: start })
    if (token !== version) return
    names.value = [...new Set(response.objects.map(item => item.name))]
    more.value = response.more
    loaded = true
  } catch (error) {
    if (token !== version) return
    names.value = []
    more.value = loaded = false
    problem.value = errorText(error)
  } finally {
    if (token === version) loading.value = false
  }
}
function choose(value?: string) {
  emit('update:modelValue', value || '')
  emit('change')
}
watch(() => [props.revision, props.catalog], reset)
onBeforeUnmount(() => { version++ })
</script>

<template>
  <el-select v-if="databaseActive" :model-value="modelValue || undefined" :aria-label="action === 'catalogs' ? '选择数据库' : '选择模式'"
    :placeholder="action === 'catalogs' ? '默认数据库' : '默认模式'" :disabled="disabled"
    remote filterable allow-create clearable size="small" :loading="loading"
    :remote-method="load" @visible-change="open => { if (open) load('') }" @update:model-value="choose">
    <template #prefix>
      <Database v-if="action === 'catalogs'" :size="12" /><BookOpenText v-else :size="12" />
    </template>
    <el-option v-for="name in names" :key="name" :value="name" :label="name" />
    <template #empty>
      <div class="scope-empty">{{ problem || (loading ? '正在加载…' : '可输入完整名称') }}</div>
    </template>
    <template v-if="more || offset" #footer>
      <div class="scope-controls" @mousedown.prevent>
        <button type="button" :disabled="loading || !offset" aria-label="上一页名称" @click="load(search, Math.max(0, offset - pageSize))"><ChevronLeft :size="14" /></button>
        {{ offset + 1 }} – {{ offset + names.length }}
        <button type="button" :disabled="loading || !more" aria-label="下一页名称" @click="load(search, offset + pageSize)"><ChevronRight :size="14" /></button>
      </div>
    </template>
  </el-select>
</template>

<style scoped>
.scope-empty { padding: 10px; max-width: 300px; color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
.scope-controls { display: flex; justify-content: space-between; align-items: center; font-size: 11px; color: var(--muted); }
.scope-controls button { display: grid; place-items: center; width: 24px; height: 23px; color: var(--accent-dark); background: #f3f2ff; border: 0; border-radius: 4px; }
.scope-controls button:disabled { cursor: default; opacity: .45; }
</style>

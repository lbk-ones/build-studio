<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { ElPopover } from 'element-plus'
import { BookOpenText, Check, ChevronDown, ChevronLeft, ChevronRight, Database, LoaderCircle, Plus, Search, X } from 'lucide-vue-next'
import { errorText } from '../studio'
import type { Request, Response } from './api'

const props = defineProps<{
  modelValue: string[]
  multiple?: boolean
  action: 'catalogs' | 'schemas'
  label: string
  catalog?: string
  schema?: string
  request: (req: Request) => Promise<Response>
  revision: number
  disabled: boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [names: string[]] }>()
const databaseActive = inject('databaseActive', ref(true))
const popover = ref<InstanceType<typeof ElPopover>>()
const input = ref<HTMLInputElement>()
const trigger = ref<HTMLButtonElement>()
const names = shallowRef<string[]>([])
const draft = ref<string[]>([])
const selected = computed(() => new Set(draft.value))
const nextOffset = ref(0)
const previous: number[] = []
const loading = ref(false)
const problem = ref('')
const offset = ref(0)
const search = ref('')
const visible = ref(false)
const pageSize = 150
let version = 0
let timer: ReturnType<typeof setTimeout>

function open() {
  visible.value = true
  draft.value = [...props.modelValue]
  search.value = ''
  void load()
}
function cancelPending() {
  visible.value = false
  clearTimeout(timer)
  version++
}
function filter() {
  clearTimeout(timer)
  version++
  loading.value = true
  timer = setTimeout(() => load(), 220)
}
async function load(start = 0) {
  if (!databaseActive.value || props.disabled || !visible.value) return
  const token = ++version
  loading.value = true
  problem.value = ''
  if (!start) previous.length = 0
  else if (start > offset.value) previous.push(offset.value)
  else if (start < offset.value) previous.pop()
  offset.value = start
  try {
    const response = await props.request({ action: props.action, catalog: props.catalog, schema: props.schema,
      search: search.value.trim(), limit: pageSize, offset: start })
    if (token !== version) return
    names.value = [...new Set(response.objects.map(item => item.name))]
    nextOffset.value = response.more && response.objects.length ? start + response.objects.length : 0
  } catch (error) {
    if (token !== version) return
    names.value = []
    nextOffset.value = 0
    problem.value = errorText(error)
  } finally {
    if (token === version) loading.value = false
  }
}
function close() {
  popover.value?.hide()
  trigger.value?.focus()
}
function apply(values: string[]) {
  close()
  emit('update:modelValue', values)
}
function toggle(name: string) {
  if (!name || loading.value || props.disabled) return
  if (!props.multiple) return apply([name])
  if (selected.value.has(name)) draft.value = draft.value.filter(value => value !== name)
  else draft.value.push(name)
}
watch(() => [props.revision, props.catalog, props.schema, databaseActive.value, props.disabled], () => {
  if (!visible.value) return
  cancelPending()
  popover.value?.hide()
})
onBeforeUnmount(cancelPending)
</script>

<template>
  <ElPopover v-if="databaseActive" ref="popover" trigger="click" placement="bottom-end" :disabled="disabled"
    :show-arrow="false" :offset="6" width="min(290px, calc(100vw - 20px))" popper-class="db-scope-popover"
    @before-enter="open" @after-enter="input?.focus()" @before-leave="cancelPending">
    <template #reference>
      <button ref="trigger" type="button" class="scope-trigger" :disabled="disabled" :aria-label="'切换' + label"
        :aria-expanded="visible" :title="'选择' + label + '，仅影响对象浏览器'">
        <component :is="action === 'catalogs' ? Database : BookOpenText" :size="13" />
        {{ label }}<span v-if="multiple && modelValue.length > 1">{{ modelValue.length }}</span><ChevronDown :size="13" />
      </button>
    </template>
    <div class="scope-panel" @keydown.esc.stop.prevent="close">
      <header><strong>选择{{ label }}</strong><small v-if="multiple">已选 {{ draft.length }} 项</small></header>
      <label class="scope-search">
        <Search :size="14" />
        <input ref="input" v-model="search" :aria-label="'搜索' + label" :placeholder="'搜索或输入' + label + '名称'"
          @input="filter" @keydown.enter="!$event.isComposing && toggle(search.trim())" />
        <button v-if="search" type="button" aria-label="清空筛选" @click="search = ''; filter(); input?.focus()"><X :size="13" /></button>
      </label>
      <div class="scope-options" :aria-busy="loading" role="group" :aria-label="label + '列表'">
        <div v-if="loading" class="scope-status"><LoaderCircle class="spin" :size="14" />正在加载…</div>
        <template v-else>
          <div v-if="problem" class="scope-status" role="alert">{{ problem }}<button @click="load(offset)">重试</button></div>
          <div v-else-if="!names.length" class="scope-status">{{ search ? '没有匹配的' + label : '暂无可选' + label }}</div>
          <button v-for="name in names" :key="name" type="button" class="scope-option" :title="name"
            :aria-pressed="selected.has(name)" @click="toggle(name)">
            <span v-if="multiple" class="scope-check"><Check v-if="selected.has(name)" :size="12" :stroke-width="3" /></span>
            <component v-else :is="action === 'catalogs' ? Database : BookOpenText" :size="14" />
            <span class="truncate">{{ name }}</span>
            <Check v-if="!multiple && selected.has(name)" :size="14" />
          </button>
          <button v-if="search.trim() && !names.includes(search.trim())" class="scope-option manual" type="button"
            :aria-pressed="selected.has(search.trim())" @click="toggle(search.trim())">
            <component :is="selected.has(search.trim()) ? Check : Plus" :size="14" />
            <span class="truncate">使用完整名称「{{ search.trim() }}」</span>
          </button>
        </template>
      </div>
      <div v-if="!loading && (nextOffset || offset)" class="scope-controls">
        <button type="button" :disabled="!offset" aria-label="上一页名称" @click="load(previous.at(-1))"><ChevronLeft :size="14" /></button>
        <span v-if="names.length">{{ offset + 1 }} – {{ offset + names.length }}</span>
        <button type="button" :disabled="!nextOffset" aria-label="下一页名称" @click="load(nextOffset)"><ChevronRight :size="14" /></button>
      </div>
      <footer>
        <button type="button" class="restore" @click="apply([])">恢复默认</button>
        <button type="button" @click="close">取消</button>
        <button v-if="multiple" type="button" class="apply" :disabled="disabled || (!modelValue.length && !draft.length)"
          :title="draft.length ? undefined : '清空选择并恢复默认范围'" @click="apply(draft)">应用</button>
      </footer>
    </div>
  </ElPopover>
</template>

<style scoped>
.scope-trigger, .scope-panel button { border: 0; background: transparent; display: inline-flex; align-items: center; justify-content: center; }
.scope-trigger { height: 24px; gap: 4px; padding: 0 6px; border-radius: 6px; flex: none; font-size: 11px;
  color: var(--accent-dark); background: #f0effd; }
.scope-trigger:hover, .scope-trigger[aria-expanded=true] { background: #e6e2ff; }
.scope-trigger[aria-expanded=true] svg:last-child { transform: rotate(180deg); }
.scope-trigger span { font-size: 10px; background: #fff; min-width: 16px; padding: 1px 4px; border-radius: 5px; }
.scope-trigger:disabled, .scope-panel button:disabled { cursor: default; opacity: .5; }
:global(.ep-popover.ep-popper.db-scope-popover) { padding: 0; border: 1px solid var(--line); border-radius: 11px;
  box-shadow: 0 8px 30px #2023421c, 0 2px 6px #2023420a; overflow: hidden; }
.scope-panel { background: white; color: var(--text); font-size: 12px; padding: 12px 0 0; line-height: 1.45; }
.scope-panel button { color: inherit; border-radius: 6px; padding: 5px; gap: 7px; }
.scope-panel button:hover:not(:disabled) { background: #f3f4fa; }
header, footer, .scope-status, .scope-controls, .scope-search { display: flex; align-items: center; gap: 6px; }
header, .scope-controls { justify-content: space-between; padding: 0 13px 8px; }
header strong { font-size: 13px; }
header small, .scope-controls, .scope-status { color: var(--muted); font-size: 11px; }
.scope-search { margin: 0 11px 6px; border: 1px solid #daddeb; border-radius: 6px; padding: 0 8px; height: 30px; color: #8187a2; }
.scope-search:focus-within { border-color: #9386e8; box-shadow: 0 0 0 2px #6f5fdb12; }
.scope-search input { flex: 1; min-width: 0; outline: none; background: transparent; padding: 0; border: none; color: var(--text); }
.scope-options { padding: 0 6px 6px; overflow-y: auto; max-height: min(252px, 44vh); scrollbar-width: thin; }
.scope-panel .scope-option { padding: 0 9px; display: flex; justify-content: start; width: 100%; height: 30px; text-align: left; margin: 2px 0; }
.scope-option .truncate { flex: 1; }
.scope-option[aria-pressed=true] { background: #f0eefe; color: var(--accent-dark); font-weight: 550; }
.scope-check { display: grid; place-items: center; width: 14px; height: 14px; border: 1px solid #c6cbdb; border-radius: 4px; }
.scope-option[aria-pressed=true] .scope-check { background: var(--accent); border-color: var(--accent); color: white; }
.scope-panel .manual, .scope-status button { color: var(--accent-dark); }
.scope-status { padding: 16px 8px; justify-content: center; overflow-wrap: anywhere; }
.spin { animation: spin .9s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
footer { padding: 8px 11px; border-top: 1px solid var(--line); }
.scope-panel footer button { padding: 5px 10px; }
footer .restore { color: var(--muted); margin-right: auto; }
.scope-panel footer .apply { color: white; background: var(--accent); padding-inline: 14px; }
footer .apply:hover:not(:disabled) { background: var(--accent-dark); }
</style>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { LocateFixed, Search, Table2, X } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'

const props = defineProps<{ paths: string[][] }>()
const emit = defineEmits<{ select: [path: string[]], close: [] }>()
const listId = useId()
const input = ref<HTMLInputElement>()
const list = ref<HTMLElement>()
const query = ref('')
const cursor = ref(0)
const entries = computed(() => props.paths.map(path => ({
  path, name: path.at(-1), scope: path.slice(0, -1).join('.'), full: path.join('.'),
})))
const matches = computed(() => {
  const term = query.value.trim().toLowerCase()
  return term ? entries.value.filter(item => item.full.toLowerCase().includes(term)) : entries.value
})

watch(matches, () => {
  cursor.value = 0
  if (list.value) list.value.scrollTop = 0
})
function focusSearch() {
  // Element Plus first moves focus to the dialog container on its next tick.
  requestAnimationFrame(() => input.value?.focus({ preventScroll: true }))
}
function navigate(event: KeyboardEvent) {
  if (event.isComposing || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return
  const count = matches.value.length
  if (!count) return
  if (event.key === 'Enter') emit('select', matches.value[cursor.value].path)
  else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    cursor.value = (cursor.value + (event.key === 'ArrowDown' ? 1 : -1) + count) % count
    list.value?.children[cursor.value]?.scrollIntoView({ block: 'nearest' })
  } else return
  event.preventDefault()
  event.stopPropagation()
}
</script>

<template>
  <Modal title="定位结果关联的表" width="min(520px, calc(100vw - 36px))" @open-auto-focus="focusSearch" @close="emit('close')">
    <div class="search">
      <Search :size="16" aria-hidden="true" />
      <input ref="input" v-model="query" placeholder="搜索表名、数据库或模式" autocomplete="off" :spellcheck="false"
        role="combobox" aria-label="搜索关联表" aria-autocomplete="list" aria-expanded="true" :aria-controls="listId"
        :aria-activedescendant="matches.length ? listId + '-' + cursor : undefined" @keydown="navigate" />
      <button v-if="query" type="button" aria-label="清空搜索" @click="query = ''; input?.focus()"><X :size="14" /></button>
      <span role="status">{{ query.trim() ? matches.length + ' / ' : '' }}{{ paths.length }} 项</span>
    </div>
    <div ref="list" :id="listId" class="tables" role="listbox" aria-label="结果关联的表">
      <button v-for="(item, index) in matches" :id="listId + '-' + index" :key="JSON.stringify(item.path)"
        type="button" role="option" tabindex="-1" :aria-selected="cursor === index" :aria-label="item.full" :title="item.full"
        @mousedown.prevent @mousemove="cursor = index" @click="emit('select', item.path)">
        <Table2 :size="16" aria-hidden="true" />
        <strong>{{ item.name }}</strong>
        <small v-if="item.scope">{{ item.scope }}</small>
        <LocateFixed class="target" :size="15" aria-hidden="true" />
      </button>
    </div>
    <p v-if="!matches.length" class="empty" role="status">没有匹配的关联表</p>
    <div class="hints" aria-hidden="true">
      <span><kbd>↑</kbd><kbd>↓</kbd> 选择</span>
      <span><kbd>Enter</kbd> 定位</span>
      <span><kbd>Esc</kbd> 关闭</span>
    </div>
  </Modal>
</template>

<style scoped>
.search, button, .hints, .hints span { display: flex; align-items: center; }
button { padding: 0; border: 0; color: inherit; background: transparent; }
.search {
  gap: 8px; height: 36px; padding: 0 11px; border: 1px solid var(--line); border-radius: 8px;
  color: var(--muted); background: var(--canvas); margin: 2px 2px 10px;
}
.search:focus-within { background: var(--surface); border-color: #a49bec; box-shadow: 0 0 0 2px #7261ed18; }
.search input { flex: 1; min-width: 0; border: none; outline: none; background: transparent; color: var(--text); font-size: 13px; }
.search input::placeholder { color: #858da4; }
.search span { font-size: 12px; font-variant-numeric: tabular-nums; }
.search button { padding: 3px; border-radius: 4px; }
.search button:hover { background: var(--canvas); color: var(--text); }
.tables { max-height: min(360px, 52dvh); overflow-y: auto; overscroll-behavior: contain; scrollbar-width: thin; }
.tables button { width: 100%; gap: 10px; padding: 8px 11px; min-height: 40px; text-align: left; border-radius: 7px; }
.tables svg { flex: none; color: #818ba4; }
strong, small { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
strong { flex: 1; color: var(--text); font-size: 13px; font-weight: 560; }
small { max-width: 34%; padding: 2px 6px; background: var(--canvas); border-radius: 5px; font-size: 11px; }
.tables .target { opacity: 0; }
.tables button[aria-selected=true] { background: #f1efff; }
.tables button[aria-selected=true] :is(strong, svg) { color: var(--accent-dark); opacity: 1; }
.tables button[aria-selected=true] small { background: #e5e1ff; color: var(--accent-dark); }
.empty { text-align: center; color: var(--muted); font-size: 13px; padding: 30px 0; }
.hints { gap: 16px; flex-wrap: wrap; margin-top: 10px; padding-top: 12px; border-top: 1px solid var(--line); font-size: 11px; color: var(--muted); }
.hints span { gap: 4px; }
kbd { min-width: 19px; text-align: center; font: inherit; line-height: 17px; padding: 0 4px; border-radius: 4px; border: 1px solid var(--line); background: var(--canvas); }
</style>

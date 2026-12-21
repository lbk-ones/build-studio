<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from 'vue'
import { Filter } from 'lucide-vue-next'
import type { Column } from './api'

const text = defineModel<string>({ required: true })
const props = defineProps<{ columns: Column[], order?: boolean }>()
const input = ref<HTMLInputElement>()
const list = ref<HTMLElement>()
const listId = useId()
const match = ref<{ start: number, end: number, prefix: string }>()
const current = ref(0)
const options = computed(() => {
  if (!match.value) return []
  const prefix = match.value.prefix.toLowerCase()
  return props.columns.filter(c => c.name.toLowerCase().startsWith(prefix)).slice(0, 40)
})
function suggest() {
  const el = input.value
  match.value = undefined
  if (!el || el.selectionStart !== el.selectionEnd) return
  const pos = el.selectionStart ?? 0
  const before = el.value.slice(0, pos)
  const word = /[\p{L}\p{N}_$]*$/u.exec(before)![0]
  const start = pos - word.length
  const context = before.slice(0, start).trimEnd()
  if (context && !(props.order ? /,$/ : /(?:\(|\b(?:AND|OR|NOT))$/i).test(context)) return
  const tail = /^[\p{L}\p{N}_$]*/u.exec(el.value.slice(pos))![0]
  match.value = { start, end: pos + tail.length, prefix: word }
  current.value = 0
}
function choose(name: string) {
  if (!match.value) return
  const { start, end } = match.value
  text.value = text.value.slice(0, start) + name + text.value.slice(end)
  match.value = undefined
  void nextTick(() => input.value?.setSelectionRange(start + name.length, start + name.length))
}
function navigate(e: KeyboardEvent) {
  if (e.isComposing) return
  if (e.key === 'ArrowDown' && !options.value.length) { suggest(); return }
  if (!options.value.length) return
  if (e.key === 'Escape') match.value = undefined
  else if ((e.key === 'Tab' && !e.shiftKey) || e.key === 'Enter') choose(options.value[current.value].name)
  else if (['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) { match.value = undefined; return }
  else if (e.key === 'ArrowDown' || e.key === 'ArrowUp')
    current.value = (current.value + (e.key === 'ArrowDown' ? 1 : -1) + options.value.length) % options.value.length
  else return
  e.preventDefault()
  e.stopPropagation()
}
watch(current, () => list.value?.children[current.value]?.scrollIntoView({ block: 'nearest' }), { flush: 'post' })
defineExpose({ focusEnd() {
  input.value?.focus()
  input.value?.setSelectionRange(text.value.length, text.value.length)
  match.value = undefined
} })
</script>

<template>
  <div class="clause db-search">
    <Filter v-if="!order" :size="13" />{{ order ? 'ORDER BY' : 'WHERE' }}
    <input ref="input" v-model="text" :placeholder="order ? '例如 id DESC' : '例如 id > 10'" :aria-label="order ? '排序字段' : 'WHERE 条件'"
      role="combobox" autocomplete="off" aria-autocomplete="list" :aria-expanded="!!options.length"
      :aria-controls="options.length ? listId : undefined" :aria-activedescendant="options.length ? listId + '-' + current : undefined"
      @input="suggest" @click="suggest" @keydown="navigate" @blur="match = undefined" />
    <div v-if="options.length" :id="listId" ref="list" role="listbox" class="column-options">
      <button v-for="(col, i) in options" :id="listId + '-' + i" :key="col.name" type="button" role="option" tabindex="-1"
        :aria-selected="i === current" @mousedown.prevent @click="choose(col.name)">
        <span class="truncate">{{ col.name }}</span><small class="truncate">{{ col.type }}</small>
      </button>
    </div>
  </div>
</template>

<style scoped>
.clause { flex: 2; position: relative; color: var(--muted); font-size: 11px; font-weight: 600; min-width: 128px; }
.clause + .clause { flex: 1; }
.clause input { font: 12px "Cascadia Mono", Consolas, monospace; }
.column-options { position: absolute; z-index: 12; top: calc(100% + 4px); left: 0; width: min(100%, 360px); max-height: 185px; padding: 4px; overflow: auto; border: 1px solid #d9dcec; border-radius: 7px; background: white; box-shadow: 0 5px 18px #20233a18; }
.column-options button { display: flex; align-items: center; gap: 10px; width: 100%; padding: 5px 8px; border: none; border-radius: 4px; background: white; color: var(--text); font: 12px Consolas, monospace; }
.column-options small { margin-left: auto; color: var(--muted); }
.column-options button:hover, .column-options button[aria-selected=true] { background: #eeebff; color: var(--accent-dark); }
</style>

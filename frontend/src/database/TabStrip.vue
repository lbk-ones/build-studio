<script setup lang="ts" generic="T">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch, watchEffect } from 'vue'
import { Check, ChevronLeft, ChevronRight, List, Search } from 'lucide-vue-next'
import { scrollStrip } from './scrollStrip'
import { shortcutTitle } from './sqlShortcuts'

const props = defineProps<{
  items: T[]
  current?: T
  active: boolean
  workspace?: boolean
  disabled?: boolean
  idOf: (item: T) => string | number
  titleOf: (item: T) => string
  matchesText: (item: T, text: string) => boolean
}>()
const emit = defineEmits<{ select: [item: T] }>()
defineSlots<{
  default(props: { choose: (item: T) => void, tabKey: (event: KeyboardEvent, index: number) => void }): unknown
  option(props: { item: T }): unknown
}>()
const noun = computed(() => props.workspace ? '工作区标签' : '连接')
const host = ref<HTMLElement>()
const strip = ref<HTMLElement>()
const track = ref<HTMLElement>()
const trigger = ref<HTMLButtonElement>()
const popup = ref<HTMLElement>()
const search = ref<HTMLInputElement>()
const overflow = ref(false)
const open = ref(false)
const query = ref('')
const cursor = ref(0)
const listId = useId()
const matches = computed(() => {
  const needle = query.value.trim().toLowerCase()
  return needle ? props.items.filter(item => props.matchesText(item, needle)) : props.items
})
const selected = () => strip.value?.querySelector<HTMLElement>('[aria-selected=true]')
function reveal(focus = false) {
  if (!props.active) return
  const tab = selected()
  if (focus) tab?.focus({ preventScroll: true })
  tab?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}
function move(direction: number) {
  const el = strip.value
  if (el) el.scrollLeft += direction * Math.max(el.clientWidth * 0.8, 80)
}
function measure() {
  if (!props.active || !host.value || !track.value) return
  // Compare against the space available without the switcher. Measuring the
  // scroller instead would prevent the switcher from disappearing at the edge.
  overflow.value = track.value.scrollWidth > host.value.clientWidth
  if (!overflow.value && !props.workspace) open.value = false
  void nextTick(() => reveal())
}
let observer: ResizeObserver | undefined
onMounted(() => {
  observer = new ResizeObserver(measure)
  observer.observe(host.value!)
  observer.observe(track.value!)
  measure()
})
onBeforeUnmount(() => observer?.disconnect())
watch(() => props.active, active => {
  open.value = false
  if (active) measure()
}, { flush: 'post' })
watch(() => props.current, () => { open.value = false; reveal() }, { flush: 'post' })

watch(() => props.disabled, disabled => { if (disabled) open.value = false })
function dismiss() {
  open.value = false
  if (trigger.value) trigger.value.focus({ preventScroll: true })
  else reveal(true)
}
function choose(item: T) {
  if (props.disabled) return
  const fromMenu = open.value
  open.value = false
  if (item === props.current) reveal()
  if (fromMenu) void nextTick(() => reveal(true))
  emit('select', item)
}
function show() {
  if (!props.active || props.disabled || !props.items.length || (!props.workspace && !overflow.value)) return
  query.value = ''
  cursor.value = Math.max(0, props.items.findIndex(item => item === props.current))
  open.value = true
  void nextTick(() => search.value?.focus({ preventScroll: true }))
}
defineExpose({ reveal, show })
watchEffect(onCleanup => {
  if (!open.value) return
  const outside = (e: Event) => {
    if (!popup.value?.contains(e.target as Node) && !trigger.value?.contains(e.target as Node)) open.value = false
  }
  document.addEventListener('pointerdown', outside, true)
  document.addEventListener('focusin', outside, true)
  onCleanup(() => {
    document.removeEventListener('pointerdown', outside, true)
    document.removeEventListener('focusin', outside, true)
  })
})
watch(query, () => { cursor.value = 0 }, { flush: 'sync' })
watch([open, cursor, matches], () => {
  if (!open.value) return
  if (cursor.value >= matches.value.length) cursor.value = 0
  popup.value?.querySelector('[data-current=true]')?.scrollIntoView({ block: 'nearest' })
}, { flush: 'post' })
function navigate(e: KeyboardEvent) {
  if (e.isComposing) return
  const count = matches.value.length
  if (e.key === 'Escape') dismiss()
  else if (e.key === 'Enter' && count) choose(matches.value[cursor.value])
  else if (e.key === 'ArrowDown' && count) cursor.value = (cursor.value + 1) % count
  else if (e.key === 'ArrowUp' && count) cursor.value = (cursor.value + count - 1) % count
  else if (e.key === 'Home' && !query.value) cursor.value = 0
  else if (e.key === 'End' && !query.value && count) cursor.value = count - 1
  else return
  e.preventDefault()
  e.stopPropagation()
}
function tabKey(e: KeyboardEvent, index: number) {
  if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || e.isComposing) return
  const count = props.items.length
  if (e.key === 'Enter' || e.key === ' ') choose(props.items[index])
  else if (e.key === 'ArrowDown' && (props.workspace || overflow.value)) show()
  else {
    const target = { ArrowLeft: (index + count - 1) % count, ArrowRight: (index + 1) % count,
      Home: 0, End: count - 1 }[e.key]
    if (target === undefined) return
    const tab = track.value?.children[target] as HTMLElement
    tab.focus()
    tab.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }
  e.preventDefault()
}
</script>

<template>
  <div ref="host" class="session-switch" :class="{ 'work-switch': workspace }">
    <div ref="strip" role="tablist" :aria-label="workspace ? noun : '已打开的连接'" :class="workspace ? 'tab-strip' : 'session-strip'"
      @wheel="overflow && scrollStrip(strip, $event)">
      <div ref="track" class="session-track" role="presentation">
        <slot :choose="choose" :tab-key="tabKey" />
      </div>
    </div>
    <template v-if="workspace && overflow">
      <button class="db-btn scroll-tabs" aria-label="向左滚动标签" title="向左滚动标签" @click="move(-1)"><ChevronLeft :size="14" /></button>
      <button class="db-btn scroll-tabs" aria-label="向右滚动标签" title="向右滚动标签" @click="move(1)"><ChevronRight :size="14" /></button>
    </template>
    <button v-if="overflow" ref="trigger" class="db-btn session-toggle" :class="{ picked: open }" aria-haspopup="listbox"
      :aria-expanded="open" :aria-controls="open ? listId : undefined" :disabled="disabled"
      :title="workspace ? shortcutTitle('查找工作区标签', 'P') : '切换已打开的连接'" :aria-label="'所有已打开的' + noun"
      @click="open ? dismiss() : show()" @keydown.down.prevent="show" @keydown.esc.stop="dismiss">
      <Search v-if="workspace" :size="15" /><List v-else :size="17" />
    </button>
    <div v-if="open && active" ref="popup" class="session-popup">
      <label class="db-search">
        <Search :size="14" />
        <input ref="search" v-model="query" type="text" role="combobox" aria-expanded="true" aria-autocomplete="list"
          :aria-label="'查找已打开的' + noun" :placeholder="workspace ? '查找脚本、表名或数据库' : '查找连接、引擎或主机'"
          autocomplete="off" :aria-controls="listId" :aria-activedescendant="matches.length ? listId + '-' + cursor : undefined"
          @keydown="navigate" />
        <span>{{ matches.length }} / {{ items.length }}</span>
      </label>
      <div :id="listId" role="listbox" class="session-options" :aria-label="'切换' + noun">
        <button v-for="(item, i) in matches" :key="idOf(item)" :id="listId + '-' + i" type="button" role="option" tabindex="-1"
          :aria-selected="item === current" :data-current="cursor === i" :title="titleOf(item)"
          @mousedown.prevent @click="choose(item)">
          <slot name="option" :item="item" />
          <Check v-if="item === current" :size="15" />
        </button>
      </div>
      <p v-if="!matches.length" role="status">没有匹配的{{ noun }}</p>
    </div>
  </div>
</template>

<style scoped>
.session-switch { position: relative; min-width: 0; height: 100%; display: flex; flex: 1; gap: 7px; align-items: center; }
.session-track { display: flex; flex: none; align-items: center; gap: 7px; width: max-content; }
.db-btn.session-toggle { height: 30px; width: 30px; border-color: var(--line); border-radius: 6px; }
.session-toggle:focus-visible { outline: 2px solid var(--accent); outline-offset: -2px; }
.session-popup {
  position: absolute; z-index: 32; right: 0; top: calc(100% - 2px); width: clamp(250px, 100%, 344px);
  background: white; padding: 7px; border: 1px solid var(--line); border-radius: 10px;
  box-shadow: 0 8px 28px #22274522, 0 2px 6px #2227450a;
}
.session-popup .db-search { height: 31px; color: var(--muted); margin: 1px 1px 6px; }
.db-search span { font-size: 11px; font-variant-numeric: tabular-nums; }
.session-options { max-height: min(420px, 56vh); overflow: auto; scrollbar-width: thin; overscroll-behavior: contain; }
.session-options button {
  display: flex; align-items: center; gap: 10px; width: 100%; border: 0; text-align: left; border-radius: 6px;
  padding: 8px 10px; background: transparent; color: #47516a; font-size: 12px;
}
.session-options button:hover, .session-options button[data-current=true] { background: #f3f4fa; }
.session-options button[aria-selected=true] { color: var(--accent-dark); }
.session-options button[data-current=true] { background: #eeecfd; box-shadow: inset 0 0 0 1px #d8d4fb; }
.session-options :slotted(.identity) { flex: 1; display: grid; gap: 3px; min-width: 0; }
.session-options :slotted(span:not(.identity)) { display: inline-flex; gap: 4px; align-items: center; }
.session-popup p { text-align: center; color: var(--muted); padding: 24px 8px; }
.work-switch { flex: 0 1 auto; gap: 1px; }
.work-switch .session-track { height: 100%; align-items: stretch; gap: 0; }
.tab-strip { display: flex; min-width: 0; overflow-x: auto; overflow-y: hidden; height: 100%; scrollbar-width: none; }
.work-switch .db-btn { width: 24px; min-width: 24px; height: 25px; padding: 0; }
.work-switch .session-popup { width: min(360px, 90cqw); right: min(0px, 100% - min(360px, 90cqw)); }
@container (max-width: 760px) {
  .work-switch .scroll-tabs { display: none; }
  .work-switch .session-popup { left: 0; right: auto; }
}
</style>

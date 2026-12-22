<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch, watchEffect } from 'vue'
import { Check, CircleAlert, GitBranch, List, LoaderCircle, Search, X } from 'lucide-vue-next'
import { connectionMatches, connectionEngineName } from './connection'
import type { Session } from './workspace'

const props = defineProps<{
  modelValue: string
  sessions: Session[]
  active: boolean
  agentName: (id: string) => string
}>()
const emit = defineEmits<{ 'update:modelValue': [id: string], disconnect: [session: Session] }>()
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
const tabStop = computed(() => props.modelValue || props.sessions[0]?.profile.id)
const matches = computed(() => {
  const needle = query.value.trim().toLowerCase()
  return props.sessions.filter(({ profile: p }) => !needle || connectionMatches(p, needle) ||
    [p.name, p.database, p.host, props.agentName(p.agentId)].some(value => value?.toLowerCase().includes(needle)))
})

function reveal() {
  if (props.active) strip.value?.querySelector('[aria-selected=true]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}
function measure() {
  if (!props.active || !host.value || !track.value) return
  // Compare against the space available without the switcher. Measuring the
  // scroller instead would prevent the switcher from disappearing at the edge.
  overflow.value = track.value.scrollWidth > host.value.clientWidth
  if (!overflow.value) open.value = false
  void nextTick(reveal)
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
watch(() => props.modelValue, () => { open.value = false; reveal() }, { flush: 'post' })

function wheel(event: WheelEvent) {
  const el = strip.value
  if (!el || !overflow.value || event.ctrlKey || event.metaKey || event.shiftKey ||
      Math.abs(event.deltaX) >= Math.abs(event.deltaY)) return
  const unit = event.deltaMode === 1 ? 32 : event.deltaMode === 2 ? el.clientWidth : 1
  const before = el.scrollLeft
  el.scrollLeft += event.deltaY * unit
  if (el.scrollLeft !== before) event.preventDefault()
}
function dismiss() {
  open.value = false
  trigger.value?.focus({ preventScroll: true })
}
function choose(id: string) {
  if (open.value) dismiss()
  if (id === props.modelValue) reveal()
  else emit('update:modelValue', id)
}
function show() {
  if (!overflow.value) return
  query.value = ''
  cursor.value = Math.max(0, props.sessions.findIndex(s => s.profile.id === props.modelValue))
  open.value = true
  void nextTick(() => search.value?.focus({ preventScroll: true }))
}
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
  else if (e.key === 'Enter' && count) choose(matches.value[cursor.value].profile.id)
  else if (e.key === 'ArrowDown' && count) cursor.value = (cursor.value + 1) % count
  else if (e.key === 'ArrowUp' && count) cursor.value = (cursor.value + count - 1) % count
  else if (e.key === 'Home' && !query.value) cursor.value = 0
  else if (e.key === 'End' && !query.value && count) cursor.value = count - 1
  else return
  e.preventDefault()
  e.stopPropagation()
}
function tabKey(e: KeyboardEvent, index: number) {
  const count = props.sessions.length
  if (e.key === 'Enter' || e.key === ' ') choose(props.sessions[index].profile.id)
  else if (e.key === 'ArrowDown' && overflow.value) show()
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
  <div ref="host" class="session-switch">
    <div ref="strip" role="tablist" aria-label="已打开的连接" class="session-strip" @wheel="wheel">
      <div ref="track" class="session-track" role="presentation">
        <div v-for="(item, index) in sessions" :key="item.profile.id" :aria-selected="item.profile.id === modelValue"
          :title="[item.profile.name, agentName(item.profile.agentId), item.profile.driverId].join(' · ')"
          class="session-chip" :tabindex="item.profile.id === tabStop ? 0 : -1" role="tab"
          @click="choose(item.profile.id)" @keydown.self="tabKey($event, index)">
          <LoaderCircle v-if="item.busy || item.closing" :size="13" class="db-spin" />
          <CircleAlert v-else-if="item.expired" :size="14" class="expired" aria-label="已断开" />
          <i v-else class="session-dot" :style="{ backgroundColor: item.profile.color || '#159469' }" />
          <span class="truncate">{{ item.profile.name }}</span>
          <GitBranch v-if="(item.transaction || item.independentTransaction) && !item.expired" class="transaction" :size="13" aria-label="事务中" />
          <button class="db-btn" :disabled="!!item.busy || item.closing" :tabindex="item.profile.id === tabStop ? 0 : -1"
            :aria-label="'断开 ' + item.profile.name" title="断开连接" @click.stop="emit('disconnect', item)"><X :size="13" /></button>
        </div>
      </div>
    </div>
    <button v-if="overflow" ref="trigger" class="db-btn session-toggle" :class="{ picked: open }" aria-haspopup="listbox"
      :aria-expanded="open" :aria-controls="open ? listId : undefined" title="切换已打开的连接" aria-label="所有已打开的连接"
      @click="open ? dismiss() : show()" @keydown.down.prevent="show" @keydown.esc="dismiss">
      <List :size="17" />
    </button>
    <div v-if="open && active" ref="popup" class="session-popup">
      <label class="db-search">
        <Search :size="14" />
        <input ref="search" v-model="query" type="text" role="combobox" aria-expanded="true" aria-autocomplete="list"
          aria-label="查找已打开的连接" placeholder="查找连接、引擎或主机" autocomplete="off" :aria-controls="listId"
          :aria-activedescendant="matches.length ? listId + '-' + cursor : undefined" @keydown="navigate" />
        <span>{{ matches.length }} / {{ sessions.length }}</span>
      </label>
      <div :id="listId" role="listbox" class="session-options" aria-label="切换连接">
        <button v-for="({ profile, busy, closing, expired, transaction, independentTransaction }, i) in matches" :key="profile.id"
          :id="listId + '-' + i" type="button" role="option" tabindex="-1"
          :aria-selected="profile.id === modelValue" :data-current="cursor === i"
          :title="[profile.name, profile.driverId, agentName(profile.agentId)].join(' · ')"
          @mousedown.prevent @click="choose(profile.id)">
          <i class="session-dot" :style="{ backgroundColor: profile.color || '#159469' }" />
          <span class="identity">
            <b class="truncate">{{ profile.name }}</b>
            <small class="truncate">{{ connectionEngineName(profile) }} · {{ agentName(profile.agentId) }}</small>
          </span>
          <span v-if="closing">断开中</span>
          <span v-else-if="expired" class="expired"><CircleAlert :size="13" />已断开</span>
          <span v-else-if="transaction || independentTransaction" class="transaction"><GitBranch :size="13" />事务中</span>
          <span v-else-if="busy"><LoaderCircle :size="13" class="db-spin" />执行中</span>
          <Check v-if="profile.id === modelValue" :size="15" />
        </button>
      </div>
      <p v-if="!matches.length" role="status">没有匹配的连接</p>
    </div>
  </div>
</template>

<style scoped>
.session-switch { position: relative; min-width: 0; height: 100%; display: flex; flex: 1; gap: 7px; align-items: center; }
.session-track { display: flex; flex: none; align-items: center; gap: 7px; width: max-content; }
.db-btn.session-toggle { height: 30px; width: 30px; border-color: var(--line); border-radius: 6px; }
.session-chip:focus-visible, .session-toggle:focus-visible { outline: 2px solid var(--accent); outline-offset: -2px; }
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
.session-options .identity { flex: 1; display: grid; gap: 3px; min-width: 0; }
.identity b { font-size: 13px; font-weight: 600; }
.identity small { font-size: 11px; }
.session-options span:not(.identity) { display: inline-flex; gap: 4px; align-items: center; }
.session-popup p { text-align: center; color: var(--muted); padding: 24px 8px; }
</style>

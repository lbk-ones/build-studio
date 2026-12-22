<script setup lang="ts">
import { computed, ref, watch, nextTick } from 'vue'
import { BookOpen, Columns2, FileCode2, History, PanelRightClose, Search, X } from 'lucide-vue-next'
import { hasDraft, type Tab } from './workspace'
import type { Script } from './api'

const props = defineProps<{
  opened: Tab[]
  closed: Tab[]
  saved: Pick<Script, 'id' | 'name' | 'scope'>[]
  current: number
  disabled: boolean
  loading: boolean
  closeDisabled: boolean
}>()
defineEmits<{
  select: [tab: Tab]
  load: [id: string]
  close: [tab: Tab]
  forget: [tab: Tab]
  forgetAll: []
  dismiss: [id: string]
  library: []
  hide: []
}>()
const search = ref('')
const searching = ref(false)
const input = ref<HTMLInputElement>()
const list = ref<HTMLElement>()
const match = (name: string) => name.toLowerCase().includes(search.value.trim().toLowerCase())
const groups = computed(() => [
  { title: '已打开', items: props.opened.filter(item => match(item.title)), closed: false },
  { title: '已关闭', items: props.closed.filter(item => match(item.title)), closed: true },
])
const savedItems = computed(() => props.saved.filter(item => match(item.name)))
function toggleSearch() {
  searching.value = !searching.value
  search.value = ''
  if (searching.value) void nextTick(() => input.value?.focus())
}
watch(() => props.current, () => {
  list.value?.querySelector('[aria-current=true]')?.scrollIntoView({ block: 'nearest' })
}, { flush: 'post' })
</script>

<template>
  <aside class="script-side" aria-label="脚本侧栏">
    <div class="side-head">
      <b>脚本</b>
      <button class="db-btn" title="筛选脚本" aria-label="筛选脚本" :aria-pressed="searching" @click="toggleSearch">
        <Search :size="13" />
      </button>
      <button class="db-btn" title="隐藏脚本列表" aria-label="隐藏脚本列表" @click="$emit('hide')">
        <PanelRightClose :size="14" />
      </button>
    </div>
    <label v-if="searching" class="db-search">
      <input ref="input" v-model="search" aria-label="按名称筛选脚本" placeholder="脚本名称" @keydown.esc.stop="toggleSearch" />
    </label>
    <div ref="list" class="script-scroll">
      <template v-for="group in groups" :key="group.title">
        <template v-if="group.items.length">
          <h4 :title="group.closed ? '本次连接内保留，点击可恢复编辑' : undefined">
            <span>{{ group.title }} · {{ group.items.length }}</span>
            <button v-if="group.closed" class="clear" :disabled="disabled || loading" :title="'移除全部 ' + closed.length + ' 条已关闭的编辑记录，保留脚本库内容'"
              aria-label="关闭所有已关闭脚本" @click="$emit('forgetAll')">关闭所有</button>
          </h4>
          <div v-for="item in group.items" :key="item.id" class="script-line" :class="{ closed: group.closed }">
            <button :title="item.title + (hasDraft(item) ? ' · 未保存' : '') + (group.closed ? ' · 重新打开' : '')"
              :aria-current="item.id === current" :disabled="disabled" @click="$emit('select', item)">
              <component :is="group.closed ? History : item.split ? Columns2 : FileCode2" :size="13" />
              <span class="truncate">{{ item.title }}</span>
              <i v-if="hasDraft(item)" aria-label="未保存" />
            </button>
            <button v-if="group.closed" class="forget" :disabled="disabled || loading" title="移除本次编辑记录，保留脚本库内容"
              :aria-label="'移除编辑记录 ' + item.title" @click="$emit('forget', item)"><X :size="12" /></button>
            <button v-else class="forget" :disabled="disabled || closeDisabled" title="关闭脚本，可从已关闭列表恢复"
              :aria-label="'关闭脚本 ' + item.title" @click="$emit('close', item)"><X :size="12" /></button>
          </div>
        </template>
      </template>
      <h4 v-if="savedItems.length">已保存 · {{ savedItems.length }}</h4>
      <div v-for="item in savedItems" :key="item.id" class="script-line">
        <button :title="[item.name, item.scope].filter(Boolean).join(' · ')" :disabled="disabled || loading" @click="$emit('load', item.id)">
          <BookOpen :size="13" /><span class="truncate">{{ item.name }}</span>
        </button>
        <button class="forget" :disabled="disabled || loading" title="从本次列表隐藏，可从脚本库打开"
          :aria-label="'隐藏已保存脚本 ' + item.name" @click="$emit('dismiss', item.id)"><X :size="12" /></button>
      </div>
      <p v-if="!groups.some(g => g.items.length) && !savedItems.length">{{ search.trim() ? '没有匹配的脚本' : '暂无脚本' }}</p>
    </div>
    <button class="db-btn library" :disabled="disabled || loading" @click="$emit('library')"><BookOpen :size="13" />脚本库</button>
  </aside>
</template>

<style scoped>
.script-side { display: flex; flex-direction: column; min-width: 0; min-height: 0; background: #fbfcff; overflow: hidden; color: #505874; }
.side-head { display: flex; align-items: center; height: 29px; flex-shrink: 0; padding: 0 4px 0 9px; border-bottom: 1px solid var(--line); }
.side-head b { flex: 1; font-size: 12px; }
.side-head .db-btn { height: 21px; min-width: 20px; padding: 0 3px; }
.script-side .db-search { height: 24px; margin: 4px 5px 0; padding: 0 5px; }
.script-scroll { padding: 0 4px 5px; flex: 1; min-height: 0; overflow-y: auto; scrollbar-width: thin; }
.script-scroll h4, .script-scroll p { margin: 7px 4px 3px; color: var(--muted); font-size: 11px; font-weight: 500; }
.script-scroll h4 { display: flex; align-items: center; justify-content: space-between; gap: 2px; flex-wrap: wrap; }
.clear { border: 0; background: transparent; color: var(--accent-dark); font-size: 11px; padding: 2px 0; }
.clear:hover:enabled { color: #b3334c; }
.clear:disabled { opacity: .5; }
.script-line { display: flex; align-items: center; border-radius: 4px; }
.script-line button { display: flex; align-items: center; min-width: 0; background: transparent; color: inherit; gap: 5px; font-size: 12px; border: 0; border-radius: 4px; height: 25px; padding: 0 5px; }
.script-line button:first-child { flex: 1; }
.script-line :is(svg,i) { flex-shrink: 0; }
.script-line i { width: 5px; height: 5px; border-radius: 50%; background: #be751f; margin-left: auto; }
.script-line:hover { background: #eef1fa; }
.script-line [aria-current=true] { background: #ebe8ff; color: var(--accent-dark); font-weight: 600; }
.script-line .forget { flex-shrink: 0; padding: 0 2px; color: var(--muted); }
.script-line .forget:enabled:hover { color: #a42a46; background: #fbe6ec; }
.script-line button:disabled { cursor: default; opacity: .5; }
@media (hover: hover) {
  .script-line:not(:hover,:focus-within) .forget { visibility: hidden; }
}
.script-side .library { border-radius: 0; border-top: 1px solid var(--line); color: var(--accent-dark); }
</style>

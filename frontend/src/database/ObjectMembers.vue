<script setup lang="ts">
import { computed, reactive, ref, shallowRef, watch } from 'vue'
import { ChevronRight, CornerDownRight, LoaderCircle, RefreshCw } from 'lucide-vue-next'
import { errorText } from '../studio'
import type { DBObject, Response } from './api'
import type { CatalogObject, Namespace } from './metadata'
import { memberGroups } from './objectFolders'

const props = defineProps<{
  entry: CatalogObject
  levels: Namespace[]
  engine: string
  busy: boolean
  loadDescription: (table: DBObject, force?: boolean) => Promise<Response>
  descriptionFor: (table: DBObject) => Response | undefined
}>()
const emit = defineEmits<{ insert: [name: string], locate: [table: DBObject] }>()
const loading = ref(false)
const problem = ref('')
const partial = shallowRef<Response>()
const cached = computed(() => props.descriptionFor(props.entry.object))
const description = computed(() => cached.value ?? partial.value)
watch(cached, response => {
  if (response) { partial.value = undefined; problem.value = '' }
})
const groups = computed(() => description.value
  ? memberGroups(props.engine, props.levels, props.entry, description.value) : [])
const page = 80
const visible = reactive(new Map<string, number>())
function toggle(kind: string) {
  if (!visible.delete(kind)) visible.set(kind, page)
}

async function load(force: boolean) {
  if (loading.value || props.busy) return
  loading.value = true
  problem.value = ''
  partial.value = undefined
  try {
    const result = await props.loadDescription(props.entry.object, force)
    // Complete responses live only in the shared, bounded workspace cache.
    if (!cached.value) partial.value = result
  } catch (error) { if (!cached.value) problem.value = errorText(error) }
  finally { loading.value = false }
}

// A node is mounted only while expanded. Wait once for a busy connection,
// and don't reload evicted pages in a loop when many tables are expanded.
let started = false
watch(() => props.busy, busy => {
  if (busy || started) return
  started = true
  if (!description.value) void load(false)
}, { immediate: true })
</script>

<template>
  <div class="members" role="group" :aria-label="entry.object.name + ' 的成员'">
    <div class="member-status">
      <LoaderCircle v-if="loading" :size="12" class="db-spin" />
      <span v-if="problem" role="alert">{{ problem }}</span>
      <span v-else-if="!description">{{ loading ? '读取结构…' : busy ? '等待读取…' : '结构缓存已失效' }}</span>
      <span v-else-if="description.message || !groups.length">{{ description.message || '暂无成员' }}</span>
      <span v-else>对象成员</span>
      <button class="db-btn" title="刷新此对象结构" :aria-label="'刷新 ' + entry.object.name + ' 的结构'"
        :disabled="busy || loading" @click="load(true)"><RefreshCw :size="12" /></button>
    </div>
    <div v-for="group in groups" :key="group.id">
      <button class="member-group" :aria-expanded="visible.has(group.kind)" @click="toggle(group.kind)">
        <ChevronRight :size="12" />{{ group.label }}<small>{{ group.rows.length }}</small>
      </button>
      <template v-if="visible.has(group.kind)">
        <button v-for="row in group.rows.slice(0, visible.get(group.kind))" :key="row.id"
          class="member-item truncate" :disabled="!!row.target && busy"
          :title="[row.name, row.detail, row.target ? '定位目标对象' : '插入名称'].filter(Boolean).join(' · ')"
          @click="row.target ? emit('locate', row.target) : emit('insert', row.name)">
          <CornerDownRight v-if="row.target" :size="11" />{{ row.name }} <small>{{ row.detail }}</small>
        </button>
        <button v-if="group.rows.length > visible.get(group.kind)!" class="member-item more"
          @click="visible.set(group.kind, visible.get(group.kind)! + page)">显示更多</button>
      </template>
    </div>
  </div>
</template>

<style scoped>
.members { margin: 0 3px 4px 33px; padding-left: 5px; border-left: 1px solid var(--line); }
.member-status, .member-group { display: flex; align-items: center; gap: 4px; }
.member-status, .members small { color: var(--muted); font-size: 11px; }
.member-status span { flex: 1; overflow-wrap: anywhere; }
.member-status [role=alert] { color: #9c2942; }
.member-status .db-btn { height: 22px; padding: 3px; }
.member-group, .member-item { background: transparent; width: 100%; height: 24px; text-align: left; border: 0;
  color: #454b68; font-size: 12px; cursor: pointer; border-radius: 4px; padding: 0 3px; }
.member-group[aria-expanded=true] svg { transform: rotate(90deg); }
.member-item { display: block; padding-left: 18px; }
.member-group:hover, .member-item:hover { background: #eff1f9; }
.more, .member-item svg { color: var(--accent-dark); }
.member-item:disabled { cursor: default; opacity: .6; }
</style>

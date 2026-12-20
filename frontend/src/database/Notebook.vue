<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ChevronRight, Copy, History, Pencil, Search, Star, Trash2 } from 'lucide-vue-next'
import { copyText, errorText, useStudio } from '../studio'
import Modal from '../components/Modal.vue'
import { db, type Profile } from './api'
import type { QueryLog } from './workspace'

type Page = 'history' | 'favorites' | 'new'
type Favorite = { name: string, sql: string, time: number, scope?: string }
const props = defineProps<{ profile: Profile, initial: Page, sql: string, history: QueryLog[], scope: string, origin: string }>()
const emit = defineEmits<{ close: [], query: [sql: string, title?: string, origin?: string], clear: [] }>()
const store = useStudio()
const page = ref(props.initial)
const input = ref('')
const name = ref('')
const saving = ref(false)
const loading = ref(false)
const problem = ref('')
const loadError = ref('')
const favorites = ref<Favorite[]>([])
const candidate = ref(props.sql)
const source = ref(props.origin || props.scope)
const editing = ref<Favorite>()
const search = ref<HTMLInputElement>()
const clearPending = ref(false)
const deleting = ref<Favorite>()
const active = ref<Favorite | QueryLog>()
const records = computed(() => {
  const needle = input.value.trim().toLowerCase()
  const items: (Favorite | QueryLog)[] = page.value === 'history' ? props.history : favorites.value
  return items.filter(item => !needle || item.sql.toLowerCase().includes(needle) || item.scope?.toLowerCase().includes(needle) ||
    ('name' in item ? item.name : item.error).toLowerCase().includes(needle))
})
watch(records, items => {
  if (!active.value || !items.includes(active.value)) active.value = items[0]
  deleting.value = undefined
}, { immediate: true })
watch(active, () => { deleting.value = undefined })
watch(page, () => { input.value = ''; problem.value = ''; clearPending.value = false })
function preview(sql: string) { return sql.slice(0, 160).replace(/\s+/g, ' ') }
function create(sql: string, favorite?: Favorite, origin?: string) {
  editing.value = favorite
  candidate.value = sql
  source.value = origin || favorite?.scope || props.origin || props.scope
  name.value = favorite?.name ?? ''
  page.value = 'new'
}
function open(item: Favorite | QueryLog) {
  if (saving.value) return
  emit('query', item.sql, 'name' in item ? item.name : undefined, item.scope)
}
async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const text = await db.notes(props.profile.id)
    if (!text) return
    const data = JSON.parse(text)
    if (data.version !== 1 || !Array.isArray(data.items) || !data.items.every((item: Favorite) =>
      typeof item?.name === 'string' && typeof item?.sql === 'string' && typeof item?.time === 'number' &&
      (item.scope === undefined || typeof item.scope === 'string'))) {
      throw new Error('收藏格式不兼容，已暂停写入')
    }
    favorites.value = data.items
  } catch (error) { loadError.value = errorText(error) }
  finally { loading.value = false }
}
async function persist(items: Favorite[]) {
  if (saving.value || loading.value || loadError.value) return
  const json = JSON.stringify({ version: 1, items })
  if (new TextEncoder().encode(json).length > 256 * 1024) {
    problem.value = '本连接收藏超过 256 KiB，请移除不再使用的收藏或精简 SQL'
    return
  }
  saving.value = true
  problem.value = ''
  try {
    await db.saveNotes(props.profile.id, json)
    favorites.value = items
    if (page.value === 'new') { store.tell('SQL 已保存到当前连接的收藏'); emit('close') }
    deleting.value = undefined
  } catch (error) { problem.value = errorText(error) }
  finally { saving.value = false }
}
function save() {
  if (!candidate.value.trim() || !name.value.trim()) return
  const item = { sql: candidate.value, name: name.value.trim(), time: Date.now(), scope: source.value }
  const others = favorites.value.filter(f => f !== editing.value)
  if (others.some(f => f.name === item.name)) {
    problem.value = '该名称已存在，请使用其他名称'
    return
  }
  void persist([item, ...others])
}
function remove(item: Favorite) {
  if (deleting.value !== item) { deleting.value = item; return }
  void persist(favorites.value.filter(f => f !== item))
}
async function copy(sql: string) {
  try { await copyText(sql); store.tell('已复制 SQL') }
  catch (error) { problem.value = errorText(error) }
}
onMounted(() => { void load(); search.value?.focus() })
</script>

<template>
  <Modal :title="'SQL 记录 · ' + profile.name" width="min(830px, calc(100vw - 48px))" :busy="saving" @close="emit('close')">
    <div class="notebook">
      <div class="notebook-tools">
        <el-button size="small" :type="page === 'history' ? 'primary' : 'default'" :disabled="saving" @click="page = 'history'"><History :size="13" />执行历史</el-button>
        <el-button size="small" :type="page === 'favorites' ? 'primary' : 'default'" :disabled="saving" @click="page = 'favorites'"><Star :size="13" />收藏</el-button>
        <label v-if="page !== 'new'"><Search :size="13" /><input ref="search" v-model="input" placeholder="搜索名称、库或 SQL" aria-label="搜索名称、库或 SQL" /></label>
        <el-button v-if="page !== 'new'" :disabled="!sql.trim()" size="small" @click="create(sql)"><Star :size="13" />收藏当前 SQL</el-button>
      </div>
      <p v-if="loadError && page !== 'history'" role="alert">{{ loadError }} <el-button text size="small" @click="load">重试</el-button></p>
      <p v-if="problem" role="alert">{{ problem }}</p>
      <div v-if="page === 'new'" class="note-form">
        <small v-if="source" class="truncate">来源　{{ source }}</small>
        <el-input v-model="name" :disabled="saving" autofocus maxlength="80" placeholder="收藏名称" aria-label="收藏名称" @keyup.enter="save" />
        <el-input v-model="candidate" type="textarea" :disabled="saving" :rows="11" aria-label="收藏 SQL" />
        <small>收藏会在本地加密保存。请先移除不需要保留的密码或其他敏感信息。</small>
      </div>
      <div v-else class="note-columns">
        <div class="record-list">
          <button v-for="(item, i) in records" :key="i" :class="{ selected: item === active }" @click="active = item"
            @dblclick="open(item)">
            <b class="truncate">{{ 'name' in item ? item.name : preview(item.sql) }}</b>
            <small>{{ new Date(item.time).toLocaleString() }} <span v-if="'duration' in item" :class="{ failed: item.error }">{{ item.error ? '失败' : item.duration + ' ms' }}</span></small>
          </button>
          <p v-if="!records.length">{{ page === 'favorites' && loading ? '加载中…' : '暂无匹配记录' }}</p>
        </div>
        <section v-if="active" class="note-detail">
          <div>
            <el-button size="small" text @click="copy(active.sql)"><Copy :size="13" />复制</el-button>
            <template v-if="'name' in active">
              <el-button size="small" text :disabled="saving" @click="create(active.sql, active)"><Pencil :size="13" />编辑</el-button>
              <el-button size="small" text type="danger" :disabled="saving" @click="remove(active)"><Trash2 :size="13" />{{ deleting === active ? '确认删除' : '删除' }}</el-button>
            </template>
            <el-button v-else size="small" text @click="create(active.sql, undefined, active.scope)"><Star :size="13" />收藏</el-button>
          </div>
          <small v-if="active.scope" class="record-context" :class="{ mismatch: active.scope !== scope }">
            {{ active.scope }}{{ 'inTransaction' in active && active.inTransaction ? ' · 事务内执行' : '' }}
            <template v-if="active.scope !== scope">　当前为 {{ scope || '默认范围' }}，打开记录不会切换数据库。</template>
          </small>
          <pre>{{ active.sql }}</pre>
          <p v-if="'error' in active && active.error" class="failed">{{ active.error }}</p>
        </section>
      </div>
    </div>
    <template #footer>
      <div class="notebook-tools">
        <template v-if="page === 'history'">
          <small>仅保留当前连接最近 100 条，断开后清空</small>
          <el-button text type="danger" size="small" :disabled="!history.length" @click="clearPending ? emit('clear') : clearPending = true">
            {{ clearPending ? '确认清空' : '清空历史' }}
          </el-button>
        </template>
        <span class="spacer" />
        <el-button :disabled="saving" @click="emit('close')">关闭</el-button>
        <el-button v-if="page === 'new'" type="primary" :loading="saving" :disabled="loading || !!loadError || !name.trim() || !candidate.trim()" @click="save">保存收藏</el-button>
        <el-button v-else-if="active" type="primary" :disabled="saving" @click="open(active)">在新查询打开<ChevronRight :size="14" /></el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.notebook, .note-form { display: grid; gap: 12px; }
.notebook-tools { display: flex; align-items: center; gap: 8px; }
.notebook-tools label { flex: 1; display: flex; gap: 7px; padding: 5px 9px; align-items: center; border: 1px solid var(--line); border-radius: 6px; }
.notebook-tools input { flex: 1; min-width: 0; outline: none; border: none; font-size: 12px; }
.notebook-tools label:focus-within { border-color: var(--accent); }
.spacer { flex: 1; }
.note-columns { display: grid; grid-template-columns: minmax(0, 38%) minmax(0, 1fr); height: min(380px, 52dvh); border: 1px solid var(--line); border-radius: 8px; overflow: hidden; }
.record-list { overflow: auto; background: #fafbfe; border-right: 1px solid var(--line); }
.record-list button { display: grid; gap: 6px; width: 100%; text-align: left; padding: 11px 13px; border: 0; color: var(--text); border-bottom: 1px solid var(--line); background: transparent; font-size: 12px; }
.record-list button:hover, .record-list button.selected { background: #ece9fd; color: var(--accent-dark); }
.record-list small { display: flex; justify-content: space-between; font-size: 11px; }
.record-list p { text-align: center; margin: 20px 0; font-size: 12px; color: var(--muted); }
.note-detail { display: flex; flex-direction: column; overflow: hidden; padding: 10px; }
.record-context { padding: 4px 8px; overflow-wrap: anywhere; }
.record-context.mismatch { color: #975c11; background: #fff9ed; }
.note-detail pre { flex: 1; white-space: pre-wrap; overflow: auto; overflow-wrap: anywhere; padding-inline: 8px; font-size: 12px; line-height: 1.7; }
.failed, [role=alert] { color: var(--ep-color-danger); max-height: 90px; overflow: auto; font-size: 12px; }
.note-form :deep(textarea) { font: 13px/1.6 "Cascadia Mono", Consolas, monospace; }
</style>

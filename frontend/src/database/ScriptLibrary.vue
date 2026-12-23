<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'
import { Copy, FileCode2, FilePlus2, FolderOpen, Save, Trash2 } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { copyText, errorText, useStudio } from '../studio'
import { db, type Profile, type Script } from './api'
import { nativeEngine, sqlEngine } from './engineTemplate'
import DbEngineIcon from './DbEngineIcon.vue'
import SqlEditor from './SqlEditor.vue'
import SqlCleanupButtons from './SqlCleanupButtons.vue'

const props = defineProps<{ profile: Profile, scope?: string, canOpen?: boolean, version?: string }>()
const engine = computed(() => sqlEngine(props.profile))
const emit = defineEmits<{ close: [], open: [item: Script] }>()
const studio = useStudio()
const items = shallowRef<Awaited<ReturnType<typeof db.scripts>>>([])
const search = ref('')
const busy = ref(false)
const error = ref('')
const draft = ref<Script>()
const sqlEditor = ref<InstanceType<typeof SqlEditor>>()
const saved = shallowRef<Script>()
const confirm = shallowRef<{ message: string, action: string, run: () => void }>()
const dirty = computed(() => !!draft.value &&
  (draft.value.sql !== (saved.value?.sql ?? '') || draft.value.name !== (saved.value?.name ?? '')))
const filtered = computed(() => {
  const needle = search.value.trim().toLowerCase()
  return items.value.filter(item => (item.name + ' ' + item.scope).toLowerCase().includes(needle))
})
function change(run: () => void) {
  if (busy.value) return
  if (!dirty.value) return run()
  confirm.value = { message: '当前脚本尚未保存，确定放弃修改？', action: '放弃修改', run }
}
function askClear() {
  const target = draft.value
  if (!target?.sql || busy.value) return
  const before = target.sql
  confirm.value = {
    message: '确定清空编辑器？可撤销，已保存的脚本会保留。', action: '清空',
    run: () => {
      if (target === draft.value && target.sql === before) sqlEditor.value?.clear()
    },
  }
}
function proceed() {
  const next = confirm.value
  confirm.value = undefined
  next?.run()
}
function create() {
  saved.value = undefined
  draft.value = { id: '', profileId: props.profile.id, name: '', scope: props.scope ?? '', sql: '', revision: '', updatedAt: 0 }
  error.value = ''
}
async function read(id: string) {
  busy.value = true
  error.value = ''
  try {
    const item = await db.readScript(props.profile.id, id)
    saved.value = item
    draft.value = { ...item }
  } catch (reason) { error.value = errorText(reason) }
  finally { busy.value = false }
}
async function reload() {
  busy.value = true
  error.value = ''
  try {
    items.value = await db.scripts(props.profile.id)
    search.value = ''
    if (items.value.length) await read(items.value[0].id)
    else create()
  } catch (reason) { error.value = errorText(reason) }
  finally { busy.value = false }
}
async function save() {
  const item = draft.value
  if (busy.value || !item || !dirty.value || confirm.value) return
  busy.value = true
  error.value = ''
  try {
    const result = await db.storeScript({ ...item })
    saved.value = result
    Object.assign(item, result)
    search.value = ''
    items.value = [{ ...result, sql: undefined }, ...items.value.filter(entry => entry.id !== result.id)]
    studio.tell('已保存脚本「' + result.name + '」')
  } catch (reason) { error.value = errorText(reason) }
  finally { busy.value = false }
}
async function openInQuery() {
  const item = saved.value
  if (!item || !props.canOpen || busy.value || dirty.value || confirm.value) return
  busy.value = true
  error.value = ''
  try {
    // Previewing a script in the library should leave the sidebar alone.
    await db.markScriptOpened(item)
    emit('open', item)
  } catch (reason) { error.value = errorText(reason) }
  finally { busy.value = false }
}
function duplicate() {
  if (!draft.value) return
  saved.value = undefined
  draft.value = { ...draft.value, name: draft.value.name + ' 副本', id: '', revision: '', updatedAt: 0 }
  error.value = ''
}
function remove(item: Script) {
  confirm.value = { message: '确定删除脚本「' + item.name + '」及其未保存的修改？', action: '删除', run: async () => {
    busy.value = true
    try {
      await db.deleteScript(item)
      saved.value = draft.value = undefined
      await reload()
    } catch (reason) { error.value = errorText(reason) }
    finally { busy.value = false }
  } }
}
async function copy(sql: string) {
  try { await copyText(sql); studio.tell('已复制脚本') }
  catch (reason) { error.value = errorText(reason) }
}
onMounted(reload)
</script>

<template>
  <Modal :title="'脚本库 · ' + profile.name" width="min(960px, calc(100vw - 48px))"
    :busy="busy || dirty || !!confirm" @close="emit('close')">
    <div class="scripts" :inert="busy || !!confirm" @keydown.stop>
      <aside>
        <el-button @click="change(create)"><FilePlus2 :size="15" />新建脚本</el-button>
        <el-input v-model="search" clearable placeholder="搜索名称或库名" aria-label="搜索脚本" />
        <div class="list">
          <button v-for="item in filtered" :key="item.id" :class="{ selected: draft?.id === item.id }"
            :title="[item.name, item.scope].filter(Boolean).join(' · ')" @click="change(() => read(item.id))">
            <b class="truncate"><FileCode2 :size="14" />{{ item.name }}</b>
            <small class="truncate">{{ new Date(item.updatedAt).toLocaleString() }}</small>
          </button>
          <small v-if="!busy && !filtered.length">{{ items.length ? '没有匹配的脚本' : '此连接还没有保存的脚本' }}</small>
        </div>
      </aside>
      <section v-if="draft">
        <div class="name">
          <el-input v-model="draft.name" class="script-name" maxlength="100" placeholder="输入脚本名称" aria-label="脚本名称" @keyup.enter="save" />
          <SqlCleanupButtons :native="nativeEngine(engine)" :disabled="!draft.sql" :clean="sqlEditor?.cleanup" @clear="askClear" />
          <el-button text :disabled="!draft.sql" @click="copy(draft.sql)"><Copy :size="14" />复制</el-button>
          <el-button v-if="saved" text @click="duplicate">另存副本</el-button>
        </div>
        <SqlEditor ref="sqlEditor" :engine="engine" :version="version" :doc="draft" @change="draft.sql = $event" @save="save" @error="error = $event" />
        <small class="truncate"><DbEngineIcon :engine="engine" :size="14" /> {{ dirty ? '未保存' : saved ? '已保存' : '新脚本' }} · {{ draft.scope || profile.name }} · 脚本正文在本机加密保存</small>
      </section>
      <small v-else>{{ busy ? '正在读取脚本…' : '请重新选择脚本' }}</small>
    </div>
    <p v-if="error" role="alert">{{ error }} <el-button text size="small" @click="change(reload)">重新加载</el-button></p>
    <template #footer>
      <div v-if="confirm" class="actions">
        <span role="alert">{{ confirm.message }}</span>
        <el-button @click="confirm = undefined">取消</el-button>
        <el-button type="danger" @click="proceed">{{ confirm.action }}</el-button>
      </div>
      <div v-else class="actions">
        <el-button v-if="saved" type="danger" text :disabled="busy" @click="remove(saved)"><Trash2 :size="14" />删除</el-button>
        <span />
        <el-button :disabled="busy" @click="change(() => emit('close'))">关闭</el-button>
        <el-button :type="dirty || !canOpen ? 'primary' : 'default'" :disabled="busy || !dirty || !draft?.name.trim() || !draft?.sql.trim()" @click="save">
          <Save :size="14" />保存
        </el-button>
        <el-button v-if="canOpen" type="primary" :disabled="busy || dirty || !saved" title="在查询中打开，不会自动执行"
          @click="openInQuery"><FolderOpen :size="14" />在查询中打开</el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.scripts { display: grid; grid-template-columns: minmax(165px, 26%) minmax(0, 1fr); height: min(58vh, 580px); gap: 16px; }
aside, section { display: grid; grid-template-rows: auto auto minmax(0, 1fr); gap: 10px; min-height: 0; }
section { grid-template-rows: auto minmax(0, 1fr) auto; grid-template-columns: minmax(0, 1fr); }
.name, .actions { display: flex; align-items: center; gap: 6px; }
.name { container-type: inline-size; flex-wrap: wrap; }
.name .script-name { flex: 1 1 120px; }
.actions span { flex: 1; text-align: left; overflow-wrap: anywhere; }
.name .el-button, .actions .el-button { margin-left: 0; }
.scripts :deep(svg), .actions :deep(svg) { margin-right: 5px; vertical-align: middle; }
.sql-editor, .list { border: 1px solid #e2e5ed; border-radius: 7px; }
.list { padding: 5px; overflow: auto; }
.list button { display: block; width: 100%; border: 0; border-radius: 5px; text-align: left; padding: 10px; color: var(--text); background: transparent; cursor: pointer; }
.list button:hover { background: #f5f6fa; }
.list button.selected { color: var(--accent); background: #eeedff; }
.list b, small { display: block; }
small { font-size: 12px; color: #69758c; }
.list small { margin-top: 5px; }
[role=alert] { color: #b04432; margin: 8px 0 0; }
</style>

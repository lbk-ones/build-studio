<script setup lang="ts">
import { computed, inject, ref, watch } from 'vue'
import { AlertTriangle, ChevronLeft, ChevronRight, CircleAlert, FileCode2, KeyRound, RotateCcw, Search } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { errorText, useStudio } from '../studio'
import { db, DatabaseError, type Column, type DBObject, type Profile, type Response } from './api'
import { analytical, qualified, sqlEngine } from './dialect'
import {
  deleteRowsPlan, editRequest, fieldChanged, fieldHint, fieldsFor, generated, locked, paramType, validateField,
  type EditMode, type GridField,
} from './gridEdit'

const props = defineProps<{
  mode: EditMode
  result: Response
  row: number
  deleteRows?: number[]
  disabled?: boolean
  table: DBObject
  columns: Column[]
  sessionId: string
  profile: Profile
  inTransaction: boolean
}>()
const emit = defineEmits<{ running: [active: boolean], transaction: [active: boolean], saved: [], close: [] }>()
const databaseActive = inject('databaseActive', ref(true))
watch(() => props.sessionId, () => emit('close'))
const store = useStudio()
const engine = sqlEngine(props.profile, props.result.compatibility)
const initial = { engine, mode: props.mode, columns: props.columns, table: props.table, row: props.row, result: props.result }
const sessionId = props.sessionId
const originalTx = props.inTransaction
const selected = props.mode === 'delete' ? [...(props.deleteRows ?? [props.row])] : []
const multiple = selected.length > 1
const fields = ref(fieldsFor(initial))
const labels = { insert: '新增行', duplicate: '复制为新行', update: '编辑行', delete: '删除行' }
const title = (multiple ? `删除选中的 ${selected.length} 行` : labels[props.mode]) + ' · ' + qualified(engine, props.table)
const updating = props.mode === 'update'
const deleting = props.mode === 'delete'
const search = ref('')
const changedOnly = ref(false)
const current = ref(0)
const pageSize = 50
const preview = ref(false)
const submitted = ref(false)
const saving = ref(false)
const blocked = ref(false)
const problem = ref('')
// Snapshot the typed parameters at confirmation time, independent of later
// scroll, sort or page changes. The preview uses these exact row identities.
function prepareDeletion() {
  if (!multiple) return
  try { return deleteRowsPlan(initial, selected) }
  catch (error) {
    blocked.value = true
    problem.value = errorText(error)
  }
}
const deletion = prepareDeletion()
const changed = computed(() => fields.value.filter(fieldChanged).length)
const matching = computed(() => {
  const needle = search.value.trim().toLowerCase()
  return fields.value.filter(field => (!changedOnly.value || fieldChanged(field)) &&
    [field.column.name, field.column.type, field.column.comment].some(value => value?.toLowerCase().includes(needle)))
})
const pageCount = computed(() => Math.max(1, Math.ceil(matching.value.length / pageSize)))
const visible = computed(() => matching.value.slice(current.value * pageSize, (current.value + 1) * pageSize))
const editable = (field: GridField) => !locked(engine, props.mode, field.column)
const fieldType = (field: GridField) => paramType(field.column, engine)
const previous = (field: GridField) => field.original === null ? 'NULL' : field.original === '' ? "''" : field.original
const oracle = ['oracle', 'dm'].includes(engine) ||
  (['opengauss', 'gaussdb'].includes(engine) && (!props.result.compatibility || props.result.compatibility === 'A'))
const sql = computed(() => {
  if (!preview.value) return ''
  if (multiple) return deletion?.request.sql
  try { return editRequest(initial, fields.value).sql }
  catch (error) { return errorText(error) }
})
watch([search, changedOnly], () => { current.value = 0 }, { flush: 'sync' })
watch(pageCount, count => { current.value = Math.min(current.value, count - 1) })
function revert(field: GridField) {
  field.kind = field.original === null ? 'null' : 'value'
  field.text = field.original ?? ''
}
function input(field: GridField, event: Event) {
  field.kind = 'value'
  field.text = (event.target as HTMLTextAreaElement).value
}
function hint(field: GridField) {
  if (field.kind === 'null') return 'NULL'
  if (field.kind === 'default') return field.column.default || (generated(engine, field.column) ? '数据库生成' : '使用默认值')
  return fieldHint(fieldType(field), engine)
}
function errorFor(field: GridField) {
  if (!editable(field) || (updating && !fieldChanged(field))) return ''
  return validateField(engine, field)
}
function setTransaction(active: boolean) {
  if (active !== props.inTransaction) emit('transaction', active)
}
async function save() {
  if (saving.value || blocked.value || props.disabled) return
  submitted.value = true
  problem.value = ''
  if (sessionId !== props.sessionId || initial.result !== props.result || initial.row !== props.row ||
      initial.table !== props.table || initial.columns !== props.columns || props.profile.readOnly || props.result.readOnly ||
      originalTx !== props.inTransaction || (deleting && props.deleteRows &&
        (selected.length !== props.deleteRows.length || selected.some((row, i) => props.deleteRows![i] !== row)))) {
    problem.value = '连接、结果或可写状态已变更。请关闭窗口，刷新表后重试。'
    blocked.value = true
    return
  }
  const invalid = fields.value.findIndex(field => !!errorFor(field))
  if (invalid >= 0) {
    search.value = ''
    changedOnly.value = false
    current.value = Math.floor(invalid / pageSize)
    const field = fields.value[invalid]
    problem.value = field.column.name + ' · ' + errorFor(field)
    return
  }
  try {
    const request = deletion?.request ?? editRequest(initial, fields.value)
    saving.value = true
    emit('running', true)
    const response = await db.run(sessionId, request)
    setTransaction(response.inTransaction)
    if (multiple && response.affected !== selected.length) {
      blocked.value = true
      problem.value = `选中了 ${selected.length} 行，驱动报告影响 ${response.affected} 行。请${response.inTransaction ? '回滚事务并' : ''}刷新核对，避免重复提交。`
      return
    }
    if ((updating || deleting) && response.affected === 0) {
      blocked.value = true
      problem.value = '未修改任何行。原始行可能已被其他操作更新或删除，请关闭窗口并刷新表数据。'
      return
    }
    if (!multiple && response.affected > 1) {
      blocked.value = true
      problem.value = `驱动报告影响 ${response.affected} 行，请${response.inTransaction ? '回滚事务并' : ''}核对主键和表结构，避免重复提交。`
      return
    }
    store.tell(response.message || (multiple ? `已删除 ${selected.length} 行${response.inTransaction ? '，当前事务尚未提交' : ''}` :
      response.inTransaction ? '已写入当前事务，尚未提交' :
      response.affected === 1 ? labels[props.mode] + '成功' : '驱动未返回影响行数，请刷新后核对'))
    emit('running', false)
    saving.value = false
    emit('saved')
  } catch (error) {
    const message = errorText(error)
    if (multiple && message.includes('不支持的数据库操作')) {
      blocked.value = true
      problem.value = '当前 Agent 不支持批量删除，请先升级 Agent。'
      return
    }
    if (error instanceof DatabaseError && !error.result.lost) {
      setTransaction(error.result.inTransaction)
      if (multiple) blocked.value = true
    }
    else if (saving.value) {
      // A transport failure does not establish whether the database committed.
      blocked.value = true
      problem.value = '请求结果未知，请核对表数据后再操作。'
    }
    problem.value += message
  } finally {
    if (saving.value) { saving.value = false; emit('running', false) }
  }
}
</script>

<template>
  <Modal v-if="databaseActive" :title="title" width="min(890px, calc(100vw - 44px))" :busy="saving" @close="emit('close')">
    <div class="row-editor">
      <p v-if="multiple" class="row-warning">
        <AlertTriangle :size="16" />确认删除本页选中的 {{ selected.length }} 行？{{ inTransaction ? '写入当前事务，不会自动提交。' : '全部匹配后将一次提交。' }}
      </p>
      <p v-else-if="deleting" class="row-warning">
        <AlertTriangle :size="16" />确认删除下方这一行？{{ inTransaction ? '提交事务前可回滚。' : '删除后将自动提交。' }}
      </p>
      <p v-else-if="mode === 'duplicate'" class="row-warning">
        <KeyRound :size="15" />将插入一条新记录。自增列和生成列使用数据库默认值，手动维护的主键请填写新值。
      </p>
      <p v-if="analytical.has(engine)" class="row-warning">此引擎不保证事务回滚。写入前请核对数据。</p>
      <p v-if="problem" class="row-problem" role="alert"><CircleAlert :size="15" /><span>{{ problem }}</span></p>
      <div v-if="deletion" class="delete-preview">
        <table>
          <thead><tr><th>本页行号</th><th v-for="key in deletion.keys" :key="key"><KeyRound :size="12" /> {{ key }}</th></tr></thead>
          <tbody>
            <tr v-for="item in deletion.identities" :key="item.row">
              <th>{{ item.row + 1 }}</th>
              <td v-for="(value, i) in item.values" :key="i">{{ value === '' ? "''" : value }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-if="!multiple" class="row-tools">
        <label><Search :size="14" /><input v-model="search" placeholder="搜索列名、类型、注释" aria-label="搜索编辑列" /></label>
        <el-checkbox v-if="updating" v-model="changedOnly">仅显示修改 ({{ changed }})</el-checkbox>
        <span>{{ matching.length }} 列</span>
        <template v-if="pageCount > 1">
          <button type="button" aria-label="上一页列" :disabled="current <= 0" @click="current--"><ChevronLeft :size="14" /></button>
          <span>{{ current + 1 }} / {{ pageCount }}</span>
          <button type="button" aria-label="下一页列" :disabled="current + 1 >= pageCount" @click="current++"><ChevronRight :size="14" /></button>
        </template>
      </div>
      <div v-if="!multiple" :key="current" class="row-fields" :class="{ deleting }">
        <div v-for="field in visible" :key="field.column.name" class="row-field" :class="{ changed: updating && fieldChanged(field) }">
          <div class="field-info">
            <b :title="field.column.name"><KeyRound v-if="field.column.primaryKey" :size="12" />{{ field.column.name }}</b>
            <small>{{ field.column.type }}
              {{ field.column.autoIncrement ? ' · 自增' : generated(engine, field.column) ? ' · 生成列' : field.column.primaryKey ? ' · 主键' : !field.column.nullable ? ' · 必填' : '' }}
            </small>
            <small v-if="field.column.comment" :title="field.column.comment" class="truncate">{{ field.column.comment }}</small>
          </div>
          <div v-if="!editable(field)" class="field-locked">{{ deleting || updating ? previous(field) : hint(field) }}</div>
          <template v-else>
            <div class="field-input">
              <textarea :value="field.kind === 'value' ? field.text : ''" :disabled="saving || blocked" :aria-label="field.column.name"
                :placeholder="hint(field)" :title="fieldHint(fieldType(field), engine)" spellcheck="false"
                :rows="field.text.length > 66 || field.text.includes('\n') ? 3 : 1" @input="input(field, $event)" />
              <small v-if="submitted && errorFor(field)" class="invalid">{{ errorFor(field) }}</small>
              <small v-else-if="updating && fieldChanged(field)" class="truncate" :title="previous(field)">原值　{{ previous(field) }}</small>
            </div>
            <div class="field-controls">
              <select v-model="field.kind" :aria-label="field.column.name + ' 值类型'" :disabled="saving || blocked">
                <option value="value">输入值</option>
                <option v-if="field.column.nullable" value="null">NULL</option>
                <option v-if="!updating || engine !== 'sqlite'" value="default">默认值</option>
              </select>
              <button v-if="updating" type="button" :disabled="saving || blocked || !fieldChanged(field)" title="还原字段"
                :aria-label="'还原 ' + field.column.name" @click="revert(field)"><RotateCcw :size="13" /></button>
            </div>
          </template>
        </div>
        <p v-if="!visible.length" class="no-fields">没有匹配的字段</p>
      </div>
      <small v-if="!deleting" class="row-help">
        NULL 表示空值，默认值由数据库处理。{{ oracle ? '部分兼容模式会将空字符串转换为 NULL。' : '输入值为空时表示空字符串。' }}
      </small>
      <small v-if="updating || deleting" class="row-help">将按完整主键和原始行值校验，数据发生变化时可能需要重新加载。</small>
      <pre v-if="preview" class="edit-preview">{{ sql }}</pre>
    </div>
    <template #footer>
      <div class="row-actions">
        <el-button v-if="!multiple || deletion" text @click="preview = !preview"><FileCode2 :size="14" />{{ preview ? '收起 SQL' : '预览参数化 SQL' }}</el-button>
        <span>{{ inTransaction ? '写入当前事务' : '自动提交' }}</span>
        <el-button :disabled="saving" @click="emit('close')">{{ blocked ? '关闭' : '取消' }}</el-button>
        <el-button :type="deleting ? 'danger' : 'primary'" :loading="saving" :disabled="disabled || blocked || (updating && !changed)" @click="save">
          {{ multiple ? '确认删除 ' + selected.length + ' 行' : deleting ? '确认删除' : updating ? '保存修改' : '插入新行' }}
        </el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.row-editor { display: flex; flex-direction: column; gap: 10px; min-height: 120px; max-height: 65dvh; font-size: 12px; }
.row-warning, .row-problem, .row-tools, .row-tools label, .field-controls, .row-actions { display: flex; gap: 8px; align-items: center; }
.row-warning, .row-problem { padding: 9px 12px; background: #fff8e8; color: #996014; border-radius: 6px; line-height: 1.6; }
.row-problem { background: #fff0f2; color: #a8223b; }
.row-problem span { overflow-wrap: anywhere; max-height: 88px; overflow: auto; }
.row-problem svg, .row-warning svg { flex-shrink: 0; }
.delete-preview { overflow: auto; min-height: 60px; border: 1px solid var(--line); border-radius: 6px; }
.delete-preview table { width: 100%; border-spacing: 0; text-align: left; }
.delete-preview th, .delete-preview td { padding: 7px 12px; border-bottom: 1px solid var(--line); }
.delete-preview th { color: #505b74; white-space: nowrap; background: #f5f6fb; }
.delete-preview thead th { position: sticky; top: 0; }
.delete-preview th:first-child { width: 84px; }
.delete-preview td { min-width: 85px; white-space: pre-wrap; overflow-wrap: anywhere; font-family: Consolas, monospace; }
.row-tools label { padding: 0 9px; width: min(300px, 55%); border: 1px solid #d9dcec; border-radius: 6px; height: 32px; }
.row-tools label:focus-within { border-color: var(--accent); }
.row-tools input { border: none; outline: none; flex: 1; min-width: 0; }
.row-tools span:first-of-type { margin-left: auto; }
.row-tools button, .field-controls button { height: 25px; width: 25px; display: grid; place-items: center; border: none; background: transparent; color: var(--accent); padding: 3px; }
button:disabled { opacity: .4; cursor: default; }
.row-fields { overflow: auto; flex: 1 1 auto; min-height: 66px; border: 1px solid var(--line); border-radius: 6px; }
.row-field { padding: 9px 11px; display: grid; grid-template-columns: minmax(120px, 24%) minmax(0, 1fr) auto; align-items: center; gap: 14px; }
.row-field + .row-field { border-top: 1px solid var(--line); }
.row-field.changed { background: #f6f4ff; }
.row-field:hover { background: #f8f9fd; }
.field-info, .field-input { display: grid; gap: 4px; }
.field-info b, .field-info small { overflow-wrap: anywhere; }
.field-info b svg { color: #ad6c12; margin-right: 5px; }
.row-editor small { font-size: 11px; line-height: 1.4; }
.field-locked { grid-column: 2 / -1; white-space: pre-wrap; overflow-wrap: anywhere; color: var(--muted); max-height: 100px; overflow: auto; }
.field-input textarea, .field-controls select { min-width: 0; min-height: 31px; border: 1px solid #d9dcec; border-radius: 5px; padding: 6px 8px; background: white; color: var(--text); font-size: 12px; }
.field-input textarea { resize: vertical; font-family: "Cascadia Mono", Consolas, monospace; line-height: 1.5; }
.field-input textarea:focus, .field-controls select:focus { outline: 1px solid var(--accent); }
.field-input .invalid { color: var(--ep-color-danger); }
.no-fields { padding: 22px; text-align: center; }
.edit-preview { padding: 10px; white-space: pre-wrap; overflow-wrap: anywhere; margin: 0; max-height: 120px; overflow: auto; border-radius: 6px; background: #f4f5fb; }
.row-actions span { flex: 1; text-align: left; font-size: 12px; color: var(--muted); }
</style>

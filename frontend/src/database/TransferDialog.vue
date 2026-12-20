<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { Events } from '@wailsio/runtime'
import { AlertTriangle, Check, Download, FileSpreadsheet, FolderOpen, LoaderCircle, Square, Upload } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { api, errorText, formatBytes, useStudio, type DatabaseFileProgress, type DatabasePreview } from '../studio'
import { db, type Column, type DBObject, type Profile, type Response } from './api'
import { baseTable, qualified, sqlEngine, tableSQL } from './dialect'
import { importMapping } from './grid'
import { generated } from './gridEdit'
import { exportRequest, importPolicy, inspectMapping, replaySQL, type DataSlice, type ExportRange, type FileOptions } from './transfer'
import ImportPreview from './ImportPreview.vue'

const props = defineProps<{
  mode: 'import' | 'export'
  sessionId: string
  profile: Profile
  result: Response
  sourceSql: string
  selection: DataSlice
  columns: Column[]
  table?: DBObject
  inTransaction: boolean
}>()
const emit = defineEmits<{ running: [active: boolean], transaction: [active: boolean], saved: [], close: [] }>()
const databaseActive = inject('databaseActive', ref(true))
const store = useStudio()
const importing = props.mode === 'import'
const engine = sqlEngine(props.profile.engine, props.result.compatibility)
const target = props.table ? qualified(engine, props.table) : '查询结果'
const title = (importing ? '导入数据 · ' : '导出数据 · ') + target
const options = ref<FileOptions>({ format: 'csv', delimiter: ',', header: true, protect: true })
const batchSize = ref(200)
const range = ref<ExportRange>('page')
const preview = shallowRef<DatabasePreview>()
const mapping = ref<string[]>([])
const confirmed = ref(false)
const checkRetry = ref(false)
const issue = ref('')
const running = ref(false)
const choosing = ref(false)
const stopping = ref(false)
const busy = computed(() => running.value || choosing.value)
const progress = shallowRef<DatabaseFileProgress>()
const policy = computed(() => importPolicy(engine, props.inTransaction))
const modeText = {
  direct: '分批直接写入，失败或停止时已写入的数据可能保留。',
  current: '加入当前事务，导入完成后请自行核对并提交或回滚。',
  atomic: '使用独立事务，全部成功后提交，失败或停止时尝试回滚。',
}
const source = computed<DataSlice>(() => ({
  columns: preview.value?.columns ?? [], rows: preview.value?.rows?.map(row => row ?? []) ?? [],
}))
const writable = computed(() => props.columns.filter(column => !generated(engine, column)))
const report = computed(() => inspectMapping(engine, writable.value, mapping.value, source.value.rows))
const query = computed(() => replaySQL(engine, props.sourceSql || ''))
const whole = computed(() => props.table ? tableSQL(engine, props.table) : '')
const ranges = computed(() => {
  const items: { id: ExportRange, name: string, info: string, disabled?: boolean }[] = [
    { id: 'page', name: '当前页', info: `${props.result.rows.length} 行 · ${props.result.columns.length} 列` },
    { id: 'selection', name: '选中区域', info: `${props.selection.rows.length} 行 · ${props.selection.columns.length} 列`,
      disabled: !props.selection.rows.length || !props.selection.columns.length },
  ]
  if (query.value && query.value !== whole.value)
    items.push({ id: 'query', name: '全部查询结果', info: '保留查询条件和行数限制' })
  if (whole.value) items.push({ id: 'table', name: '整张表', info: '忽略筛选条件和排序' })
  return items
})
const retrySQL = computed(() => range.value === 'query' ? query.value : range.value === 'table' ? whole.value : '')
const needsConfirmation = computed(() => importing ? checkRetry.value || policy.value === 'direct' || !!report.value.missing.length : !!retrySQL.value)
const reason = computed(() => {
  if (importing) {
    if (props.result.readOnly || props.profile.readOnly || !baseTable(props.table)) return '请在可写表中导入数据'
    if (!preview.value) return ''
    if (!report.value.mapped) return '请选择至少一个目标列'
    if (report.value.errors.size) return '请先修正异常映射或跳过对应列'
  } else if (!retrySQL.value) {
    if (props.result.truncated) return '当前页含截断值，不能完整导出。请缩小字段范围后再试。'
    const names = range.value === 'selection' ? props.selection.columns : props.result.columns.map(c => c.name)
    if (options.value.format === 'json' && new Set(names).size !== names.length) return 'JSON 不支持重名列，请在 SQL 中设置别名或导出 CSV'
  }
  return ''
})
const ready = computed(() => !busy.value && (!importing || !!preview.value) && !reason.value && (!needsConfirmation.value || confirmed.value))
let disposed = false

const off = Events.On('database:file', event => {
  const data = event.data as DatabaseFileProgress
  if (running.value && data?.sessionId === props.sessionId) progress.value = data
})
async function forget(token?: string) {
  if (token) await api.DatabaseForgetFile(token).catch(() => {})
}
function clearPreview() {
  void forget(preview.value?.token)
  preview.value = undefined
  mapping.value = []
}
watch(() => [options.value.format, options.value.delimiter, options.value.header], () => {
  clearPreview()
  issue.value = ''
  confirmed.value = false
})
watch([range, mapping], () => { confirmed.value = false; issue.value = '' })
watch(policy, () => { confirmed.value = false })
watch(databaseActive, active => {
  // Keep the controller alive until a running transfer unlocks the session.
  if (!active && !running.value) emit('close')
})
watch(() => props.sessionId, () => emit('close'))
onBeforeUnmount(() => { disposed = true; off(); clearPreview() })

async function choose() {
  if (busy.value) return
  issue.value = ''
  choosing.value = true
  try {
    const file = await api.DatabasePreview({ ...options.value })
    if (!file) return
    if (disposed) { await forget(file.token); return }
    clearPreview()
    preview.value = file
    const byPosition = file.options.format === 'csv' && !file.options.header
    mapping.value = importMapping(source.value.columns, writable.value, byPosition)
    progress.value = undefined
  } catch (error) { issue.value = errorText(error) }
  finally { choosing.value = false }
}
async function cancel() {
  if (!running.value || stopping.value) return
  stopping.value = true
  try { await api.DatabaseStopTransfer(props.sessionId) }
  catch (error) { stopping.value = false; issue.value = errorText(error) }
}

async function start() {
  if (!ready.value) return
  running.value = true
  stopping.value = false
  progress.value = undefined
  issue.value = ''
  emit('running', true)
  let done = false
  try {
    if (importing && props.table && preview.value) {
      const status = await api.DatabaseImport({
        sessionId: props.sessionId, table: props.table, token: preview.value.token,
        mode: policy.value, mapping: [...mapping.value], batchSize: batchSize.value,
      })
      // An independent import crosses transaction boundaries and closes
      // existing JDBC cursors. Reusing a live transaction must not evict them.
      if (policy.value === 'atomic' || status.inTransaction !== props.inTransaction)
        emit('transaction', status.inTransaction)
      store.tell(`已导入 ${status.rows.toLocaleString()} 行` + (status.inTransaction ? '，当前事务尚未提交' : ''))
      clearPreview()
      done = true
    } else if (!importing) {
      const req = exportRequest(props.sessionId, engine, props.table, props.sourceSql,
        props.result, props.selection, options.value, range.value, confirmed.value)
      const status = await api.DatabaseExport(req)
      if (!status) return
      const protection = status.protected ? `，已为 ${status.protected.toLocaleString()} 个单元格添加公式保护` : ''
      store.tell(`已导出 ${status.rows.toLocaleString()} 行` + protection)
      done = true
    }
  } catch (error) {
    issue.value = errorText(error)
    confirmed.value = false
    if (importing && props.table) {
      checkRetry.value = true
      // A transfer may have opened and rolled back a transaction before
      // failing. Reconcile the state without ever committing it here.
      if (policy.value === 'atomic' && databaseActive.value) {
        const { catalog, schema, name, type } = props.table
        try {
          const info = await db.run(props.sessionId, { action: 'describe', catalog, schema, table: name, objectType: type })
          emit('transaction', info.inTransaction)
        } catch {
          issue.value += ' 无法确认事务状态，请先核对数据库。'
        }
      }
    }
  } finally {
    running.value = false
    stopping.value = false
    emit('running', false)
    if (done) {
      if (importing) emit('saved')
      else emit('close')
    }
  }
}
</script>

<template>
  <Modal v-if="databaseActive" :title="title" :busy="busy" :width="importing ? 'min(900px, calc(100vw - 40px))' : 'min(730px, calc(100vw - 40px))'" @close="emit('close')">
    <div class="file-panel">
      <div class="file-controls">
        <b>文件格式</b>
        <div class="format-toggle">
          <button v-for="format in ['csv','json']" :key="format" type="button" :disabled="busy" :aria-pressed="options.format === format"
            @click="options.format = format">{{ format.toUpperCase() }}</button>
        </div>
        <template v-if="options.format === 'csv'">
          <el-select v-model="options.delimiter" size="small" aria-label="CSV 分隔符" :disabled="busy" style="width: 116px">
            <el-option label="逗号 ," value="," /><el-option label="分号" value=";" /><el-option label="制表符 Tab" :value="'\t'" />
          </el-select>
          <el-checkbox v-model="options.header" :disabled="busy" size="small">{{ importing ? '首行为列名' : '包含列名' }}</el-checkbox>
          <el-checkbox v-if="!importing" v-model="options.protect" :disabled="busy" size="small">防止表格公式执行</el-checkbox>
        </template>
        <span class="file-space" />
        <label v-if="importing" class="batch-count">每批行数
          <select v-model.number="batchSize" :disabled="busy" aria-label="每批导入行数">
            <option v-for="n in [1,50,100,200,500]" :key="n" :value="n">{{ n }}</option>
          </select>
        </label>
      </div>
      <div class="format-help">
        <template v-if="options.format === 'csv'">
          UTF-8 编码，<code>\N</code> 表示 NULL，<code>\\N</code> 表示文本 \N。
          <template v-if="!importing && options.protect">以 =、+、-、@ 开头的值会加单引号前缀，包括负数。</template>
        </template>
        <template v-else>{{ importing ? 'UTF-8 对象数组，首行定义字段，单元格可为字符串、数值、布尔值或 null。' :
          'UTF-8 对象数组，保留 null，其余单元格输出为字符串以保留大整数与小数精度。' }}</template>
      </div>

      <template v-if="importing">
        <div class="file-source" :class="{ empty: !preview }">
          <FileSpreadsheet :size="preview ? 21 : 30" />
          <div v-if="preview">
            <b class="truncate" :title="preview.name">{{ preview.name }}</b>
            <small>{{ formatBytes(preview.size) }}　{{ source.columns.length }} 列</small>
          </div>
          <span v-else>选择本机文件，先预览内容并确认列映射</span>
          <el-button :loading="choosing" :disabled="busy" @click="choose"><FolderOpen :size="14" />{{ preview ? '更换文件' : '选择文件' }}</el-button>
        </div>
        <ImportPreview v-if="preview" :key="preview.token" :source="source" :columns="writable" v-model:mapping="mapping"
          :report="report" :disabled="busy" />
        <p class="file-note" :class="{ caution: policy !== 'atomic' }">
          <AlertTriangle v-if="policy !== 'atomic'" :size="14" /><Check v-else :size="14" />{{ modeText[policy] }}
        </p>
        <el-checkbox v-if="preview && needsConfirmation" v-model="confirmed" size="small" :disabled="busy">
          {{ checkRetry ? '已核对上次导入结果，确认可重试' : '已核对将写入 ' + target + ' 的列映射与事务模式' }}
        </el-checkbox>
      </template>

      <template v-else>
        <b>导出范围</b>
        <div class="file-ranges">
          <button v-for="opt in ranges" :key="opt.id" :disabled="busy || opt.disabled" :aria-pressed="opt.id === range" type="button" @click="range = opt.id">
            <b>{{ opt.name }}</b><Check v-if="opt.id === range" :size="14" /><small>{{ opt.info }}</small>
          </button>
        </div>
        <template v-if="retrySQL">
          <pre>{{ retrySQL }}</pre>
          <p class="file-note caution"><AlertTriangle :size="14" />将通过 Agent 重新执行上方 SQL，按页导出全部返回行。数据变化可能导致结果与当前页不同。</p>
          <el-checkbox v-model="confirmed" :disabled="busy">确认重新执行上方 SELECT 并导出</el-checkbox>
        </template>
        <p v-else class="file-note"><Check :size="14" />使用当前已读取的数据，不会重新执行 SQL。</p>
      </template>
      <p v-if="issue || reason" class="file-note file-error" role="alert">{{ issue || reason }}</p>
      <div v-if="running" class="file-status" role="status">
        <LoaderCircle :size="15" />{{ stopping ? '正在停止…' : importing ? '正在导入…' : '正在导出…' }}
        <template v-if="progress">{{ progress.rows.toLocaleString() }} 行　{{ (progress.elapsedMs / 1000).toFixed(1) }} 秒</template>
      </div>
    </div>
    <template #footer>
      <div class="file-actions">
        <el-button v-if="running" :disabled="stopping" type="danger" plain @click="cancel"><Square :size="13" />停止</el-button>
        <el-button v-else :disabled="choosing" @click="emit('close')">取消</el-button>
        <el-button type="primary" :loading="running" :disabled="!ready" @click="start">
          <Upload v-if="importing" :size="14" /><Download v-else :size="14" />{{ importing ? '开始导入' : '选择保存位置' }}
        </el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.file-panel { font-size: 12px; display: flex; flex-direction: column; gap: 12px; max-height: 68dvh; overflow: auto; padding: 2px; }
.file-controls, .file-source, .file-note, .file-status, .batch-count, .file-actions { display: flex; align-items: center; gap: 10px; }
.file-controls { flex-wrap: wrap; }
.file-space { flex: 1; }
.file-actions { justify-content: flex-end; }
.format-toggle { display: flex; align-items: center; gap: 2px; border-radius: 6px; padding: 3px; background: #eef0f7; }
.format-toggle button { border: none; padding: 4px 11px; border-radius: 4px; background: transparent; color: var(--muted); font-weight: 600; }
.format-toggle button[aria-pressed=true] { background: white; color: var(--accent); box-shadow: 0 1px 4px #1d204415; }
.batch-count select { width: 75px; padding: 3px 5px; border-radius: 5px; background: white; border: 1px solid #dadeeb; }
.format-help { color: var(--muted); line-height: 1.6; }
.file-source { padding: 9px 13px; border: 1px dashed #c7cbe0; background: #fafbff; border-radius: 8px; }
.file-source.empty { flex-direction: column; text-align: center; padding: 30px; }
.file-source > svg { color: var(--accent); }
.file-source > div { flex: 1; display: grid; gap: 4px; min-width: 0; }
.file-note { line-height: 1.6; color: #16724f; border-radius: 7px; background: #eefaf4; padding: 8px 11px; overflow-wrap: anywhere; }
.file-note svg { flex-shrink: 0; }
.file-note.caution { background: #fff7e8; color: #966016; }
.file-error { background: #fff0f2; color: #a2223e; }
.file-ranges { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 9px; }
.file-ranges button { background: white; text-align: left; display: grid; grid-template-columns: 1fr 20px; gap: 5px; padding: 12px; border: 1px solid #dce0ed; border-radius: 8px; color: var(--text); }
.file-ranges button:hover:not(:disabled), .file-ranges button[aria-pressed=true] { color: var(--accent-dark); background: #f4f2ff; border-color: #988de7; }
.file-ranges button:disabled { opacity: .52; cursor: default; }
.file-ranges small { grid-column: 1 / -1; font-size: 11px; }
.file-panel pre { overflow: auto; background: #f6f7fc; padding: 10px; border-radius: 6px; font-size: 12px; max-height: 120px; white-space: pre-wrap; overflow-wrap: anywhere; margin: 0; }
.file-status { color: var(--accent-dark); }
.file-status svg { animation: spin .95s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
</style>

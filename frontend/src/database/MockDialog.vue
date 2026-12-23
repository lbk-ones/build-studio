<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { Events } from '@wailsio/runtime'
import { LockKeyhole, Square } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { api, errorText, type DatabaseMock, type DatabaseMockPreview, type DatabaseFileProgress } from '../studio'
import type { Column, DBObject } from './api'
import type { Session } from './workspace'
import { qualified, scopeNames } from './dialect'
import { importPolicy } from './transfer'
import { previewType } from './structurePreview'
import { makeRule, rules, prompts, mockColumns, mockIssue } from './mockData'

const props = defineProps<{ session: Session, engine: string, table: DBObject, columns: Column[] }>()
const emit = defineEmits<{ close: [], running: [boolean], transaction: [boolean], saved: [DBObject] }>()
const active = inject('databaseActive', ref(true))
const sessionId = props.session.connection.sessionId
const target = qualified(props.engine, props.table)
const fields = ref(props.columns.map(c => makeRule(props.engine, c)))
const mergedChar = ['duckdb', 'iris', 'clickhouse'].includes(props.engine) &&
  props.columns.some(c => /^(?:VARCHAR|STRING)\b/i.test(c.type))
const rows = ref(1000)
const batch = ref(500)
const byBatch = ref(false)
const policy = computed(() => importPolicy(props.engine, props.session.transaction))
const mode = computed(() => policy.value === 'atomic' && byBatch.value ? 'batch' : policy.value)
const notes = {
  atomic: '独立事务，全部成功后提交。失败或取消时回滚。大量写入时请留意事务日志空间。',
  batch: '逐批提交，适合百万行写入。失败或取消后，已提交的批次会保留。',
  direct: '直接写入，失败或取消后已写入的数据可能保留。',
  current: '使用当前事务，完成后仍需手动提交或回滚。回滚会影响该事务中的其他修改。',
}
const outcomes: Record<string, string> = {
  committed: '已提交', pending: '等待手动提交或回滚', rolledBack: '已回滚',
  partial: '可能已写入部分数据，请核对目标表', unknown: '提交状态未知，请先核对目标表', none: '未写入',
}
const preview = shallowRef<{ request: DatabaseMock, sample: DatabaseMockPreview }>()
const confirmed = ref(false)
const busy = ref(false)
const writing = ref(false)
const stopping = ref(false)
const problem = ref('')
const progress = shallowRef<DatabaseFileProgress>()
const issue = computed(() => mockIssue(rows.value, batch.value, fields.value))
const writable = computed(() => active.value && sessionId === props.session.connection.sessionId &&
  !props.session.profile.readOnly && !props.session.connection.readOnly)
const off = Events.On('database:file', event => {
  const status = event.data as DatabaseFileProgress
  if (writing.value && status?.sessionId === sessionId) progress.value = status
})
onBeforeUnmount(off)
watch(active, visible => { if (!visible) confirmed.value = false })

function setBusy(value: boolean) {
  busy.value = value
  emit('running', value)
}
function edit() {
  preview.value = undefined
  confirmed.value = false
  problem.value = ''
}
async function inspect() {
  if (busy.value || !writable.value || issue.value) return
  edit()
  const request: DatabaseMock = {
    sessionId, table: props.table, mode: mode.value, rows: rows.value, batchSize: batch.value,
    seed: Date.now(), confirmed: false, columns: mockColumns(fields.value),
  }
  setBusy(true)
  try {
    const sample = await api.DatabaseMockPreview(request)
    preview.value = { request, sample }
  } catch (error) { problem.value = errorText(error) }
  finally { setBusy(false) }
}
async function write() {
  if (!preview.value || !confirmed.value || busy.value || !writable.value || progress.value) return
  const { request } = preview.value
  if (request.mode !== mode.value) {
    edit()
    problem.value = '事务状态已变化，请重新预览'
    return
  }
  confirmed.value = false
  writing.value = true
  setBusy(true)
  problem.value = ''
  try {
    const status = await api.DatabaseMock({ ...request, confirmed: true })
    progress.value = status
    if (status.outcome !== 'none' && (request.mode === 'batch' || request.mode === 'atomic' ||
      status.inTransaction !== props.session.transaction)) emit('transaction', status.inTransaction)
  } catch (error) {
    // A lost bridge response is not proof of rollback. Do not offer a blind retry.
    progress.value = { sessionId, rows: progress.value?.rows ?? 0, elapsedMs: 0, protected: 0,
      inTransaction: props.session.transaction, status: 'failed', outcome: 'unknown', message: errorText(error) }
  } finally {
    writing.value = false
    stopping.value = false
    setBusy(false)
  }
}
async function stop() {
  if (!writing.value || stopping.value) return
  stopping.value = true
  try { await api.DatabaseStopTransfer(sessionId) }
  catch (error) { stopping.value = false; problem.value = errorText(error) }
}
function close() {
  if (busy.value) return
  if (progress.value && ['committed', 'pending', 'partial'].includes(progress.value.outcome ?? '')) emit('saved', props.table)
  emit('close')
}
</script>

<template>
  <Modal v-if="active" title="插入 Mock 数据" width="min(830px, calc(100vw - 40px))" :busy="busy" @close="close">
    <div class="db-mock-dialog">
      <div class="destination"><span>{{ session.profile.name }} · {{ scopeNames(engine, table).join(' / ') || session.profile.database }}</span>
        <strong>{{ target }}</strong></div>
      <template v-if="!preview">
        <div class="options">
          <label>总行数 <input v-model.number="rows" type="number" min="1" max="10000000" aria-label="总行数" :disabled="busy" /></label>
          <button v-for="n in [10000,1000000,2000000]" :key="n" type="button" :disabled="busy" @click="rows = n">{{ n / 10000 }} 万</button>
          <label>每批最多 <input v-model.number="batch" type="number" min="1" max="500" aria-label="每批行数" :disabled="busy" /> 行</label>
          <label v-if="policy === 'atomic'"><input v-model="byBatch" type="checkbox" :disabled="busy" />逐批提交</label>
        </div>
        <div class="scroll">
          <table>
            <thead><tr><th>目标字段</th><th>生成规则</th><th>参数</th></tr></thead>
            <tbody>
              <tr v-for="f in fields" :key="f.column.name">
                <td><b>{{ f.column.name }}</b><small>{{ previewType(f.column) }}{{ f.required ? ' · 必填' : '' }}</small></td>
                <td v-if="f.locked" colspan="2" class="muted"><LockKeyhole :size="12" /> 由数据库生成</td>
                <template v-else>
                  <td><select v-model="f.kind" :aria-label="f.column.name + ' 生成规则'" :disabled="busy" @change="f.value = ''">
                    <option v-for="(label, key) in rules" :key="key" :value="key"
                      :disabled="key === 'skip' && f.required || key === 'null' && !f.column.nullable">{{ label }}</option>
                  </select></td>
                  <td><input v-if="prompts[f.kind]" v-model="f.value" :aria-label="f.column.name + ' 参数'" :disabled="busy" :placeholder="prompts[f.kind]" /></td>
                </template>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-if="mergedChar" class="muted">此数据库可能将 CHAR 和 VARCHAR 映射为同一类型。这里显示数据库实际返回的类型和长度。</p>
        <p class="muted">{{ notes[mode] }}</p>
      </template>
      <template v-else>
        <p>计划写入 <b>{{ preview.request.rows.toLocaleString() }}</b> 行，每批最多 {{ preview.request.batchSize }} 行。{{ notes[mode] }}</p>
        <template v-if="writing || progress">
          <el-progress :percentage="Math.min(100, Math.floor((progress?.rows ?? 0) * 100 / preview.request.rows))"
            :status="writing ? undefined : progress?.status === 'completed' ? 'success' : 'exception'" />
          <p>已处理 {{ (progress?.rows ?? 0).toLocaleString() }} 行
            <span v-if="progress?.elapsedMs"> · {{ (progress.elapsedMs / 1000).toFixed(1) }} 秒 · {{ Math.round(progress.rows * 1000 / progress.elapsedMs).toLocaleString() }} 行/秒</span>
          </p>
          <strong v-if="!writing && progress" role="status">
            {{ progress.status === 'completed' ? '写入完成' : progress.status === 'cancelled' ? '写入已取消' : '写入失败' }} · {{ outcomes[progress.outcome ?? 'unknown'] }}
          </strong>
          <p v-if="!writing && progress?.message" class="problem">{{ progress.message }}</p>
        </template>
        <template v-else>
          <div class="scroll">
            <table class="sample">
              <thead><tr><th v-for="col in preview.sample.columns" :key="col">{{ col }}</th></tr></thead>
              <tbody><tr v-for="(row, i) in preview.sample.rows" :key="i">
                <td v-for="(value, j) in row" :key="j" :title="value ?? 'NULL'"><i v-if="value === null">NULL</i><template v-else>{{ value }}</template></td>
              </tr></tbody>
            </table>
          </div>
          <p class="muted">仅预览前 {{ preview.sample.rows?.length }} 行。请核对主键起始值、唯一约束和外键，避免与已有数据冲突。</p>
          <label class="confirm"><input v-model="confirmed" type="checkbox" />我已核对目标表、行数和提交方式，确认向 {{ target }} 写入模拟数据</label>
        </template>
      </template>
      <p v-if="!writable || problem || (!preview && issue)" class="problem" role="alert">{{ !writable ? '连接已改变或为只读，请重新打开' : problem || issue }}</p>
    </div>
    <template #footer>
      <el-button v-if="writing" type="danger" plain :loading="stopping" @click="stop"><Square :size="12" /> 停止写入</el-button>
      <el-button v-else-if="progress" type="primary" @click="close">完成</el-button>
      <template v-else-if="preview">
        <el-button @click="edit">返回修改</el-button>
        <el-button type="danger" :disabled="!confirmed || !writable || busy" @click="write">确认写入 {{ preview.request.rows.toLocaleString() }} 行</el-button>
      </template>
      <template v-else>
        <el-button :disabled="busy" @click="close">取消</el-button>
        <el-button type="primary" :loading="busy" :disabled="!!issue || !writable" @click="inspect">预览数据</el-button>
      </template>
    </template>
  </Modal>
</template>

<style scoped>
.db-mock-dialog { display: flex; flex-direction: column; gap: 13px; max-height: 64vh; overflow: auto; font-size: 13px; overflow-wrap: anywhere; }
.destination, .options, label { display: flex; align-items: center; gap: 7px; }
.destination, .options { flex-wrap: wrap; }
.destination { padding: 10px 12px; border-radius: 7px; background: #f3f6fb; color: #54617b; }
.destination strong { color: #2c3954; }
.options label + button { margin-left: 2px; }
.options button { background: #f4f5ff; color: var(--accent-dark); padding: 5px 7px; border: 0; border-radius: 5px; font-size: 12px; }
.options button + label, .options label + label { margin-left: 10px; }
input:not([type=checkbox]), select { padding: 6px 8px; border: 1px solid var(--line); border-radius: 5px; width: 100%; font: inherit; background: white; color: inherit; }
input[type=checkbox] { accent-color: var(--accent); margin: 0; }
.options input[type=number] { width: 102px; }
.options input[max="500"] { width: 66px; }
.scroll { border: 1px solid var(--line); border-radius: 7px; overflow: auto; min-height: 80px; max-height: 39vh; }
table { width: 100%; border-spacing: 0; font-size: 12px; text-align: left; }
th, td { padding: 7px 11px; }
th { position: sticky; top: 0; background: #f5f7fb; color: #55637d; font-weight: 600; }
tr + tr td { border-top: 1px solid #eff1f6; }
table:not(.sample) th:first-child { width: 33%; }
table:not(.sample) th:nth-child(2) { width: 30%; min-width: 168px; }
.sample td, .sample th { white-space: pre; max-width: 280px; overflow: hidden; text-overflow: ellipsis; }
small { display: block; margin-top: 2px; }
small, i, .muted { color: var(--muted); }
p { margin: 0; line-height: 1.55; }
.confirm { color: #965315; }
.problem { color: #b23753; }
</style>

<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { CopyPlus, Database, TriangleAlert } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { errorText, useStudio } from '../studio'
import { qualified, viewKind } from './dialect'
import { confirmationText, copyTarget, tableCommand, type TableOperation } from './tableActions'

const props = defineProps<{
  operation: TableOperation
  connection: string
  disabled: boolean
  run: (op: TableOperation, confirmation: string) => Promise<string>
}>()
const emit = defineEmits<{ close: []; stop: [] }>()
const studio = useStudio()
const { kind, engine, table } = props.operation
const copying = kind === 'copy'
const dropping = kind === 'drop' || kind === 'dropView'
const objectType = kind === 'dropView' ? viewKind(table) : '表'
const title = copying ? '复制表' : dropping ? '删除' + objectType + ' · DROP' : '清空表 · TRUNCATE'
const source = qualified(engine, table)
const destination = qualified(engine, copyTarget(table))
const includeRows = ref(true)
const running = ref(false)
const stopping = ref(false)
const secondStep = ref(false)
const input = ref<HTMLInputElement>()
const confirmation = ref('')
const problem = ref('')
const operation = computed(() => ({ ...props.operation, includeRows: includeRows.value }))
const preview = computed(() => {
  try { return { sql: tableCommand(operation.value), issue: '' } }
  catch (error) { return { sql: '', issue: errorText(error) } }
})
const ready = computed(() => !props.disabled && !running.value && !!preview.value.sql &&
  (copying || (secondStep.value && confirmation.value === confirmationText)))
const warning = computed(() => {
  if (kind === 'dropView') return table.type.toUpperCase() === 'MATERIALIZED VIEW'
    ? '将删除物化视图定义，已存储的结果也可能被删除。依赖此视图的查询可能失效。'
    : '将删除视图定义，保留来源表和数据。依赖此视图的查询可能失效。'
  if (dropping) return '将删除整张表及其全部数据、索引和约束，依赖此表的对象也可能受影响。'
  if (engine === 'sqlite') return 'SQLite 不支持 TRUNCATE。将用 DELETE 删除所有行，保留表结构和自增计数，可能触发删除触发器或外键级联。'
  return '将清空表内的所有数据，保留表结构。自增计数和关联分区可能受影响。'
})

function review() {
  if (copying || running.value || props.disabled || !preview.value.sql) return
  confirmation.value = ''
  secondStep.value = true
  void nextTick(() => input.value?.focus())
}
async function execute() {
  if (!ready.value) return
  running.value = true
  problem.value = ''
  try {
    const message = await props.run(operation.value, confirmation.value)
    const result = copying ? '已创建 ' + destination : (dropping ? '已删除 ' : '已清空 ') + source
    studio.tell(result + (message ? ' · ' + message : ''))
    emit('close')
  } catch (error) {
    problem.value = errorText(error) + '。请核对数据库实际状态后再操作。'
    secondStep.value = false
  } finally {
    confirmation.value = ''
    running.value = false
    stopping.value = false
  }
}
</script>

<template>
  <Modal :title="secondStep ? '再次确认 · ' + title : title" :busy="running" width="min(540px, calc(100vw - 40px))" @close="emit('close')">
    <div class="table-operation" :class="{ danger: !copying }">
      <div class="target">
        <span><Database :size="14" />{{ connection }}</span>
        <strong>{{ source }}</strong>
        <template v-if="copying"><span><CopyPlus :size="14" />副本</span><strong>{{ destination }}</strong></template>
      </div>
      <template v-if="copying">
        <label class="choice"><input v-model="includeRows" type="checkbox" :disabled="running" />同时复制数据</label>
        <p>{{ includeRows ? '将复制全部可见列和行，大表可能耗时较长并占用额外空间。' : '只创建空表。' }}同名表已存在时不会覆盖。主键、索引、默认值、注释及其他属性是否保留取决于数据库和复制语法。</p>
      </template>
      <p v-else class="risk"><TriangleAlert :size="16" />{{ warning }}此操作可能无法撤销。</p>
      <p v-if="operation.transaction" class="risk">当前已开启事务，部分数据库执行 DDL 时会隐式提交此前的操作。</p>
      <pre v-if="preview.sql" aria-label="即将执行的 SQL">{{ preview.sql }};</pre>
      <label v-if="secondStep && !running" class="verify">
        <span>请手动输入 <b>{{ confirmationText }}</b> 以{{ dropping ? '删除此' + objectType : '清空所有行' }}</span>
        <input ref="input" v-model="confirmation" autocomplete="off" spellcheck="false" aria-label="手动输入我确认"
          placeholder="我确认" @paste.prevent @drop.prevent @keydown.enter.stop />
      </label>
      <p v-if="preview.issue || problem" role="alert" class="risk">{{ preview.issue || problem }}</p>
    </div>
    <template #footer>
      <template v-if="running">
        <el-button :disabled="stopping" @click="stopping = true; emit('stop')">{{ stopping ? '正在停止…' : '停止执行' }}</el-button>
        <el-button loading>正在执行</el-button>
      </template>
      <template v-else>
        <el-button @click="emit('close')">取消</el-button>
        <el-button v-if="copying" type="primary" :disabled="!ready" @click="execute">确认复制</el-button>
        <el-button v-else-if="!secondStep" type="danger" plain :disabled="disabled || !preview.sql" @click="review">下一步</el-button>
        <el-button v-else type="danger" :disabled="!ready" @click="execute">{{ dropping ? '确认删除' + objectType : '确认清空表' }}</el-button>
      </template>
    </template>
  </Modal>
</template>

<style scoped>
.table-operation { display: grid; gap: 14px; color: #505874; font-size: 13px; overflow-wrap: anywhere; }
.target { padding: 12px; background: #f5f6fc; border-radius: 8px; display: grid; gap: 7px; }
.target span, .choice, .risk { display: flex; align-items: center; gap: 7px; }
.target span { font-size: 12px; color: var(--muted); }
.target strong { font: 600 14px Consolas, monospace; color: var(--text); user-select: text; white-space: pre-wrap; }
.target strong + span { margin-top: 6px; }
.danger .target { background: #fff4f5; }
p { line-height: 1.65; margin: 0; }
.risk { align-items: flex-start; color: #b3334c; }
.risk svg { flex: none; margin-top: 3px; }
pre { font: 12px/1.6 Consolas, monospace; margin: 0; background: #f6f7fa; padding: 11px; max-height: 140px; overflow: auto; white-space: pre-wrap; user-select: text; border-radius: 6px; }
.verify { display: grid; gap: 7px; }
.verify b { color: #b3334c; }
.verify input { height: 34px; padding: 0 10px; border: 1px solid var(--line); border-radius: 6px; outline: none; }
.verify input:focus { border-color: #d8506a; box-shadow: 0 0 0 2px #d8506a18; }
.choice input { margin: 0; accent-color: var(--accent); }
</style>

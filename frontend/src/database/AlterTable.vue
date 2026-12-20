<script setup lang="ts">
import { computed, inject, reactive, ref } from 'vue'
import {
  AlertCircle, ArrowDown, ArrowUp, Columns3, Copy, FileCode2, Info, ListTree, PencilLine, Table2, X,
} from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { qualified, quote } from './dialect'
import {
  addColumnModes, buildChangeDDL, defaultLabels as labels, dimensions, fieldTypes, indexColumnIssue, isDolphin, isOlap,
  newChange, operationIssue, setFieldType, templateNote, type ChangeKind, type ChangeTarget,
} from './tableDesigner'

const props = defineProps<{ target: ChangeTarget; selected: string[] }>()
const emit = defineEmits<{ close: []; copy: [text: string]; sql: [text: string] }>()
const databaseActive = inject('databaseActive', computed(() => true))
const engine = computed(() => props.target.engine)
const table = computed(() => qualified(engine.value, props.target.table))
const operations = [
  { id: 'add', label: '新增字段', icon: Columns3 },
  { id: 'index', label: '创建索引', icon: ListTree },
  { id: 'rename', label: '重命名字段', icon: PencilLine },
] as const
const options = computed(() => operations.map(item => ({ ...item, issue: operationIssue(props.target, item.id) })))
const change = reactive(newChange(engine.value, props.selected))
const { field, index, rename } = change
const dims = computed(() => dimensions(engine.value, field.type))
const types = computed(() => fieldTypes(engine.value))
const modes = computed(() => addColumnModes(engine.value, field))
const search = ref('')
const columns = computed(() => props.target.description?.columns ?? [])
const candidates = computed(() => columns.value.map(column => ({
  name: column.name, type: column.type, issue: indexColumnIssue(engine.value, column),
})))
const matches = computed(() => {
  const term = search.value.trim().toLowerCase()
  return candidates.value.filter(c => c.name.toLowerCase().includes(term))
})
const chosen = computed(() => new Set(index.columns))
const result = computed(() => buildChangeDDL(props.target, change, { qualified, quote }))
const ready = computed(() => !!result.value.sql && databaseActive.value)
const note = computed(() => {
  const engineNote = templateNote(engine.value)
  if (change.kind === 'index') return engineNote + (index.unique ? '唯一索引会检查已有数据是否重复。' : '') +
    '复合索引按右侧顺序创建。大表建索引可能耗时或锁表。'
  if (change.kind === 'rename') return '请先核对视图、触发器、存储过程和应用中的字段引用。'
  if (isOlap(engine.value)) return '仅在表尾新增值列。结构变更可能异步完成，请在任务结束后刷新。'
  if (engine.value === 'clickhouse') return '仅修改当前节点上的表，请核对集群范围和分布式表定义。'
  if (!field.nullable) return engineNote + '非空字段需指定默认值。执行前请核对历史数据的填充方式。'
  return engineNote + '新字段默认追加在表尾。请在执行前核对已有数据的默认值和锁表影响。'
})

function select(kind: ChangeKind) {
  if (!operationIssue(props.target, kind)) change.kind = kind
}
function setType(event: Event) {
  setFieldType(engine.value, field, (event.target as HTMLSelectElement).value)
}
function reconcile() {
  if (!modes.value.includes(field.mode)) field.mode = 'none'
}
function toggle(name: string) {
  const position = index.columns.indexOf(name)
  if (position < 0) index.columns.push(name)
  else index.columns.splice(position, 1)
}
function move(position: number, delta: number) {
  const to = position + delta
  if (to < 0 || to >= index.columns.length) return
  const [name] = index.columns.splice(position, 1)
  index.columns.splice(to, 0, name)
}
function send() {
  if (ready.value) emit('sql', result.value.sql)
}
</script>

<template>
  <Modal v-if="databaseActive" title="结构变更" width="min(720px, calc(100vw - 36px))" @close="emit('close')">
    <section class="alter" @keydown.ctrl.enter.prevent.stop @keydown.meta.enter.prevent.stop>
      <div class="context"><Table2 :size="15" /><strong :title="table">{{ table }}</strong>
        <span>{{ columns.length }} 列</span><b>{{ isDolphin(engine) ? 'B 兼容模式' : engine }}</b>
      </div>
      <div class="switch" role="group" aria-label="变更类型">
        <button v-for="item in options" :key="item.id" type="button" :disabled="!!item.issue" :title="item.issue"
          :aria-pressed="change.kind === item.id" @click="select(item.id)">
          <component :is="item.icon" :size="15" />{{ item.label }}
        </button>
      </div>
      <template v-if="change.kind === 'add'">
        <div class="row">
          <label>新字段名<input v-model="field.name" aria-label="新字段名" placeholder="输入字段名" autofocus spellcheck="false" /></label>
          <label>数据类型<select :value="field.type" aria-label="数据类型" @change="setType">
            <option v-for="type in types" :key="type">{{ type }}</option>
          </select></label>
          <label v-if="dims.max" class="size">{{ dims.scaleMax ? '精度' : '长度' }}
            <input v-model="field.size" :aria-label="dims.scaleMax ? '精度' : '长度'" inputmode="numeric" maxlength="8" />
          </label>
          <label v-if="dims.scaleMax" class="size">小数位<input v-model="field.scale" aria-label="小数位" inputmode="numeric" maxlength="3" /></label>
        </div>
        <div class="row">
          <label class="option">默认值<select v-model="field.mode" :disabled="modes.length === 1" aria-label="默认值">
            <option v-for="mode in modes" :key="mode" :value="mode">{{ labels[mode] }}</option>
          </select></label>
          <label v-if="field.mode === 'literal'">固定值<input v-model="field.value" aria-label="固定值" placeholder="无需 SQL 引号" /></label>
          <label class="check"><input v-model="field.nullable" :disabled="engine === 'hive'" type="checkbox" @change="reconcile" />允许空值</label>
        </div>
      </template>
      <template v-else-if="change.kind === 'index'">
        <div class="row">
          <label>索引名<input v-model="index.name" aria-label="索引名" placeholder="输入索引名" spellcheck="false" /></label>
          <label class="check"><input v-model="index.unique" type="checkbox" />唯一索引</label>
        </div>
        <div class="picker">
          <div>
            <div class="heading"><b>可选字段</b><input v-model="search" aria-label="搜索索引字段" placeholder="搜索字段名" type="search" /></div>
            <div class="list">
              <label v-for="column in matches" :key="column.name" :title="column.issue || column.name">
                <input type="checkbox" :disabled="!!column.issue && !chosen.has(column.name)" :checked="chosen.has(column.name)"
                  :aria-label="'索引字段 ' + column.name" @change="toggle(column.name)" />
                <span>{{ column.name }}</span><small>{{ column.type }}</small>
              </label>
              <p v-if="!matches.length">未找到字段</p>
            </div>
          </div>
          <div>
            <div class="heading"><b>索引顺序 · {{ index.columns.length }}</b>
              <button type="button" :disabled="!index.columns.length" @click="index.columns = []">清空</button>
            </div>
            <div class="list">
              <div v-for="(column, pos) in index.columns" :key="column" @keydown.alt.up.prevent="move(pos, -1)" @keydown.alt.down.prevent="move(pos, 1)">
                <small>{{ pos + 1 }}</small><span :title="column">{{ column }}</span>
                <button type="button" :disabled="pos === 0" :aria-label="'上移 ' + column" @click="move(pos, -1)"><ArrowUp :size="14" /></button>
                <button type="button" :disabled="pos === index.columns.length - 1" :aria-label="'下移 ' + column" @click="move(pos, 1)"><ArrowDown :size="14" /></button>
                <button type="button" :aria-label="'移除 ' + column" @click="toggle(column)"><X :size="14" /></button>
              </div>
              <p v-if="!index.columns.length">勾选左侧字段后可调整顺序</p>
            </div>
          </div>
        </div>
      </template>
      <div v-else class="row">
        <label>原字段<select v-model="rename.from" aria-label="原字段">
          <option disabled value="">选择字段</option>
          <option v-for="column in columns" :key="column.name" :value="column.name">{{ column.name }} · {{ column.type }}</option>
        </select></label>
        <label>新字段名<input v-model="rename.to" aria-label="新字段名" placeholder="输入新字段名" spellcheck="false" /></label>
      </div>
      <p class="note"><Info :size="14" />{{ note }}</p>
      <div class="heading"><FileCode2 :size="15" /><b>DDL 预览</b>
        <button type="button" :disabled="!ready" @click="ready && emit('copy', result.sql)"><Copy :size="14" />复制 SQL</button>
      </div>
      <pre v-if="ready" tabindex="0" class="preview" aria-label="DDL 预览"><code>{{ result.sql }}</code></pre>
      <div v-else class="issue" role="status"><AlertCircle :size="15" />{{ result.issue }}</div>
    </section>
    <template #footer>
      <div class="footer">
        <span>仅生成 SQL，需在编辑器中确认执行</span>
        <el-button @click="emit('close')">取消</el-button>
        <el-button type="primary" :disabled="!ready" @click="send"><FileCode2 :size="15" />转到查询编辑器</el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.alter {
  display: flex; flex-direction: column; gap: 13px; padding: 1px 3px; font-size: 12px;
  max-height: calc(100dvh - 170px); overflow: auto; color: var(--text); scrollbar-width: thin;
}
.alter > * { min-width: 0; flex: none; }
.context, .switch, .heading, .alter button, .row, .list > *, .note, .issue, .footer { display: flex; gap: 7px; align-items: center; }
.context { color: var(--muted); }
.context b { margin-left: auto; font-size: 11px; text-transform: uppercase; }
.context strong, .list span, .preview { font: 13px "Cascadia Mono", Consolas, monospace; }
.context strong, .list span, .list small { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; min-width: 0; color: var(--text); }
.context > :not(strong), .note svg { flex-shrink: 0; }
.alter button { height: 26px; border: none; background: none; border-radius: 5px; color: var(--accent-dark); padding: 0 7px; justify-content: center; }
.alter button:hover:not(:disabled) { background: #ece8ff; }
.alter button:disabled { opacity: .46; cursor: not-allowed; }
.switch { background: #f3f4f9; padding: 4px; border-radius: 8px; }
.switch button { flex: 1; height: 30px; color: #525e76; font-weight: 550; }
.switch button[aria-pressed=true] { color: var(--accent-dark); background: white; box-shadow: 0 1px 5px #2835561c; }
.row { gap: 10px; align-items: end; flex-wrap: wrap; }
.row label { display: flex; flex-direction: column; gap: 5px; flex: 1 1 154px; min-width: 0; color: #525c74; }
.row .size { flex: 0 1 80px; }
.row .option { flex: 0 1 174px; }
.row .check { flex: none; flex-direction: row; align-items: center; padding: 0 6px; height: 31px; }
.alter input:not([type=checkbox]), .alter select {
  width: 100%; min-width: 0; height: 31px; border: 1px solid #dce0ec; border-radius: 5px;
  background: white; padding: 0 8px; color: var(--text); outline: none; text-overflow: ellipsis;
}
.alter input:not([type=checkbox]):focus, .alter select:focus { border-color: #8676df; box-shadow: 0 0 0 2px #7160e315; }
.alter input[type=checkbox] { margin: 0; width: 14px; height: 14px; flex-shrink: 0; accent-color: var(--accent); }
.picker { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); border: 1px solid var(--line); border-radius: 7px; overflow: hidden; }
.picker > div + div { border-left: 1px solid var(--line); }
.heading b { white-space: nowrap; margin-right: auto; color: var(--text); font-size: 13px; }
.picker .heading { height: 36px; padding: 5px 9px; background: #f6f7fc; }
.picker .heading b { font-size: 12px; }
.picker .heading input:not([type=checkbox]) { width: 52%; height: 25px; }
.list { height: clamp(100px, 19dvh, 188px); overflow: auto; scrollbar-width: thin; }
.list > * { height: 30px; padding: 0 9px; gap: 5px; }
.list > :hover { background: #f8f8ff; }
.list span { margin-right: auto; font-size: 12px; }
.list button { height: 22px; width: 22px; padding: 2px; flex: none; }
.list small { color: var(--muted); max-width: 50%; }
.list p { justify-content: center; color: var(--muted); height: 100%; }
.note { color: var(--muted); line-height: 1.6; margin: 0; }
.alter > .heading { color: var(--accent-dark); margin-bottom: -8px; }
.preview, .issue { padding: 12px; border-radius: 7px; overflow-wrap: anywhere; margin: 0; }
.preview { max-height: 144px; overflow: auto; white-space: pre-wrap; line-height: 1.6; color: #383571; background: #f5f5fc; user-select: text; }
.issue { background: #fff8eb; color: #93601c; }
.footer { justify-content: flex-end; flex-wrap: wrap; gap: 9px; }
.footer span { margin-right: auto; color: var(--muted); font-size: 12px; }
.footer .ep-button { margin: 0; }
.footer svg { margin-right: 5px; }
</style>

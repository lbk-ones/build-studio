<script setup lang="ts">
import { computed, inject, reactive, ref, watch } from 'vue'
import {
  AlertCircle, ArrowDown, ArrowUp, Columns3, Copy, FileCode2, Info, ListTree, PencilLine, Table2, X,
} from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { qualified, quote } from './dialect'
import { olapIndexIssue, olapLayout, olapTypeChoices } from './olapAlter'
import {
  addColumnModes, buildChangeDDL, defaultLabels as labels, dimensions, fieldTypes, indexColumnIssue, isDolphin, isOlap,
  fieldForChange, newChange, operationIssue, setFieldType, templateNote, type ChangeKind, type ChangeTarget,
} from './tableDesigner'

const props = defineProps<{ target: ChangeTarget; selected: string[] }>()
const emit = defineEmits<{ close: []; copy: [text: string]; sql: [text: string] }>()
const databaseActive = inject('databaseActive', computed(() => true))
const engine = computed(() => props.target.engine)
const olap = computed(() => isOlap(engine.value) ? olapLayout(props.target) : undefined)
const indexType = computed(() => engine.value === 'doris' ? '倒排索引 · INVERTED' : '位图索引 · BITMAP')
const table = computed(() => qualified(engine.value, props.target.table))
const actions = [
  { label: '表属性', icon: Table2, operations: ['tableName', 'tableComment'] },
  { label: '新增字段', icon: Columns3, operations: ['add'] },
  { label: '修改字段', icon: PencilLine, operations: ['rename', 'type', 'nullable', 'default', 'comment', 'drop'] },
  { label: '创建索引', icon: ListTree, operations: ['index'] },
] as const
const operationNames: Record<ChangeKind, string> = {
  tableName: '重命名表', tableComment: '表注释', add: '新增字段', index: '创建索引',
  rename: '重命名字段', type: '数据类型', nullable: '空值约束', default: '默认值', comment: '字段注释', drop: '删除字段',
}
const options = computed(() => actions.map(({ label, icon, operations }) => {
  const items = operations.map(id => ({ id, label: operationNames[id], issue: operationIssue(props.target, id, olap.value) }))
  const available = items.find(item => !item.issue)
  return { label, icon, items, first: available?.id, issue: available ? '' : items[0].issue }
}))
const change = reactive(newChange(engine.value, props.selected))
const { field, index, rename } = change
const indexedColumn = computed({
  get: () => index.columns.length === 1 ? index.columns[0] : '',
  set: (name: string) => { index.columns = name ? [name] : [] },
})
const activeGroup = computed(() => options.value.find(group => group.items.some(item => item.id === change.kind))!)
change.tableName = props.target.table.name
change.tableComment = props.target.table.comment || ''
change.kind = (props.selected.length > 1 ? options.value[3] : props.selected.length ? options.value[2] : options.value[0]).first
  ?? options.value.find(group => group.first)?.first ?? 'add'
const dims = computed(() => dimensions(engine.value, field.type))
const editDims = computed(() => dimensions(engine.value, change.modify.type))
const types = computed(() => fieldTypes(engine.value))
const modes = computed(() => addColumnModes(engine.value, field))
const search = ref('')
const columns = computed(() => props.target.description?.columns ?? [])
const column = computed(() => columns.value.find(c => c.name === rename.from))
const original = computed(() => column.value && fieldForChange(engine.value, column.value))
const editTypes = computed(() => olap.value && original.value
  ? olapTypeChoices(engine.value, original.value.type).filter(Boolean) : types.value)
const editModes = computed(() => original.value ? addColumnModes(engine.value, original.value) : [])
watch(column, item => {
  if (!item) return
  change.modify = fieldForChange(engine.value, item)
  rename.to = item.name
  change.comment = item.comment || ''
}, { immediate: true })
const candidates = computed(() => columns.value.map(column => ({
  name: column.name, type: column.type, issue: indexColumnIssue(engine.value, column) ||
    (olap.value && olapIndexIssue(olap.value, column)),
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
  if (olap.value) {
    if (change.kind === 'index') return (engine.value === 'doris'
      ? '单列倒排索引默认不分词。请核对存储格式与历史数据的索引构建进度。'
      : '单列位图索引适合经常参与等值过滤的字段。') + (olap.value.keyIndexOnly ? '当前键模型只能选择键列。' : '')
    if (change.kind === 'rename') return (engine.value === 'doris'
      ? 'Doris 1.2 起支持字段重命名，需要启用 light_schema_change。'
      : 'StarRocks 3.3.2 起支持字段重命名。') + '请核对物化视图、其他视图与应用中的引用。'
    if (change.kind === 'type') return '仅提供整数扩宽、FLOAT 转 DOUBLE、DATE 转 DATETIME 和 VARCHAR 扩长。保留原有默认值、聚合方式和注释。'
    if (change.kind === 'nullable') return '仅支持放宽非空约束。操作可能重写数据，请在结构变更任务结束后刷新。'
  }
  if (change.kind === 'index') return engineNote + (index.unique ? '唯一索引会检查已有数据是否重复。' : '') +
    '复合索引按右侧顺序创建。大表建索引可能耗时或锁表。'
  if (change.kind === 'tableName' || change.kind === 'rename') return '请先核对视图、触发器、存储过程和应用中的引用。执行后请刷新对象浏览器。'
  if (change.kind === 'comment' || change.kind === 'tableComment') return '清空输入可移除已有注释。' +
    (engine.value === 'sqlserver' ? 'SQL Server 使用 MS_Description 扩展属性，请确认具有写入权限。' : '')
  if (change.kind === 'type') return '缩短长度、降低精度或转换类型可能丢失数据。请先核对已有值、默认值、排序规则和索引。'
  if (change.kind === 'nullable') return '改为非空前，请先处理已有的 NULL 值。'
  if (change.kind === 'default') return '仅修改后续写入的默认值。现有行保持不变。'
  if (change.kind === 'drop') return '删除字段将永久移除这一列的数据。请先备份并检查外键、视图、触发器和应用依赖。'
  if (isOlap(engine.value)) return '仅在表尾新增值列。结构变更可能异步完成，请在任务结束后刷新。'
  if (engine.value === 'clickhouse') return '仅修改当前节点上的表，请核对集群范围和分布式表定义。'
  if (!field.nullable) return engineNote + '非空字段需指定默认值。执行前请核对历史数据的填充方式。'
  return engineNote + '新字段默认追加在表尾。请在执行前核对已有数据的默认值和锁表影响。'
})

function setType(event: Event) {
  setFieldType(engine.value, change.kind === 'type' ? change.modify : field, (event.target as HTMLSelectElement).value)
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
      <p v-if="target.standardTemplate" class="note"><Info :size="14" />当前数据库使用通用 SQL 模板，请在编辑器中核对语法和版本兼容性。</p>
      <div class="switch" role="group" aria-label="变更类型">
        <button v-for="item in options" :key="item.label" type="button" :disabled="!!item.issue" :title="item.issue"
          :aria-pressed="activeGroup === item" @click="item.first && (change.kind = item.first)">
          <component :is="item.icon" :size="15" />{{ item.label }}
        </button>
      </div>
      <div v-if="activeGroup.items.length > 1" class="operations" role="group" :aria-label="activeGroup.label">
        <button v-for="item in activeGroup.items" :key="item.id" type="button" :disabled="!!item.issue" :title="item.issue"
          :aria-pressed="change.kind === item.id" :class="{ danger: item.id === 'drop' }" @click="change.kind = item.id">{{ item.label }}</button>
      </div>
      <div v-if="change.kind === 'tableName'" class="row">
        <label>原表名<input :value="target.table.name" readonly /></label>
        <label>新表名<input v-model="change.tableName" aria-label="新表名" spellcheck="false" /></label>
      </div>
      <div v-else-if="change.kind === 'tableComment'" class="row">
        <label>表注释<textarea v-model="change.tableComment" rows="3" aria-label="表注释" placeholder="输入表注释" /></label>
      </div>
      <template v-else-if="change.kind === 'add'">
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
          <template v-if="olap">
            <label>索引类型<input :value="indexType" aria-label="索引类型" readonly /></label>
            <label>索引字段<select v-model="indexedColumn" aria-label="索引字段">
              <option value="" disabled>选择单个字段</option>
              <option v-for="c in candidates" :key="c.name" :value="c.name" :disabled="!!c.issue">
                {{ c.name }} · {{ c.type }}{{ c.issue ? ' · ' + c.issue : '' }}
              </option>
            </select></label>
          </template>
          <label v-else class="check"><input v-model="index.unique" type="checkbox" />唯一索引</label>
        </div>
        <div v-if="!olap" class="picker">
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
      <template v-else>
        <div class="row">
          <label>原字段<select v-model="rename.from" aria-label="原字段">
            <option disabled value="">选择字段</option>
            <option v-for="c in columns" :key="c.name" :value="c.name">{{ c.name }} · {{ c.type }}</option>
          </select></label>
          <label v-if="change.kind === 'rename'">新字段名<input v-model="rename.to" aria-label="新字段名" placeholder="输入新字段名" spellcheck="false" /></label>
          <template v-if="column && change.kind === 'type'">
            <label>新类型<select :value="change.modify.type" aria-label="新类型" :disabled="!!olap && editTypes.length < 2" @change="setType">
              <option value="" disabled>选择字段类型</option>
              <option v-for="type in editTypes" :key="type">{{ type }}</option>
            </select></label>
            <label v-if="editDims.max && (!olap || change.modify.type === 'VARCHAR')" class="size">{{ editDims.scaleMax ? '精度' : '长度' }}
              <input v-model="change.modify.size" :aria-label="editDims.scaleMax ? '精度' : '长度'" inputmode="numeric" maxlength="8" />
            </label>
            <label v-if="editDims.scaleMax && !olap" class="size">小数位<input v-model="change.modify.scale" aria-label="小数位" inputmode="numeric" maxlength="3" /></label>
          </template>
          <label v-if="column && change.kind === 'nullable'" class="check">
            <input v-model="change.modify.nullable" type="checkbox" :disabled="!!olap && column.nullable" />允许空值
          </label>
          <template v-if="column && change.kind === 'default'">
            <label>新默认值<select v-model="change.modify.mode" aria-label="新默认值">
              <option v-for="mode in editModes" :key="mode" :value="mode">{{ mode === 'none' ? '移除默认值' : labels[mode] }}</option>
            </select></label>
            <label v-if="change.modify.mode === 'literal'">固定值<input v-model="change.modify.value" aria-label="固定值" placeholder="无需 SQL 引号" /></label>
          </template>
        </div>
        <p v-if="column" class="original">当前定义　{{ column.type }}{{ original?.size && !column.type.includes('(') ? '(' + original.size + (original.scale ? ', ' + original.scale : '') + ')' : '' }}
          · {{ column.nullable ? '允许空值' : '非空' }} · 默认值 {{ column.default || '无' }}{{ column.primaryKey ? ' · 主键' : '' }}</p>
        <div v-if="column && change.kind === 'comment'" class="row">
          <label>字段注释<textarea v-model="change.comment" rows="3" aria-label="字段注释" placeholder="输入字段注释" /></label>
        </div>
      </template>
      <p class="note" :class="{ danger: change.kind === 'drop' }"><Info :size="14" />{{ note }}</p>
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
.operations { display: flex; flex-wrap: wrap; gap: 6px; }
.operations button { color: #525e76; }
.operations button[aria-pressed=true] { background: #eeecfd; color: var(--accent-dark); }
.alter .danger { color: var(--ep-color-danger); }
.operations .danger[aria-pressed=true] { color: var(--ep-color-danger); background: #fff0f3; }
.original { color: var(--muted); overflow-wrap: anywhere; max-height: 60px; overflow: auto; line-height: 1.65; margin: 0; }
.row { gap: 10px; align-items: end; flex-wrap: wrap; }
.row label { display: flex; flex-direction: column; gap: 5px; flex: 1 1 154px; min-width: 0; color: #525c74; }
.row .size { flex: 0 1 80px; }
.row .option { flex: 0 1 174px; }
.row .check { flex: none; flex-direction: row; align-items: center; padding: 0 6px; height: 31px; }
.alter input:not([type=checkbox]), .alter select, .alter textarea {
  width: 100%; min-width: 0; height: 31px; border: 1px solid #dce0ec; border-radius: 5px;
  background: white; padding: 0 8px; color: var(--text); outline: none; text-overflow: ellipsis;
}
.alter textarea { padding-block: 7px; height: 76px; line-height: 1.55; resize: vertical; }
.alter input:not([type=checkbox]):focus, .alter select:focus, .alter textarea:focus { border-color: #8676df; box-shadow: 0 0 0 2px #7160e315; }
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

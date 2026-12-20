<script setup lang="ts">
import { computed, inject, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { AlertCircle, ArrowDown, ArrowUp, Check, Copy, CopyPlus, Database, FileCode2, Info, KeyRound, Plus, Trash2 } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { copyText, errorText } from '../studio'
import { qualified, quote } from './dialect'
import {
  buildTableDDL, canPartitionByMonth, defaultModes, dimensions, fieldTypes, isDolphin, isOlap, keyAllowed,
  defaultLabels as labels, newDesign, newField, setFieldType, templateNote, type Field,
} from './tableDesigner'

const props = defineProps<{ engine: string; catalog: string; schema: string }>()
const emit = defineEmits<{ close: []; sql: [text: string] }>()
const databaseActive = inject('databaseActive', computed(() => true))
const engine = computed(() => props.engine.toLowerCase())
const design = reactive(newDesign(engine.value))
const grid = ref<HTMLDivElement>()
const copied = ref(false)
const copyIssue = ref('')
let copyTimer: ReturnType<typeof setTimeout>
let serial = 1

const types = computed(() => fieldTypes(engine.value))
const olap = computed(() => isOlap(engine.value))
const clickhouse = computed(() => engine.value === 'clickhouse')
const hive = computed(() => engine.value === 'hive')
const keyLabel = computed(() => clickhouse.value || (olap.value && design.model === 'duplicate') ? '排序键' :
  engine.value === 'doris' ? '唯一键' : '主键')
const namespace = computed(() => [props.catalog, props.schema].filter(Boolean).join(' / ') || '默认命名空间')
const note = computed(() => templateNote(engine.value))
const keys = computed(() => design.fields.filter(field => field.key))
const months = computed(() => design.fields.filter(canPartitionByMonth))
const partitions = computed(() => design.fields.filter(field => field.type !== 'BINARY'))
watch(partitions, list => {
  if (design.partition && !list.some(f => f.id === design.partition)) design.partition = 0
})
const rows = computed(() => design.fields.map(field => ({
  field, dims: dimensions(engine.value, field.type), modes: defaultModes(engine.value, field),
  supportsKey: keyAllowed(engine.value, field.type),
})))
const sample = computed(() => !design.name)
const result = computed(() => buildTableDDL(props,
  sample.value ? { ...design, name: 'table_name' } : design, { quote, qualified }))
const ready = computed(() => !sample.value && !!result.value.sql)

watch(engine, value => Object.assign(design, newDesign(value)))
watch(() => result.value.sql, () => { copied.value = false; copyIssue.value = '' })
watch(keys, list => {
  if (design.bucketKey && !list.some(f => f.id === design.bucketKey)) design.bucketKey = 0
})
watch(months, list => {
  if (design.monthKey && !list.some(f => f.id === design.monthKey)) design.monthKey = 0
})
onBeforeUnmount(() => clearTimeout(copyTimer))

function setType(field: Field, event: Event) {
  setFieldType(engine.value, field, (event.target as HTMLSelectElement).value)
}
function reconcile(field: Field) {
  if (field.key) field.nullable = false
  if (!defaultModes(engine.value, field).includes(field.mode)) field.mode = 'none'
}
function focusName(id: number) {
  nextTick(() => {
    const input = grid.value?.querySelector<HTMLInputElement>(`input[data-field="${id}"]`)
    input?.focus()
    input?.select()
  })
}
function add(after?: number) {
  const id = ++serial
  const field = newField(engine.value, id)
  if (after == null) design.fields.push(field)
  else {
    const source = design.fields[after]
    Object.assign(field, source, { id, key: false, name: '', mode: source.mode === 'identity' ? 'none' : source.mode })
    design.fields.splice(after + 1, 0, field)
  }
  focusName(id)
}
function move(index: number, delta: number) {
  const to = index + delta
  if (to < 0 || to >= design.fields.length) return
  const [field] = design.fields.splice(index, 1)
  design.fields.splice(to, 0, field)
  focusName(field.id)
}
function remove(index: number) {
  if (design.fields.length === 1) return
  design.fields.splice(index, 1)
  focusName(design.fields[Math.min(index, design.fields.length - 1)].id)
}
async function copy() {
  if (!ready.value) return
  copyIssue.value = ''
  try {
    await copyText(result.value.sql)
    copied.value = true
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => { copied.value = false }, 1600)
  } catch (error) { copyIssue.value = errorText(error) }
}
function openEditor() {
  if (ready.value) emit('sql', result.value.sql)
}
</script>

<template>
  <Modal v-if="databaseActive" title="新建表" width="min(1020px, calc(100vw - 36px))" @close="emit('close')">
    <section class="designer" @keydown.ctrl.enter.prevent.stop @keydown.meta.enter.prevent.stop>
      <div class="target">
        <label class="table-name">表名
          <input v-model="design.name" aria-label="表名" placeholder="输入新表名称" autofocus
            autocomplete="off" spellcheck="false" @keydown.enter.prevent="focusName(design.fields[0].id)" />
        </label>
        <div class="location" :title="namespace"><Database :size="14" /><strong>{{ isDolphin(engine) ? 'B 兼容模式' : engine }}</strong><span>{{ namespace }}</span></div>
      </div>

      <div class="fields-title">
        <b>字段</b><span>{{ rows.length }} 列</span>
        <span v-if="keys.length" class="key-count"><KeyRound :size="13" />{{ keyLabel }} {{ keys.length }} 列</span>
        <span class="spacer" />
        <button class="minor add" type="button" @click="add()"><Plus :size="14" />添加字段</button>
      </div>
      <div ref="grid" class="columns">
        <table>
          <colgroup>
            <col style="width:35px" /><col style="width:19%" /><col style="width:16%" /><col style="width:116px" />
            <col style="width:50px" /><col style="width:60px" /><col /><col style="width:108px" />
          </colgroup>
          <thead><tr>
            <th class="center">#</th><th>字段名</th><th>数据类型</th><th title="定点数填写总精度和小数位数">长度 / 精度</th>
            <th class="center">可空</th><th class="center">{{ keyLabel }}</th><th>默认值</th><th class="center">操作</th>
          </tr></thead>
          <tbody>
            <tr v-for="({ field, dims, modes, supportsKey }, index) in rows" :key="field.id"
              :class="{ invalid: field.id === result.fieldId }" @keydown.alt.up.prevent="move(index, -1)"
              @keydown.alt.down.prevent="move(index, 1)">
              <td class="center ordinal">{{ index + 1 }}</td>
              <td>
                <input v-model="field.name" :data-field="field.id" :aria-label="`第 ${index+1} 列字段名`" placeholder="字段名"
                  spellcheck="false" autocomplete="off" @keydown.enter.exact.prevent="add()" />
              </td>
              <td>
                <select :value="field.type" :aria-label="`第 ${index+1} 列类型`" :title="field.type" @change="setType(field, $event)">
                  <option v-for="type in types" :key="type">{{ type }}</option>
                </select>
              </td>
              <td>
                <div v-if="dims.max" class="size">
                  <input v-model="field.size" :aria-label="`第 ${index+1} 列${dims.scaleMax ? '精度' : '长度'}`"
                    inputmode="numeric" maxlength="8" :title="`范围 1 至 ${dims.max}`" @input="reconcile(field)" />
                  <template v-if="dims.scaleMax">
                    <span>,</span>
                    <input v-model="field.scale" :aria-label="`第 ${index+1} 列小数位数`" inputmode="numeric" maxlength="3"
                      title="小数位数" @input="reconcile(field)" />
                  </template>
                </div>
                <span v-else class="empty">—</span>
              </td>
              <td class="center">
                <input v-model="field.nullable" type="checkbox" :disabled="field.key || hive" :aria-label="`第 ${index+1} 列允许空值`" @change="reconcile(field)" />
              </td>
              <td class="center">
                <input v-model="field.key" type="checkbox" :disabled="!supportsKey" :aria-label="`第 ${index+1} 列${keyLabel}`"
                  :title="supportsKey ? '可选多列，顺序与字段顺序一致' : '此类型暂不支持作为键列'" @change="reconcile(field)" />
              </td>
              <td>
                <div class="default">
                  <select v-model="field.mode" :aria-label="`第 ${index+1} 列默认值方式`" :disabled="modes.length === 1">
                    <option v-for="mode in modes" :key="mode" :value="mode">{{ labels[mode] }}</option>
                  </select>
                  <input v-if="field.mode === 'literal'" v-model="field.value" :aria-label="`第 ${index+1} 列固定值`"
                    placeholder="无需引号" autocomplete="off" spellcheck="false" />
                </div>
              </td>
              <td>
                <div class="actions">
                  <button type="button" :disabled="!index" title="上移 Alt + ↑" :aria-label="`上移第 ${index+1} 列`" @click="move(index,-1)"><ArrowUp :size="14" /></button>
                  <button type="button" :disabled="index === rows.length - 1" title="下移 Alt + ↓" :aria-label="`下移第 ${index+1} 列`" @click="move(index,1)"><ArrowDown :size="14" /></button>
                  <button type="button" title="复制字段设置" :aria-label="`复制第 ${index+1} 列设置`" @click="add(index)"><CopyPlus :size="14" /></button>
                  <button type="button" class="remove" :disabled="rows.length === 1" title="删除字段" :aria-label="`删除第 ${index+1} 列`" @click="remove(index)"><Trash2 :size="14" /></button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <template v-if="olap">
        <div class="storage">
          <label>表模型<select v-model="design.model" aria-label="表模型">
            <option value="primary">{{ engine === 'doris' ? '唯一键 UNIQUE' : '主键 PRIMARY' }}</option>
            <option value="duplicate">明细 DUPLICATE</option>
          </select></label>
          <label>哈希分桶<select v-model="design.bucketKey" aria-label="分桶键">
            <option :value="0">首个键列</option>
            <option v-for="field in keys" :key="field.id" :value="field.id">{{ field.name }}</option>
          </select></label>
          <label>分桶数<input v-model="design.buckets" inputmode="numeric" maxlength="4" aria-label="分桶数" /></label>
          <label>副本数<select v-model="design.replicas" aria-label="副本数">
            <option value="">集群默认</option>
            <option v-for="n in [1, 2, 3, 4, 5]" :key="n" :value="String(n)">{{ n }}</option>
          </select></label>
        </div>
        <p class="help"><Info :size="14" />键列需排在最前面，分桶键须属于键列。
          {{ design.model === 'duplicate' ? '明细模型保留重复行。' : '同键写入会更新已有行。' }}
          {{ design.replicas === '1' ? '单副本不提供冗余。' : '副本数不能超过可用节点数。' }}
        </p>
      </template>
      <template v-else-if="hive">
        <div class="storage">
          <label>存储格式<select v-model="design.storage" aria-label="Hive 存储格式">
            <option>ORC</option><option>PARQUET</option><option>TEXTFILE</option>
          </select></label>
          <label>分区列<select v-model="design.partition" aria-label="Hive 分区列">
            <option :value="0">不分区</option>
            <option v-for="field in partitions" :key="field.id" :value="field.id">{{ field.name }}</option>
          </select></label>
        </div>
        <p class="help"><Info :size="14" />{{ note }}{{ design.partition ? '分区列单独声明在 PARTITIONED BY 中。' : '' }}</p>
      </template>
      <template v-else-if="clickhouse">
        <div class="storage click-options">
          <b>MergeTree</b>
          <label>按月分区<select v-model="design.monthKey" aria-label="按月分区字段">
            <option :value="0">不分区</option>
            <option v-for="field in months" :key="field.id" :value="field.id">{{ field.name }}</option>
          </select></label>
          <span>可选非空 Date 或 DateTime 字段</span>
        </div>
        <p class="help"><Info :size="14" />排序键不保证行唯一。{{ keys.length ? '多列按字段顺序排序。' : '未勾选排序键，将使用 ORDER BY tuple()。' }}</p>
      </template>
      <p v-else-if="note" class="help"><Info :size="14" />{{ note }}</p>

      <div class="preview-heading">
        <FileCode2 :size="15" /><b>DDL 预览</b>
        <span>{{ sample ? '示例 · 请填写表名' : note ? '模板' : '' }}</span>
        <span class="spacer" />
        <button type="button" class="minor" :disabled="!ready" @click="copy">
          <Check v-if="copied" :size="14" /><Copy v-else :size="14" />{{ copied ? '已复制' : '复制 SQL' }}
        </button>
      </div>
      <pre v-if="result.sql" class="preview" tabindex="0" aria-label="DDL 预览"><code>{{ result.sql }}</code></pre>
      <div v-if="result.issue || copyIssue" role="alert" class="issue">
        <AlertCircle :size="15" />{{ result.issue || copyIssue }}
      </div>
    </section>
    <template #footer>
      <div class="footer">
        <span>仅生成 SQL，需在编辑器中确认执行</span>
        <el-button @click="emit('close')">取消</el-button>
        <el-button type="primary" :disabled="!ready" @click="openEditor">
          <FileCode2 :size="15" />转到查询编辑器
        </el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.designer {
  display: flex; flex-direction: column; gap: 10px; overflow: auto; max-height: min(72dvh, calc(100dvh - 168px));
  color: var(--text); font-size: 12px; padding: 2px 3px; scrollbar-width: thin;
}
.designer > * { flex: none; min-width: 0; }
.target, .location, .fields-title, .key-count, .preview-heading, .footer, .storage, .actions,
.size, .default, .help, .issue, .minor, .designer label { display: flex; align-items: center; gap: 7px; }
.spacer { flex: 1; }
.table-name { white-space: nowrap; font-weight: 600; font-size: 13px; flex: 1; min-width: 160px; max-width: 470px; }
.location, .fields-title, .preview-heading, .storage, .ordinal, .footer span, .help { color: var(--muted); }
.location { min-width: 0; margin-left: auto; }
.location strong { text-transform: uppercase; font-size: 11px; letter-spacing: .03em; }
.location span { white-space: nowrap; text-overflow: ellipsis; overflow: hidden; }
.designer input:not([type=checkbox]), .designer select {
  border: 1px solid #dce0ec; border-radius: 5px; min-width: 0; height: 29px; padding: 0 7px;
  width: 100%; background: #fff; color: var(--text); outline: none; font-weight: 400;
}
.designer .table-name input:not([type=checkbox]) { height: 33px; padding-inline: 10px; }
.designer input::placeholder { color: #9199ac; }
.designer select { padding-right: 3px; text-overflow: ellipsis; }
.designer input:not([type=checkbox]):focus, .designer select:focus { border-color: #8676df; box-shadow: 0 0 0 2px #7160e315; }
.designer input[type=checkbox] { accent-color: var(--accent); width: 14px; height: 14px; margin: 0; vertical-align: middle; cursor: pointer; }
.designer :disabled { cursor: default !important; opacity: .46; }
.fields-title, .preview-heading { gap: 8px; margin-bottom: -4px; }
.fields-title b, .preview-heading b, .storage b { font-size: 13px; color: var(--text); }
.key-count { gap: 4px; color: var(--accent-dark); }
.designer button {
  display: inline-flex; justify-content: center; align-items: center; color: #5f6881; height: 25px;
  background: transparent; border: 0; border-radius: 5px; padding: 0 4px;
}
.designer button.minor { color: var(--accent-dark); font-weight: 600; padding: 0 7px; gap: 5px; }
.designer button.add { background: #f0edff; height: 27px; padding: 0 10px; }
.designer button:hover:not(:disabled) { color: var(--accent-dark); background: #ebe7ff; }
.designer button.remove:hover:not(:disabled) { color: #b12742; background: #ffebed; }
.columns { border: 1px solid #dde1ee; border-radius: 7px; max-height: clamp(146px, 30dvh, 365px); overflow: auto; scrollbar-width: thin; }
table { table-layout: fixed; border-collapse: separate; border-spacing: 0; min-width: 840px; width: 100%; text-align: left; }
th { position: sticky; top: 0; z-index: 1; padding: 7px 6px; background: #f5f6fa; color: #58637b; font-weight: 550; white-space: nowrap; }
td { padding: 5px 4px; border-top: 1px solid var(--line); }
tr:focus-within td { background: #f8f8ff; }
tr.invalid td { background: #fff1f0; }
.center { text-align: center; }
.ordinal { font-variant-numeric: tabular-nums; }
.empty { display: block; text-align: center; color: #afb5c5; }
.size, .default { gap: 4px; }
.size input { text-align: center; }
.default select:not(:only-child) { width: 74px; flex-shrink: 0; }
.actions { justify-content: center; gap: 2px; }
.storage { font-size: 12px; flex-wrap: wrap; gap: 8px 16px; margin-top: 3px; }
.storage label { white-space: nowrap; }
.designer .storage select { width: auto; max-width: 156px; }
.designer .storage input:not([type=checkbox]) { width: 55px; text-align: center; }
.help { line-height: 1.55; font-size: 12px; }
.help svg, .location svg, .issue svg { flex-shrink: 0; }
.preview { background: #f6f7fc; border: 1px solid var(--line); border-radius: 7px; color: #363d61; margin: 0;
  padding: 11px 13px; line-height: 1.6; max-height: clamp(112px, 23dvh, 220px); overflow: auto; user-select: text; scrollbar-width: thin; }
.issue { background: #fff0f1; border: 1px solid #ffd6da; color: #a1203a; padding: 11px 12px; border-radius: 7px; }
.footer { gap: 9px; justify-content: flex-end; flex-wrap: wrap; }
.footer span { margin-right: auto; font-size: 12px; text-align: left; }
.footer .ep-button { margin: 0; }
.footer svg { margin-right: 5px; }
@media (max-width: 680px) {
  .target { align-items: stretch; flex-direction: column-reverse; }
  .location { margin-left: 0; }
  .footer span { flex-basis: 100%; }
}
</style>

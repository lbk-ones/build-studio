<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { LoaderCircle } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { copyText, errorText, useStudio } from '../studio'
import type { DBObject, Request, Response } from './api'
import { scopeNames } from './dialect'
import { completeColumns, objectRequest, type Session } from './workspace'
import { changeIssue, isOlap, needsStandardTemplate, type ChangeTarget } from './tableDesigner'
import type { TableAction, TableOperation } from './tableActions'
import AlterTable from './AlterTable.vue'
import ViewDDL from './ViewDDL.vue'
import TableOperationDialog from './TableOperationDialog.vue'

const props = defineProps<{
  kind: TableAction
  table: DBObject
  selected: string[]
  session: Session
  engine: string
  busy: boolean
  request: (req: Request) => Promise<Response>
  run: (op: TableOperation, confirmation: string) => Promise<string>
}>()
const emit = defineEmits<{ close: []; sql: [sql: string]; stop: [] }>()
const studio = useStudio()
const { table, engine, kind } = props
const { catalog, schema, sessionId, version } = props.session.connection
const connectionName = [props.session.profile.name, scopeNames(engine, table).join(' / ') || catalog || props.session.profile.database].filter(Boolean).join(' · ')
const operation: TableOperation | undefined = kind === 'view' || kind === 'alter' ? undefined : {
  table, kind, sessionId, catalog, schema, engine, transaction: props.session.transaction, includeRows: true,
}
const description = shallowRef<Response>()
const ddl = shallowRef<Response>()
const problem = ref('')
const readOnly = computed(() => props.session.profile.readOnly || props.session.connection.readOnly)
const target = computed<ChangeTarget>(() => ({
  table, engine, version, standardTemplate: needsStandardTemplate(engine), description: description.value, ddl: ddl.value,
  readOnly: readOnly.value, busy: props.busy,
}))
let disposed = false
onBeforeUnmount(() => { disposed = true })

async function load() {
  if (operation) return
  problem.value = ''
  try {
    const info = await props.request({ action: 'describe', ...objectRequest(table) })
    if (disposed) return
    if (!completeColumns(info)) throw new Error('列定义不完整，请检查表结构和字段访问权限')
    if (kind === 'alter') {
      if (isOlap(engine) || ['mysql', 'mariadb', 'tidb', 'oceanbase'].includes(engine)) {
        // Optional for engines that need the full current definition for MODIFY.
        try { ddl.value = await props.request({ action: 'ddl', ...objectRequest(table) }) }
        catch { /* Operations requiring native DDL check its availability separately. */ }
      }
      const issue = changeIssue({ ...target.value, description: info, busy: false })
      if (issue) throw new Error(issue)
    }
    description.value = info
  } catch (error) { problem.value = errorText(error) }
}
async function copy(sql: string) {
  try { await copyText(sql); studio.tell('已复制到剪贴板') }
  catch (error) { studio.tell(errorText(error)) }
}
function edit(sql: string) {
  emit('close')
  emit('sql', sql)
}
onMounted(load)
</script>

<template>
  <TableOperationDialog v-if="operation" :operation="operation" :connection="connectionName" :disabled="busy || readOnly"
    :run="run" @close="emit('close')" @stop="emit('stop')" />
  <Modal v-else-if="!description" :title="kind === 'view' ? '转为视图' : '结构变更'" @close="emit('close')">
    <p v-if="problem" class="db-warning" role="alert">{{ problem }}</p>
    <p v-else class="loading" role="status"><LoaderCircle class="db-spin" :size="15" />正在读取「{{ table.name }}」的结构…</p>
    <template v-if="problem" #footer>
      <el-button @click="emit('close')">关闭</el-button>
      <el-button type="primary" :disabled="busy" @click="load">重新读取</el-button>
    </template>
  </Modal>
  <ViewDDL v-else-if="kind === 'view'" :table="table" :engine="engine" :catalog="catalog" :columns="description.columns" :notice="description.message"
    @sql="edit" @close="emit('close')" />
  <AlterTable v-else :target="target" :selected="selected" @sql="edit" @copy="copy" @close="emit('close')" />
</template>

<style scoped>
.loading { display: flex; align-items: center; gap: 8px; overflow-wrap: anywhere; }
</style>

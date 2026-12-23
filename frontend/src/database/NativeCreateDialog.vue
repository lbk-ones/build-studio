<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowUpRight, ChevronRight, Database, FileCode2 } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { errorText, useStudio } from '../studio'
import { nativeCreateCommand, type NativeCreate, type NativeCreateTarget } from './nativeCreate'

const props = defineProps<{
  target: NativeCreateTarget
  connection: string
  disabled: boolean
  run: (op: NativeCreate) => Promise<void>
}>()
const emit = defineEmits<{ close: [], editor: [command: string], created: [name: string] }>()
const studio = useStudio()
const index = props.target.engine === 'elasticsearch'
const object = index ? '索引' : '集合'
const name = ref('')
const shards = ref('')
const replicas = ref('')
const options = ref('')
const running = ref(false)
const problem = ref('')
const example = index ? { properties: { title: { type: 'text' }, created_at: { type: 'date' } } }
  : { validator: { title: { $type: 'string' } }, validationAction: 'error' }
const operation = computed(() => ({
  ...props.target, name: name.value, options: options.value, shards: shards.value, replicas: replicas.value,
}))
const preview = computed(() => {
  try { return { sql: nativeCreateCommand(operation.value), issue: '' } }
  catch (error) { return { sql: '', issue: errorText(error) } }
})
const ready = computed(() => !!preview.value.sql && !props.disabled && !running.value)
watch(operation, () => { problem.value = '' })
async function create() {
  if (!ready.value) return
  const op = operation.value
  running.value = true
  problem.value = ''
  try {
    await props.run(op)
    studio.tell('已创建' + object + '「' + op.name + '」')
    emit('created', op.name)
  } catch (error) {
    problem.value = errorText(error)
  } finally {
    running.value = false
  }
}
</script>

<template>
  <Modal :title="'创建' + object" :busy="running" width="min(560px, calc(100vw - 40px))" @close="emit('close')">
    <div class="native-create">
      <div class="destination">
        <Database :size="15" /><b class="truncate" :title="connection">{{ connection }}</b>
        <template v-if="target.catalog"><ChevronRight :size="13" /><strong class="truncate" :title="target.catalog">{{ target.catalog }}</strong></template>
      </div>
      <label>{{ object }}名称
        <input v-model="name" :aria-label="object + '名称'" :disabled="running" autocomplete="off" spellcheck="false"
          :placeholder="index ? '例如 orders-2026' : '例如 orders'" autofocus />
      </label>
      <div v-if="index" class="counts">
        <label>主分片数<input v-model="shards" aria-label="主分片数" :disabled="running" inputmode="numeric" placeholder="使用集群默认值" /></label>
        <label>每个主分片的副本数<input v-model="replicas" aria-label="副本数" :disabled="running" inputmode="numeric" placeholder="使用集群默认值" /></label>
      </div>
      <div class="options">
        <div class="row">
          <span>{{ index ? '字段映射 mappings' : '集合选项' }} <small>可选 · JSON</small></span>
          <button type="button" :disabled="running || !!options.trim()" @click="options = JSON.stringify(example, null, 2)">填入示例</button>
        </div>
        <textarea v-model="options" rows="4" :aria-label="index ? '字段映射' : '集合选项'" :disabled="running" spellcheck="false"
          :placeholder="index ? '留空使用动态映射，可填写 properties 等字段。' : '留空创建普通集合，可填写 validator、collation 等选项。'" />
      </div>
      <div v-if="preview.sql" class="preview"><div class="row"><FileCode2 :size="14" />命令预览</div>
        <pre>{{ preview.sql }}</pre>
      </div>
      <p v-if="problem || (name && preview.issue)" role="alert">{{ problem || preview.issue }}</p>
    </div>
    <template #footer>
      <el-button :disabled="running" @click="emit('close')">取消</el-button>
      <el-button :disabled="!ready" @click="ready && emit('editor', preview.sql)"><ArrowUpRight :size="14" />转到编辑器</el-button>
      <el-button type="primary" :disabled="!ready" :loading="running" @click="create">确认创建</el-button>
    </template>
  </Modal>
</template>

<style scoped>
.native-create { display: grid; gap: 14px; font-size: 13px; color: #454b68; max-height: 65vh; overflow: auto; }
.destination, .row { display: flex; align-items: center; gap: 7px; min-width: 0; }
.destination { padding: 10px 12px; border-radius: 7px; background: #f3f5fb; color: #525b78; }
.destination svg { flex: none; color: #8376cf; }
.destination strong, button { color: var(--accent-dark); }
.counts { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
label, .options { display: grid; gap: 6px; min-width: 0; }
input, textarea { box-sizing: border-box; width: 100%; padding: 8px 10px; border-radius: 6px; border: 1px solid var(--line); color: inherit; font: inherit; outline: none; }
textarea, pre { font: 12px/1.6 Consolas, monospace; }
textarea { resize: vertical; min-height: 64px; }
input:focus, textarea:focus { border-color: #8676df; box-shadow: inset 0 0 0 1px #7160e322; }
button { margin-left: auto; font-size: 12px; background: transparent; border: 0; }
button:disabled, small { color: var(--muted); }
.preview { min-width: 0; padding: 10px 12px; border-radius: 7px; background: #f7f8fc; }
.preview .row { font-size: 12px; color: var(--muted); }
pre { margin: 6px 0 0; max-height: 144px; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; }
p { margin: 0; color: #b23753; white-space: pre-wrap; overflow-wrap: anywhere; }
</style>

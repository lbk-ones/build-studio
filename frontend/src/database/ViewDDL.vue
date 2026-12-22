<script setup lang="ts">
import { computed, inject, ref, watch } from 'vue'
import { Check, Copy, FileCode2, Table2 } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { copyText, errorText } from '../studio'
import type { Column, DBObject } from './api'
import { qualified } from './dialect'
import { buildViewDDL, defaultViewName } from './viewDDL'

const props = defineProps<{ engine: string; table: DBObject; columns: Column[]; catalog?: string; notice?: string }>()
const emit = defineEmits<{ close: []; sql: [text: string] }>()
const databaseActive = inject('databaseActive', computed(() => true))
const source = computed(() => qualified(props.engine, props.table))
const name = ref(defaultViewName(props.engine, props.table.name))
const nativeComments = ref(true)
const result = computed(() => buildViewDDL(props.engine, props.table, props.columns, name.value, nativeComments.value))
const copied = ref(false)
const copyIssue = ref('')
const otherDatabase = computed(() => props.engine === 'sqlserver' && props.table.catalog &&
  props.table.catalog !== props.catalog)

watch(source, () => { name.value = defaultViewName(props.engine, props.table.name) })
watch(() => result.value.sql, () => { copied.value = false; copyIssue.value = '' })

async function copy() {
  const { sql } = result.value
  if (!sql) return
  copyIssue.value = ''
  try {
    await copyText(sql)
    copied.value = result.value.sql === sql
  } catch (error) { copyIssue.value = errorText(error) }
}
function openEditor() {
  if (!result.value.sql) return
  emit('sql', result.value.sql)
}
</script>

<template>
  <Modal v-if="databaseActive" title="转为视图" wide @close="emit('close')">
    <section class="view-ddl" @keydown.ctrl.enter.prevent.stop @keydown.meta.enter.prevent.stop>
      <div class="source">
        <Table2 :size="15" />源表 <strong :title="source">{{ source }}</strong>
        <span>{{ columns.length }} 列</span>
      </div>
      <label class="view-name">视图名
        <input v-model="name" aria-label="视图名" autocomplete="off" spellcheck="false" placeholder="输入视图名，无需引号" />
      </label>
      <p v-if="otherDatabase" class="warning" role="status">
        执行前请切换到目标数据库「{{ table.catalog }}」。脚本不会自动切换数据库。
      </p>
      <p v-if="notice" class="warning" role="status">{{ notice }}</p>
      <div class="heading">
        <b>DDL 预览</b>
        <label v-if="result.comments"><input v-model="nativeComments" type="checkbox" />附加 COMMENT ON 语句</label>
      </div>
      <pre v-if="result.sql" tabindex="0" aria-label="视图 DDL 预览"><code>{{ result.sql }}</code></pre>
      <p v-if="result.issue || copyIssue" class="issue" role="alert">{{ result.issue || copyIssue }}</p>
      <p>模板使用 NULL 占位，默认返回零行。请在编辑器中补充取值和数据来源，并调整筛选条件。</p>
    </section>
    <template #footer>
      <div class="view-actions">
        <el-button @click="emit('close')">关闭</el-button>
        <el-button :disabled="!result.sql" @click="openEditor"><FileCode2 :size="15" />转到查询编辑器</el-button>
        <el-button type="primary" :disabled="!result.sql" @click="copy">
          <Check v-if="copied" :size="15" /><Copy v-else :size="15" />{{ copied ? '已复制' : '复制 DDL' }}
        </el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.view-ddl { display: grid; gap: 12px; grid-template-columns: minmax(0, 1fr); font-size: 13px; }
.source, .view-name, .heading, .heading label, .view-actions { display: flex; align-items: center; gap: 8px; }
.source, .heading label, p { font-size: 12px; color: var(--muted); }
.source strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--text); }
.source span { flex: none; }
.view-name { font-weight: 600; }
.view-name input {
  flex: 1; min-width: 0; height: 32px; padding: 0 10px; color: var(--text); font-size: 13px;
  background: white; border: 1px solid var(--line); border-radius: 6px;
}
.view-name input:focus { border-color: var(--accent); box-shadow: 0 0 0 3px #6f5be918; outline: none; }
.heading { justify-content: space-between; }
.heading label { cursor: pointer; gap: 4px; }
.heading input { margin: 0; accent-color: var(--accent); }
pre {
  margin: -4px 0 0; padding: 12px 14px; min-height: 90px; max-height: min(42dvh, max(100px, 100dvh - 380px)); overflow: auto; user-select: text;
  background: #f7f8fd; border: 1px solid var(--line); border-radius: 8px; color: #393e60;
}
code { font: 12px/1.7 'Cascadia Mono', Consolas, 'Microsoft YaHei', monospace; }
p { margin: 0; line-height: 1.6; overflow-wrap: anywhere; }
.warning { color: #915815; }
.issue { color: var(--ep-color-danger); }
.view-actions { justify-content: flex-end; flex-wrap: wrap; }
.view-actions :deep(button) { margin: 0; }
.view-actions :deep(svg) { margin-right: 5px; }
</style>

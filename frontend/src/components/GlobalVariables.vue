<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, ref } from 'vue'
import { Copy, Plus, Search, Trash2 } from 'lucide-vue-next'
import Modal from './Modal.vue'
import { api, errorText, useStudio, type GlobalVariable } from '../studio'
import { variableValueTypes } from '../variableValueTypes'

const VariableValueEditor = defineAsyncComponent(() => import('./VariableValueEditor.vue'))
const emit = defineEmits<{ copy: [value: string] }>()
const store = useStudio()
const items = ref<GlobalVariable[]>([])
const query = ref('')
const typeQuery = ref('')
const loading = ref(true)
const loadError = ref('')
const draft = ref<GlobalVariable>()
const removal = ref<GlobalVariable>()
const busy = ref(false)
const problem = ref('')

function reference(name: string) {
  return '${vars.' + name + '}'
}

function valuePreview(value: string) {
  const newline = value.search(/[\r\n]/)
  return newline < 0 ? value : value.slice(0, newline) + ' …'
}

const visibleItems = computed(() => {
  const search = query.value.trim().toLowerCase()
  return items.value.filter(item => reference(item.name).toLowerCase().includes(search) ||
    item.value.toLowerCase().includes(search))
})
const visibleValueTypes = computed(() => {
  const search = typeQuery.value.trim().toLowerCase()
  return variableValueTypes.filter(type => type.search.includes(search))
})

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    items.value = await api.GlobalVariables() ?? []
  } catch (reason) {
    loadError.value = errorText(reason)
  } finally {
    loading.value = false
  }
}
onMounted(load)

function edit(id?: string) {
  const item = items.value.find(entry => entry.id === id)
  problem.value = ''
  typeQuery.value = ''
  draft.value = item ? { ...item } : { id: '', name: '', value: '', valueType: 'text', builtin: false }
}

function askRemoval(id: string) {
  problem.value = ''
  removal.value = items.value.find(entry => entry.id === id && !entry.builtin)
}

async function save() {
  const item = draft.value
  if (!item || busy.value) return
  problem.value = ''
  busy.value = true
  try {
    const saved = await api.SaveGlobalVariable(item)
    if (item.id) {
      items.value = items.value.map(entry => entry.id === saved.id ? saved : entry)
    } else {
      items.value.push(saved)
      query.value = ''
    }
    draft.value = undefined
    store.tell('变量已保存')
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}

async function remove() {
  const item = removal.value
  if (!item || busy.value) return
  problem.value = ''
  busy.value = true
  try {
    await api.DeleteGlobalVariable(item.id)
    items.value = items.value.filter(entry => entry.id !== item.id)
    removal.value = undefined
    store.tell('变量已删除')
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="collection" aria-label="自定义变量">
    <div class="variable-toolbar">
      <el-input v-model="query" class="search-box" clearable aria-label="搜索变量" placeholder="搜索变量名称或值">
        <template #prefix><Search :size="16" /></template>
      </el-input>
      <el-button type="primary" :disabled="loading || !!loadError" @click="edit()"><Plus :size="16" />新增变量</el-button>
    </div>
    <p class="muted variable-help">默认部署变量以 <code>_</code> 结尾，例如 <code>${vars.deploy.java_}</code>。打开变量可编辑脚本。</p>
    <div v-if="loadError" class="inline-error" role="alert">{{ loadError }}<el-button text type="primary" @click="load">重试</el-button></div>
    <div v-else-if="loading" class="card empty-state compact">正在加载变量…</div>
    <div v-else class="card">
      <el-table :data="visibleItems" row-key="id" class="studio-table" :empty-text="items.length ? '未找到匹配的变量' : '暂无自定义变量'">
        <el-table-column label="引用语法" min-width="190" show-overflow-tooltip>
          <template #default="{ row }"><code>{{ reference(row.name) }}</code></template>
        </el-table-column>
        <el-table-column label="变量值" min-width="210" show-overflow-tooltip>
          <template #default="{ row }"><code v-if="row.value" class="variable-value">{{ valuePreview(row.value) }}</code><span v-else class="muted">空字符串</span></template>
        </el-table-column>
        <el-table-column label="操作" width="170">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button text class="icon-button" :title="'复制 ' + reference(row.name)" :aria-label="'复制 ' + reference(row.name)" @click="emit('copy', reference(row.name))"><Copy :size="16" /></el-button>
              <el-button text type="primary" :aria-label="'编辑 ' + row.name" @click="edit(row.id)">编辑</el-button>
              <el-button v-if="!row.builtin" text type="danger" class="icon-button" :aria-label="'删除 ' + row.name" title="删除变量" @click="askRemoval(row.id)"><Trash2 :size="16" /></el-button>
            </div>
          </template>
        </el-table-column>
      </el-table>
    </div>
  </section>

  <Modal v-if="draft" :title="draft.id ? '编辑变量' : '新增变量'" :busy="busy" width="min(800px, calc(100vw - 40px))" @close="draft = undefined">
    <el-form id="global-variable-form" :disabled="busy" label-position="top" class="form-stack" @submit.prevent="save">
      <div class="form-grid">
        <el-form-item label="变量名称">
          <el-input v-model="draft.name" :readonly="draft.builtin" placeholder="例如 release.name" />
          <small v-if="draft.name.trim()">引用语法 <code>{{ reference(draft.name.trim()) }}</code></small>
        </el-form-item>
        <el-form-item label="变量值类型">
          <el-select v-model="draft.valueType" aria-label="变量值类型" placeholder="搜索语言" filterable
            :filter-method="query => { typeQuery = query }" no-match-text="没有匹配的语言"
            @visible-change="open => { if (!open) typeQuery = '' }">
            <el-option v-for="type in visibleValueTypes" :key="type.id" :label="type.label" :value="type.id" />
          </el-select>
        </el-form-item>
      </div>
      <el-form-item label="变量值" for="global-variable-value">
        <VariableValueEditor v-model="draft.value" :value-type="draft.valueType" :disabled="busy" />
        <small>可填写固定文本或其他引用，预览时展开。</small>
      </el-form-item>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    </el-form>
    <template #footer>
      <div class="row-actions dialog-footer-actions">
        <el-button :disabled="busy" @click="draft = undefined">取消</el-button>
        <el-button type="primary" native-type="submit" form="global-variable-form" :loading="busy">保存变量</el-button>
      </div>
    </template>
  </Modal>
  <Modal v-if="removal" title="删除变量" :busy="busy" @close="removal = undefined">
    <p>删除 <code>{{ reference(removal.name) }}</code>？仍在使用此引用的配置会在预览时提示变量缺失。</p>
    <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    <template #footer>
      <div class="row-actions dialog-footer-actions">
        <el-button :disabled="busy" @click="removal = undefined">取消</el-button>
        <el-button type="danger" :loading="busy" @click="remove">确认删除</el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.variable-toolbar { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.variable-help { font-size: 12px; }
.variable-value { white-space: pre; }
</style>

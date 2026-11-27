<script setup lang="ts">
import { computed, ref } from 'vue'
import { Plus, Search } from 'lucide-vue-next'
import Modal from './Modal.vue'
import PipelineTagBadge from './PipelineTagBadge.vue'
import { api, defaultTagID, errorText, type PipelineTag } from '../studio'

const props = defineProps<{ tags: PipelineTag[] }>()
const emit = defineEmits<{ close: []; changed: [tags: PipelineTag[]] }>()
const query = ref('')
const draft = ref<PipelineTag>()
const removal = ref<PipelineTag>()
const busy = ref(false)
const problem = ref('')
const visibleTags = computed(() => {
  const search = query.value.trim().toLowerCase()
  return props.tags.filter(tag => tag.name.toLowerCase().includes(search) || tag.code.includes(search))
})

function edit(tag?: PipelineTag) {
  removal.value = undefined
  problem.value = ''
  draft.value = tag ? { ...tag } : { id: '', name: '', code: '' }
}

function askRemoval(tag: PipelineTag) {
  draft.value = undefined
  problem.value = ''
  removal.value = tag
}

async function save() {
  if (!draft.value || busy.value) return
  problem.value = ''
  busy.value = true
  try {
    const saved = await api.SavePipelineTag(draft.value)
    emit('changed', draft.value.id ? props.tags.map(tag => tag.id === saved.id ? saved : tag) : [...props.tags, saved])
    if (!draft.value.id) query.value = ''
    draft.value = undefined
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}

async function remove() {
  if (!removal.value || busy.value) return
  const id = removal.value.id
  problem.value = ''
  busy.value = true
  try {
    await api.DeletePipelineTag(id)
    emit('changed', props.tags.filter(tag => tag.id !== id))
    removal.value = undefined
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal title="标签维护" wide :busy="busy" @close="emit('close')">
    <div class="form-stack">
      <div class="row-actions">
        <el-input v-model="query" aria-label="搜索标签" placeholder="搜索名称或标识"><template #prefix><Search :size="16" /></template></el-input>
        <el-button type="primary" :disabled="busy" @click="edit()"><Plus :size="16" />新增标签</el-button>
      </div>
      <p v-if="!visibleTags.length" class="muted">未找到标签</p>
      <ul v-else class="tag-list">
        <li v-for="tag in visibleTags" :key="tag.id">
          <div class="row-actions"><PipelineTagBadge :tag="tag" /><small v-if="tag.id === defaultTagID" class="muted">默认</small></div>
          <div class="row-actions">
            <el-button text type="primary" :disabled="busy" :aria-label="'编辑 ' + tag.name" @click="edit(tag)">编辑</el-button>
            <el-button text type="danger" :disabled="busy || tag.id === defaultTagID" :aria-label="'删除 ' + tag.name" @click="askRemoval(tag)">删除</el-button>
          </div>
        </li>
      </ul>
      <el-form v-if="draft" label-position="top" :disabled="busy" class="form-stack" @submit.prevent="save">
        <div class="form-grid">
          <el-form-item label="标签名称"><el-input v-model="draft.name" maxlength="40" placeholder="例如 灰度" /></el-form-item>
          <el-form-item label="标签标识"><el-input v-model="draft.code" maxlength="16" placeholder="例如 canary" /></el-form-item>
        </div>
        <div class="row-actions dialog-footer-actions">
          <el-button @click="draft = undefined; problem = ''">取消</el-button>
          <el-button type="primary" native-type="submit" :loading="busy">保存标签</el-button>
        </div>
      </el-form>
      <div v-if="removal" class="form-stack">
        <p>删除标签「{{ removal.name }} ({{ removal.code }})」？</p>
        <div class="row-actions dialog-footer-actions">
          <el-button :disabled="busy" @click="removal = undefined; problem = ''">取消</el-button>
          <el-button type="danger" :loading="busy" @click="remove">确认删除</el-button>
        </div>
      </div>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    </div>
  </Modal>
</template>

<style scoped>
.tag-list { padding: 0; list-style: none; border: 1px solid var(--line); border-radius: 8px; }
.tag-list li { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 7px 12px; }
.tag-list li + li { border-top: 1px solid var(--line); }
</style>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import type { FormInstance } from 'element-plus'
import { FolderOpen, GitBranch } from 'lucide-vue-next'
import Modal from './Modal.vue'
import { api, errorText, requiredField, useStudio, type Credential } from '../studio'

const store = useStudio()
const router = useRouter()
const form = ref<FormInstance>()
const source = ref('local')
const folder = ref('')
const remote = ref('')
const name = ref('')
const busy = ref(false)
const problem = ref('')
const credentialId = ref('')
const gitCredentials = ref<Credential[]>([])
const gitProtocol = computed(() => remote.value.trim().match(/^(https?):\/\//i)?.[1]?.toLowerCase() ?? '')

watch(gitProtocol, () => { credentialId.value = '' })

onMounted(async () => {
  try {
    gitCredentials.value = (await api.Credentials() ?? []).filter(item => item.kind === 'git')
  } catch (error) {
    problem.value = errorText(error)
  }
})

function close() { store.importOpen = false }

async function pick() {
  try {
    const path = await api.PickFolder()
    if (path) folder.value = path
  } catch (reason) {
    problem.value = errorText(reason)
  }
}

async function add() {
  if (busy.value) return
  problem.value = ''
  busy.value = true
  try {
    if (!await form.value?.validate().catch(() => false)) return
    const project = await api.Import({ source: source.value, value: source.value === 'local' ? folder.value : remote.value, name: name.value,
      credentialId: source.value === 'git' && gitProtocol.value ? credentialId.value : undefined })
    await store.refresh()
    close()
    await router.push({ path: '/projects', query: { project: project.id } })
    store.tell('已导入 ' + project.name)
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal title="添加项目" :busy="busy" @close="close">
    <el-form ref="form" :model="{ folder, remote, name }" :disabled="busy" label-position="top" class="form-stack" @submit.prevent="add">
      <el-radio-group v-model="source" class="source-options" aria-label="项目来源" @change="problem = ''">
        <el-radio value="local" border><span class="source-option"><FolderOpen :size="21" /><strong>本地文件夹</strong><small>在原目录中构建</small></span></el-radio>
        <el-radio value="git" border><span class="source-option"><GitBranch :size="21" /><strong>Git 仓库</strong><small>克隆到托管目录</small></span></el-radio>
      </el-radio-group>
      <el-form-item v-if="source === 'local'" key="folder" label="项目目录" prop="folder" :rules="requiredField('项目目录')">
        <div class="field-inline">
          <el-input v-model="folder" aria-label="项目目录" placeholder="选择或输入本地路径" />
          <el-button @click="pick"><FolderOpen :size="16" />浏览</el-button>
        </div>
      </el-form-item>
      <el-form-item v-else key="remote" label="仓库地址" prop="remote" :rules="requiredField('仓库地址')">
        <el-input v-model="remote" placeholder="http://…、https://… 或 git@host:org/repo.git" />
        <small>SSH 仓库使用本机 SSH Agent 和 known_hosts。</small>
      </el-form-item>
      <el-form-item v-if="source === 'git' && gitProtocol" label="Git 凭证">
        <el-select v-model="credentialId">
          <el-option value="" label="使用 Git 默认认证" />
          <el-option v-for="item in gitCredentials" :key="item.id" :label="item.name + ' · ' + item.host" :value="item.id" />
        </el-select>
      </el-form-item>
      <el-form-item label="项目名称"><el-input v-model="name" placeholder="留空时使用目录或仓库名称" /></el-form-item>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      <div class="dialog-actions">
        <el-button @click="close">取消</el-button>
        <el-button type="primary" native-type="submit" :loading="busy">{{ busy ? '正在导入' : '添加项目' }}</el-button>
      </div>
    </el-form>
  </Modal>
</template>

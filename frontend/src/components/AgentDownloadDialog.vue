<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Browser } from '@wailsio/runtime'
import Modal from './Modal.vue'
import { api, errorText } from '../studio'
import { agentDownloadURL, releasesPage } from '../releases'

const props = defineProps<{ platform?: string; arch?: string }>()
const emit = defineEmits<{ close: [] }>()

const platforms = [
  { value: 'windows', label: 'Windows' },
  { value: 'linux', label: 'Linux' },
  { value: 'darwin', label: 'macOS' },
]

const platform = ref(platforms.find(item => item.value === props.platform)?.value ?? 'linux')
const arch = ref(props.arch === 'arm64' ? 'arm64' : 'amd64')
const version = ref('latest')
const releases = ref<string[]>([])
const loading = ref(false)
const loadProblem = ref('')
const openProblem = ref('')
let request: ReturnType<typeof api.AgentReleaseTags> | undefined

const downloadURL = computed(() => agentDownloadURL(version.value, platform.value, arch.value))

async function loadReleases() {
  loading.value = true
  loadProblem.value = ''
  const pending = api.AgentReleaseTags()
  request = pending
  try {
    releases.value = await pending ?? []
  } catch {
    if (request === pending) loadProblem.value = '未能读取近期版本，仍可下载最新版或输入版本号。'
  } finally {
    if (request === pending) {
      request = undefined
      loading.value = false
    }
  }
}

async function openGitHub(url: string) {
  if (!url) return
  openProblem.value = ''
  try {
    await Browser.OpenURL(url)
  } catch (reason) {
    openProblem.value = errorText(reason)
  }
}

onMounted(loadReleases)
onUnmounted(() => {
  void request?.cancel().catch(() => {})
  request = undefined
})
</script>

<template>
  <Modal title="下载 Agent 程序" @close="emit('close')">
    <el-form label-position="top" class="form-stack" @submit.prevent="openGitHub(downloadURL)">
      <el-form-item label="版本">
        <el-select v-model="version" aria-label="Agent 版本" filterable allow-create default-first-option>
          <el-option value="latest" label="最新版（正式版）" />
          <el-option v-for="tag in releases" :key="tag" :value="tag" :label="tag" />
        </el-select>
        <small>可输入历史版本号，如 v1.0.32。近期版本中可能包含尚未上传全部安装包的预发布版。</small>
      </el-form-item>
      <div class="form-grid">
        <el-form-item label="目标系统">
          <el-select v-model="platform" aria-label="目标系统">
            <el-option v-for="item in platforms" :key="item.value" :value="item.value" :label="item.label" />
          </el-select>
        </el-form-item>
        <el-form-item label="CPU 架构">
          <el-select v-model="arch" aria-label="CPU 架构">
            <el-option value="amd64" label="x64 (AMD64)" />
            <el-option value="arm64" label="ARM64" />
          </el-select>
        </el-form-item>
      </div>
      <div v-if="loadProblem" class="inline-error" role="alert">{{ loadProblem }} <el-button text @click="loadReleases">重试</el-button></div>
      <small v-else-if="loading" role="status">正在读取近期版本…</small>
      <small v-if="downloadURL" role="status">{{ downloadURL.split('/').at(-1) }}</small>
      <small v-else role="alert">请输入有效版本号，如 v1.0.32。</small>
      <div v-if="openProblem" class="inline-error" role="alert">{{ openProblem }}</div>
      <div class="dialog-actions">
        <el-button @click="openGitHub(releasesPage)">查看 GitHub 发布</el-button>
        <el-button type="primary" native-type="submit" :disabled="!downloadURL">从 GitHub 下载</el-button>
      </div>
    </el-form>
  </Modal>
</template>

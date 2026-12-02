<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Browser } from '@wailsio/runtime'
import Modal from './Modal.vue'
import { errorText } from '../studio'

const props = defineProps<{ platform?: string; arch?: string }>()
const emit = defineEmits<{ close: [] }>()

const releasesPage = 'https://github.com/lbk-ones/build-studio/releases'
const releasesAPI = 'https://api.github.com/repos/lbk-ones/build-studio/releases?per_page=100'
const platforms = [
  { value: 'windows', label: 'Windows' },
  { value: 'linux', label: 'Linux' },
  { value: 'darwin', label: 'macOS' },
]
type Release = {
  tag_name: string
  published_at: string | null
  draft: boolean
  prerelease: boolean
  assets: { name: string }[]
}

const platform = ref(platforms.find(item => item.value === props.platform)?.value ?? 'linux')
const arch = ref(props.arch === 'arm64' ? 'arm64' : 'amd64')
const version = ref('latest')
const releases = ref<Release[]>([])
const loading = ref(false)
const loadProblem = ref('')
const openProblem = ref('')
let request: AbortController | undefined

const filename = computed(() => `buildstudio-agent-${platform.value}-${arch.value}.${platform.value === 'windows' ? 'exe' : 'tar.gz'}`)
const selectedRelease = computed(() => version.value === 'latest'
  ? releases.value.find(item => !item.prerelease && item.assets.some(asset => asset.name === filename.value))
  : releases.value.find(item => item.tag_name === version.value))
const downloadURL = computed(() => {
  const release = selectedRelease.value
  if (!release?.assets.some(asset => asset.name === filename.value)) return ''
  return `${releasesPage}/download/${encodeURIComponent(release.tag_name)}/${filename.value}`
})

async function loadReleases() {
  loading.value = true
  loadProblem.value = ''
  const controller = new AbortController()
  request = controller
  const timeout = setTimeout(() => controller.abort(), 10000)
  try {
    const response = await fetch(releasesAPI, { headers: { Accept: 'application/vnd.github+json' }, signal: controller.signal })
    if (!response.ok) throw new Error(`GitHub 返回 HTTP ${response.status}`)
    const items: Release[] = await response.json()
    releases.value = items.filter(item => !item.draft)
      .sort((a, b) => (b.published_at ?? '').localeCompare(a.published_at ?? ''))
  } catch (reason) {
    if (request === controller) loadProblem.value = controller.signal.aborted ? '获取 GitHub 发布版本超时' : errorText(reason)
  } finally {
    clearTimeout(timeout)
    if (request === controller) {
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
  request?.abort()
  request = undefined
})
</script>

<template>
  <Modal title="下载 Agent 程序" @close="emit('close')">
    <el-form label-position="top" class="form-stack" @submit.prevent="openGitHub(downloadURL)">
      <el-form-item label="版本">
        <el-select v-model="version" aria-label="Agent 版本" filterable :loading="loading">
          <el-option value="latest" label="最新版（正式版）" />
          <el-option v-for="release in releases" :key="release.tag_name" :value="release.tag_name"
            :label="release.tag_name + (release.prerelease ? ' · 预发布' : '')" />
        </el-select>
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
      <small v-else-if="loading" role="status">正在读取 GitHub 发布版本…</small>
      <small v-else-if="downloadURL" role="status">{{ selectedRelease?.tag_name }} · {{ filename }}</small>
      <small v-else role="status">GitHub 暂未发布与所选版本、系统和架构匹配的 Agent 安装包。</small>
      <div v-if="openProblem" class="inline-error" role="alert">{{ openProblem }}</div>
      <div class="dialog-actions">
        <el-button @click="openGitHub(releasesPage)">查看 GitHub 发布</el-button>
        <el-button type="primary" native-type="submit" :disabled="!downloadURL || loading">从 GitHub 下载</el-button>
      </div>
    </el-form>
  </Modal>
</template>

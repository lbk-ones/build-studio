import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import type { UpdateInfo } from '../bindings/build-studio/internal/desktop/models'
import { api, errorText } from './studio'

type UpdateStage = 'idle' | 'checking' | 'current' | 'available' | 'downloading' | 'ready' | 'restarting'

export const useUpdate = defineStore('update', () => {
  const release = ref<UpdateInfo | null>(null)
  const stage = ref<UpdateStage>('idle')
  const dialogOpen = ref(false)
  const problem = ref('')
  const busy = computed(() => stage.value === 'checking' || stage.value === 'downloading' || stage.value === 'restarting')
  const status = computed(() => {
    switch (stage.value) {
      case 'checking': return '正在检查更新…'
      case 'current': return '没有可用更新'
      case 'available': return `可用版本 v${release.value?.version}`
      case 'downloading': return '正在下载并校验更新…'
      case 'ready': return '更新已下载，可以重试安装'
      case 'restarting': return '正在重启并安装更新…'
      default: return ''
    }
  })

  async function check(showCheckError = true) {
    if (busy.value) return
    stage.value = 'checking'
    release.value = null
    problem.value = ''
    try {
      release.value = await api.CheckForUpdate()
      stage.value = release.value ? 'available' : 'current'
      dialogOpen.value = release.value !== null
    } catch (reason) {
      stage.value = 'idle'
      if (showCheckError) problem.value = errorText(reason)
    }
  }

  async function install() {
    if (stage.value !== 'available' && stage.value !== 'ready') return
    problem.value = ''
    if (stage.value === 'available') {
      stage.value = 'downloading'
      try {
        await api.DownloadUpdate()
      } catch (reason) {
        stage.value = 'idle'
        problem.value = errorText(reason)
        return
      }
    }
    stage.value = 'restarting'
    try {
      await api.RestartForUpdate()
    } catch (reason) {
      stage.value = 'ready'
      problem.value = errorText(reason)
    }
  }

  return { release, stage, dialogOpen, problem, busy, status, check, install }
})

<script setup lang="ts">
import { Browser } from '@wailsio/runtime'
import { releasesPage, releaseTag } from '../releases'
import { errorText, useStudio } from '../studio'
import { useUpdate } from '../update'
import Modal from './Modal.vue'

const update = useUpdate()
const store = useStudio()
function showRelease() {
  const tag = releaseTag(update.release?.version ?? '')
  if (tag) void Browser.OpenURL(releasesPage + '/tag/' + tag).catch(error => store.tell(errorText(error)))
}
</script>

<template>
  <Modal v-if="update.dialogOpen" :title="update.release ? `发现新版 v${update.release.version}` : '应用更新'"
    :busy="update.busy" @close="update.dialogOpen = false">
    <p v-if="update.stage === 'available'" class="muted">点击「确定」后将下载并校验更新，完成后自动重启。</p>
    <p v-else-if="update.status" role="status">{{ update.status }}</p>
    <div v-if="update.problem" class="inline-error" role="alert">{{ update.problem }}</div>
    <details v-if="update.release?.notes" class="release-notes">
      <summary>更新说明</summary>
      <p>{{ update.release.notes }}</p>
    </details>
    <el-button v-else-if="update.release" type="primary" link class="release-notes" @click="showRelease">在 GitHub 查看更新说明</el-button>
    <template #footer>
      <el-button :disabled="update.busy" @click="update.dialogOpen = false">取消</el-button>
      <el-button v-if="update.stage === 'idle'" type="primary" @click="update.check()">重新检查</el-button>
      <el-button v-else type="primary" :loading="update.busy" @click="update.install()">
        {{ update.stage === 'ready' ? '重试安装' : '确定' }}
      </el-button>
    </template>
  </Modal>
</template>

<style scoped>
.release-notes { margin-top: 12px; }
.release-notes p { max-height: 220px; overflow: auto; margin-top: 8px; white-space: pre-wrap; overflow-wrap: anywhere; }
.inline-error { margin-top: 12px; }
</style>

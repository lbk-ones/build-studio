<script setup lang="ts">
import { ref, watch } from 'vue'
import { Box, ExternalLink, TerminalSquare } from 'lucide-vue-next'
import { api, errorText, useStudio, type Component } from '../studio'
import type { UpdateInfo } from '../../bindings/build-studio/internal/desktop/models'

const props = defineProps<{ section: 'components' | 'settings' }>()
const store = useStudio()
const components = ref<Component[]>([])
const problem = ref('')
const update = ref<UpdateInfo | null>(null)
const updateStatus = ref('')
const updateProblem = ref('')
const updateBusy = ref(false)
const updateReady = ref(false)
const scriptCommands: Partial<Record<string, { inline: string; file: string }>> = {
  'js-script': { inline: 'node - [参数…]', file: 'node "<脚本绝对路径>" [参数…]' },
  'python-script': { inline: 'python -u - [参数…]', file: 'python -u "<脚本绝对路径>" [参数…]' },
  'shell-script': { inline: 'bash -s -- [参数…]', file: 'bash "<脚本绝对路径>" [参数…]' },
}

async function load() {
  problem.value = ''
  try {
    if (props.section === 'components') components.value = await api.Components() ?? []
  } catch (reason) {
    problem.value = errorText(reason)
  }
}
watch(() => props.section, load, { immediate: true })

async function openDataFolder() {
  try {
    await api.OpenDataFolder()
  } catch (reason) {
    problem.value = errorText(reason)
  }
}

async function checkForUpdate() {
  updateBusy.value = true
  updateStatus.value = '正在检查更新…'
  updateProblem.value = ''
  update.value = null
  updateReady.value = false
  try {
    update.value = await api.CheckForUpdate()
    updateStatus.value = update.value ? '可用版本 v' + update.value.version : '没有可用更新'
  } catch (reason) {
    updateStatus.value = ''
    updateProblem.value = errorText(reason)
  } finally {
    updateBusy.value = false
  }
}

async function downloadUpdate() {
  updateBusy.value = true
  updateStatus.value = '正在下载并校验更新…'
  updateProblem.value = ''
  try {
    await api.DownloadUpdate()
    updateReady.value = true
    updateStatus.value = '更新已就绪，重启后生效'
  } catch (reason) {
    update.value = null
    updateStatus.value = ''
    updateProblem.value = errorText(reason)
  } finally {
    updateBusy.value = false
  }
}

async function restartForUpdate() {
  updateBusy.value = true
  updateProblem.value = ''
  try {
    await api.RestartForUpdate()
  } catch (reason) {
    updateProblem.value = errorText(reason)
    updateBusy.value = false
  }
}

</script>

<template>
  <div class="page">
    <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    <template v-if="section === 'components'">
      <header class="page-heading"><div><h1>组件库</h1><p>在流水线中组合命令、脚本、归档、上传、部署和通知步骤。</p></div></header>
      <section class="library-grid"><article v-for="item in components" :key="item.id" class="card library-card">
        <div class="library-card-top"><span class="icon-tile purple"><TerminalSquare v-if="item.id === 'process'" :size="20" /><Box v-else :size="20" /></span><el-tag size="small">v{{ item.version }}</el-tag></div>
        <h3>{{ item.name }}</h3><p>{{ item.description }}</p><div class="stage-chips"><el-tag size="small">{{ item.category }}</el-tag></div>
        <details v-if="scriptCommands[item.id]" class="component-command-details">
          <summary>命令示例</summary>
          <dl class="component-commands">
            <dt>内联脚本</dt><dd><code>{{ scriptCommands[item.id]?.inline }}</code></dd>
            <dt>项目文件</dt><dd><code>{{ scriptCommands[item.id]?.file }}</code></dd>
          </dl>
          <p>内联代码通过标准输入传入，文件模式使用绝对路径。方括号内为可选参数。</p>
        </details>
      </article></section>
    </template>
    <template v-else>
      <header class="page-heading"><div><h1>设置</h1><p>查看应用版本、更新和本地数据目录。</p></div></header>
      <section class="card settings-card">
        <div class="card-heading"><div><h2>本地数据</h2><p>保存项目配置、执行记录、日志和制品。</p></div></div>
        <div class="settings-row"><div><strong>数据目录</strong><code>{{ store.info?.dataDir ?? '—' }}</code></div><el-button @click="openDataFolder"><ExternalLink :size="15" />打开目录</el-button></div>
        <div class="settings-row">
          <div>
            <strong>应用版本</strong>
            <span>{{ store.info?.version ? 'Build Studio v' + store.info.version : '—' }}</span>
            <small v-if="updateStatus" role="status">{{ updateStatus }}</small>
          </div>
          <div class="row-actions">
            <el-button v-if="updateReady" type="primary" :loading="updateBusy" @click="restartForUpdate">重启并更新</el-button>
            <template v-else>
              <el-button :disabled="updateBusy" @click="checkForUpdate">检查更新</el-button>
              <el-button v-if="update" type="primary" :loading="updateBusy" @click="downloadUpdate">下载更新</el-button>
            </template>
          </div>
        </div>
        <div v-if="updateProblem" class="settings-row"><div class="inline-error" role="alert">{{ updateProblem }}</div></div>
        <div v-if="update?.notes" class="settings-row"><details>
          <summary>v{{ update.version }} 更新说明</summary>
          <p class="update-notes">{{ update.notes }}</p>
        </details></div>
        <div class="settings-row"><strong>构建并发</strong><span>全局 2 · 每个工作目录 1</span></div>
        <div class="settings-row"><strong>单次构建超时</strong><span>60 分钟</span></div>
      </section>
    </template>
  </div>
</template>

<style scoped>
.settings-row > .row-actions { display: flex; }
.update-notes { max-height: 230px; overflow: auto; margin-top: 8px; white-space: pre-wrap; overflow-wrap: anywhere; }
</style>

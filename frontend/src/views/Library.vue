<script setup lang="ts">
import { ref, watch } from 'vue'
import { Box, ExternalLink, TerminalSquare } from 'lucide-vue-next'
import { api, errorText, useStudio, type Component } from '../studio'
import { useUpdate } from '../update'

const props = defineProps<{ section: 'components' | 'settings' }>()
const store = useStudio()
const components = ref<Component[]>([])
const problem = ref('')
const update = useUpdate()
const autostart = ref<boolean>()
const autostartBusy = ref(false)
const autostartProblem = ref('')
const closeSettingBusy = ref(false)
const closeSettingProblem = ref('')
const scriptCommands: Partial<Record<string, { inline: string; file: string }>> = {
  'js-script': { inline: 'node - [参数…]', file: 'node "<脚本绝对路径>" [参数…]' },
  'python-script': { inline: 'python -u - [参数…]', file: 'python -u "<脚本绝对路径>" [参数…]' },
  'shell-script': { inline: 'bash -s -- [参数…]', file: 'bash "<脚本绝对路径>" [参数…]' },
  'groovy-script': { inline: 'groovy "<临时脚本>.groovy" [参数…]', file: 'groovy "<脚本绝对路径>" [参数…]' },
  taskfile: {
    inline: 'task --dir "<工作目录>" --taskfile "<临时 Taskfile>.yml" [任务…]',
    file: 'task --dir "<工作目录>" --taskfile "<Taskfile 绝对路径>" [任务…]',
  },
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

async function loadAutostart() {
  if (autostartBusy.value) return
  autostartBusy.value = true
  autostartProblem.value = ''
  try {
    autostart.value = await api.AutostartEnabled()
  } catch (reason) {
    autostartProblem.value = errorText(reason)
  } finally {
    autostartBusy.value = false
  }
}
watch(() => props.section === 'settings' && store.info?.autostartSupported, supported => {
  if (supported) void loadAutostart()
}, { immediate: true })

async function setAutostart(enabled: boolean) {
  if (autostartBusy.value) return
  autostartBusy.value = true
  autostartProblem.value = ''
  try {
    await api.SetAutostart(enabled)
    autostart.value = enabled
  } catch (reason) {
    autostartProblem.value = errorText(reason)
  } finally {
    autostartBusy.value = false
  }
}

async function setQuitOnClose(enabled: boolean) {
  if (closeSettingBusy.value) return
  closeSettingBusy.value = true
  closeSettingProblem.value = ''
  try {
    await api.SetQuitOnClose(enabled)
    if (store.info) store.info.quitOnClose = enabled
  } catch (reason) {
    closeSettingProblem.value = errorText(reason)
  } finally {
    closeSettingBusy.value = false
  }
}

async function openDataFolder() {
  try {
    await api.OpenDataFolder()
  } catch (reason) {
    problem.value = errorText(reason)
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
            <small v-if="update.status" role="status">{{ update.status }}</small>
          </div>
          <div v-if="store.info?.updatesEnabled" class="row-actions">
            <el-button :disabled="update.busy" @click="update.check()">检查更新</el-button>
            <el-button v-if="update.release" :disabled="update.busy" type="primary" @click="update.dialogOpen = true">查看更新</el-button>
          </div>
        </div>
        <div v-if="update.problem && !update.dialogOpen" class="settings-row"><div class="inline-error" role="alert">{{ update.problem }}</div></div>
        <template v-if="store.info?.tray">
          <div class="settings-row">
            <div><strong>关闭窗口时退出程序</strong><small>关闭此选项时，窗口会隐藏到托盘。</small></div>
            <el-switch aria-label="关闭窗口时退出程序" :model-value="store.info.quitOnClose" :loading="closeSettingBusy"
              :disabled="closeSettingBusy" @update:model-value="value => setQuitOnClose(value === true)" />
          </div>
          <div v-if="closeSettingProblem" class="settings-row"><div class="inline-error" role="alert">{{ closeSettingProblem }}</div></div>
        </template>
        <template v-if="store.info?.autostartSupported">
          <div class="settings-row">
            <div><strong>开机自启</strong><small>登录 Windows 后在托盘启动。</small></div>
            <el-switch aria-label="开机自启" :model-value="autostart ?? false" :loading="autostartBusy"
              :disabled="autostart === undefined || autostartBusy" @update:model-value="value => setAutostart(value === true)" />
          </div>
          <div v-if="autostartProblem" class="settings-row">
            <div class="inline-error" role="alert">{{ autostartProblem }}</div>
            <el-button v-if="autostart === undefined" :disabled="autostartBusy" @click="loadAutostart">重试</el-button>
          </div>
        </template>
        <div class="settings-row"><strong>构建并发</strong><span>全局 2 · 每个工作目录 1</span></div>
        <div class="settings-row"><strong>单次构建超时</strong><span>60 分钟</span></div>
      </section>
    </template>
  </div>
</template>

<style scoped>
.settings-row > .row-actions { display: flex; }
</style>

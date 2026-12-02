<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { Box, Download, ExternalLink, TerminalSquare, Upload } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { api, copyText, errorText, useStudio, type AgentNode, type Component } from '../studio'
import { useUpdate } from '../update'

const props = defineProps<{ section: 'components' | 'settings' }>()
const store = useStudio()
const components = ref<Component[]>([])
const agentNodes = ref<AgentNode[]>()
const problem = ref('')
const update = useUpdate()
const autostart = ref<boolean>()
const autostartBusy = ref(false)
const autostartProblem = ref('')
const closeSettingBusy = ref(false)
const closeSettingProblem = ref('')
const buildSettings = [
  {
    key: 'buildConcurrency', label: '构建并发', max: 64, unit: '', save: api.SetBuildConcurrency,
    note: '本控制端同时运行的本机构建上限，默认 2。同一工作目录一次只运行 1 个构建。降低上限后，已运行的构建会继续，排队任务等待空位。远程任务使用 Agent 的并发设置。',
  },
  {
    key: 'buildTimeoutMinutes', label: '单次构建超时', max: 1440, unit: '分钟', save: api.SetBuildTimeoutMinutes,
    note: '本机和 Agent 构建的整体时限，默认 60 分钟，从开始执行时计时。保存后用于新提交的构建，已提交的任务沿用原时限。',
  },
] as const
type BuildSetting = typeof buildSettings[number]
type BuildSettingKey = BuildSetting['key']
const buildValues = reactive<Partial<Record<BuildSettingKey, number>>>({})
const savingBuildSetting = ref<BuildSettingKey>()
const buildProblems = reactive<Partial<Record<BuildSettingKey, string>>>({})
const environmentAction = ref<'import' | 'export'>()
const environmentPassword = ref('')
const environmentBusy = ref(false)
const environmentProblem = ref('')
const localDirectories = [
  { label: '应用数据库', path: 'data/build-studio.db', description: '项目和流水线配置、执行记录、Agent 节点与加密凭据。' },
  { label: '日志', path: 'logs', description: '应用日志 app.log，以及本机执行和 Agent 回传的任务日志。' },
  { label: '制品', path: 'artifacts', description: '按项目和执行 ID 归档，包含 Agent 回传并校验后的制品。' },
  { label: '项目工作区', path: 'workspaces', description: '从 Git 导入的托管项目。以本地目录导入的项目仍使用所选目录。' },
  { label: '独立流水线工作区', path: 'pipeline-runs', description: '独立流水线在本机执行时，按每次执行分配工作区。' },
  { label: '本机托管工具', path: 'tools', description: '在桌面端一键安装的工具版本。' },
  { label: 'Agent 传输暂存', path: 'agent-gateway', description: 'transfers 暂存待发的源码和工具包，received 暂存拉取的制品。' },
]
const agentDirectories = [
  { label: '配置文件', path: 'agent.json', description: '默认位于 Agent 数据根目录，可用 --config 指定文件。' },
  { label: '任务工作区', path: 'workspaces/<节点 ID>/', description: '各控制端使用自己的子目录，任务正常收尾时清理临时工作区。可通过 workDir 指定绝对路径作为工作区根目录。' },
  { label: '任务日志与制品暂存', path: 'controllers/<节点 ID>/journal/tasks/', description: '暂存任务状态、输出事件和待传制品，供所属控制端重连后恢复。' },
  { label: '命令记录', path: 'controllers/<节点 ID>/journal/commands/', description: '保存命令处理结果，供重连时识别重复请求。' },
  { label: '接收文件暂存', path: 'controllers/<节点 ID>/incoming/', description: '缓存桌面端上传的源码包和工具包，支持断点续传。' },
  { label: '共享托管工具', path: 'toolchains/', description: '按工具和版本保存，同一 Agent 的所有控制端共用。' },
]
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
    else agentNodes.value = await api.Agents() ?? []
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

watch(() => store.info, info => {
  for (const setting of buildSettings) buildValues[setting.key] = info?.[setting.key]
}, { immediate: true })

function canSaveBuildSetting(setting: BuildSetting) {
  const value = buildValues[setting.key]
  return !savingBuildSetting.value && store.info !== undefined && value !== undefined && Number.isInteger(value) &&
    value >= 1 && value <= setting.max && value !== store.info[setting.key]
}

async function saveBuildSetting(setting: BuildSetting) {
  const value = buildValues[setting.key]
  if (value === undefined || !canSaveBuildSetting(setting)) return
  savingBuildSetting.value = setting.key
  buildProblems[setting.key] = ''
  try {
    await setting.save(value)
    if (store.info) store.info[setting.key] = value
    store.tell(setting.label + '已保存')
  } catch (reason) {
    buildProblems[setting.key] = errorText(reason)
  } finally {
    savingBuildSetting.value = undefined
  }
}

async function openDataFolder() {
  try {
    await api.OpenDataFolder()
  } catch (reason) {
    problem.value = errorText(reason)
  }
}

function localPath(relative: string) {
  const root = store.info?.dataDir
  if (!root) return ''
  const separator = store.info?.platform === 'windows' ? '\\' : '/'
  return [root.replace(/[\\/]+$/, ''), ...relative.split('/')].join(separator)
}

async function copyLocalPath(relative: string) {
  const path = localPath(relative)
  if (!path) return
  await copySetting(path, '路径已复制')
}

async function copySetting(value: string, notice: string) {
  try {
    await copyText(value)
    store.tell(notice)
  } catch (reason) {
    problem.value = errorText(reason)
  }
}

function openEnvironment(action: 'import' | 'export') {
  environmentPassword.value = ''
  environmentProblem.value = ''
  environmentAction.value = action
}

async function transferEnvironment() {
  const action = environmentAction.value
  if (!action || environmentBusy.value) return
  environmentBusy.value = true
  environmentProblem.value = ''
  try {
    const complete = await (action === 'export' ? api.ExportEnvironment : api.ImportEnvironment)(environmentPassword.value)
    if (!complete) return
    environmentAction.value = undefined
    environmentPassword.value = ''
    store.tell(action === 'export' ? '已导出环境配置' : '已导入环境配置')
    if (action === 'import') {
      store.info = await api.Info()
      await store.refresh()
    }
  } catch (reason) {
    environmentProblem.value = errorText(reason)
  } finally {
    environmentBusy.value = false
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
      <header class="page-heading"><div><h1>设置</h1><p>查看数据目录、备份和应用设置。</p></div></header>
      <section class="card settings-card">
        <div class="card-heading"><div><h2>桌面端目录</h2><p>下方路径基于这台桌面端的实际数据目录。</p></div></div>
        <div class="settings-row"><div><strong>数据根目录</strong><code>{{ store.info?.dataDir ?? '—' }}</code><small>可在启动桌面端前设置 <code>BUILD_STUDIO_HOME</code>。</small></div><el-button @click="openDataFolder"><ExternalLink :size="15" />打开目录</el-button></div>
        <details class="directory-details">
          <summary>桌面端目录明细</summary>
          <div v-for="item in localDirectories" :key="item.path" class="settings-row">
            <div><strong>{{ item.label }}</strong><code>{{ localPath(item.path) || '—' }}</code><small>{{ item.description }}</small></div>
            <el-button text :disabled="!store.info?.dataDir" :aria-label="'复制' + item.label + '路径'" @click="copyLocalPath(item.path)">复制路径</el-button>
          </div>
        </details>
      </section>
      <section class="card settings-card">
        <div class="card-heading"><div><h2>远程 Agent</h2><p>每个已登记的 Agent 节点都有自己的固定 ID。在重连、改名、改地址或更换口令时沿用原 ID。</p></div></div>
        <details v-if="agentNodes" class="directory-details" open>
          <summary>本控制端的 Agent 节点 ID</summary>
          <div v-if="!agentNodes.length" class="settings-row"><small>尚未登记 Agent。可在「远程 Agent」添加节点。</small></div>
          <div v-for="node in agentNodes" :key="node.id" class="settings-row">
            <div><strong>{{ node.name }}</strong><small>{{ node.address || '地址待配置' }}</small><code>{{ node.id }}</code></div>
            <el-button text :aria-label="'复制 ' + node.name + ' 的节点 ID'" @click="copySetting(node.id, '节点 ID 已复制')">复制节点 ID</el-button>
          </div>
        </details>
        <div class="settings-row"><div><strong>数据根目录</strong><small>默认在 Agent 运行账户的用户配置目录下，目录名为 <code>BuildStudioAgent</code>。可通过 <code>--home</code> 或 <code>BUILD_STUDIO_AGENT_HOME</code> 指定。</small></div></div>
        <details class="directory-details">
          <summary>Agent 目录明细</summary>
          <div class="settings-row"><small>路径相对于 Agent 机器上的数据根目录。目录中的节点 ID 对应该控制端登记的 Agent。</small></div>
          <div v-for="item in agentDirectories" :key="item.path" class="settings-row">
            <div><strong>{{ item.label }}</strong><code>{{ item.path }}</code><small>{{ item.description }}</small></div>
          </div>
          <div class="settings-row"><div><strong>授权目录与旧版数据</strong><small><code>authorizedDirectories</code> 将别名映射到 Agent 机器上的绝对路径。旧版任务继续保存在 <code>journal/</code>，旧版接收缓存继续使用 <code>transfers/incoming/</code>，归原控制端管理。</small></div></div>
        </details>
      </section>
      <section class="card settings-card">
        <div class="card-heading"><div><h2>应用设置</h2></div></div>
        <div class="settings-row">
          <div><strong>环境配置备份</strong><small>使用加密 ZIP 在其他机器恢复流水线、标签、变量、凭证和自定义工具定义。</small></div>
          <div class="row-actions">
            <el-button @click="openEnvironment('export')"><Download :size="15" />导出</el-button>
            <el-button @click="openEnvironment('import')"><Upload :size="15" />导入</el-button>
          </div>
        </div>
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
        <div v-for="setting in buildSettings" :key="setting.key" class="settings-row">
          <div>
            <strong>{{ setting.label }}</strong>
            <small :id="setting.key + '-note'">{{ setting.note }}</small>
            <div v-if="buildProblems[setting.key]" class="inline-error" role="alert">{{ buildProblems[setting.key] }}</div>
          </div>
          <form class="row-actions" @submit.prevent="saveBuildSetting(setting)">
            <el-input-number v-model="buildValues[setting.key]" class="build-setting-number" :aria-label="setting.label"
              :aria-describedby="setting.key + '-note'" :min="1" :max="setting.max" :precision="0" :disabled="!store.info || !!savingBuildSetting">
              <template v-if="setting.unit" #suffix>{{ setting.unit }}</template>
            </el-input-number>
            <el-button native-type="submit" :loading="savingBuildSetting === setting.key" :disabled="!canSaveBuildSetting(setting)">保存</el-button>
          </form>
        </div>
      </section>
    </template>
  </div>
  <Modal v-if="environmentAction" :title="environmentAction === 'export' ? '导出环境配置' : '导入环境配置'"
    :busy="environmentBusy" @close="environmentAction = undefined; environmentPassword = ''">
    <el-form label-position="top" class="form-stack" @submit.prevent="transferEnvironment">
      <p v-if="environmentAction === 'export'" class="muted">备份仅包含可迁移配置。项目、执行历史、日志、制品和本机工具路径不包含在备份中。</p>
      <p v-else class="muted">导入会合并配置并更新匹配的标签、变量和凭证。遇到不同内容的同编号流水线版本时会取消本次导入。</p>
      <el-form-item label="备份密码">
        <el-input v-model="environmentPassword" type="password" show-password autocomplete="off"
          :placeholder="environmentAction === 'export' ? '至少 8 个字符，导入时需要相同密码' : '输入导出时设置的密码'" />
      </el-form-item>
      <div v-if="environmentProblem" class="inline-error" role="alert">{{ environmentProblem }}</div>
      <div class="dialog-actions">
        <el-button :disabled="environmentBusy" @click="environmentAction = undefined; environmentPassword = ''">取消</el-button>
        <el-button type="primary" native-type="submit" :disabled="!environmentPassword" :loading="environmentBusy">
          {{ environmentAction === 'export' ? '选择保存位置' : '选择备份文件并导入' }}
        </el-button>
      </div>
    </el-form>
  </Modal>
</template>

<style scoped>
.settings-row > .row-actions { display: flex; }
.build-setting-number { width: 170px; }
.directory-details summary { padding: 13px 21px; border-top: 1px solid var(--line); cursor: pointer; font-size: 13px; font-weight: 650; }
</style>

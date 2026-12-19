<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import type { FormInstance } from 'element-plus'
import { Cpu, Download, Info, Plus, RefreshCw } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { api, errorText, parameterLines, requiredField, useStudio, type Tool, type ToolVersion } from '../studio'

const store = useStudio()
const tools = ref<Tool[]>([])
const selected = ref('')
const problem = ref('')
const checking = ref('')
const checkingAll = ref(false)
const checkingVersions = computed(() => checkingAll.value || !!checking.value)
const loading = ref(false)
const saving = ref(false)
const installing = ref<string[]>([])
const cancelling = ref(false)
const pathForm = ref<'default' | 'version'>()
const form = ref<FormInstance>()
const version = ref('')
const path = ref('')
const updatingVersion = ref(false)
const newTool = ref<{ name: string; label: string; path: string; versionArgs: string }>()
const newForm = ref<FormInstance>()

const item = computed(() => tools.value.find(tool => tool.name === selected.value))
const busy = computed(() => saving.value || installing.value.length > 0)
const versions = computed(() => {
  const entries = new Map((item.value?.versions ?? []).map(entry => [entry.version, entry]))
  const names = new Set([...(item.value?.presets ?? []), ...entries.keys()])
  return Array.from(names, name => ({ name, entry: entries.get(name), preset: item.value?.presets?.includes(name) }))
})
const missing = computed(() => versions.value.filter(({ entry, preset }) => preset && (!entry || (entry.managed && !entry.available))).map(row => row.name))
const defaultValue = computed(() => item.value?.defaultVersion || (item.value?.configured ? '#path' : ''))
const detectionHint = computed(() => {
  const name = selected.value
  const fromPath = `在系统 PATH 中查找 ${name}。`
  switch (name) {
    case 'java': return `优先查找 JAVA_HOME/bin 下的 java，然后${fromPath}`
    case 'npm': return `优先在工具链已配置的 Node.js 可执行文件所在目录查找 npm，然后${fromPath}`
    case 'python': return '在系统 PATH 中查找 python 或 python3。Windows 上会跳过仅用于安装的商店别名。'
    case 'powershell': return '在系统 PATH 中优先查找 pwsh，其次查找 powershell。'
    case 'groovy': return '在系统 PATH 中查找 groovy，执行时使用已配置的 JDK 或系统 Java。'
    case 'bash':
      return store.info?.platform === 'windows'
        ? '先在系统 PATH 中查找 Bash，跳过 Windows 系统目录下的 WSL 启动器，再根据 Git 的位置查找 Git Bash。'
        : fromPath
    default: return fromPath
  }
})

async function load() {
  const latest = await api.Tools() ?? []
  tools.value = latest.map(tool => {
    const previous = tools.value.find(entry => entry.name === tool.name)
    return { ...tool, version: previous?.path === tool.path ? previous.version : '' }
  })
}

async function reload() {
  loading.value = true
  problem.value = ''
  try {
    await load()
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    loading.value = false
  }
}
onMounted(reload)

async function check(name: string) {
  checking.value = name
  problem.value = ''
  try {
    const result = await api.CheckTool(name)
    tools.value = tools.value.map(entry => entry.name === result.name ? result : entry)
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    checking.value = ''
  }
}

async function checkAll() {
  if (checkingVersions.value || loading.value) return
  checkingAll.value = true
  problem.value = ''
  try {
    tools.value = await api.CheckAllTools() ?? []
    store.tell('版本检测完成')
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    checkingAll.value = false
  }
}

function open(name: string) {
  selected.value = name
  pathForm.value = undefined
  problem.value = ''
}

async function addTool() {
  const draft = newTool.value
  if (!draft || saving.value) return
  saving.value = true
  problem.value = ''
  try {
    if (!await newForm.value?.validate().catch(() => false)) return
    await api.AddTool({ ...draft, versionArgs: parameterLines(draft.versionArgs).map(line => line.trim()).filter(Boolean) })
    newTool.value = undefined
    await load()
    store.tell('已新增工具')
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    saving.value = false
  }
}

function editPath(mode: 'default' | 'version', entry?: ToolVersion) {
  pathForm.value = mode
  version.value = entry?.version ?? ''
  path.value = entry?.path ?? (mode === 'default' && !item.value?.defaultVersion ? item.value?.configured ?? '' : '')
  updatingVersion.value = !!entry
  form.value?.clearValidate()
  problem.value = ''
}

async function save(action: () => Promise<unknown>, validatePath = false) {
  if (busy.value) return
  saving.value = true
  problem.value = ''
  try {
    if (validatePath && !await form.value?.validate().catch(() => false)) return
    await action()
    pathForm.value = undefined
    await load()
    store.tell('工具链已更新')
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    saving.value = false
  }
}

function savePath() {
  const name = selected.value
  if (pathForm.value === 'default') return save(() => api.SetTool(name, path.value))
  return save(() => api.AddToolVersion(name, version.value, path.value), true)
}

function selectDefault(value: string) {
  const name = selected.value
  return save(() => value ? api.SetToolVersion(name, value) : api.SetTool(name, ''))
}

async function install(requested: string[]) {
  const name = selected.value
  installing.value = [...requested]
  pathForm.value = undefined
  problem.value = ''
  try {
    await api.InstallToolVersions(name, requested)
    store.tell(cancelling.value ? '安装已停止' : '版本已安装')
  } catch (reason) {
    if (cancelling.value) store.tell('安装已停止')
    else problem.value = errorText(reason)
  } finally {
    try {
      await load()
    } catch (reason) {
      if (!problem.value) problem.value = errorText(reason)
    }
    installing.value = []
    cancelling.value = false
  }
}

async function cancelInstall() {
  cancelling.value = true
  try {
    await api.CancelToolInstall(selected.value)
  } catch (reason) {
    problem.value = errorText(reason)
    cancelling.value = false
  }
}
</script>

<template>
  <div class="page">
    <header class="page-heading">
      <div><h1>工具链</h1><p>安装并切换工具版本，或在项目配置中锁定版本。<RouterLink to="/agents">管理 Agent 工具链</RouterLink></p></div>
      <div class="row-actions">
        <el-button :disabled="loading || checkingVersions" @click="reload"><RefreshCw :size="16" />重新检测路径</el-button>
        <el-button :loading="checkingAll" :disabled="loading || !!checking" @click="checkAll">一键检测所有版本</el-button>
        <el-button type="primary" :disabled="checkingVersions" @click="newTool = { name: '', label: '', path: '', versionArgs: '' }; problem = ''"><Plus :size="16" />新增工具</el-button>
      </div>
    </header>
    <div v-if="problem && !item && !newTool" class="inline-error" role="alert">{{ problem }}</div>
    <section class="card">
      <el-table :data="tools" row-key="name" class="studio-table">
        <el-table-column label="工具" min-width="120">
          <template #default="{ row: tool }">
            <div class="tool-label">
              <span class="table-link"><Cpu :size="16" />{{ tool.label }}</span>
              <el-tag v-if="tool.presets?.length" type="success" size="small" disable-transitions>可一键安装</el-tag>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="默认可执行文件" min-width="225">
          <template #default="{ row: tool }"><code v-if="tool.path" class="truncate tool-path" :title="tool.path">{{ tool.path }}</code><span v-else class="muted">{{ tool.configured ? '路径不可用' : '未发现' }}</span></template>
        </el-table-column>
        <el-table-column label="当前版本" min-width="120">
          <template #default="{ row: tool }">
            <span v-if="tool.checkError" class="warning-text" :title="tool.checkError">检测失败</span>
            <span v-else class="truncate" :title="tool.version">{{ tool.version || tool.defaultVersion || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="205">
          <template #default="{ row: tool }"><div class="row-actions">
            <el-button type="primary" text :disabled="!tool.path || checkingVersions || loading" @click="check(tool.name)">{{ checking === tool.name ? '检测中' : '检查版本' }}</el-button>
            <el-button type="primary" text :disabled="checkingVersions || loading" @click="open(tool.name)">管理版本</el-button>
          </div></template>
        </el-table-column>
      </el-table>
    </section>
  </div>

  <Modal v-if="newTool" title="新增工具" :busy="saving" @close="newTool = undefined; problem = ''">
    <el-form ref="newForm" id="new-tool-form" :model="newTool" :disabled="saving" label-position="top" class="form-stack" @submit.prevent="addTool">
      <div class="form-grid">
        <el-form-item label="工具标识" prop="name" :rules="requiredField('工具标识')"><el-input v-model="newTool.name" placeholder="例如 buf" maxlength="64" /></el-form-item>
        <el-form-item label="显示名称" prop="label" :rules="requiredField('显示名称')"><el-input v-model="newTool.label" placeholder="例如 Buf" /></el-form-item>
      </div>
      <el-form-item label="可执行文件绝对路径" prop="path" :rules="requiredField('可执行文件绝对路径')"><el-input v-model="newTool.path" /></el-form-item>
      <el-form-item label="版本检测参数">
        <el-input v-model="newTool.versionArgs" type="textarea" :autosize="{ minRows: 2, maxRows: 12 }" resize="none" placeholder="每行一个参数，留空使用 --version" />
        <small>支持以 # 开头的整行注释。</small>
      </el-form-item>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    </el-form>
    <template #footer><div class="row-actions dialog-footer-actions"><el-button :disabled="saving" @click="newTool = undefined; problem = ''">取消</el-button><el-button type="primary" native-type="submit" form="new-tool-form" :loading="saving">保存工具</el-button></div></template>
  </Modal>

  <Modal v-if="item" :title="item.label + ' 版本管理'" wide :busy="busy" @close="selected = ''; problem = ''">
    <div class="form-stack">
      <div class="info-line">
        <Info :size="16" aria-hidden="true" />
        <div><strong>自动检测规则</strong><div>{{ detectionHint }}</div></div>
      </div>
      <el-form class="default-row" :disabled="busy" label-position="top" @submit.prevent>
        <el-form-item label="默认版本">
          <el-select :model-value="defaultValue" @change="selectDefault">
            <el-option value="" label="自动检测" />
            <el-option v-if="defaultValue === '#path'" value="#path" label="自定义路径" disabled />
            <el-option v-for="row in versions.filter(row => row.entry)" :key="row.name" :value="row.name"
              :label="row.entry?.available ? row.name : row.name + ' · 路径不可用'" :disabled="!row.entry?.available" />
          </el-select>
        </el-form-item>
        <el-button @click="editPath('default')">指定默认路径</el-button>
      </el-form>
      <code v-if="item.configured || item.path" class="default-path muted">{{ item.configured || item.path }}</code>

      <div class="version-heading">
        <h3>可用版本</h3>
        <div class="row-actions">
          <el-button :disabled="busy" @click="editPath('version')">登记本地版本</el-button>
          <el-button v-if="missing.length" type="primary" :disabled="busy" @click="install(missing)"><Download :size="16" />一键安装常用版本</el-button>
        </div>
      </div>
      <div v-if="installing.length" class="info-line install-status" role="status">
        <span>{{ cancelling ? '正在停止安装' : '正在安装 ' + installing.join('、') }}…</span>
        <el-button type="primary" text :disabled="cancelling" @click="cancelInstall">取消安装</el-button>
      </div>
      <p v-else-if="missing.length && (item.name === 'wails3' || item.name === 'wails') && !tools.some(tool => tool.name === 'go' && tool.path)" class="muted">安装 Wails 需要先配置 Go。</p>
      <p v-else-if="item.name === 'groovy' && !tools.some(tool => tool.name === 'java' && tool.path)" class="muted">运行 Groovy 需要先配置 JDK。</p>
      <p v-else-if="item.name === 'flutter' && !tools.some(tool => tool.name === 'git' && tool.path)" class="muted">安装 Flutter 需要先配置 Git。</p>
      <p v-else-if="item.name === 'pnpm' || item.name === 'yarn'" class="muted">运行 {{ item.label }} 需要 Node.js。{{ item.name === 'pnpm' ? 'pnpm 11 需要 Node.js 22.13 或更高版本。' : '' }}</p>
      <p v-if="!versions.length" class="muted">暂无已登记的版本。</p>
      <ul v-else class="version-list">
        <li v-for="row in versions" :key="row.name">
          <div class="version-details">
            <div><strong>{{ row.name }}</strong> <span class="muted">{{ row.entry?.available ? (row.entry.managed ? '已安装' : '本地版本') : row.entry ? '路径不可用' : '未安装' }}</span></div>
            <code v-if="row.entry" class="truncate muted" :title="row.entry.path">{{ row.entry.path }}</code>
            <small v-if="row.entry?.checkError" class="warning-text" :title="row.entry.checkError">检测失败</small>
            <small v-else-if="row.entry?.detectedVersion">{{ row.entry.detectedVersion }}</small>
          </div>
          <el-button v-if="row.entry && !row.entry.managed" type="primary" text :disabled="busy" @click="editPath('version', row.entry)">修改路径</el-button>
          <el-button v-else-if="row.preset && !row.entry?.available" type="primary" text :disabled="busy" @click="install([row.name])">{{ row.entry ? '重新安装' : '安装' }}</el-button>
        </li>
      </ul>

      <el-form v-if="pathForm" ref="form" :model="{ version, path }" :disabled="saving" label-position="top" class="form-stack path-form" @submit.prevent="savePath">
        <el-form-item v-if="pathForm === 'version'" label="版本号" prop="version" :rules="requiredField('版本号')">
          <el-input v-model="version" placeholder="例如 1.2.3" :maxlength="64" :readonly="updatingVersion" />
        </el-form-item>
        <el-form-item label="可执行文件绝对路径" prop="path" :rules="pathForm === 'version' ? requiredField('可执行文件绝对路径') : undefined">
          <el-input v-model="path" :placeholder="pathForm === 'default' ? '留空时自动检测' : '粘贴本地可执行文件路径'" />
        </el-form-item>
        <div class="row-actions path-actions">
          <el-button @click="pathForm = undefined; problem = ''">取消</el-button>
          <el-button type="primary" native-type="submit" :loading="saving">保存路径</el-button>
        </div>
      </el-form>
      <div v-if="problem" class="inline-error tool-error" role="alert">{{ problem }}</div>
    </div>
  </Modal>
</template>

<style scoped lang="scss">
.tool-label { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; }
.default-row {
  display: grid;
  grid-template-columns: minmax(140px, 1fr) auto;
  align-items: end;
  gap: 10px;

  :deep(.ep-form-item) { margin-bottom: 0; }
}
.default-path, .version-details code { font-size: 11px; }
.default-path { overflow-wrap: anywhere; margin-top: -5px; }
.version-heading, .version-list li, .install-status { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.version-heading h3 { font-size: 14px; }
.version-list { padding: 0; margin: 0; list-style: none; border: 1px solid var(--line); border-radius: 8px; }
.version-list li { padding: 9px 12px; min-height: 46px; font-size: 12px; }
.version-list li + li, .path-form { border-top: 1px solid var(--line); }
.version-details { display: grid; gap: 4px; min-width: 0; }
.version-details span { margin-left: 6px; font-size: 11px; }
.path-form { padding-top: 12px; }
.path-actions { justify-content: flex-end; }
.tool-error { white-space: pre-wrap; }
</style>

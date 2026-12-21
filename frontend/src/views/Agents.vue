<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Events } from '@wailsio/runtime'
import { ArrowLeft, Database, Download, FileKey2, MonitorCheck, Plus, RefreshCw, RotateCw, Server, Terminal } from 'lucide-vue-next'
import AgentCards from '../components/AgentCards.vue'
import AgentCertificateDialog from '../components/AgentCertificateDialog.vue'
import AgentConfigHelp from '../components/AgentConfigHelp.vue'
import AgentDownloadDialog from '../components/AgentDownloadDialog.vue'
import AgentSetupDialog from '../components/AgentSetupDialog.vue'
import AgentUpdateDialog from '../components/AgentUpdateDialog.vue'
import Modal from '../components/Modal.vue'
import Status from '../components/Status.vue'
import { returnToPath } from '../router'
import { agentTags } from '../agentSetup'
import { api, copyText, errorText, formatBytes, formatTime, useStudio, type AgentCertificate, type AgentNode, type AgentOperation, type AgentToolPreset, type Execution } from '../studio'

const store = useStudio()
const router = useRouter()
const route = useRoute()
const nodes = shallowRef<AgentNode[]>([])
const loading = ref(false)
const loadError = ref('')
const problem = ref('')
const busy = ref(false)
const selectedID = computed(() => typeof route.query.agent === 'string' ? route.query.agent : '')
const selected = computed(() => nodes.value.find(node => node.id === selectedID.value))
const operations = ref<AgentOperation[]>([])
const executions = ref<Execution[]>([])
const historyPageSize = 5
const operationPage = ref(1)
const operationTotal = ref(0)
const executionPage = ref(1)
const executionTotal = ref(0)
const clearingHistory = ref<AgentNode>()
const createdConfig = ref('')
const downloadOpen = ref(false)
const setupOpen = ref(false)
const checked = ref<string[]>([])
const maintenance = shallowRef<{ nodes: AgentNode[]; mode: 'update' | 'batch' | 'restart' }>()
const editingOpen = ref(false)
const certificateOpen = ref(false)
const certificate = shallowRef<AgentCertificate>()
const editing = ref({ id: '', agentId: '', name: '', tags: '', max: 1, enabled: true, address: '', password: '' })
const removing = ref<AgentNode>()
const removingTool = ref<{ agentID: string; name: string; version: string }>()
const installing = ref<{ agentID: string; name: string; version: string; packagePath: string; downloadUrl: string; sha256: string; installType: string; executable: string; verify: string; update: boolean }>()
const catalog = ref<Awaited<ReturnType<typeof api.Tools>>>([])
const source = ref('file')
const presets = ref<AgentToolPreset[]>([])
const installMode = ref('manual')
const presetName = ref('')
const requestedVersions = ref<string[]>([])
const installNode = computed(() => nodes.value.find(node => node.id === installing.value?.agentID))
const preset = computed(() => presets.value.find(item => item.name === presetName.value))
const missingPresets = computed(() => preset.value?.versions?.filter(version =>
  !installNode.value?.capabilities.toolchains?.some(tool => tool.name === presetName.value && tool.version === version),
) ?? [])
const management: Record<string, string> = { PENDING_APPROVAL: '待配置', ENABLED: '已启用', DISABLED: '已禁用' }
const operationStatus: Record<string, string> = { PENDING: '待下发', SENT: '已下发', ACKNOWLEDGED: '已接收', SUCCEEDED: '成功', FAILED: '失败', CANCELLED: '已取消' }
const toolStages: Record<string, string> = {
  uploading: '上传安装包', upload_verify: '校验上传的安装包', downloading: 'Agent 下载安装包',
  installing: 'Agent 安装中', verifying: 'Agent 校验中',
}
const displayedOperations = computed(() => operations.value.map(row => {
  const installing = ['toolchain.install', 'toolchain.update'].includes(row.kind) &&
    ['PENDING', 'SENT', 'ACKNOWLEDGED'].includes(row.status)
  const progress = row.progress
  const uploadFinished = row.status === 'ACKNOWLEDGED' && (progress?.stage === 'uploading' || progress?.stage === 'upload_verify')
  if (!installing) return { ...row, stage: '', bytesText: '', percentage: null }
  if (!progress || uploadFinished) {
    return { ...row, stage: row.status === 'ACKNOWLEDGED' ? 'Agent 安装中' : '等待分发', bytesText: '', percentage: null }
  }
  const transferring = progress.stage === 'uploading' || progress.stage === 'downloading'
  const hasTotal = transferring && progress.total > 0
  return {
    ...row, stage: toolStages[progress.stage] || '',
    bytesText: hasTotal ? `${formatBytes(progress.bytes)} / ${formatBytes(progress.total)}` : transferring && progress.bytes > 0 ? formatBytes(progress.bytes) : '',
    percentage: hasTotal ? Math.min(100, Math.floor(progress.bytes / progress.total * 100)) : null,
  }
}))
let refreshTimer: ReturnType<typeof setTimeout>
let unsubscribe: (() => void) | undefined
let historyRequest = 0
let nodeRequest = 0

function openNode(id: string) {
  const target = { path: '/agents', query: { agent: id } }
  if (selectedID.value) void router.replace(target)
  else void router.push(target)
}

async function refresh() {
  const request = ++nodeRequest
  loading.value = true
  try {
    const items = await api.Agents() ?? []
    if (request !== nodeRequest) return
    loadError.value = ''
    const previous = selected.value?.id
    nodes.value = items
    if (selectedID.value && !selected.value) void router.replace('/agents')
    if (previous && previous === selected.value?.id) await loadOperations()
  } catch (reason) {
    if (request === nodeRequest) loadError.value = errorText(reason)
  } finally {
    if (request === nodeRequest) loading.value = false
  }
}

async function loadOperations() {
  const id = selectedID.value
  const request = ++historyRequest
  if (!id) return
  try {
    const [actions, runs] = await Promise.all([api.AgentOperations(id, operationPage.value), api.AgentExecutions(id, executionPage.value)])
    if (request === historyRequest && selectedID.value === id) {
      operations.value = actions.items ?? []
      operationTotal.value = actions.total
      operationPage.value = actions.page
      executions.value = runs.items ?? []
      executionTotal.value = runs.total
      executionPage.value = runs.page
    }
  } catch (reason) {
    if (request === historyRequest && selectedID.value === id) problem.value = errorText(reason)
  }
}

watch(() => selected.value?.id, id => {
  operations.value = []
  executions.value = []
  operationPage.value = executionPage.value = 1
  operationTotal.value = executionTotal.value = 0
  if (id) void loadOperations()
})
onMounted(() => {
  void refresh()
  unsubscribe = Events.On('studio:changed', () => {
    clearTimeout(refreshTimer)
    refreshTimer = setTimeout(() => { void refresh() }, 200)
  })
})
onUnmounted(() => {
  ++nodeRequest
  ++historyRequest
  unsubscribe?.()
  clearTimeout(refreshTimer)
})

async function perform(action: () => Promise<unknown>, notice?: string) {
  if (busy.value) return
  busy.value = true
  problem.value = ''
  try {
    await action()
    if (notice) store.tell(notice)
    await refresh()
  } catch (reason) { problem.value = errorText(reason) }
  finally { busy.value = false }
}

function edit(node?: AgentNode) {
  problem.value = ''
  certificate.value = node?.tlsCertificate ?? undefined
  editing.value = { id: node?.id ?? '', agentId: node?.id ?? '', name: node?.name ?? '', tags: node?.tags?.join(', ') ?? '',
    max: node?.maxConcurrency ?? 1, enabled: node?.management !== 'DISABLED', address: node?.address ?? '', password: '' }
  editingOpen.value = true
}

function closeEdit() {
  editing.value.password = ''
  certificate.value = undefined
  editingOpen.value = false
}

function useCertificate(value: AgentCertificate, address = '') {
  certificateOpen.value = false
  if (!editingOpen.value) edit(selected.value)
  const form = editing.value
  // 绑定证书只升级协议，不能用证书中的主机覆盖已保存口令的连接目标。
  if (form.address.trim()) {
    const original = form.address.trim()
    form.address = /^https?:\/\//i.test(original) ? original.replace(/^http:/i, 'https:') : address || original
  } else form.address = address
  problem.value = ''
  certificate.value = value
}

async function pickCertificate() {
  if (busy.value) return
  busy.value = true
  try {
    const value = await api.PickAgentCertificate()
    if (value) useCertificate(value)
  } catch (reason) { problem.value = errorText(reason) }
  finally { busy.value = false }
}

function createNode() {
  void perform(async () => {
    createdConfig.value = await api.CreateAgentConfig()
  })
}

async function copyControllerCertificate() {
  const id = editing.value.agentId.trim()
  await perform(async () => {
    const pem = await api.AgentControllerCertificate(id)
    await copyText(JSON.stringify({ controllerCertificates: { [id]: pem } }, null, 2))
  }, '已复制客户端证书配置，请合并到服务器 agent.json 并重启 Agent')
}

function closeSetup(id: string) {
  setupOpen.value = false
  if (id) openNode(id)
  void refresh()
}

function closeMaintenance(completed: string[]) {
  if (maintenance.value?.mode !== 'restart') {
    const done = new Set(completed)
    checked.value = checked.value.filter(id => !done.has(id))
  }
  maintenance.value = undefined
  void refresh()
}

async function copyAgentConfig() {
  try {
    await copyText(createdConfig.value)
    store.tell('Agent 配置已复制')
  } catch (reason) {
    problem.value = errorText(reason)
  }
}

function save() {
  const node = editing.value
  if (!editingOpen.value) return
  void perform(async () => {
    const saveNode = node.id ? api.SaveAgent : api.AddAgent
    const saved = await saveNode({ id: node.id || node.agentId, name: node.name, tags: agentTags(node.tags),
      maxConcurrency: node.max, enabled: node.enabled, address: node.address, password: node.password,
      tlsCertificate: certificate.value?.pem ?? '' })
    closeEdit()
    openNode(saved.id)
  }, node.id ? '节点已保存' : '节点已添加')
}

function remove() {
  const id = removing.value?.id
  if (!id) return
  void perform(async () => {
    await api.DeleteAgent(id)
    removing.value = undefined
  }, '节点已移除')
}

function openInstall(name = '') {
  const node = selected.value
  if (!node) return
  void perform(async () => {
    const [tools, options] = await Promise.all([api.Tools(), api.AgentToolPresets(node.id)])
    catalog.value = tools ?? []
    presets.value = options ?? []
    const preferred = name ? presets.value.find(tool => tool.name === name) : presets.value[0]
    installMode.value = preferred ? 'preset' : 'manual'
    presetName.value = preferred?.name || presets.value[0]?.name || ''
    requestedVersions.value = []
    source.value = 'file'
    installing.value = { agentID: node.id, name, version: '', packagePath: '', downloadUrl: '', sha256: '', installType: 'zip', executable: '', verify: '', update: !!name }
  })
}

function installPresets() {
  const node = installNode.value
  if (!node || !preset.value) return
  const versions = requestedVersions.value.length
    ? requestedVersions.value.filter(version => missingPresets.value.includes(version))
    : missingPresets.value
  if (!versions.length) return
  void perform(async () => {
    const queued = await api.InstallAgentToolPresets(node.id, presetName.value, versions)
    store.tell(queued ? `已将 ${queued} 个版本加入安装队列` : '选中版本已安装或已加入队列')
    installing.value = undefined
  })
}

function install() {
  const node = installNode.value
  const form = installing.value
  if (!node || !form) return
  void perform(async () => {
    await api.InstallAgentTool({
      agentId: node.id, name: form.name, version: form.version.trim(), packagePath: source.value === 'file' ? form.packagePath.trim() : '',
      downloadUrl: source.value === 'url' ? form.downloadUrl.trim() : '', sha256: form.sha256.trim().toLowerCase(),
      installType: form.installType, executable: form.executable.trim(), verifyArguments: form.verify.split(/\r?\n/).map(value => value.trim()).filter(Boolean),
      update: form.update,
    })
    installing.value = undefined
  }, '安装已加入节点命令队列')
}

function removeTool() {
  const tool = removingTool.value
  if (!tool) return
  void perform(async () => {
    await api.RemoveAgentTool(tool.agentID, tool.name, tool.version)
    removingTool.value = undefined
  }, '卸载已加入节点命令队列')
}

function clearOperations() {
  const id = clearingHistory.value?.id
  if (!id) return
  void perform(async () => {
    await api.ClearAgentOperations(id)
    if (selectedID.value === id) operationPage.value = 1
    clearingHistory.value = undefined
  }, '操作记录已清空')
}
</script>

<template>
  <section class="page agent-page">
    <header class="page-heading">
      <div><h1>远程 Agent</h1><p v-if="!selected">管理构建节点，查看资源和工具链。</p></div>
      <div class="row-actions">
        <el-button v-if="selected" class="icon-button" title="刷新" aria-label="刷新" :loading="loading" :disabled="busy" @click="refresh"><RefreshCw v-if="!loading" :size="15" /></el-button>
        <el-button @click="downloadOpen = true"><Download :size="15" />下载 Agent</el-button>
        <el-button :disabled="busy" @click="certificateOpen = true"><FileKey2 :size="15" />生成证书</el-button>
        <el-button v-if="selected" :disabled="busy" @click="returnToPath(router, '/agents')"><ArrowLeft :size="15" />返回列表</el-button>
        <template v-else>
          <el-button :disabled="busy" @click="createNode">创建节点</el-button>
          <el-button :disabled="busy" @click="edit()">添加节点</el-button>
          <el-button type="primary" :disabled="busy" @click="setupOpen = true"><Plus :size="16" />新建并接入节点</el-button>
        </template>
      </div>
    </header>
    <div v-if="problem && !editingOpen && !createdConfig && !installing && !removing && !removingTool && !clearingHistory" class="inline-error" role="alert">{{ problem }}</div>
    <div v-if="loadError" class="inline-error" role="alert">{{ loadError }}</div>
    <AgentCards v-model:checked="checked" :hidden="!!selected" :nodes="nodes" :loading="loading" :failed="!!loadError"
      :disabled="busy" @open="openNode" @refresh="refresh" @update="items => maintenance = { nodes: items, mode: 'batch' }">
      <template #empty>
        <p>新节点可以在同一窗口生成证书、创建配置并登记。已有运行中的 Agent 可直接添加。</p>
        <div class="row-actions">
          <el-button :disabled="busy" @click="edit()">添加节点</el-button>
          <el-button type="primary" :disabled="busy" @click="setupOpen = true"><Plus :size="15" />新建并接入节点</el-button>
        </div>
      </template>
    </AgentCards>
    <div v-if="selected" class="agent-grid">
      <section class="agent-panel agent-sidebar" aria-label="Agent 节点">
        <button v-for="node in nodes" :key="node.id" type="button" class="agent-node" :class="{ active: node.id === selectedID }" @click="openNode(node.id)">
          <Server :size="17" />
          <span><strong class="truncate" :title="node.name">{{ node.name }}</strong><small>{{ node.capabilities.platform.os || '待上报' }} {{ node.capabilities.platform.arch }}</small></span>
          <el-tag size="small" :type="node.connection === 'ONLINE' ? 'success' : 'info'">{{ node.connection === 'ONLINE' ? '在线' : '离线' }}</el-tag>
        </button>
      </section>
      <div class="agent-details">
        <section class="agent-panel">
          <header class="agent-heading">
            <div><h2>{{ selected.name }}</h2><small>最近心跳 {{ formatTime(selected.lastSeen) }}</small></div>
            <el-tag>{{ selected.management === 'ENABLED' && !selected.address ? '待配置' : management[selected.management] }}</el-tag>
          </header>
          <div class="row-actions agent-actions">
            <RouterLink class="button" :to="{ path: '/agent-monitor', query: { agent: selectedID } }"><MonitorCheck :size="15" />主机监控</RouterLink>
            <RouterLink class="button" :to="{ path: '/agent-shell', query: { agent: selectedID } }"><Terminal :size="15" />Agent Shell</RouterLink>
            <RouterLink class="button" :to="{ path: '/agent-database', query: { agentId: selectedID } }"><Database :size="15" />数据库</RouterLink>
            <el-button :disabled="busy" @click="edit(selected)">编辑</el-button>
            <el-button :disabled="busy || selected.management !== 'ENABLED' || !selected.address" @click="perform(() => api.TestAgent(selectedID), '节点连接正常')">测试连接</el-button>
            <el-button title="通过 SSH 重启一键部署的 Linux Agent，重新加载 agent.json"
              :disabled="busy || selected.management !== 'ENABLED' || !selected.address || !!selected.capabilities.platform.os && selected.capabilities.platform.os !== 'linux'"
              @click="maintenance = { nodes: [selected], mode: 'restart' }"><RotateCw :size="15" />重启 Agent</el-button>
            <el-button type="primary" plain :disabled="busy || selected.management !== 'ENABLED' || !selected.address"
              @click="maintenance = { nodes: [selected], mode: 'update' }"><RefreshCw :size="15" />一键更新 Agent</el-button>
            <el-button type="danger" plain :disabled="busy" @click="removing = selected">移除</el-button>
          </div>
          <div v-if="selected.connectionError" class="inline-error" role="alert">{{ selected.connectionError }}</div>
          <dl class="agent-metrics">
            <div class="node-address"><dt>Agent 地址</dt><dd>{{ selected.address || "待配置" }}</dd></div>
            <div v-if="selected.tlsCertificate"><dt>绑定证书有效期至</dt><dd :title="selected.tlsCertificate.fingerprint">{{ new Date(selected.tlsCertificate.expiresAt).toLocaleDateString('zh-CN') }}</dd></div>
            <div><dt>节点 ID</dt><dd><el-button link @click="copyText(selectedID)">复制节点 ID</el-button></dd></div>
            <div><dt>任务</dt><dd>{{ selected.health.runningTasks }} / {{ selected.health.maxConcurrency || selected.maxConcurrency }}</dd></div>
            <div><dt>CPU</dt><dd>{{ selected.health.resources.cpuCount || '—' }} 核 · {{ selected.health.resources.cpuUsage.toFixed(1) }}%</dd></div>
            <div><dt>可用内存</dt><dd>{{ formatBytes(selected.health.resources.memoryAvailable) }}</dd></div>
            <div><dt>可用磁盘</dt><dd>{{ formatBytes(selected.health.resources.diskAvailable) }}</dd></div>
            <div><dt>Agent 版本</dt><dd>{{ selected.version || '—' }}</dd></div>
            <div><dt>桌面端内置 Agent</dt><dd>{{ selected.bundledVersion || '未打包' }} <el-tag v-if="selected.versionStatus === 'available'" size="small">有新版本</el-tag></dd></div>
            <div><dt>标签</dt><dd>{{ selected.tags?.join('、') || '—' }}</dd></div>
            <div><dt>授权目录</dt><dd>{{ selected.capabilities.authorizedDirectories?.join('、') || '—' }}</dd></div>
            <div><dt>执行器</dt><dd>{{ selected.capabilities.executors?.join('、') || '—' }}</dd></div>
          </dl>
        </section>
        <section class="agent-panel">
          <header class="agent-heading">
            <h2>工具链</h2>
            <div class="row-actions">
              <el-button :disabled="busy || selected.connection !== 'ONLINE'" @click="perform(() => api.InspectAgentTools(selectedID), '检测已加入节点命令队列')">检测</el-button>
              <el-button type="primary" :disabled="busy || selected.connection !== 'ONLINE'" @click="openInstall()">分发工具链</el-button>
            </div>
          </header>
          <el-table class="agent-tools" :data="selected.capabilities.toolchains ?? []" size="small" empty-text="尚无上报的工具链">
            <el-table-column prop="name" label="工具" min-width="90" />
            <el-table-column label="版本" min-width="90"><template #default="{ row }">{{ row.version || '默认' }}</template></el-table-column>
            <el-table-column label="托管版本操作" min-width="155"><template #default="{ row }">
              <div v-if="row.version" class="row-actions">
                <el-button link type="primary" :disabled="busy || selected?.connection !== 'ONLINE'" @click="openInstall(row.name)">安装新版本</el-button>
                <el-button link type="danger" :disabled="busy || selected?.connection !== 'ONLINE'"
                  @click="removingTool = { agentID: selectedID, name: row.name, version: row.version }">卸载</el-button>
              </div>
            </template></el-table-column>
          </el-table>
        </section>
        <section class="agent-panel">
          <header class="agent-heading">
            <h2>操作记录</h2>
            <el-button type="danger" plain :disabled="busy || !operationTotal" @click="clearingHistory = selected">清空操作记录</el-button>
          </header>
          <el-table :data="displayedOperations" size="small" empty-text="暂无操作记录">
            <el-table-column label="操作" min-width="160"><template #default="{ row }">{{ row.label || '检测工具链' }}</template></el-table-column>
            <el-table-column label="结果" min-width="88"><template #default="{ row }">{{ operationStatus[row.status] || row.status }}</template></el-table-column>
            <el-table-column label="进度" min-width="180">
              <template #default="{ row }">
                <div v-if="row.stage" class="agent-operation-progress">
                  <span>{{ row.stage }}</span>
                  <el-progress v-if="row.percentage !== null" :percentage="row.percentage" :stroke-width="6" :aria-label="row.stage" />
                  <small v-if="row.bytesText">{{ row.bytesText }}</small>
                </div>
                <span v-else>—</span>
              </template>
            </el-table-column>
            <el-table-column prop="message" label="详情" min-width="130" show-overflow-tooltip />
            <el-table-column label="提交时间" min-width="145"><template #default="{ row }">{{ formatTime(row.createdAt) }}</template></el-table-column>
          </el-table>
          <el-pagination v-if="operationTotal > historyPageSize" class="agent-pagination" aria-label="操作记录分页" :current-page="operationPage"
            :page-size="historyPageSize" :total="operationTotal" layout="prev, pager, next, total"
            @update:current-page="page => { operationPage = page; loadOperations() }" />
        </section>
        <section class="agent-panel">
          <header class="agent-heading"><h2>最近执行</h2></header>
          <el-table :data="executions" size="small" empty-text="此节点暂未执行构建">
            <el-table-column label="执行" min-width="160"><template #default="{ row }">
              <RouterLink :to="'/executions/' + row.id">{{ row.projectName }} #{{ row.number }}</RouterLink>
            </template></el-table-column>
            <el-table-column label="状态" min-width="95"><template #default="{ row }"><Status :status="row.status" /></template></el-table-column>
            <el-table-column label="创建时间" min-width="95"><template #default="{ row }">{{ formatTime(row.createdAt) }}</template></el-table-column>
          </el-table>
          <el-pagination v-if="executionTotal > historyPageSize" class="agent-pagination" aria-label="最近执行分页" :current-page="executionPage"
            :page-size="historyPageSize" :total="executionTotal" layout="prev, pager, next, total"
            @update:current-page="page => { executionPage = page; loadOperations() }" />
        </section>
      </div>
    </div>

    <AgentSetupDialog v-if="setupOpen" @close="closeSetup" />
    <AgentUpdateDialog v-if="maintenance" :nodes="maintenance.nodes" :mode="maintenance.mode" @close="closeMaintenance" />
    <AgentDownloadDialog v-if="downloadOpen" :platform="selected?.capabilities.platform.os || store.info?.platform"
      :arch="selected?.capabilities.platform.arch" @close="downloadOpen = false" />
    <Modal v-if="editingOpen" :title="editing.id ? '编辑节点' : '添加节点'" :busy="busy" @close="closeEdit">
      <el-form label-position="top" class="form-stack" :disabled="busy" @submit.prevent="save">
        <p v-if="!editing.id" class="muted">请使用本机生成的节点 ID、客户端证书和口令。首次接入已有 Agent 时，需在服务器登记本机客户端证书。</p>
        <p v-else class="muted">这里的设置保存后在控制端生效。修改服务器上的 agent.json 后，请在节点空闲时重启 Agent。</p>
        <el-form-item label="节点名称"><el-input v-model="editing.name" /></el-form-item>
        <el-form-item label="Agent 地址"><el-input v-model="editing.address" placeholder="https://agent.example.com:18765" />
          <small>仅支持 HTTPS，服务器和控制端必须互相验证证书。</small>
        </el-form-item>
        <el-form-item label="HTTPS 服务器证书">
          <div class="certificate-field">
            <div v-if="certificate" class="certificate-info">
              <strong>{{ certificate.host }}</strong> · 有效期至 {{ new Date(certificate.expiresAt).toLocaleDateString('zh-CN') }}
              <code>{{ certificate.fingerprint }}</code>
            </div>
            <small v-else>默认使用系统信任。自签名证书请选择服务器的公开证书 server.crt。</small>
            <div class="row-actions">
              <el-button size="small" @click="pickCertificate">{{ certificate ? '更换证书' : '选择证书' }}</el-button>
              <el-button size="small" @click="certificateOpen = true"><FileKey2 :size="14" />生成证书</el-button>
              <el-button v-if="certificate" link type="primary" @click="certificate = undefined">恢复系统信任</el-button>
            </div>
          </div>
        </el-form-item>
        <el-form-item label="节点 ID（agentId）">
          <el-input v-model="editing.agentId" :readonly="!!editing.id" placeholder="输入 Agent 配置中的节点 ID" />
          <small v-if="editing.id">节点 ID 固定，用于证书绑定、口令认证和任务归属。</small>
        </el-form-item>
        <el-form-item label="双向 TLS 客户端证书">
          <div class="certificate-field">
            <div><el-button size="small" :disabled="!editing.agentId.trim()" @click="copyControllerCertificate">复制客户端证书配置</el-button></div>
            <small>新建模板和一键部署已自动配置。旧节点升级或更换控制端时，将复制的条目合并到 agent.json 的 controllerCertificates，保留其他 ID，重启 Agent 并保存节点。客户端私钥只保存在本机。</small>
          </div>
        </el-form-item>
        <el-form-item label="连接口令（password）">
          <el-input v-model="editing.password" type="password" show-password autocomplete="new-password" :placeholder="editing.id ? '留空沿用已保存的口令' : '输入 Agent 配置中的口令'" />
        </el-form-item>
        <el-form-item label="标签"><el-input v-model="editing.tags" placeholder="用逗号或空格分隔" /></el-form-item>
        <el-form-item label="最大并发数"><el-input-number v-model="editing.max" :min="1" :max="64" /></el-form-item>
        <el-form-item label="启用节点"><el-switch v-model="editing.enabled" /></el-form-item>
        <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
        <div class="dialog-actions"><el-button @click="closeEdit">取消</el-button><el-button native-type="submit" type="primary" :loading="busy">保存</el-button></div>
      </el-form>
    </Modal>
    <AgentCertificateDialog v-if="certificateOpen" :address="editingOpen ? editing.address : selected?.address ?? ''"
      :for-node="editingOpen || !!selected" @close="certificateOpen = false" @apply="useCertificate" />
    <Modal v-if="createdConfig" title="创建节点" width="min(760px, calc(100vw - 40px))" @close="createdConfig = ''; problem = ''">
      <div class="form-stack">
        <p>填写服务器证书和私钥路径，将模板保存为 <code>agent.json</code>。启动 Agent 后，在本机「添加节点」中填写 HTTPS 地址、节点 ID 和口令。自签名服务器证书需选择对应的 server.crt。</p>
        <el-input class="agent-config-json" :model-value="createdConfig" type="textarea" :autosize="{ minRows: 8, maxRows: 12 }" readonly aria-label="Agent JSON 配置模板" />
        <AgentConfigHelp />
        <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      </div>
      <template #footer><div class="row-actions dialog-footer-actions"><el-button type="primary" @click="copyAgentConfig">复制 JSON 模板</el-button></div></template>
    </Modal>
    <Modal v-if="removing" title="移除 Agent" :busy="busy" @close="removing = undefined">
      <p>移除 {{ removing.name }} 将删除本机口令和客户端私钥。请同时在服务器撤销对应的凭据和证书。重新添加时需要重新登记客户端证书。</p>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      <div class="dialog-actions"><el-button @click="removing = undefined">取消</el-button><el-button type="danger" :loading="busy" @click="remove">移除</el-button></div>
    </Modal>
    <Modal v-if="clearingHistory" title="清空操作记录" :busy="busy" @close="clearingHistory = undefined">
      <p>清空「{{ clearingHistory.name }}」的操作记录，已提交的操作会继续执行。</p>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      <div class="dialog-actions"><el-button @click="clearingHistory = undefined">取消</el-button><el-button type="danger" :loading="busy" @click="clearOperations">清空</el-button></div>
    </Modal>
    <Modal v-if="removingTool" title="卸载托管工具版本" :busy="busy" @close="removingTool = undefined">
      <p>从 Agent 卸载 {{ removingTool.name }} {{ removingTool.version }}。</p>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      <div class="dialog-actions"><el-button @click="removingTool = undefined">取消</el-button><el-button type="danger" :loading="busy" @click="removeTool">卸载</el-button></div>
    </Modal>
    <Modal v-if="installing" :title="installing.update ? '安装新版本' : '安装工具链'" :busy="busy" @close="installing = undefined">
      <el-form label-position="top" class="form-stack" :disabled="busy" @submit.prevent>
        <el-form-item label="安装方式">
          <el-radio-group v-model="installMode" aria-label="安装方式">
            <el-radio-button value="preset" label="常用版本" :disabled="!presets.length" />
            <el-radio-button value="manual" label="手动分发" />
          </el-radio-group>
          <small v-if="!presets.length" class="install-mode-hint">此节点暂无可用的常用版本，可以手动分发。</small>
        </el-form-item>
        <template v-if="installMode === 'preset'">
          <el-form-item label="工具">
            <el-select v-model="presetName" filterable @change="requestedVersions = []">
              <el-option v-for="item in presets" :key="item.name" :label="item.label" :value="item.name" />
            </el-select>
          </el-form-item>
          <el-form-item label="待安装版本">
            <el-select v-model="requestedVersions" multiple clearable placeholder="默认安装全部缺失的常用版本">
              <el-option v-for="version in missingPresets" :key="version" :label="version" :value="version" />
            </el-select>
            <small v-if="!missingPresets.length">常用版本已安装。</small>
            <small v-else>在 {{ installNode?.capabilities.platform.os }}/{{ installNode?.capabilities.platform.arch }} 上下载并安装。</small>
            <small v-if="presetName === 'git'" class="install-mode-hint">
              从 GitHub 下载便携版 Git。系统未安装 Git 时，Agent 将自动使用托管版本拉取源码和执行构建。旧版 Agent 请先更新。
            </small>
            <small v-if="presetName === 'pnpm' || presetName === 'yarn'" class="install-mode-hint">
              运行 {{ preset?.label }} 需要 Node.js。{{ presetName === 'pnpm' ? 'pnpm 11 需要 Node.js 22.13 或更高版本。' : '' }}旧版 Agent 请先更新。
            </small>
          </el-form-item>
          <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
          <div class="dialog-actions">
            <el-button @click="installing = undefined">取消</el-button>
            <el-button type="primary" :loading="busy" :disabled="!missingPresets.length" @click="installPresets">
              {{ requestedVersions.length ? '安装所选版本' : '一键安装常用版本' }}
            </el-button>
          </div>
        </template>
      </el-form>
      <el-form v-if="installMode === 'manual'" label-position="top" class="form-stack" :disabled="busy" @submit.prevent="install">
        <el-form-item label="工具"><el-select v-model="installing.name" filterable><el-option v-for="tool in catalog" :key="tool.name" :label="tool.label" :value="tool.name" /></el-select></el-form-item>
        <el-form-item label="版本"><el-input v-model="installing.version" /></el-form-item>
        <el-form-item label="安装包来源">
          <el-radio-group v-model="source" aria-label="安装包来源">
            <el-radio-button value="file" label="控制端文件" />
            <el-radio-button value="url" label="HTTPS 下载" />
          </el-radio-group>
        </el-form-item>
        <el-form-item v-if="source === 'file'" label="安装包路径"><el-input v-model="installing.packagePath" /></el-form-item>
        <el-form-item v-else label="下载地址"><el-input v-model="installing.downloadUrl" /></el-form-item>
        <el-form-item label="SHA-256"><el-input v-model="installing.sha256" /></el-form-item>
        <el-form-item label="归档格式"><el-select v-model="installing.installType"><el-option label="ZIP" value="zip" /><el-option label="TAR.GZ" value="tar.gz" /></el-select></el-form-item>
        <el-form-item label="包内可执行文件">
          <el-input v-model="installing.executable" placeholder="bin/tool" />
          <small v-if="installing.name === 'git'">请使用可独立运行的 Git 压缩包，填写包内路径，例如 {{ installNode?.capabilities.platform.os === 'windows' ? 'cmd/git.exe' : 'bin/git' }}。</small>
        </el-form-item>
        <el-form-item label="验证参数"><el-input v-model="installing.verify" type="textarea" placeholder="可选，每行一个参数" /></el-form-item>
        <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
        <div class="dialog-actions"><el-button @click="installing = undefined">取消</el-button><el-button native-type="submit" type="primary" :loading="busy">分发</el-button></div>
      </el-form>
    </Modal>
  </section>
</template>

<style scoped>
.agent-page { gap: 14px; grid-template-columns: minmax(0, 1fr); }
.page-heading .row-actions { flex-wrap: wrap; justify-content: flex-end; }
.page-heading h1 { white-space: nowrap; }
.certificate-field { display: grid; width: 100%; gap: 9px; line-height: 1.55; }
.certificate-info { border-radius: 8px; background: var(--canvas); padding: 10px 12px; font-size: 12px; overflow-wrap: anywhere; }
.certificate-info code { display: block; font-size: 11px; }
.agent-config-json :deep(textarea) { font: 13px/1.6 'Cascadia Mono', Consolas, monospace; }
.agent-grid { display: grid; grid-template-columns: minmax(180px, 240px) minmax(0, 1fr); gap: 16px; align-items: start; }
.agent-panel { min-width: 0; border: 1px solid var(--ep-border-color); border-radius: 12px; background: var(--ep-bg-color); padding: 16px; }
.agent-details { display: grid; gap: 16px; min-width: 0; grid-template-columns: minmax(0, 1fr); }
.agent-sidebar { padding: 7px; max-height: calc(100vh - 185px); overflow-y: auto; position: sticky; top: 14px; }
.agent-heading { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.agent-heading h2 { margin: 0; font-size: 17px; overflow-wrap: anywhere; }
.agent-node { appearance: none; width: 100%; border: 0; background: transparent; color: inherit; padding: 10px 8px; border-radius: 8px; display: flex; gap: 8px; align-items: center; cursor: pointer; text-align: left; }
.agent-node.active { background: var(--ep-color-primary-light-9); }
.agent-node span:nth-child(2) { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.agent-node strong { display: block; font-size: 13px; }
.agent-node small { display: block; margin-top: 4px; font-size: 11px; }
.agent-actions, .agent-tools { margin: 12px 0; flex-wrap: wrap; }
.agent-pagination { justify-content: flex-end; margin-top: 12px; }
.agent-operation-progress { display: grid; gap: 3px; }
.agent-metrics { display: grid; grid-template-columns: repeat(auto-fit, minmax(135px, 1fr)); gap: 12px 16px; overflow-wrap: anywhere; }
.node-address { grid-column: span 2; }
.agent-metrics dt, small { color: var(--ep-text-color-secondary); }
.agent-metrics dd { margin: 5px 0 0; }
.install-mode-hint { display: block; width: 100%; }
@media (max-width: 1050px) { .agent-grid { grid-template-columns: minmax(150px, 185px) minmax(0, 1fr); } }
</style>

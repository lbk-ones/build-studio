<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Events } from '@wailsio/runtime'
import { Download, Plus, RefreshCw, Server } from 'lucide-vue-next'
import AgentDownloadDialog from '../components/AgentDownloadDialog.vue'
import Modal from '../components/Modal.vue'
import Status from '../components/Status.vue'
import { api, copyText, errorText, formatBytes, formatTime, useStudio, type AgentNode, type AgentOperation, type AgentToolPreset, type Execution } from '../studio'

const store = useStudio()
const nodes = ref<AgentNode[]>([])
const problem = ref('')
const busy = ref(false)
const selectedID = ref('')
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
const editingOpen = ref(false)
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

async function refresh() {
  try {
    nodes.value = await api.Agents() ?? []
    if (!selected.value) selectedID.value = nodes.value[0]?.id ?? ''
    await loadOperations()
  } catch (reason) { problem.value = errorText(reason) }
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

watch(selectedID, () => {
  operations.value = []
  executions.value = []
  operationPage.value = executionPage.value = 1
  operationTotal.value = executionTotal.value = 0
  void loadOperations()
})
onMounted(() => {
  void refresh()
  unsubscribe = Events.On('studio:changed', () => {
    clearTimeout(refreshTimer)
    refreshTimer = setTimeout(() => { void refresh() }, 200)
  })
})
onUnmounted(() => {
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
  editing.value = { id: node?.id ?? '', agentId: node?.id ?? '', name: node?.name ?? '', tags: node?.tags?.join(', ') ?? '',
    max: node?.maxConcurrency ?? 1, enabled: node?.management !== 'DISABLED', address: node?.address ?? '', password: '' }
  editingOpen.value = true
}

function closeEdit() {
  editing.value.password = ''
  editingOpen.value = false
}

function createNode() {
  void perform(async () => {
    createdConfig.value = await api.CreateAgentConfig()
  })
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
    const saved = await saveNode({ id: node.id || node.agentId, name: node.name, tags: [...new Set(node.tags.split(/[,，\s]+/).filter(Boolean))],
      maxConcurrency: node.max, enabled: node.enabled, address: node.address, password: node.password })
    selectedID.value = saved.id
    closeEdit()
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
      <div><h1>远程 Agent</h1><p>创建节点生成配置，添加节点登记已配置的 Agent。</p></div>
      <div class="row-actions">
        <el-button :disabled="busy" @click="refresh"><RefreshCw :size="15" />刷新</el-button>
        <el-button @click="downloadOpen = true"><Download :size="15" />下载 Agent</el-button>
        <el-button :disabled="busy" @click="createNode">创建节点</el-button>
        <el-button type="primary" :disabled="busy" @click="edit()"><Plus :size="16" />添加节点</el-button>
      </div>
    </header>
    <div v-if="problem && !editingOpen && !createdConfig && !installing && !removing && !removingTool && !clearingHistory" class="inline-error" role="alert">{{ problem }}</div>
    <div class="agent-grid">
      <section class="agent-panel" aria-label="Agent 节点">
        <div v-if="!nodes.length" class="empty-state compact">还没有远程节点</div>
        <button v-for="node in nodes" :key="node.id" type="button" class="agent-node" :class="{ active: node.id === selectedID }" @click="selectedID = node.id">
          <Server :size="17" />
          <span><strong>{{ node.name }}</strong><small>{{ node.capabilities.platform.os || '待上报' }} {{ node.capabilities.platform.arch }}</small></span>
          <el-tag size="small" :type="node.connection === 'ONLINE' ? 'success' : 'info'">{{ node.connection === 'ONLINE' ? '在线' : '离线' }}</el-tag>
        </button>
      </section>
      <div v-if="selected" class="agent-details">
        <section class="agent-panel">
          <header class="agent-heading">
            <div><h2>{{ selected.name }}</h2><small>最近心跳 {{ formatTime(selected.lastSeen) }}</small></div>
            <el-tag>{{ selected.management === 'ENABLED' && !selected.address ? '待配置' : management[selected.management] }}</el-tag>
          </header>
          <div class="row-actions agent-actions">
            <el-button :disabled="busy" @click="edit(selected)">编辑</el-button>
            <el-button :disabled="busy || selected.management !== 'ENABLED' || !selected.address" @click="perform(() => api.TestAgent(selectedID), '节点连接正常')">测试连接</el-button>
            <el-button type="danger" plain :disabled="busy" @click="removing = selected">移除</el-button>
          </div>
          <div v-if="selected.connectionError" class="inline-error" role="alert">{{ selected.connectionError }}</div>
          <dl class="agent-metrics">
            <div><dt>Agent 地址</dt><dd>{{ selected.address || "待配置" }}</dd></div>
            <div><dt>节点 ID</dt><dd><el-button link @click="copyText(selectedID)">复制节点 ID</el-button></dd></div>
            <div><dt>任务</dt><dd>{{ selected.health.runningTasks }} / {{ selected.health.maxConcurrency || selected.maxConcurrency }}</dd></div>
            <div><dt>CPU</dt><dd>{{ selected.health.resources.cpuCount || '—' }} 核 · {{ selected.health.resources.cpuUsage.toFixed(1) }}%</dd></div>
            <div><dt>可用内存</dt><dd>{{ formatBytes(selected.health.resources.memoryAvailable) }}</dd></div>
            <div><dt>可用磁盘</dt><dd>{{ formatBytes(selected.health.resources.diskAvailable) }}</dd></div>
            <div><dt>Agent 版本</dt><dd>{{ selected.version || '—' }}</dd></div>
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

    <AgentDownloadDialog v-if="downloadOpen" :platform="selected?.capabilities.platform.os || store.info?.platform"
      :arch="selected?.capabilities.platform.arch" @close="downloadOpen = false" />
    <Modal v-if="editingOpen" :title="editing.id ? '编辑节点' : '添加节点'" :busy="busy" @close="closeEdit">
      <el-form label-position="top" class="form-stack" :disabled="busy" @submit.prevent="save">
        <p v-if="!editing.id" class="muted">登记已经配置好的 Agent。填写可访问的地址，用配置中的节点 ID 和口令进行 Basic 认证。</p>
        <el-form-item label="节点名称"><el-input v-model="editing.name" /></el-form-item>
        <el-form-item label="Agent 地址"><el-input v-model="editing.address" placeholder="http://192.168.1.10:18765" /></el-form-item>
        <el-form-item label="节点 ID（agentId）">
          <el-input v-model="editing.agentId" :readonly="!!editing.id" placeholder="输入 Agent 配置中的节点 ID" />
          <small v-if="editing.id">节点 ID 固定，用于 Basic 认证和任务归属。</small>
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
    <Modal v-if="createdConfig" title="创建节点 · Agent 配置模板" @close="createdConfig = ''; problem = ''">
      <div class="form-stack">
        <p>将 JSON 保存到 Agent 机器上的 <code>agent.json</code>。启动 Agent 后，在桌面端通过「添加节点」登记地址、节点 ID 和口令。</p>
        <el-input :model-value="createdConfig" type="textarea" :autosize="{ minRows: 8, maxRows: 12 }" readonly aria-label="Agent JSON 配置模板" />
        <dl class="agent-config-fields" aria-label="Agent 配置参数说明">
          <dt><code>listen</code></dt>
          <dd>Agent 的监听地址和端口。默认 <code>0.0.0.0:18765</code>，监听所有 IPv4 网卡。桌面端连接时填写服务器的实际 IP 和端口。</dd>
          <dt><code>agentId</code></dt>
          <dd>与顶层口令配对的节点 ID。桌面端登记时填写相同值，更新已有节点时保留原 ID。</dd>
          <dt><code>password</code></dt>
          <dd>与顶层节点 ID 配对的连接口令。模板随机生成，桌面端登记时填写同一个口令。</dd>
          <dt><code>controllers</code></dt>
          <dd>额外控制端的凭据。键是各控制端生成的节点 ID，值是对应的连接口令。每组 ID 和口令都必须唯一。只有一个控制端时可保留 <code>{}</code>。</dd>
          <dt><code>workDir</code></dt>
          <dd>任务工作区的根目录。有自定义目录时填写 Agent 机器上的绝对路径，留空时使用数据目录下的 <code>workspaces</code>。</dd>
          <dt><code>maxConcurrency</code></dt>
          <dd>Agent 同时运行的构建总数，所有控制端共享。可设为 1 至 64，模板默认 10。桌面端可为本控制端另设上限。</dd>
          <dt><code>authorizedDirectories</code></dt>
          <dd>允许复制到任务工作区的目录。键是目录别名，值是 Agent 机器上的绝对路径。没有授权目录时保留 <code>{}</code>。</dd>
          <dt><code>redactEnv</code></dt>
          <dd>需要在日志中脱敏的环境变量名，例如 <code>["DEPLOY_TOKEN"]</code>。Agent 会遮盖日志中出现的对应变量值。</dd>
          <dt><code>systemTools</code></dt>
          <dd>额外从 Agent 的 <code>PATH</code> 探测的命令名，例如 <code>["terraform"]</code>。保留 <code>[]</code> 时只探测内置命令。</dd>
        </dl>
        <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      </div>
      <template #footer><div class="row-actions dialog-footer-actions"><el-button type="primary" @click="copyAgentConfig">复制 JSON 模板</el-button></div></template>
    </Modal>
    <Modal v-if="removing" title="移除 Agent" :busy="busy" @close="removing = undefined">
      <p>移除 {{ removing.name }} 将删除桌面端保存的地址和口令。</p>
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
        <el-form-item label="包内可执行文件"><el-input v-model="installing.executable" placeholder="bin/tool" /></el-form-item>
        <el-form-item label="验证参数"><el-input v-model="installing.verify" type="textarea" placeholder="可选，每行一个参数" /></el-form-item>
        <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
        <div class="dialog-actions"><el-button @click="installing = undefined">取消</el-button><el-button native-type="submit" type="primary" :loading="busy">分发</el-button></div>
      </el-form>
    </Modal>
  </section>
</template>

<style scoped>
.agent-config-fields { display: grid; grid-template-columns: minmax(0, 155px) minmax(0, 1fr); gap: 10px 12px; margin: 0; font-size: 13px; line-height: 1.5; overflow-wrap: anywhere; }
.agent-config-fields dt { font-weight: 600; }
.agent-config-fields dd { margin: 0; color: var(--ep-text-color-secondary); }
.agent-grid { display: grid; grid-template-columns: minmax(180px, 240px) minmax(0, 1fr); gap: 16px; align-items: start; }
.agent-panel { border: 1px solid var(--ep-border-color); border-radius: 12px; background: var(--ep-bg-color); padding: 16px; }
.agent-details { display: grid; gap: 16px; }
.agent-heading { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.agent-heading h2 { margin: 0; font-size: 17px; }
.agent-node { appearance: none; width: 100%; border: 0; background: transparent; color: inherit; padding: 10px 8px; border-radius: 8px; display: flex; gap: 8px; align-items: center; cursor: pointer; text-align: left; }
.agent-node.active { background: var(--ep-color-primary-light-9); }
.agent-node span:nth-child(2) { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.agent-node small { display: block; margin-top: 4px; }
.agent-actions, .agent-tools { margin: 12px 0; flex-wrap: wrap; }
.agent-pagination { justify-content: flex-end; margin-top: 12px; }
.agent-operation-progress { display: grid; gap: 3px; }
.agent-metrics { display: grid; grid-template-columns: repeat(auto-fit, minmax(135px, 1fr)); gap: 12px 16px; overflow-wrap: anywhere; }
.agent-metrics dt, small { color: var(--ep-text-color-secondary); }
.agent-metrics dd { margin: 5px 0 0; }
.install-mode-hint { display: block; width: 100%; }
@media (max-width: 1050px) { .agent-grid { grid-template-columns: minmax(150px, 185px) minmax(0, 1fr); } }
</style>

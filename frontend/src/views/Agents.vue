<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Events } from '@wailsio/runtime'
import { Plus, RefreshCw, Server } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import Status from '../components/Status.vue'
import { api, copyText, errorText, formatBytes, formatTime, useStudio, type AgentNode, type AgentOperation, type Execution } from '../studio'

const store = useStudio()
const nodes = ref<AgentNode[]>([])
const problem = ref('')
const busy = ref(false)
const selectedID = ref('')
const selected = computed(() => nodes.value.find(node => node.id === selectedID.value))
const operations = ref<AgentOperation[]>([])
const executions = ref<Execution[]>([])
const setup = ref<{ node: AgentNode; password: string }>()
const editingOpen = ref(false)
const editing = ref({ id: '', name: '', tags: '', max: 1, enabled: true, address: '', password: '' })
const removing = ref<AgentNode>()
const removingTool = ref<{ agentID: string; name: string; version: string }>()
const installing = ref<{ name: string; version: string; packagePath: string; downloadUrl: string; sha256: string; installType: string; executable: string; verify: string; update: boolean }>()
const catalog = ref<Awaited<ReturnType<typeof api.Tools>>>([])
const source = ref('file')
const management: Record<string, string> = { PENDING_APPROVAL: '待配置', ENABLED: '已启用', DISABLED: '已禁用' }
const operationStatus: Record<string, string> = { PENDING: '待下发', SENT: '已下发', ACKNOWLEDGED: '已接收', SUCCEEDED: '成功', FAILED: '失败', CANCELLED: '已取消' }
let refreshTimer: ReturnType<typeof setTimeout>
let unsubscribe: (() => void) | undefined

async function refresh() {
  try {
    nodes.value = await api.Agents() ?? []
    if (!selected.value) selectedID.value = nodes.value[0]?.id ?? ''
    await loadOperations()
  } catch (reason) { problem.value = errorText(reason) }
}

async function loadOperations() {
  const id = selectedID.value
  try {
    const [actions, runs] = id ? await Promise.all([api.AgentOperations(id), api.AgentExecutions(id)]) : [[], []]
    if (selectedID.value === id) {
      operations.value = actions ?? []
      executions.value = runs ?? []
    }
  } catch (reason) { problem.value = errorText(reason) }
}

watch(selectedID, () => { operations.value = []; executions.value = []; void loadOperations() })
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
  editing.value = { id: node?.id ?? '', name: node?.name ?? '', tags: node?.tags?.join(', ') ?? '',
    max: node?.maxConcurrency ?? 1, enabled: node?.management !== 'DISABLED', address: node?.address ?? '', password: '' }
  editingOpen.value = true
}

function closeEdit() {
  editing.value.password = ''
  editingOpen.value = false
}

function generatePassword() {
  void perform(async () => {
    editing.value.password = await api.GenerateAgentPassword()
  })
}

function agentConfig() {
  if (!setup.value) return ''
  return JSON.stringify({ agentId: setup.value.node.id, password: setup.value.password }, null, 2)
}

function save() {
  const node = editing.value
  if (!editingOpen.value) return
  void perform(async () => {
    const saved = await api.SaveAgent({ id: node.id, name: node.name, tags: [...new Set(node.tags.split(/[,，\s]+/).filter(Boolean))],
      maxConcurrency: node.max, enabled: node.enabled, address: node.address, password: node.password })
    selectedID.value = saved.id
    if (node.password) setup.value = { node: saved, password: node.password }
    closeEdit()
  }, '节点已保存')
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
  void perform(async () => {
    catalog.value = await api.Tools() ?? []
    source.value = 'file'
    installing.value = { name, version: '', packagePath: '', downloadUrl: '', sha256: '', installType: 'zip', executable: '', verify: '', update: !!name }
  })
}

function install() {
  const node = selected.value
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
</script>

<template>
  <section class="page agent-page">
    <header class="page-heading">
      <div><h1>远程 Agent</h1></div>
      <div class="row-actions">
        <el-button :disabled="busy" @click="refresh"><RefreshCw :size="15" />刷新</el-button>
        <el-button type="primary" @click="edit()"><Plus :size="16" />添加节点</el-button>
      </div>
    </header>
    <div v-if="problem && !editingOpen && !installing && !removing && !removingTool" class="inline-error" role="alert">{{ problem }}</div>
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
            <el-table-column label="版本" min-width="90"><template #default="{ row }">{{ row.version || '系统' }}</template></el-table-column>
            <el-table-column label="托管版本操作" min-width="155"><template #default="{ row }">
              <div v-if="row.version" class="row-actions">
                <el-button link type="primary" :disabled="busy || selected?.connection !== 'ONLINE'" @click="openInstall(row.name)">安装新版本</el-button>
                <el-button link type="danger" :disabled="busy || selected?.connection !== 'ONLINE'"
                  @click="removingTool = { agentID: selectedID, name: row.name, version: row.version }">卸载</el-button>
              </div>
            </template></el-table-column>
          </el-table>
          <el-table v-if="operations.length" :data="operations" size="small">
            <el-table-column label="操作" min-width="160"><template #default="{ row }">{{ row.label || '检测工具链' }}</template></el-table-column>
            <el-table-column label="结果" min-width="88"><template #default="{ row }">{{ operationStatus[row.status] || row.status }}</template></el-table-column>
            <el-table-column prop="message" label="详情" min-width="130" show-overflow-tooltip />
          </el-table>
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
        </section>
      </div>
    </div>

    <Modal v-if="editingOpen" :title="editing.id ? '编辑节点' : '添加节点'" :busy="busy" @close="closeEdit">
      <el-form label-position="top" class="form-stack" :disabled="busy" @submit.prevent="save">
        <el-form-item label="节点名称"><el-input v-model="editing.name" /></el-form-item>
        <el-form-item label="Agent 地址"><el-input v-model="editing.address" placeholder="http://192.168.1.10:18765" /></el-form-item>
        <el-form-item label="连接口令">
          <el-input v-model="editing.password" type="password" show-password :placeholder="editing.id ? '留空沿用已保存的口令' : '输入或生成口令'">
            <template #append><el-button :disabled="busy" @click="generatePassword">生成口令</el-button></template>
          </el-input>
        </el-form-item>
        <el-form-item label="标签"><el-input v-model="editing.tags" placeholder="用逗号或空格分隔" /></el-form-item>
        <el-form-item label="最大并发数"><el-input-number v-model="editing.max" :min="1" :max="64" /></el-form-item>
        <el-form-item label="启用节点"><el-switch v-model="editing.enabled" /></el-form-item>
        <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
        <div class="dialog-actions"><el-button @click="closeEdit">取消</el-button><el-button native-type="submit" type="primary" :loading="busy">保存</el-button></div>
      </el-form>
    </Modal>
    <Modal v-if="setup" title="Agent 连接配置" @close="setup = undefined">
      <p>在远程机器的 agent.json 中填入以下字段，并设置 listen 为 Agent 的监听地址。</p>
      <pre>{{ agentConfig() }}</pre>
      <div class="dialog-actions"><el-button type="primary" @click="copyText(agentConfig())">复制配置字段</el-button></div>
    </Modal>
    <Modal v-if="removing" title="移除 Agent" :busy="busy" @close="removing = undefined">
      <p>移除 {{ removing.name }} 将删除桌面端保存的地址和口令。</p>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      <div class="dialog-actions"><el-button @click="removing = undefined">取消</el-button><el-button type="danger" :loading="busy" @click="remove">移除</el-button></div>
    </Modal>
    <Modal v-if="removingTool" title="卸载托管工具版本" :busy="busy" @close="removingTool = undefined">
      <p>从 Agent 卸载 {{ removingTool.name }} {{ removingTool.version }}。</p>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      <div class="dialog-actions"><el-button @click="removingTool = undefined">取消</el-button><el-button type="danger" :loading="busy" @click="removeTool">卸载</el-button></div>
    </Modal>
    <Modal v-if="installing" :title="installing.update ? '安装新版本' : '分发工具链'" :busy="busy" @close="installing = undefined">
      <el-form label-position="top" class="form-stack" @submit.prevent="install">
        <el-form-item label="工具"><el-select v-model="installing.name" filterable><el-option v-for="tool in catalog" :key="tool.name" :label="tool.label" :value="tool.name" /></el-select></el-form-item>
        <el-form-item label="版本"><el-input v-model="installing.version" /></el-form-item>
        <el-form-item label="安装包来源"><el-radio-group v-model="source"><el-radio-button value="file">控制端文件</el-radio-button><el-radio-button value="url">HTTPS 下载</el-radio-button></el-radio-group></el-form-item>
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
.agent-metrics { display: grid; grid-template-columns: repeat(auto-fit, minmax(135px, 1fr)); gap: 12px 16px; overflow-wrap: anywhere; }
.agent-metrics dt, small { color: var(--ep-text-color-secondary); }
.agent-metrics dd { margin: 5px 0 0; }
@media (max-width: 1050px) { .agent-grid { grid-template-columns: minmax(150px, 185px) minmax(0, 1fr); } }
</style>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Events } from '@wailsio/runtime'
import { CheckCircle2, RefreshCw } from 'lucide-vue-next'
import { api, errorText, type AgentNode, type Credential } from '../studio'
import Modal from './Modal.vue'

const props = defineProps<{ nodes: AgentNode[]; mode: 'update' | 'batch' | 'restart' }>()
const emit = defineEmits<{ close: [completed: string[]] }>()
const batch = props.mode === 'batch'
const restart = props.mode === 'restart'
const action = restart ? '重启' : '更新'

interface UpdateRow {
  node: AgentNode
  items: Credential[]
  credentialID: string
  state: 'ready' | 'running' | 'confirm' | 'failed' | 'success'
  stage: string
  problem: string
  fingerprint: string
  version: string
}

const rows = ref<UpdateRow[]>(props.nodes.map(node => ({
  node, items: [], credentialID: '', state: 'ready', stage: '', problem: '', fingerprint: '', version: '',
})))
const loading = ref(true)
const busy = ref(false)
const stop = ref(false)
const started = ref(false)
const completed = computed(() => rows.value.filter(row => row.state === 'success'))
const running = computed(() => rows.value.find(row => row.state === 'running'))
const skipped = computed(() => loading.value ? 0 : rows.value.filter(row => !row.credentialID).length)
const failed = computed(() => rows.value.filter(row => row.state === 'failed'))
const waiting = computed(() => rows.value.filter(row => row.state === 'confirm'))
const pending = computed(() => rows.value.filter(row => (row.state === 'ready' || row.state === 'failed') && credential(row)))
const reinstall = computed(() => pending.value.filter(row => row.node.versionStatus === 'current').length)
const shellChanges = computed(() => props.nodes.filter(node => {
  const shell = node.capabilities.shell
  return shell?.enabled && !shell.allowlistEnabled && !shell.native
}).map(node => node.name))
const finished = computed(() => completed.value.length === rows.value.length)
const credential = (row: UpdateRow) => row.items.find(item => item.id === row.credentialID)
function directory(node: AgentNode) {
  const port = node.address.match(/:(\d+)$/)?.[1] || (node.address.startsWith('http:') ? '80' : '443')
  return '~/buildstudio-agent-' + port
}

const unsubscribe = Events.On(restart ? 'agent:restart' : 'agent:update', ({ data }) => {
  if (running.value && running.value.node.id === data?.id) running.value.stage = data.stage
})
onUnmounted(() => unsubscribe())

onMounted(async () => {
  for (const row of rows.value) {
    try {
      const choices = await api.AgentUpdateCredentials(row.node.id) ?? []
      row.items = choices
      const previous = choices.find(item => item.id === row.node.sshCredentialId)
      if (previous) row.credentialID = previous.id
      else if (!row.node.sshCredentialId && choices.length === 1) row.credentialID = choices[0].id
      if (!choices.length) row.problem = '缺少同一主机的 SSH 凭证，请在「凭证管理」中添加。'
    } catch (error) { row.problem = errorText(error) }
  }
  loading.value = false
})

function choose(row: UpdateRow, id: string) {
  row.credentialID = id
  row.fingerprint = ''
  row.problem = ''
  row.state = 'ready'
}

// 各节点独立验证 SSH 主机和凭证。等待指纹确认的节点不阻塞其余节点。
async function run(queue: UpdateRow[], confirm = false) {
  if (busy.value || loading.value) return
  busy.value = true
  started.value = true
  stop.value = false
  try {
    for (const row of queue) {
      if (stop.value) break
      const item = credential(row)
      if (!item || row.state === 'success' || (row.state === 'confirm' && !confirm)) continue
      const pin = confirm ? row.fingerprint : ''
      row.state = 'running'
      row.stage = '检查节点状态'
      row.problem = row.fingerprint = ''
      try {
        const operation = restart ? api.RestartAgent : api.UpdateAgent
        const response = await operation({
          nodeId: row.node.id, address: row.node.address,
          credentialId: item.id, revision: item.revision, confirmedFingerprint: pin,
          expectedVersion: batch ? row.node.version : '',
        })
        if (response.fingerprint) {
          row.fingerprint = response.fingerprint
          row.state = 'confirm'
        } else {
          row.state = 'success'
          row.version = response.version
          row.problem = response.warning
        }
      } catch (error) {
        row.state = 'failed'
        row.problem = errorText(error)
      }
    }
  } finally { busy.value = false }
}

function close() {
  if (!busy.value) emit('close', completed.value.map(row => row.node.id))
}
</script>

<template>
  <Modal :title="batch ? '批量更新 Agent' : action + ' Agent'" :busy="busy"
    :width="batch ? 'min(730px, calc(100vw - 40px))' : 'min(540px, calc(100vw - 40px))'" @close="close">
    <div class="agent-update">
      <div v-if="!finished && restart" class="notice">
        <strong>通过 SSH 重启一键部署的 Linux Agent</strong>
        <p>按原启动方式重新加载 <code>agent.json</code>，保留当前程序、证书和配置。服务器和桌面应用会继续运行。</p>
        <p class="warning">节点会短暂离线。若有其他控制端共用此节点，请先确认它们的任务也已结束。</p>
      </div>
      <div v-else-if="!finished" class="notice">
        <strong>桌面端内置 Agent {{ nodes[0]?.bundledVersion || '未打包' }} · Linux x64 / ARM64</strong>
        <p>只替换程序，保留证书、私钥、agent.json 和原启动方式。重启或连接测试失败时会尝试恢复旧程序。</p>
        <p v-if="batch">依次更新已选凭证的节点，单台失败或需要核对指纹时继续处理其他节点。</p>
        <p v-if="shellChanges.length" class="warning">「{{ shellChanges.join('、') }}」升级后将默认开放原生终端和文件管理，命令使用 Agent 账户权限。若只允许预设命令，请先将 <code>shell.allowlistEnabled</code> 设为 <code>true</code>。</p>
        <p v-if="reinstall" class="warning">{{ batch ? reinstall + ' 个节点' : '当前节点' }}与内置版本相同，继续会重新安装并重启。</p>
        <p v-if="!batch && nodes[0]?.versionStatus === 'ahead'" class="warning">当前节点版本更高，继续会降级到内置版本。</p>
      </div>
      <div v-for="row in rows" :key="row.node.id" class="entry" :class="{ batch }">
        <div class="node">
          <strong>{{ row.node.name }}</strong>
          <span>{{ row.node.address }} · {{ row.node.version || '未知版本' }}</span>
          <small v-if="row.state !== 'success'"><code>{{ directory(row.node) }}/{{ restart ? 'agent.json' : 'buildstudio-agent' }}</code></small>
        </div>
        <div v-if="row.state === 'success'" role="status" class="success">
          <CheckCircle2 :size="16" />已{{ action }}并通过连接测试{{ row.version ? ' · ' + row.version : '' }}
        </div>
        <div v-else class="account">
          <el-select :model-value="row.credentialID" :aria-label="row.node.name + ' 的 SSH 凭证'" filterable
            :loading="loading" :disabled="busy || loading || !row.items.length" placeholder="选择原部署账户的 SSH 凭证"
            @update:model-value="id => choose(row, id)">
            <el-option v-for="item in row.items" :key="item.id" :value="item.id"
              :label="item.name + ' · ' + item.username + '@' + item.host" />
          </el-select>
          <small v-if="row.state === 'running'" class="progress" role="status">{{ row.stage }}…</small>
          <small v-else-if="row.state === 'failed'" class="warning">{{ action }}未通过</small>
          <small v-else-if="row.state === 'confirm'" class="warning">等待核对指纹</small>
          <small v-else-if="!loading && !row.credentialID" class="warning">未选凭证{{ batch ? '，本次跳过' : '' }}</small>
          <small v-else-if="!loading">{{ row.credentialID === row.node.sshCredentialId ? '沿用上次凭证' : action + '成功后记住此凭证' }}</small>
        </div>
        <div v-if="row.fingerprint" class="notice full" role="alert">
          请通过服务器控制台或管理员核对 {{ credential(row)?.host }} 的 SSH 主机指纹。仅对本次{{ action }}有效。
          <div><code>{{ row.fingerprint }}</code></div>
          <el-button type="primary" size="small" :disabled="busy" @click="run([row], true)">指纹一致，继续{{ action }}</el-button>
        </div>
        <div v-if="row.problem" class="inline-error full" role="alert">{{ row.problem }}</div>
      </div>
    </div>
    <template #footer>
      <div v-if="batch && running" class="active-stage truncate" role="status">{{ running.node.name }} · {{ running.stage }}…</div>
      <div class="row-actions dialog-footer-actions">
        <span v-if="batch" class="summary" role="status">共 {{ rows.length }} 台 · 成功 {{ completed.length }} · 失败 {{ failed.length }}
          <template v-if="waiting.length"> · 待确认 {{ waiting.length }}</template>
          <template v-if="skipped"> · 跳过 {{ skipped }}</template>
        </span>
        <el-button v-if="busy && batch" :disabled="stop" @click="stop = true">{{ stop ? '当前节点完成后停止' : '停止后续更新' }}</el-button>
        <el-button v-else :type="finished ? 'primary' : 'default'" :disabled="busy" @click="close">{{ finished ? '完成' : started ? '关闭' : '取消' }}</el-button>
        <el-button v-if="!finished && (busy || pending.length || !waiting.length)" type="primary" :loading="busy"
          :disabled="loading || busy || !pending.length" @click="run(pending)">
          <RefreshCw v-if="!busy" :size="15" />{{ busy ? '正在' + action : restart ? '确认重启' : pending.length && pending.length === failed.length ? '重试失败节点' : batch ? '更新并重启（' + pending.length + '）' : '更新并重启' }}
        </el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped lang="scss">
.agent-update { display: grid; gap: 12px; line-height: 1.65; font-size: 13px; overflow-wrap: anywhere; }
.entry, .node, .account { display: grid; gap: 6px; min-width: 0; }
.entry.batch { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); align-items: center; gap: 8px 16px; }
.entry + .entry { border-top: 1px solid var(--line); padding-top: 12px; }
.node { gap: 2px; }
.node span, small, .summary { color: var(--muted); font-size: 12px; }
.notice { padding: 10px 12px; background: var(--canvas); border: 1px solid var(--line); border-radius: 9px; }
.notice p { margin: 5px 0 0; color: var(--muted); }
.full { grid-column: 1 / -1; }
.full .ep-button { margin-top: 6px; }
code { font-size: 12px; user-select: text; }
.progress { color: var(--accent-dark); }
.active-stage { text-align: left; font-size: 12px; color: var(--accent-dark); margin-bottom: 8px; }
.warning, .notice .warning { color: #965712; }
.success { display: flex; align-items: center; gap: 8px; color: #137453; }
.summary { margin-right: auto; }
</style>

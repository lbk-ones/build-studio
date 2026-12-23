<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { Events } from '@wailsio/runtime'
import { Check, Copy, FileKey2, FileJson, ShieldCheck, UploadCloud } from 'lucide-vue-next'
import { agentConfigJSON, agentHTTPSAddress, agentPort, agentTags, databaseSetupIssue, type AgentTemplate } from '../agentSetup'
import { api, copyText, errorText, useStudio, type AgentCertificate, type AgentDeployResult, type Credential } from '../studio'
import Modal from './Modal.vue'
import AgentConfigHelp from './AgentConfigHelp.vue'
import { defaultDatabaseConnections } from '../database/connectionPool'

const emit = defineEmits<{ close: [addedID: string] }>()
const store = useStudio()
const target = ref('')
const directory = ref('/etc/buildstudio/tls')
const name = ref('')
const tags = ref('')
const max = ref(1)
const enabled = ref(true)
const busy = ref<'generate' | 'add' | 'deploy' | 'test'>()
const problem = ref('')
const addedID = ref('')
const copied = ref('')
const generated = shallowRef<{ target: string; address: string; cert: AgentCertificate; template: AgentTemplate }>()
const setup = computed(() => generated.value?.target === target.value.trim() ? generated.value : undefined)
const credentials = shallowRef<Credential[]>([])
const credentialID = ref('')
const ssh = computed(() => credentials.value.find(item => item.id === credentialID.value))
const autostart = ref(true)
const shellEnabled = ref(true)
const databaseEnabled = ref(false)
const databaseFileAccess = ref(false)
const databaseReadOnly = ref(false)
const databaseMaxSessions = ref(defaultDatabaseConnections)
const databaseIdleMinutes = ref(30)
const databaseHosts = ref('')
const database = computed(() => ({
  enabled: databaseEnabled.value,
  fileAccess: databaseFileAccess.value,
  readOnly: databaseReadOnly.value,
  maxSessions: databaseMaxSessions.value,
  idleMinutes: databaseIdleMinutes.value,
  allowedHosts: agentTags(databaseHosts.value),
}))
const databaseIssue = computed(() => databaseSetupIssue(database.value))
const overwrite = ref(false)
const reviewingOverwrite = ref(false)
const fingerprint = ref('')
const progress = ref('')
const deployment = ref<AgentDeployResult>()
const json = computed(() => setup.value
  ? agentConfigJSON(setup.value.template, setup.value.address, ssh.value ? undefined : directory.value, shellEnabled.value, database.value)
  : '')
const ready = computed(() => !databaseIssue.value && !!name.value.trim() && !!max.value && (ssh.value ? !!target.value.trim() : !!json.value))
const port = computed(() => agentPort(target.value) || '443')
const remoteDirectory = computed(() => '~/buildstudio-agent-' + port.value)

let unsubscribe: (() => void) | undefined
onMounted(async () => {
  unsubscribe = Events.On('agent:deploy', ({ data }) => {
    if (busy.value === 'deploy' && data?.id === setup.value?.template.agentId) progress.value = data.stage
  })
  try {
    credentials.value = (await api.Credentials() ?? []).filter(item => item.kind === 'ssh')
  } catch (error) { problem.value = errorText(error) }
})
onUnmounted(() => unsubscribe?.())
// 覆盖确认只对选定的主机、账户和端口有效。
watch([target, credentialID], () => { overwrite.value = false })
watch([target, credentialID, autostart, shellEnabled, database, overwrite, name, tags, max], () => {
  reviewingOverwrite.value = false
  fingerprint.value = ''
  problem.value = ''
})
watch(ssh, (item, previous) => {
  if (!item) return
  // SSH 端口只用于上传，不是 Agent 的监听端口。
  const host = item.host.replace(/:\d+$/, '')
  const oldHost = previous?.host.replace(/:\d+$/, '')
  if (!name.value.trim() || name.value === oldHost || name.value === generated.value?.cert.host) name.value = host
  if (target.value.replace(/^https?:\/\//i, '').replace(/\/$/, '').replace(/:\d+$/, '').toLowerCase() !== host.toLowerCase()) {
    target.value = host
  }
})

async function generate() {
  const host = target.value.trim()
  if (!host || busy.value || addedID.value || setup.value) return
  busy.value = 'generate'
  problem.value = ''
  try {
    const cert = await api.GenerateAgentCertificate(host)
    if (!cert) return
    const template: AgentTemplate = JSON.parse(await api.CreateAgentConfig())
    if (!name.value.trim() || name.value === generated.value?.cert.host) name.value = cert.host
    generated.value = { target: host, address: agentHTTPSAddress(host, cert.host), cert, template }
    copied.value = ''
  } catch (error) { problem.value = errorText(error) }
  finally { busy.value = undefined }
}

async function copy(value: string, config = false) {
  try {
    await copyText(value)
    copied.value = config ? value : ''
    store.tell(config ? 'Agent 配置已复制' : '文件路径已复制')
  } catch (error) { problem.value = errorText(error) }
}

async function add(step: 'start' | 'overwrite' | 'fingerprint' = 'start') {
  if (!ready.value || busy.value || addedID.value) return
  if (step === 'overwrite' && !reviewingOverwrite.value || step === 'fingerprint' && !fingerprint.value) return
  if (ssh.value && !setup.value) await generate()
  const current = setup.value
  if (!current || !ready.value || busy.value || addedID.value) return
  const credential = ssh.value
  // 核对 SSH 指纹后继续当前已确认的请求。
  if (credential && overwrite.value && step === 'start') {
    problem.value = ''
    reviewingOverwrite.value = true
    return
  }
  const confirmed = step === 'fingerprint' ? fingerprint.value : ''
  reviewingOverwrite.value = false
  busy.value = credential ? 'deploy' : 'add'
  problem.value = ''
  progress.value = ''
  fingerprint.value = ''
  try {
    const node = {
      name: name.value.trim(), tags: agentTags(tags.value), maxConcurrency: max.value, enabled: !!credential || enabled.value,
      address: current.address, tlsCertificate: current.cert.pem,
      id: current.template.agentId, password: current.template.password,
    }
    if (!credential) {
      addedID.value = (await api.AddAgent(node)).id
      return
    }
    const result = await api.DeployAgent({
      node, credentialId: credential.id, revision: credential.revision,
      confirmedFingerprint: confirmed, autostart: autostart.value, shellEnabled: shellEnabled.value, overwrite: overwrite.value,
      database: databaseEnabled.value ? database.value : undefined,
    })
    if (result.fingerprint) {
      fingerprint.value = result.fingerprint
      return
    }
    deployment.value = result
    addedID.value = result.nodeId
  } catch (error) { problem.value = errorText(error) }
  finally { busy.value = undefined }
}

async function retryTest() {
  if (!deployment.value || busy.value) return
  busy.value = 'test'
  try {
    await api.TestAgent(addedID.value)
    deployment.value.testError = ''
  } catch (error) { deployment.value.testError = errorText(error) }
  finally { busy.value = undefined }
}
</script>

<template>
  <Modal title="新建并接入节点" width="min(940px, calc(100vw - 40px))" :busy="!!busy" @close="emit('close', '')">
    <div class="setup">
      <section class="certificate">
        <h3><span>1</span>生成证书</h3>
        <el-form label-position="top" class="form-stack" :disabled="!!busy || !!addedID" @submit.prevent="generate">
          <el-form-item label="部署方式 / SSH 凭证">
            <el-select v-model="credentialID" filterable placeholder="手动部署" :empty-values="[null, undefined]">
              <el-option label="手动部署" value="" />
              <el-option v-for="item in credentials" :key="item.id" :value="item.id"
                :label="'SSH · ' + item.name + ' · ' + item.username + '@' + item.host" />
            </el-select>
            <small v-if="!credentials.length">在「凭证管理」添加 SSH 凭证后可一键部署。</small>
          </el-form-item>
          <el-form-item label="Agent 访问地址，可指定端口">
            <div class="field-inline">
              <el-input v-model="target" placeholder="例如 192.168.1.20:18765" autofocus @input="problem = ''" />
              <el-button :disabled="!target.trim() || !!setup" :loading="busy === 'generate'" @click="generate">
                <FileKey2 v-if="!busy" :size="15" />{{ setup ? '已生成' : '生成证书' }}
              </el-button>
            </div>
          </el-form-item>
        </el-form>
        <template v-if="setup">
          <div class="bound"><ShieldCheck :size="15" /><strong>{{ setup.address }}</strong></div>
          <div class="files">
            <div v-for="path in [setup.cert.certificatePath, setup.cert.keyPath]" :key="path">
              <code>{{ path }}</code>
              <el-button text size="small" class="icon-button" title="复制本机路径" :aria-label="'复制 ' + path" @click="copy(path)"><Copy :size="14" /></el-button>
            </div>
            <small>证书指纹 <code>{{ setup.cert.fingerprint }}</code></small>
          </div>
        </template>
        <p v-else>Agent 默认端口为 18765。{{ ssh ? '也可直接点击部署按钮，选择证书保存目录后继续。' : '选择本机保存目录后，会生成证书和私钥，并创建节点配置。' }}</p>
      </section>

      <section class="config">
        <h3><span>2</span>创建节点配置</h3>
        <div v-if="ssh" class="deploy-info">
          <strong>Linux x64 / ARM64 · 自动匹配内置 Agent</strong>
          <div>部署到 <code>{{ ssh.username }}@{{ ssh.host }}</code> 的 <code>{{ remoteDirectory }}</code></div>
          <div class="deploy-options">
            <el-checkbox v-model="autostart" :disabled="!!busy || !!addedID">开机自启（systemd）</el-checkbox>
            <el-checkbox v-model="shellEnabled" :disabled="!!busy || !!addedID">开启 Agent Shell</el-checkbox>
            <el-checkbox v-model="overwrite" :disabled="!!busy || !!addedID">覆盖已有服务</el-checkbox>
          </div>
          <div v-if="overwrite && !addedID" class="overwrite-warning" role="alert">
            将停止旧 Agent，移除其 systemd 服务和自启链接，清空 <code>{{ remoteDirectory }}</code> 下的配置、证书、日志及全部工作数据。
          </div>
          <p v-if="autostart">普通账户使用用户服务并启用 linger，root 使用系统服务。</p>
          <p v-else>使用 nohup 后台启动，服务器重启后需手动启动。</p>
          <p v-if="shellEnabled">白名单默认关闭。已授权的控制端可使用 {{ ssh.username }} 账户权限执行命令和管理文件。</p>
          <p v-else>关闭 Agent Shell 后仍可执行远程构建。</p>
          <p v-if="ssh.username === 'root'" class="warning">构建{{ shellEnabled ? '和终端命令' : '任务' }}将以 root 权限执行，建议使用专用普通账户。</p>
        </div>
        <el-form v-else label-position="top" :disabled="!!busy || !!addedID" @submit.prevent>
          <el-form-item label="服务器上的证书目录">
            <el-input v-model="directory" placeholder="/etc/buildstudio/tls 或 D:\Agent\tls" />
            <small v-if="setup && !json && !databaseIssue" class="warning" role="alert">请填写服务器上的绝对路径。</small>
          </el-form-item>
        </el-form>
        <div class="deploy-options">
          <el-checkbox v-model="databaseEnabled" :disabled="!!busy || !!addedID">开启数据库中转</el-checkbox>
          <el-checkbox v-if="databaseEnabled" v-model="databaseReadOnly" :disabled="!!busy || !!addedID">强制只读</el-checkbox>
          <el-checkbox v-if="databaseEnabled" v-model="databaseFileAccess" :disabled="!!busy || !!addedID">允许 H2、SQLite 和 DuckDB</el-checkbox>
        </div>
        <div v-if="databaseEnabled" class="db-policy">
          <p>使用 JDBC 时，Agent 需安装 JDK 17+。目标列表留空时，所有已授权控制端可连接 Agent 能访问的数据库。</p>
          <el-input v-model="databaseHosts" :disabled="!!busy || !!addedID" aria-label="允许的数据库目标"
            placeholder="限制目标，如 db:3306, pg:5432" clearable />
          <div class="form-grid">
            <label>物理连接上限 <el-input-number v-model="databaseMaxSessions" :min="1" :max="32" :precision="0" :disabled="!!busy || !!addedID" size="small" /></label>
            <label>空闲分钟 <el-input-number v-model="databaseIdleMinutes" :min="1" :max="1440" :precision="0" :disabled="!!busy || !!addedID" size="small" /></label>
          </div>
          <small v-if="databaseIssue" class="warning" role="alert">{{ databaseIssue }}</small>
        </div>
        <p v-if="databaseEnabled && databaseFileAccess" class="warning">文件库 SQL 可能访问 Agent 本地文件或执行代码。仅向可信控制端开放，建议使用专用低权限账户。</p>
        <div class="preview">
          <header>
            <strong><FileJson :size="15" />agent.json</strong>
            <el-button size="small" :disabled="!json" @click="copy(json, true)">
              <Check v-if="json && copied === json" :size="14" /><Copy v-else :size="14" />{{ json && copied === json ? '已复制' : '复制配置' }}
            </el-button>
          </header>
          <pre v-if="json" tabindex="0" aria-label="Agent JSON 配置">{{ json }}</pre>
          <div v-else class="placeholder">{{ databaseIssue ? '请检查数据库中转参数' : setup ? '填写证书目录后预览配置' : '生成证书后将在这里显示配置' }}</div>
        </div>
        <p v-if="copied && json && copied !== json" class="warning" role="status">配置已更改，请重新复制。</p>
        <p v-if="ssh">通过 SFTP 上传程序、服务器证书和私钥、配置。以 SSH 账户启动并测试双向 TLS 连接。<template v-if="!overwrite">已有目录不会覆盖。</template></p>
        <p v-else>将 <code>server.crt</code> 和 <code>server.key</code> 安全传到上述目录，将配置保存为 Agent 数据目录下的 <code>agent.json</code>，然后启动 Agent。请妥善保管私钥和口令。</p>
        <details>
          <summary>配置参数说明</summary>
          <AgentConfigHelp />
        </details>
      </section>

      <section class="registration">
        <h3><span>3</span>添加节点</h3>
        <el-form label-position="top" class="form-stack" :disabled="!!busy || !!addedID" @submit.prevent>
          <div class="form-grid">
            <el-form-item label="节点名称"><el-input v-model="name" maxlength="100" placeholder="默认使用主机名" /></el-form-item>
            <el-form-item label="标签"><el-input v-model="tags" placeholder="用逗号或空格分隔" /></el-form-item>
          </div>
          <div class="form-grid">
            <el-form-item label="控制端最大并发数"><el-input-number v-model="max" :min="1" :max="64" :precision="0" /></el-form-item>
            <el-form-item v-if="!ssh" label="启用节点"><el-switch v-model="enabled" /></el-form-item>
            <el-form-item v-else label="启用节点"><el-switch :model-value="true" disabled /></el-form-item>
          </div>
        </el-form>
        <p>登记时自动绑定 HTTPS 服务器证书。配置已包含与节点 ID 对应的客户端证书，客户端私钥仅加密保存在本机。连接时还需验证口令。</p>
      </section>
    </div>
    <template #footer>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      <div v-if="reviewingOverwrite && ssh && setup" class="overwrite-warning" role="alert">
        <strong>确认覆盖 {{ setup.address }} 的已有服务？此操作无法撤销。</strong>
        <div>将以 <code>{{ ssh.username }}@{{ ssh.host }}</code> 停止旧 Agent 并移除其 systemd 服务，清空 <code>{{ remoteDirectory }}</code> 的全部内容，再按当前表单部署。请先备份。</div>
        <div>该地址已有的本机接入信息将被替换。指定旧节点的流水线需重新选择节点。</div>
      </div>
      <div v-if="fingerprint && ssh" class="info-line" role="alert">
        <div>请通过服务器控制台或管理员核对 {{ ssh.host }} 的 SSH 主机指纹。确认仅对本次部署有效。<br /><code>{{ fingerprint }}</code></div>
      </div>
      <div v-if="deployment" class="deployment" role="status">
        <div>Linux {{ deployment.arch }} · {{ deployment.directory }}
          <span v-if="deployment.service"> · {{ deployment.userService ? '用户服务' : '系统服务' }} {{ deployment.service }}</span>
        </div>
        <div v-if="deployment.warning" class="warning" role="alert">{{ deployment.warning }}</div>
        <div v-if="deployment.testError" class="inline-error">节点已登记，连接测试未通过。{{ deployment.testError }} 请检查服务状态与 Agent 端口是否可达。</div>
      </div>
      <div class="row-actions dialog-footer-actions">
        <span v-if="busy === 'deploy'" class="stage" role="status">{{ progress || '正在连接 SSH…' }}</span>
        <span v-else-if="addedID && !deployment?.testError" class="bound" role="status"><Check :size="16" />{{ deployment ? '部署完成，连接测试通过' : '节点已添加，请在关闭前保存配置。' }}</span>
        <template v-if="reviewingOverwrite">
          <el-button type="danger" @click="add('overwrite')">确认清空并部署</el-button>
          <el-button @click="reviewingOverwrite = false">返回修改</el-button>
        </template>
        <template v-else-if="fingerprint">
          <el-button @click="fingerprint = ''">取消部署</el-button>
          <el-button :type="overwrite ? 'danger' : 'primary'" @click="add('fingerprint')">{{ overwrite ? '指纹一致，继续覆盖部署' : '指纹一致，继续部署' }}</el-button>
        </template>
        <template v-else>
          <el-button :disabled="!!busy" @click="emit('close', '')">{{ addedID ? '关闭' : '取消' }}</el-button>
          <el-button v-if="deployment?.testError" :loading="busy === 'test'" @click="retryTest">重新测试</el-button>
          <el-button v-if="addedID" type="primary" :disabled="!!busy" @click="emit('close', addedID)">查看节点</el-button>
          <el-button v-else :type="ssh && overwrite ? 'danger' : 'primary'" :disabled="!ready || !!busy" :loading="busy === 'add' || busy === 'deploy'" @click="add()">
            <UploadCloud v-if="ssh && !busy" :size="15" />{{ !ssh ? '添加节点' : overwrite ? '核对覆盖部署' : '一键部署并测试' }}
          </el-button>
        </template>
      </div>
    </template>
  </Modal>
</template>

<style scoped lang="scss">
.setup { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 18px 22px; font-size: 13px; line-height: 1.6; }
section { display: grid; align-content: start; grid-template-columns: minmax(0, 1fr); gap: 10px; min-width: 0; }
h3, .bound, header, header strong { display: flex; align-items: center; gap: 7px; }
h3 { font-size: 14px; }
h3 span { display: grid; place-items: center; width: 22px; height: 22px; font-size: 12px; border-radius: 50%; background: #eeeaff; color: var(--accent-dark); }
p, small, .placeholder { color: var(--muted); font-size: 12px; }
.field-inline .ep-input { min-width: 0; }
.bound { color: #137453; overflow-wrap: anywhere; }
.bound svg { flex-shrink: 0; }
.files { padding: 9px 12px; border-radius: 9px; background: var(--canvas); overflow-wrap: anywhere; }
.files > div { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 6px; align-items: center; }
.files small { display: block; margin-top: 6px; }
code, pre { font-size: 12px; user-select: text; }
.config { grid-area: 1 / 2 / 3 / 3; padding-left: 22px; border-left: 1px solid var(--line); }
.preview { border: 1px solid var(--line); border-radius: 9px; overflow: hidden; background: var(--canvas); }
header { padding: 8px 12px; justify-content: space-between; border-bottom: 1px solid var(--line); background: white; }
pre, .placeholder { height: clamp(180px, 32vh, 330px); }
pre { overflow: auto; padding: 12px; white-space: pre-wrap; overflow-wrap: anywhere; }
.placeholder { display: grid; place-items: center; }
.registration { padding-top: 15px; border-top: 1px solid var(--line); }
.warning { color: #a16a21; }
.overwrite-warning { margin: 6px 0 10px; padding: 9px 12px; text-align: left; color: #a8223b; background: #fcecef; border-radius: 8px; font-size: 12px; line-height: 1.6; overflow-wrap: anywhere; }
summary { cursor: pointer; color: var(--accent-dark); font-size: 12px; }
details[open] summary { margin-bottom: 10px; }
details :deep(.agent-controllers-hint) { margin-top: 10px; }
.deploy-info { padding: 10px 12px; border-radius: 9px; background: #f5f2ff; font-size: 12px; overflow-wrap: anywhere; }
.deploy-options { display: flex; flex-wrap: wrap; column-gap: 16px; }
.deploy-options .ep-checkbox { margin-right: 0; }
.db-policy { display: grid; gap: 8px; padding: 10px 12px; border: 1px solid var(--line); border-radius: 8px; }
.db-policy label { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; font-size: 12px; }
.db-policy .ep-input-number { flex: 1; min-width: 85px; max-width: 120px; }
.deploy-info strong { color: var(--accent-dark); }
.deployment, .info-line, .inline-error { margin-bottom: 10px; text-align: left; overflow-wrap: anywhere; }
.deployment { display: grid; gap: 6px; font-size: 12px; }
.stage { margin-right: auto; font-size: 13px; color: var(--accent-dark); }
.dialog-footer-actions .bound { font-size: 13px; margin-right: auto; }
@media (max-width: 800px) {
  .setup { grid-template-columns: minmax(0, 1fr); }
  .config { grid-area: auto; padding-left: 0; border: 0; }
}
</style>

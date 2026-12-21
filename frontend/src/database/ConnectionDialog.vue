<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, shallowRef, watch } from 'vue'
import { Browser } from '@wailsio/runtime'
import { Check, CircleAlert, CircleCheck, Database, Download, FileKey2, LockKeyhole, RefreshCw, Search, Server, ShieldCheck, X } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { api, errorText, formatBytes, type AgentNode } from '../studio'
import { db, localDatabaseID, type Driver, type DriverProgress, type Profile, type Settings } from './api'
import { certificatePem, connectionDefaults, driverOptions, engineMatches, engineNames as names, requiredJava } from './connection'

const props = defineProps<{ profile?: Profile; agentId?: string }>()
const emit = defineEmits<{ close: []; saved: [profile: Profile, connect: boolean] }>()
const colors = ['#6154d9', '#087bb8', '#138675', '#c07614', '#cb4562', '#6a7489']
const model = reactive<Profile>(props.profile ? { ...props.profile } : {
  id: '', agentId: props.agentId || '', name: '', engine: 'mysql', driverId: '', host: '127.0.0.1',
  database: '', user: '', group: '', port: 3306, ssl: false, readOnly: false, hasPassword: false, color: colors[0],
})
const password = ref('')
const clearPassword = ref(false)
const search = ref('')
const agents = shallowRef<AgentNode[]>([])
const catalog = shallowRef<Driver[]>([])
const loading = ref(false)
const busy = ref<'install' | 'save' | 'test' | 'connect' | ''>('')
const problem = ref('')
const warning = ref('')
const success = ref('')
const certificateName = ref(model.trustedCertificate ? '已绑定证书' : '')
const certPicker = ref<HTMLInputElement>()
const progress = shallowRef<DriverProgress>()
const selected = computed(() => agents.value.find(a => a.id === model.agentId))
const local = computed(() => model.agentId === localDatabaseID)
const location = computed(() => local.value ? '本机' : 'Agent')
const policy = computed(() => selected.value?.capabilities.database)
const isFile = computed(() => ['h2', 'sqlite'].includes(model.engine))
const databasePlaceholder = computed(() => isFile.value ? (local.value ? '绝对路径、文件名或 :memory:' : '文件名或 :memory:')
  : model.engine === 'iris' ? '例如 USER 或 %SYS'
  : model.engine === 'postgresql' ? '留空时使用与用户名同名的数据库'
    : model.engine === 'starrocks' ? 'database 或 catalog.database' : '默认连接的数据库名')
const canUseTLS = computed(() => !isFile.value && !['dm', 'gbase', 'shenzhou'].includes(model.engine))
const online = computed(() => local.value || selected.value?.connection === 'ONLINE' && !!policy.value?.enabled && selected.value.address.startsWith('https://'))
const products = computed(() => {
  const q = search.value.trim().toLowerCase()
  return [...new Set([...catalog.value.map(d => d.engine), ...Object.keys(names)])]
    .filter(id => !q || engineMatches(id, q))
})
const choices = new Map<string, string>()
if (model.driverId) choices.set(model.engine, model.driverId)
const versions = computed(() => driverOptions(catalog.value, model.engine, model.driverId))
const driver = computed(() => versions.value.driver)
const isReady = computed(() => online.value && driver.value?.installed && !versions.value.incompatible &&
  (local.value || !isFile.value || policy.value?.fileAccess))
const fallbackName = computed(() => title(model.engine) + ' · ' + (model.database.trim() || model.host.trim() || selected.value?.name || '连接'))
const changed = computed(() => {
  const old = props.profile
  return !!old?.hasPassword && (['agentId', 'engine', 'driverId', 'host', 'port', 'database', 'user', 'ssl', 'trustedCertificate'] as const)
    .some(key => (old[key] ?? '') !== (model[key] ?? ''))
})
function title(id: string) { return names[id] || id }
function label(d: Driver) {
  const kind = d.kind === 'compatible' ? '兼容' : d.kind === 'custom' ? '本地' : '原生'
  return d.name + '  ' + d.version + ' · ' + kind + ' · JDK ' + requiredJava(d) + '+'
}
function selectProduct(engine: string) {
  if (model.engine === engine) return
  model.engine = engine
  model.driverId = choices.get(engine) || ''
  const first = loading.value ? undefined : driver.value
  if (first) model.driverId = first.id
  Object.assign(model, connectionDefaults(engine, first?.port))
  model.ssl = false
  if (!isFile.value && !model.host) model.host = '127.0.0.1'
  password.value = ''
  clearPassword.value = false
}
function selectDriver(id: string) {
  const old = driver.value
  choices.set(model.engine, id)
  model.driverId = id
  if (driver.value && (!model.port || model.port === old?.port)) model.port = driver.value.port
}
let revision = 0
async function refresh() {
  const rev = ++revision
  loading.value = true
  warning.value = ''
  try {
    const items = local.value ? [] : (await api.Agents()) ?? []
    if (rev !== revision) return
    agents.value = items
    if (!model.agentId) model.agentId = (items.find(a => a.connection === 'ONLINE' && a.capabilities.database?.enabled) ?? items[0])?.id || ''
    const id = model.agentId
    let list: Driver[]
    try { list = await db.drivers(online.value ? id : '') }
    catch (error) {
      if (rev !== revision) return
      warning.value = errorText(error)
      list = await db.drivers('')
    }
    if (rev !== revision || id !== model.agentId) return
    catalog.value = list
    if (!model.driverId && driver.value) {
      model.driverId = driver.value.id
      if (!model.port) model.port = driver.value.port
    }
    if (local.value) {
      if (!warning.value && !versions.value.java) warning.value = '未检测到可用的 JDK。请在本机「工具链」配置 JDK 17 或更高版本后刷新。'
    } else if (!selected.value) warning.value = '请先在远程 Agent 页面添加或选择一个节点'
    else if (selected.value.connection !== 'ONLINE') warning.value = 'Agent 当前离线。可先保存配置，上线后下载驱动并连接。'
    else if (!selected.value.address.startsWith('https://')) warning.value = '数据库中转要求 Agent 使用 HTTPS'
    else if (!policy.value) warning.value = '请先升级 Agent 至具备数据库中转能力的版本'
    else if (!policy.value.enabled) warning.value = '请在 Agent 的 agent.json 中开启 database.enabled 并重启节点'
    else if (!warning.value && !versions.value.java && !selected.value.capabilities.toolchains?.some(tool => tool.name === 'java'))
      warning.value = '尚未确认 Agent 的 JDBC 运行环境。请检查 JDK 或 database.java 配置。'
  } catch (e) { if (rev === revision) warning.value = errorText(e) }
  finally { if (rev === revision) loading.value = false }
}
let abort: (() => void) | undefined
let off: (() => void) | undefined
onMounted(() => {
  off = db.onProgress(p => {
    if (p.agentId === model.agentId && p.driverId === model.driverId) progress.value = p
  })
  void refresh()
})
onBeforeUnmount(() => {
  revision++
  off?.()
  abort?.()
  password.value = ''
})
watch([model, password, clearPassword], () => { problem.value = ''; success.value = '' }, { deep: true })
watch(() => [model.agentId, model.host, model.port], () => { password.value = '' })
watch(() => model.ssl, enabled => {
  if (!enabled) { model.trustedCertificate = ''; certificateName.value = '' }
})
async function certificate(event: Event) {
  const el = event.target as HTMLInputElement
  const file = el.files?.[0]
  if (!file) return
  el.value = ''
  try {
    if (file.size > 65536) throw new Error('证书不能超过 64 KiB')
    model.trustedCertificate = certificatePem(await file.text())
    certificateName.value = file.name
  } catch (e) { problem.value = errorText(e) }
}
async function install() {
  if (!driver.value || busy.value) return
  busy.value = 'install'
  progress.value = undefined
  problem.value = success.value = ''
  try {
    const operation = db.install(model.agentId, model.driverId)
    abort = () => operation.cancel()
    await operation
    await refresh()
    if (driver.value?.installed) success.value = '驱动已下载到' + location.value + '并通过校验'
  } catch (e) { problem.value = errorText(e) }
  finally { busy.value = ''; abort = undefined }
}
async function irisTerms() {
  try { await Browser.OpenURL('https://www.intersystems.com/IERTU/') }
  catch (error) { problem.value = errorText(error) }
}
async function act(action: 'save' | 'test' | 'connect') {
  if (busy.value) return
  problem.value = success.value = ''
  if ((!local.value && !selected.value) || !driver.value) { problem.value = local.value ? '请选择驱动版本' : '请选择 Agent 和驱动版本'; return }
  if (changed.value && !password.value && !clearPassword.value) { problem.value = '连接目标发生变化，请重新输入密码或选择清除原密码'; return }
  const settings: Settings = { profile: { ...model, name: model.name.trim() || fallbackName.value },
    password: password.value, clearPassword: clearPassword.value }
  busy.value = action
  try {
    if (action === 'test') {
      const op = db.test(settings)
      abort = () => op.cancel()
      const value = await op
      success.value = ['连接成功', value.product, value.version, value.readOnly ? '只读' : ''].filter(Boolean).join(' · ')
    } else {
      emit('saved', await db.save(settings), action === 'connect')
    }
  } catch (e) { problem.value = errorText(e) }
  finally { busy.value = ''; abort = undefined }
}
async function pickFile() {
  try {
    const path = await api.DatabasePickFile()
    if (path) model.database = path
  } catch (error) { problem.value = errorText(error) }
}
</script>
<template>
  <Modal :title="(profile ? '编辑' : '新建') + (local ? '本地直连' : ' Agent 数据库连接')" width="min(850px, calc(100vw - 42px))" :busy="!!busy" @close="emit('close')">
    <div class="connection-body">
      <aside>
        <el-input v-model="search" placeholder="搜索数据库" :prefix-icon="Search" clearable aria-label="搜索数据库" />
        <div class="engines" aria-label="数据库类型">
          <button v-for="id in products" :key="id" :disabled="!!busy" :aria-pressed="id === model.engine" @click="selectProduct(id)">
            <Database :size="15" /><span>{{ title(id) }}</span><Check v-if="id === model.engine" :size="14" />
          </button>
          <p v-if="!products.length">未找到对应数据库</p>
        </div>
      </aside>
      <el-form label-position="top" :disabled="!!busy" @submit.prevent>
        <div class="pair">
          <el-form-item label="连接名称">
            <el-input v-model="model.name" :placeholder="fallbackName" maxlength="64" />
          </el-form-item>
          <el-form-item label="分组">
            <el-input v-model="model.group" placeholder="例如 测试环境" maxlength="64" clearable />
          </el-form-item>
        </div>
        <div v-if="local" class="agent-line">
          <p class="plain"><Server :size="14" />本机直连 · 无需 Agent <template v-if="!loading && versions.java"> · JDK {{ versions.java }}</template> · 空闲 30 分钟断开</p>
          <el-button :loading="loading && !busy" aria-label="刷新本机驱动" title="刷新本机驱动" @click="refresh"><RefreshCw :size="15" /></el-button>
        </div>
        <el-form-item v-else label="中转 Agent">
          <div class="agent-line">
            <el-select v-model="model.agentId" filterable placeholder="选择节点" :prefix-icon="Server" @change="refresh">
              <el-option v-for="a in agents" :key="a.id" :value="a.id"
                :label="a.name + ' · ' + (a.connection !== 'ONLINE' ? '离线' : a.capabilities.database?.enabled ? '在线' : '中转未启用')" />
            </el-select>
            <el-button :loading="loading && !busy" aria-label="刷新节点和驱动" title="刷新节点和驱动" @click="refresh"><RefreshCw :size="15" /></el-button>
          </div>
        </el-form-item>
        <p v-if="warning" class="warning"><CircleAlert :size="14" />{{ warning }}</p>
        <p v-else-if="online && !local" class="plain"><ShieldCheck :size="14" />通过加密连接访问 Agent · {{ policy?.maxSessions }} 个连接上限 · 空闲 {{ policy?.idleMinutes }} 分钟断开<template v-if="!loading && versions.java"> · JDK {{ versions.java }}</template></p>
        <section class="driver">
          <div class="agent-line">
            <el-select :model-value="model.driverId" :loading="loading" aria-label="JDBC 驱动版本" placeholder="请选择驱动" @change="selectDriver">
              <el-option v-for="d in versions.drivers" :key="d.id" :label="label(d)" :value="d.id">
                {{ label(d) }} <span v-if="d.installed" class="installed">已安装</span>
              </el-option>
            </el-select>
            <div v-if="driver?.installed" class="installed"><CircleCheck :size="14" />已安装</div>
            <el-button v-else type="primary" plain :disabled="!driver || loading || !online" :loading="busy === 'install'" @click="install">
              <Download v-if="busy !== 'install'" :size="14" />{{ busy === 'install' ? '下载中' : '下载到' + location }}
            </el-button>
          </div>
          <template v-if="driver">
            <div v-if="!loading && versions.incompatible" class="java-mismatch" role="status">
              <CircleAlert :size="14" />
              <div>{{ location }}使用 JDK {{ versions.java }}，当前驱动需要 JDK {{ requiredJava(driver) }} 或更高版本。可先下载驱动并保存配置。
                <button v-if="versions.alternative" type="button" class="terms" :disabled="!!busy"
                  @click="selectDriver(versions.alternative.id)">改用 {{ versions.alternative.name }} {{ versions.alternative.version }}（JDK {{ requiredJava(versions.alternative) }}+）</button>
                <template v-else>请升级{{ location }}使用的 JDK。</template>
              </div>
            </div>
            <p>{{ driver.detail }} · {{ formatBytes(driver.size) }}</p>
            <p v-if="model.engine === 'iris'">下载或使用驱动即表示接受
              <button type="button" class="terms" @click="irisTerms">InterSystems 使用条款</button>。
            </p>
            <p v-if="model.engine === 'hive'">通过 HiveServer2 二进制协议连接。暂不支持 HTTP、ZooKeeper 和 Kerberos。</p>
            <code :title="driver.class">{{ driver.class }}</code>
          </template>
          <p v-else-if="!loading">当前环境未提供该版本，请改选可用驱动。</p>
          <el-progress v-if="busy === 'install'" :percentage="progress?.total ? Math.min(100, Math.floor(progress.done * 100 / progress.total)) : 0" :stroke-width="5" />
        </section>
        <div v-if="!isFile" class="pair port">
          <el-form-item label="数据库主机">
            <el-input v-model="model.host" :placeholder="'从' + location + '访问的 IP 或域名'" autocomplete="off" />
          </el-form-item>
          <el-form-item label="端口">
            <el-input-number v-model="model.port" :min="1" :max="65535" :precision="0" :controls="false" />
          </el-form-item>
        </div>
        <el-form-item :label="isFile ? (local ? '本机数据库文件' : 'Agent 文件名') : model.engine === 'oracle' ? '服务名' : model.engine === 'iris' ? '命名空间' : '数据库'">
          <el-input v-model="model.database" :placeholder="databasePlaceholder" clearable>
            <template v-if="local && isFile" #append><el-button @click="pickFile">选择文件</el-button></template>
          </el-input>
        </el-form-item>
        <p v-if="isFile && !local && !policy?.fileAccess" class="warning">需在 Agent 配置中开启 database.fileAccess，仅限可信环境。</p>
        <p v-else-if="isFile && model.database.trim() === ':memory:'" class="plain">每次连接使用独立的内存库，断开后自动清空。</p>
        <p v-else-if="isFile" class="plain">{{ local ? '只填文件名时，使用本机应用数据目录下的 database/files/local。' : '文件位于 Agent 的专属目录。' }}{{ model.readOnly || policy?.readOnly ? '只读模式仅能打开已有文件。' : '测试连接或打开连接时会自动创建缺失的文件。' }}</p>
        <div v-if="model.engine !== 'sqlite'" class="pair">
          <el-form-item label="用户名">
            <el-input v-model="model.user" autocomplete="off" placeholder="数据库账号" />
          </el-form-item>
          <el-form-item label="密码">
            <el-input v-model="password" :disabled="clearPassword" :placeholder="model.hasPassword && !changed ? '已加密保存，留空保留' : '数据库密码'" type="password" autocomplete="new-password" show-password />
          </el-form-item>
        </div>
        <div class="options">
          <el-checkbox :disabled="policy?.readOnly" :model-value="model.readOnly || !!policy?.readOnly" @update:model-value="value => model.readOnly = !!value">{{ policy?.readOnly ? 'Agent 强制只读' : '只读模式' }}</el-checkbox>
          <el-checkbox v-if="!isFile" v-model="model.ssl" :disabled="!canUseTLS">数据库 TLS</el-checkbox>
          <el-checkbox v-if="model.hasPassword" v-model="clearPassword" @change="password = ''">清除原密码</el-checkbox>
        </div>
        <p v-if="changed && !clearPassword && !password" class="warning"><LockKeyhole :size="13" />目标已变更，请重新输入密码或清除原密码。</p>
        <p v-if="!isFile && !canUseTLS" class="plain">该驱动尚未配置可验证的数据库 TLS。<template v-if="!local">桌面与 Agent 始终使用 HTTPS。</template></p>
        <div v-if="model.ssl" class="cert-line">
          <input ref="certPicker" type="file" hidden accept=".pem,.cer,.crt" @change="certificate">
          <el-button size="small" @click="certPicker?.click()"><FileKey2 :size="14" />信任证书</el-button>
          <span>{{ certificateName || '默认使用' + location + ' JDK 信任库，可选择一张 PEM 证书' }}</span>
          <button v-if="model.trustedCertificate" :disabled="!!busy" aria-label="移除证书" @click="model.trustedCertificate = ''; certificateName = ''"><X :size="14" /></button>
        </div>
        <div class="colors" aria-label="连接标记颜色">
          连接标记
          <button v-for="c in colors" :key="c" type="button" :style="{ background: c }" :disabled="!!busy" :aria-label="'标记为 ' + c"
            :aria-pressed="c === model.color" @click="model.color = c"><Check v-if="model.color === c" :size="13" /></button>
        </div>
      </el-form>
    </div>
    <template #footer>
      <p v-if="problem" class="inline-error feedback" role="alert">{{ problem }}</p>
      <p v-else-if="success" class="installed feedback" role="status"><CircleCheck :size="15" />{{ success }}</p>
      <div class="actions">
        <el-button :disabled="!isReady || loading || !!busy" :loading="busy === 'test'" @click="act('test')">测试连接</el-button>
        <span />
        <el-button v-if="busy === 'install' || busy === 'test'" @click="abort?.()">停止</el-button>
        <el-button v-else :disabled="!!busy" @click="emit('close')">取消</el-button>
        <el-button :disabled="!!busy || !driver || (!local && !selected) || loading" :loading="busy === 'save'" @click="act('save')">保存</el-button>
        <el-button type="primary" :disabled="!isReady || loading || !!busy" :loading="busy === 'connect'" @click="act('connect')">保存并连接</el-button>
      </div>
    </template>
  </Modal>
</template>
<style scoped>
.connection-body { height: min(570px, calc(100dvh - 224px)); display: grid; grid-template-columns: 190px minmax(0, 1fr); gap: 20px; }
aside { min-height: 0; display: flex; flex-direction: column; gap: 10px; border-right: 1px solid var(--line); padding-right: 10px; }
.engines, .ep-form { overflow: auto; scrollbar-width: thin; min-width: 0; }
.engines { display: flex; flex-direction: column; gap: 2px; padding-right: 5px; }
.engines button, .colors button, .cert-line button:not(.ep-button) { border: 0; display: flex; align-items: center; background: transparent; }
.engines button { color: #465069; gap: 8px; font-size: 13px; padding: 9px; border-radius: 6px; text-align: left; }
.engines button:hover { background: #f5f6fa; }
.engines button[aria-pressed=true] { background: #eeebff; color: var(--accent-dark); font-weight: 650; }
.engines span, .actions span { flex: 1; }
.ep-form { display: flex; flex-direction: column; padding: 0 8px 4px 1px; gap: 11px; }
.ep-form > * { flex: none; }
.ep-form :deep(.ep-form-item) { margin: 0; min-width: 0; }
.ep-form :deep(.ep-form-item__label) { margin-bottom: 6px; font-size: 12px; }
.pair, .agent-line { display: grid; min-width: 0; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 12px; }
.port { grid-template-columns: minmax(0,1fr) 116px; }
.port .ep-input-number, .agent-line { width: 100%; }
.agent-line { grid-template-columns: minmax(0,1fr) auto; gap: 8px; align-items: center; }
.driver { display: grid; min-width: 0; background: #f7f8fc; border: 1px solid var(--line); border-radius: 8px; padding: 10px; gap: 6px; }
.driver code { font-size: 11px; color: #747b93; overflow-wrap: anywhere; }
.terms { padding: 0; border: 0; background: none; color: var(--accent); text-decoration: underline; font: inherit; }
p, .cert-line, .colors { font-size: 12px; line-height: 1.5; color: var(--muted); }
.installed, .warning, .plain, .cert-line, .options, .actions, .colors { display: flex; gap: 7px; align-items: center; }
svg { flex-shrink: 0; }
.warning, .plain { margin-top: -5px; }
.warning { color: #94630e; }
.java-mismatch { display: flex; gap: 6px; padding: 6px 8px; background: #fff6df; color: #805013; font-size: 12px; line-height: 1.6; border-radius: 5px; }
.java-mismatch svg { margin-top: 2px; }
.installed { font-size: 12px; color: #128263; white-space: nowrap; }
span.installed { display: inline-flex; margin-left: 12px; }
.cert-line span { overflow-wrap: anywhere; }
.options { flex-wrap: wrap; }
.actions { gap: 10px; }
.actions .ep-button { margin: 0; }
.feedback { margin-bottom: 9px; text-align: left; white-space: pre-wrap; overflow-wrap: anywhere; max-height: 64px; overflow: auto; }
.colors button { width: 19px; height: 19px; border-radius: 50%; color: white; padding: 3px; }
</style>

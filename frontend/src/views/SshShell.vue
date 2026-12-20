<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onActivated, onBeforeUnmount, onDeactivated, ref, shallowRef, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ArrowLeft, ArrowRight, Fingerprint, FolderOpen, KeyRound, Plus, Terminal, X } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import RemoteCardGrid, { type RemoteCardItem } from '../components/RemoteCardGrid.vue'
import RemoteListToolbar from '../components/RemoteListToolbar.vue'
import SshPanes from '../components/SshPanes.vue'
import { shellUnavailable } from '../agentShell'
import { registerTerminalTabs, useTerminalWorkspace } from '../terminalWorkspace'
import { api, errorText, useStudio, type AgentNode, type Credential } from '../studio'

const props = withDefaults(defineProps<{ agent?: AgentNode, shown?: boolean, openMode?: 'terminal' | 'files' }>(), { shown: true })
const emit = defineEmits<{ sessionsChanged: [open: boolean] }>()
const agentHost = computed(() => props.agent?.address ? new URL(props.agent.address).host : '')

const SshTerminal = defineAsyncComponent(() => import('../components/SshTerminal.vue'))
const SftpBrowser = defineAsyncComponent(() => import('../components/SftpBrowser.vue'))

type Session = {
  id: string
  number: number
  credential?: Credential
  filesOnly: boolean
  filesOpen: boolean
  filesLoaded: boolean
  fingerprint: string
  ended: string
  sendInput?: (input: string) => Promise<void>
}

const store = useStudio()
const workspace = useTerminalWorkspace()
const route = useRoute()
const credentials = shallowRef<Credential[]>([])
const selectedID = ref('')
const filter = ref('')
const connectedOnly = ref(false)
const sessions = ref<Session[]>([])
const current = ref('')
const closing = ref<Session>()
const trust = shallowRef<{ credential: Credential; fingerprint: string; filesOnly: boolean; replaceID: string }>()
const loading = ref(false)
const connecting = shallowRef<ReturnType<typeof api.SSHOpen>>()
const problem = ref('')
const tabs = ref<HTMLElement>()
let loadVersion = 0
let openVersion = 0
let active = false
let sequence = 0

function tabName(session: Session) {
  if (!session.credential) return (session.filesOnly ? '文件' : '终端') + ' #' + session.number
  const name = session.credential.name
  return sessions.value.some(item => item.id !== session.id && item.credential?.name === name)
    ? name + ' #' + session.number : name
}

function target(session: Session) {
  return session.credential ? session.credential.username + '@' + session.credential.host : agentHost.value
}

function selectSession(session: Session) {
  cancelOpen()
  problem.value = ''
  current.value = session.id
}

function requestClose(session: Session) {
  if (session.ended) closeSession(session)
  else closing.value = session
}

registerTerminalTabs(() => sessions.value.map(session => ({
  id: session.id,
  kind: session.filesOnly ? 'files' : props.agent ? 'agent' : 'ssh',
  agentID: props.agent?.id,
  name: (props.agent ? props.agent.name + ' · ' : '') + tabName(session),
  target: target(session),
  platform: props.agent?.capabilities.platform.os,
  active: current.value === session.id && props.shown && (props.agent ? route.path === '/agent-shell' : route.path === '/ssh-shell'),
  status: session.ended ? '已断开' : '',
  sendInput: props.agent && !session.ended && !shellUnavailable(props.agent) ? session.sendInput : undefined,
  select: () => selectSession(session),
  close: () => requestClose(session),
  newSession: props.agent ? () => void connect(undefined, false) : openList,
})))

const connectionCounts = computed(() => {
  const counts = new Map<string, number>()
  for (const { credential, ended } of sessions.value) {
    if (credential && !ended) counts.set(credential.id, (counts.get(credential.id) ?? 0) + 1)
  }
  return counts
})
const connectedCount = computed(() => credentials.value.filter(item => connectionCounts.value.has(item.id)).length)
const cards = computed<RemoteCardItem[]>(() => {
  const query = filter.value.trim().toLowerCase()
  const items: RemoteCardItem[] = []
  for (const item of credentials.value) {
    const count = connectionCounts.value.get(item.id) ?? 0
    if (connectedOnly.value && !count) continue
    const address = item.username + '@' + item.host
    if (query && !item.name.toLowerCase().includes(query) && !address.toLowerCase().includes(query)) continue
    const pending = !!connecting.value && item.id === selectedID.value
    let status = item.auth === 'key' ? '私钥认证' : '密码认证'
    if (pending) status = '连接中'
    else if (count) status = count === 1 ? '已连接' : count + ' 个会话'
    const card: RemoteCardItem = {
      id: item.id, name: item.name, address, busy: pending, status,
      tone: pending ? 'primary' : count ? 'success' : 'neutral',
      detail: item.hostKey ? '已指定主机指纹' : 'known_hosts',
    }
    if (item.id === route.query.credential) items.unshift(card)
    else items.push(card)
  }
  return items
})

async function load() {
  const version = ++loadVersion
  loading.value = true
  problem.value = ''
  try {
    const result = await api.Credentials()
    if (version !== loadVersion) return
    credentials.value = (result ?? []).filter(c => c.kind === 'ssh')
    if (!credentials.value.some(c => c.id === selectedID.value)) selectedID.value = ''
  } catch (error) {
    if (version === loadVersion) problem.value = errorText(error)
  } finally {
    if (version === loadVersion) loading.value = false
  }
}

function showChooser() {
  cancelOpen()
  current.value = ''
  void load()
}

function openList() {
  selectedID.value = typeof route.query.credential === 'string' ? route.query.credential : ''
  connectedOnly.value = false
  filter.value = ''
  showChooser()
}

onActivated(() => {
  if (props.agent) return
  active = true
  if (!workspace.expanded || !current.value) openList()
})
watch(() => props.shown, shown => {
  if (!props.agent) return
  if (!shown) {
    closing.value = undefined
    cancelOpen()
    return
  }
  // A tab switch already selected a specific session. Card clicks can also
  // request a file-only session without allocating a terminal on the Agent.
  if (current.value && !props.openMode) return
  if (shellUnavailable(props.agent)) return
  const filesOnly = props.openMode === 'files'
  const matching = sessions.value.find(s => s.id === current.value && !s.ended && s.filesOnly === filesOnly)
    ?? sessions.value.find(s => !s.ended && s.filesOnly === filesOnly)
  if (matching) selectSession(matching)
  else void connect(undefined, filesOnly)
}, { immediate: true })
watch(() => sessions.value.length > 0, open => emit('sessionsChanged', open))
watch(() => route.query.credential, () => {
  if (active && route.path === '/ssh-shell') openList()
})
watch(current, async () => {
  await nextTick()
  tabs.value?.querySelector('.is-current')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
})

function cancelOpen() {
  openVersion++
  void connecting.value?.cancel().catch(error => store.tell(errorText(error)))
  connecting.value = undefined
  trust.value = undefined
}

function openCard(id: string, filesOnly = false) {
  if (loading.value || connecting.value) return
  const credential = credentials.value.find(item => item.id === id)
  if (credential) void connect(credential, filesOnly)
}

async function connect(credential: Credential | undefined, filesOnly: boolean, fingerprint = '', replaceID = '') {
  if (connecting.value) return
  const version = ++openVersion
  selectedID.value = credential?.id ?? ''
  trust.value = undefined
  problem.value = ''
  try {
    if (props.agent) {
      const blocked = shellUnavailable(props.agent)
      if (blocked) throw new Error(blocked)
      connecting.value = api.AgentTerminalOpen(props.agent.id, 100, 30, filesOnly)
    } else if (credential) {
      connecting.value = api.SSHOpen(credential.id, credential.revision, fingerprint, 100, 30, filesOnly)
    } else return
    const result = await connecting.value
    // A user may have left the chooser while the server was still authenticating.
    if (version !== openVersion) {
      if (result.id) await api.SSHClose(result.id)
      return
    }
    if (!result.id) {
      if (!credential || props.agent) throw new Error('Agent 未返回会话 ID，请检查节点版本与配置。')
      trust.value = { credential, filesOnly, fingerprint: result.fingerprint, replaceID }
      return
    }
    const index = sessions.value.findIndex(item => item.id === replaceID)
    const tab = { ...result, number: sessions.value[index]?.number ?? ++sequence, credential, filesOnly, filesOpen: filesOnly, filesLoaded: filesOnly, ended: '' }
    if (index === -1) sessions.value.push(tab)
    else sessions.value[index] = tab
    current.value = result.id
    if (filesOnly) void watchFiles(result.id)
  } catch (error) {
    if (version === openVersion) problem.value = errorText(error)
  } finally {
    if (version === openVersion) connecting.value = undefined
  }
}

function closeSession(session: Session) {
  closing.value = undefined
  const index = sessions.value.findIndex(item => item.id === session.id)
  if (index < 0) return
  sessions.value.splice(index, 1)
  if (current.value === session.id) {
    current.value = (sessions.value[index] ?? sessions.value.at(-1))?.id ?? ''
  }
  if (!session.ended) void api.SSHClose(session.id).catch(error => store.tell(errorText(error)))
}

function ended(session: Session, message = '') {
  session.ended = message || '远程会话已结束'
  session.filesOpen = false
  session.filesLoaded = false
  void api.SSHClose(session.id).catch(() => {})
}

async function watchFiles(id: string) {
  const session = sessions.value.find(item => item.id === id)
  if (!session) return
  try {
    while (sessions.value.includes(session)) {
      const output = await api.SSHRead(id)
      if (output.closed) {
        if (sessions.value.includes(session)) ended(session, output.error)
        return
      }
    }
  } catch (error) {
    if (sessions.value.includes(session)) ended(session, errorText(error))
  }
}

async function reconnect(session: Session) {
  const credential = session.credential
  if (props.agent || !credential) {
    await connect(undefined, session.filesOnly, '', session.id)
    return
  }
  const version = ++openVersion
  current.value = ''
  connectedOnly.value = false
  filter.value = ''
  selectedID.value = credential.id
  await load()
  if (version !== openVersion || current.value || problem.value || loading.value || connecting.value) return
  if (!credentials.value.some(c => c.id === credential.id && c.revision === credential.revision)) {
    problem.value = '凭证已变更，请重新选择要连接的主机。'
    return
  }
  await connect(credential, session.filesOnly, '', session.id)
}

onDeactivated(() => {
  active = false
  cancelOpen()
})
onBeforeUnmount(() => {
  if (props.agent && sessions.value.length) emit('sessionsChanged', false)
  loadVersion++
  cancelOpen()
  for (const session of sessions.value.splice(0)) {
    if (!session.ended) void api.SSHClose(session.id).catch(() => {})
  }
})
</script>

<template>
  <div v-show="shown" class="ssh-page" :class="{ page: !agent, embedded: agent, 'session-open': current }">
    <header v-if="!workspace.expanded || !current" :class="agent ? 'agent-heading' : 'page-heading'">
      <div v-if="agent" class="agent-identity">
        <span><Terminal :size="14" />原生终端</span>
        <strong class="truncate" :title="agent.name">{{ agent.name }}</strong>
        <code class="truncate" :title="agentHost">{{ agentHost }}</code>
      </div>
      <div v-else><h1>SSH 终端</h1><p v-if="!current">使用本地 SSH 凭证连接服务器，打开交互终端或管理远程文件。</p></div>
      <div v-if="agent && current" class="row-actions">
        <el-button :disabled="!!connecting" @click="connect(undefined, true)"><FolderOpen :size="15" />仅文件</el-button>
        <el-button :disabled="!!connecting" @click="connect(undefined, false)"><Plus :size="15" />新建终端</el-button>
      </div>
      <div v-else-if="!agent" class="row-actions">
        <RouterLink class="button" to="/credentials"><KeyRound :size="15" />凭证管理</RouterLink>
        <el-button v-if="current" @click="showChooser"><ArrowLeft :size="15" />返回列表</el-button>
      </div>
    </header>
    <div v-if="!agent && sessions.length && !workspace.expanded" ref="tabs" class="sessions" aria-label="SSH 会话">
      <div v-for="session in sessions" :key="session.id" class="session" :class="{ 'is-current': current === session.id }">
        <button :title="target(session)" :aria-pressed="current === session.id"
          @click="selectSession(session)">
          <component :is="session.filesOnly ? FolderOpen : Terminal" :size="15" />
          <span class="truncate">{{ tabName(session) }}</span>
          <small v-if="session.ended">已断开</small>
        </button>
        <button title="关闭会话" aria-label="关闭会话" @click="requestClose(session)"><X :size="14" /></button>
      </div>
    </div>

    <div v-if="agent && connecting" class="row-actions" role="status">
      <span class="muted">正在创建 Agent 会话…</span>
      <el-button text size="small" @click="cancelOpen">取消</el-button>
    </div>
    <div v-if="agent && problem" role="alert" class="inline-error">{{ problem }}</div>
    <section v-if="agent && !current && !connecting" class="card empty-state">
      <span class="empty-icon"><Terminal :size="24" /></span>
      <strong>{{ problem ? '无法建立连接' : '选择会话类型' }}</strong>
      <p>通过 Agent 加密连接访问远程终端或文件。</p>
      <div class="row-actions">
        <el-button type="primary" @click="connect(undefined, false)"><Terminal :size="15" />打开终端</el-button>
        <el-button @click="connect(undefined, true)"><FolderOpen :size="15" />仅文件</el-button>
      </div>
    </section>
    <template v-if="!agent && !current">
      <div v-if="problem" role="alert" class="inline-error">{{ problem }}</div>
      <section v-if="!credentials.length" class="card empty-state">
        <span class="empty-icon"><KeyRound :size="24" /></span>
        <strong>{{ loading ? '正在读取凭证…' : problem ? '无法读取凭证' : '还没有 SSH 凭证' }}</strong>
        <template v-if="!loading">
          <el-button v-if="problem" @click="load">重新读取</el-button>
          <template v-else>
            <p>先在凭证管理中添加 SSH / SFTP 类型的主机和登录信息。</p>
            <RouterLink class="button" to="/credentials">前往凭证管理<ArrowRight :size="14" /></RouterLink>
          </template>
        </template>
      </section>
      <template v-else>
        <RemoteListToolbar v-model:query="filter" v-model:filtered="connectedOnly" label="全部凭证" filter-label="已连接"
          :count="credentials.length" :filter-count="connectedCount" placeholder="搜索名称、用户或主机"
          :loading="loading" :disabled="!!connecting" @refresh="load" />
        <RemoteCardGrid v-if="cards.length" :items="cards" kind="ssh" action="连接终端" :selected="selectedID"
          :disabled="loading || !!connecting" @open="openCard">
          <template #actions="{ id }">
            <el-button v-if="connecting && selectedID === id" text size="small" @click="cancelOpen">取消</el-button>
            <el-button v-else text size="small" :disabled="loading || !!connecting" @click="openCard(id, true)">
              <FolderOpen :size="14" />仅文件
            </el-button>
          </template>
        </RemoteCardGrid>
        <div v-else class="card empty-state">
          <p>{{ connectedOnly && !connectedCount ? '还没有已连接的凭证' : '没有匹配的 SSH 凭证' }}</p>
          <el-button text type="primary" @click="filter = ''; connectedOnly = false">显示全部凭证</el-button>
        </div>
      </template>
    </template>

    <SshPanes v-for="session in sessions" v-show="current === session.id" :key="session.id"
      :split="!session.filesOnly && session.filesOpen">
      <SshTerminal v-if="!session.filesOnly" :id="session.id" :visible="shown && current === session.id"
        :target="target(session)" :fingerprint="session.fingerprint" :native="!!agent"
        :files-open="session.filesOpen" @files="session.filesLoaded = true; session.filesOpen = !session.filesOpen" @ended="ended(session)"
        @ready="session.sendInput = $event" @reconnect="reconnect(session)" />
      <section v-if="session.filesOnly && session.ended" class="card empty-state">
        <span class="empty-icon"><FolderOpen :size="24" /></span>
        <strong>文件连接已断开</strong>
        <p>{{ session.ended }}</p>
        <el-button @click="reconnect(session)">重新连接</el-button>
      </section>
      <template #files>
        <SftpBrowser v-if="session.filesLoaded" v-show="session.filesOpen" :id="session.id" :standalone="session.filesOnly" :fingerprint="session.fingerprint"
          :host="session.credential?.host ?? agentHost" :native="!!agent" @close="session.filesOpen = false" />
      </template>
    </SshPanes>

    <Modal v-if="trust" title="核对 SSH 主机指纹" @close="cancelOpen">
      <div class="verify">
        <p>本机没有 <strong>{{ trust.credential.host }}</strong> 的可信记录。请向服务器管理员核对以下指纹。</p>
        <code><Fingerprint :size="19" />{{ trust.fingerprint }}</code>
        <small>确认仅对本次连接有效。可在凭证管理中保存已核实的指纹。</small>
      </div>
      <template #footer><div class="row-actions dialog-footer-actions">
        <el-button @click="cancelOpen">取消</el-button>
        <el-button type="primary" @click="connect(trust.credential, trust.filesOnly, trust.fingerprint, trust.replaceID)">指纹一致，继续连接</el-button>
      </div></template>
    </Modal>
    <Modal v-if="closing" :title="agent ? '关闭 Agent 会话' : '关闭 SSH 会话'" @close="closing = undefined">
      <p>断开「{{ tabName(closing) }}」的连接？该会话中正在进行的操作和传输将中断。</p>
      <template #footer><div class="row-actions dialog-footer-actions">
        <el-button @click="closing = undefined">取消</el-button>
        <el-button type="danger" @click="closeSession(closing)">断开连接</el-button>
      </div></template>
    </Modal>
  </div>
</template>

<style scoped lang="scss">
.ssh-page { gap: 14px; min-width: 0; grid-template-columns: minmax(0, 1fr); }
.ssh-page.session-open {
  display: flex; flex-direction: column; height: 100%; min-height: 460px; max-width: none;
  padding-bottom: 22px; container-type: inline-size;
}
.ssh-page.embedded {
  display: flex; flex: 1; flex-direction: column; min-height: 0; height: auto; padding: 0;
  &:not(.session-open) { overflow: auto; }
}
.agent-heading, .agent-identity, .agent-identity span { display: flex; align-items: center; gap: 10px; min-width: 0; }
.agent-heading { justify-content: space-between; }
.agent-heading .row-actions { flex: none; }
.agent-identity span { padding: 6px 9px; border-radius: 7px; gap: 6px; flex: none; color: #147761; background: #e5f7f1; font-size: 12px; }
.agent-identity code { font-size: 12px; color: var(--muted); }
.agent-identity strong { font-size: 14px; }
.sessions { display: flex; overflow-x: auto; gap: 6px; flex-shrink: 0; scrollbar-width: thin; }
.session {
  display: flex; gap: 3px; align-items: center; border-radius: 8px; background: #ecedf5; padding-right: 6px; color: var(--muted);
  button { display: flex; gap: 7px; align-items: center; border: 0; background: transparent; color: inherit; font-size: 12px; white-space: nowrap; }
  button:first-child { padding: 9px 4px 9px 12px; }
  span { max-width: 150px; }
  button + button { padding: 4px; border-radius: 5px; &:hover { background: #d4d1ec; } }
  &.is-current { background: #e5e1ff; color: var(--accent-dark); font-weight: 650; }
}
.verify { display: grid; gap: 14px; overflow-wrap: anywhere; line-height: 1.6; }
.verify code { display: flex; align-items: center; padding: 12px; gap: 8px; background: var(--canvas); border-radius: 8px; font-size: 13px; }
</style>

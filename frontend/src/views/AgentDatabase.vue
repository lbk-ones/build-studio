<script setup lang="ts">
import { computed, markRaw, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute } from 'vue-router'
import { Window } from '@wailsio/runtime'
import {
  ArrowRight, Cable, ChevronRight, CircleAlert, Copy, Database, FileCode2, FolderOpen, Laptop, LoaderCircle, Square,
  LockKeyhole, Maximize2, Minimize2, Minus, Pencil, Plus, PlugZap, RefreshCw, Search, Server, ShieldCheck, Trash2, X,
} from 'lucide-vue-next'
import { api, errorText, useStudio, type AgentNode } from '../studio'
import { maximised, toggleMaximise, windowState } from '../windowControls'
import WindowPin from '../components/WindowPin.vue'
import { db, localDatabaseID, type Profile } from '../database/api'
import ScriptLibrary from '../database/ScriptLibrary.vue'
import { connectionMatches, connectionEngineName } from '../database/connection'
import DbEngineIcon from '../database/DbEngineIcon.vue'
import { profileEngine } from '../database/engineTemplate'
import { clearScopeSelection } from '../database/scopeSelection'
import { canAutoReconnect, type Session } from '../database/workspace'
import Modal from '../components/Modal.vue'
import ClientSignature from '../components/ClientSignature.vue'
import ConnectionDialog from '../database/ConnectionDialog.vue'
import SessionPanel from '../database/SessionPanel.vue'
import SessionTabs from '../database/SessionTabs.vue'
import RefreshTasks from '../database/RefreshTasks.vue'
import { refreshTasks } from '../database/refreshTasks'
import '../database/workbench.css'

const props = defineProps<{ local?: boolean }>()
const library = shallowRef<Profile>()
const store = useStudio()
const route = useRoute()
const active = ref(true)
const expanded = ref(false)
watch(expanded, visible => { if (visible) void windowState() })
async function closeWindow() {
  if (!store.info?.tray) { store.closeRequest = 'quit'; return }
  refreshTasks.stopAll('窗口已隐藏')
  try { await api.Quit('tray') }
  catch (reason) { error.value = errorText(reason) }
}
function panelKey(event: KeyboardEvent) {
  if (!active.value || event.defaultPrevented || event.isComposing) return
  if (event.key === 'F11') {
    event.preventDefault()
    expanded.value = !expanded.value
  } else if (expanded.value && event.key === 'Escape') {
    const overlays = document.querySelectorAll('[role="dialog"], .ep-popper, .cm-tooltip-autocomplete, .work-menu')
    if (!Array.from(overlays).some(el => el.getClientRects().length)) expanded.value = false
  }
}
const profiles = shallowRef<Profile[]>([])
const agents = shallowRef<AgentNode[]>([])
const sessions = ref<Session[]>([])
const current = ref('')
const opening = ref(new Set<string>())
const error = ref('')
const search = ref('')
const selectedAgent = ref('')
const editing = shallowRef<Profile>()
const dialog = ref(false)
const loading = ref(false)
const removing = ref(false)
const confirm = shallowRef<{ profile: Profile, session?: Session }>()
const getSession = (profile: Profile) => sessions.value.find(s => s.profile.id === profile.id)
const agentName = (id: string) => id === localDatabaseID ? '本机直连' : agents.value.find(node => node.id === id)?.name || id
const requested = computed(() => !props.local && route.path === '/agent-database' && typeof route.query.agentId === 'string' && route.query.agentId !== localDatabaseID ? route.query.agentId : '')
const groups = computed(() => {
  const values = new Map<string, Profile[]>()
  const needle = search.value.toLowerCase().trim()
  for (const item of profiles.value) {
    if (selectedAgent.value && item.agentId !== selectedAgent.value) continue
    if (needle && !connectionMatches(item, needle) && ![item.name, item.database, item.user, item.group, item.host, item.agentId, agentName(item.agentId)]
      .some(value => value?.toLowerCase().includes(needle))) continue
    const name = item.group || '未分组'
    if (!values.has(name)) values.set(name, [])
    values.get(name)!.push(item)
  }
  return [...values.entries()].sort(([a], [b]) => a.localeCompare(b, 'zh-CN'))
})
let serial = 0
let disposed = false
let unsubscribe: (() => void) | undefined

async function refresh() {
  const token = ++serial
  loading.value = true
  try {
    const [items, nodes] = await Promise.all([db.profiles(), props.local ? null : api.Agents().catch(() => null)])
    if (token !== serial) return
    profiles.value = items.filter(item => (item.agentId === localDatabaseID) === !!props.local)
    if (nodes) agents.value = nodes
  } catch (reason) { if (token === serial) error.value = errorText(reason) }
  finally { if (token === serial) loading.value = false }
}
function edit(profile?: Profile) {
  if (profile && (getSession(profile) || opening.value.has(profile.id))) return
  editing.value = profile
  dialog.value = true
}
async function saved(profile: Profile, connect: boolean) {
  const previous = editing.value
  if (previous && (['agentId', 'host', 'port', 'engine', 'user'] as const).some(key => previous[key] !== profile[key])) {
    clearScopeSelection(previous.id)
  }
  dialog.value = false
  if (selectedAgent.value && profile.agentId !== selectedAgent.value) selectedAgent.value = ''
  search.value = ''
  await refresh()
  if (connect) await open(profile)
  else { current.value = ''; store.tell('数据库连接已保存') }
}

async function open(profile: Profile, reconnect = false, background = false) {
  if (opening.value.has(profile.id)) return
  const existing = getSession(profile)
  if (existing && !reconnect) { current.value = profile.id; return }
  if (existing?.busy || existing?.closing) return
  if (!background) error.value = ''
  if (existing) existing.reconnecting = true
  opening.value.add(profile.id)
  try {
    const connection = markRaw(await db.open(profile.id))
    if (disposed || (existing && !sessions.value.includes(existing))) {
      await db.close(connection.sessionId)
      return
    }
    if (existing) {
      existing.connection = connection
      existing.expired = false
      existing.transaction = connection.inTransaction
      existing.unconfirmed = false
      if (background && current.value === profile.id) store.tell('连接已恢复，已保留编辑内容和缓存结果。旧游标无法继续使用。')
    } else {
      sessions.value.push({ profile, connection, transaction: connection.inTransaction,
        busy: '', expired: false, drafts: false, closing: false })
    }
    if (!reconnect) current.value = profile.id
  } catch (reason) {
    if (!background) error.value = profile.name + ' · ' + errorText(reason)
  } finally {
    if (existing) existing.reconnecting = false
    opening.value.delete(profile.id)
  }
}
// Recover only the visible workspace. Waiting for an offline Agent does not
// consume a database login attempt. Never resubmit SQL, even on recovery.
watch(() => {
  if (!active.value || !current.value) return
  const session = sessions.value.find(item => item.profile.id === current.value)
  return session && canAutoReconnect(session) ? session : undefined
}, (session, _, cleanup) => {
  if (!session) return
  let attempts = 0, stopped = false
  let timer: ReturnType<typeof setTimeout>
  const retry = async () => {
    if (stopped || disposed || !canAutoReconnect(session)) return
    if (!props.local) {
      const nodes = await api.Agents().catch(() => null)
      if (stopped || disposed || !canAutoReconnect(session)) return
      if (!nodes?.some(node => node.id === session.profile.agentId && node.connection === 'ONLINE')) {
        timer = setTimeout(retry, 5000)
        return
      }
    }
    await open(session.profile, true, true)
    if (stopped || disposed || !canAutoReconnect(session)) return
    if (++attempts < 3) timer = setTimeout(retry, attempts * 3000)
  }
  timer = setTimeout(retry, 1000)
  cleanup(() => { stopped = true; clearTimeout(timer) })
})

function disconnect(session: Session) {
  if (session.busy || session.closing || opening.value.has(session.profile.id)) return
  if (session.transaction || session.independentTransaction || session.drafts) confirm.value = { session, profile: session.profile }
  else void close(session)
}
async function close(session: Session) {
  if (session.busy || session.closing) return
  session.closing = true
  try {
    if (!session.expired) await db.close(session.connection.sessionId)
    const index = sessions.value.indexOf(session)
    if (index < 0) return
    sessions.value.splice(index, 1)
    if (current.value === session.profile.id) current.value = sessions.value[Math.max(0, index - 1)]?.profile.id || ''
    confirm.value = undefined
  } catch (reason) { confirm.value = undefined; error.value = errorText(reason) }
  finally { session.closing = false }
}
async function remove() {
  const item = confirm.value
  if (!item || removing.value) return
  if (item.session) return close(item.session)
  if (getSession(item.profile)) return
  removing.value = true
  try {
    await db.remove(item.profile.id)
    clearScopeSelection(item.profile.id)
    store.tell('已删除连接')
    await refresh()
  } catch (reason) { error.value = errorText(reason) }
  finally { removing.value = false; confirm.value = undefined }
}
watch(requested, id => {
  if (!id) return
  if (!sessions.value.some(item => item.profile.id === current.value && item.profile.agentId === id)) current.value = ''
  selectedAgent.value = id
  search.value = ''
}, { immediate: true })
onMounted(() => {
  window.addEventListener('keydown', panelKey)
  unsubscribe = db.onExpired(id => {
    const item = sessions.value.find(s => s.connection.sessionId === id)
    if (item) item.expired = true
  })
  void refresh()
})
onActivated(() => { if (!active.value) void refresh(); active.value = true })
onDeactivated(() => { active.value = expanded.value = false; confirm.value = undefined; dialog.value = false })
onBeforeUnmount(() => {
  window.removeEventListener('keydown', panelKey)
  disposed = true
  serial++
  unsubscribe?.()
  for (const item of sessions.value) {
    if (!item.expired && !item.closing) void db.close(item.connection.sessionId).catch(() => {})
  }
})
</script>

<template>
  <div class="database-studio" :class="{ 'database-expanded': expanded }">
    <header class="db-header" @dblclick.self="expanded && toggleMaximise()">
      <button class="db-home" :class="{ selected: !current }" @click="current = ''" title="连接管理">
        <Database :size="17" />{{ local ? '本地数据库' : 'Agent 数据库' }}<span v-if="sessions.length">{{ sessions.length }}</span>
      </button>
      <SessionTabs v-model="current" :active="active" :sessions="sessions" :agent-name="agentName" @disconnect="disconnect" />
      <RefreshTasks v-if="active" />
      <button class="db-btn new-profile" @click="edit()"><Plus :size="15" />新建连接</button>
      <button class="db-btn" :title="expanded ? '退出全屏 (Esc)' : '全屏 (F11)'" :aria-label="expanded ? '退出全屏' : '全屏'" @click="expanded = !expanded">
        <Minimize2 v-if="expanded" :size="16" /><Maximize2 v-else :size="16" />
      </button>
      <div v-if="expanded" class="db-window-controls">
        <WindowPin class="db-btn" />
        <button class="db-btn" title="最小化" aria-label="最小化" @click="Window.Minimise()"><Minus :size="16" /></button>
        <button class="db-btn" :title="maximised ? '还原' : '最大化'" :aria-label="maximised ? '还原' : '最大化'" @click="toggleMaximise">
          <Copy v-if="maximised" :size="14" /><Square v-else :size="13" />
        </button>
        <button class="db-btn quit" :title="store.info?.tray ? '隐藏到托盘' : '退出程序'"
          :aria-label="store.info?.tray ? '隐藏到托盘' : '退出程序'" @click="closeWindow"><X :size="16" /></button>
      </div>
    </header>
    <div v-if="error" class="database-error" role="alert">
      <CircleAlert :size="16" /><span>{{ error }}</span><button class="db-btn" aria-label="关闭提示" @click="error = ''"><X :size="15" /></button>
    </div>
    <section v-show="!current" class="database-home">
      <div class="home-inner">
        <header class="home-title">
          <div><h1>{{ local ? '本地直连' : '数据库连接' }}</h1><p>{{ local ? '从这台电脑直接连接数据库服务器，或打开本机的 SQLite、H2 和 DuckDB 文件。' : '通过 Agent 访问远端数据库，支持同时打开多个独立会话。' }}</p></div>
          <button class="db-btn" title="刷新连接列表" aria-label="刷新连接列表" :disabled="loading" @click="refresh"><RefreshCw :class="{ 'db-spin': loading }" :size="15" />刷新</button>
        </header>

        <div v-if="profiles.length" class="profile-tools">
          <label class="db-search">
            <Search :size="15" /><input v-model="search" :placeholder="local ? '搜索连接、数据库或主机' : '搜索连接、数据库、主机或 Agent'" aria-label="搜索数据库连接" />
            <button v-if="search" class="db-btn" title="清空搜索" aria-label="清空搜索" @click="search = ''"><X :size="13" /></button>
          </label>
          <el-select v-if="!local && active && !current" :model-value="selectedAgent || undefined" aria-label="筛选 Agent" filterable clearable placeholder="全部 Agent"
            @update:model-value="value => selectedAgent = value || ''">
            <el-option v-for="agent in agents" :key="agent.id" :label="agent.name || agent.id" :value="agent.id" />
          </el-select>
          <span>共 {{ profiles.length }} 个连接</span>
        </div>
        <template v-if="groups.length">
          <section v-for="[name, list] in groups" :key="name" class="profile-group">
            <h2><FolderOpen :size="15" />{{ name }}<small>{{ list.length }}</small></h2>
            <div class="profile-list">
              <article v-for="item in list" :key="item.id" class="profile" @dblclick="open(item)">
                <span class="profile-mark" :style="{ color: item.color || '#6959d0' }"><DbEngineIcon :engine="profileEngine(item)" :size="22" /></span>
                <button class="profile-name" :title="item.driverId" @click="open(item)">
                  <b class="truncate">{{ item.name }} <LockKeyhole v-if="item.readOnly" :size="12" aria-label="只读" /></b>
                  <small class="truncate">{{ connectionEngineName(item) }} · {{ item.database || item.host || '默认数据库' }}</small>
                </button>
                <div class="profile-agent">
                  <span class="truncate"><Laptop v-if="local" :size="13" /><Server v-else :size="13" />{{ agentName(item.agentId) }}</span>
                  <small class="truncate">{{ item.host ? (item.user ? item.user + '@' : '') + item.host + (item.port ? ':' + item.port : '') : item.user || item.driverId }}</small>
                </div>
                <div class="profile-actions" @dblclick.stop>
                  <button class="db-btn" title="查看和编辑已保存的脚本，无需连接数据库" @click="library = item"><FileCode2 :size="14" />脚本库</button>
                  <button class="db-btn" :disabled="!!getSession(item) || opening.has(item.id)" :title="getSession(item) ? '断开后可编辑' : '编辑连接'" :aria-label="'编辑 ' + item.name" @click="edit(item)"><Pencil :size="14" /></button>
                  <button class="db-btn" :disabled="!!getSession(item) || opening.has(item.id)" :title="getSession(item) ? '断开后可删除' : '删除连接'" :aria-label="'删除 ' + item.name" @click="confirm = { profile: item }"><Trash2 :size="14" /></button>
                  <button class="db-btn enter-profile" :disabled="opening.has(item.id)" @click="open(item)">
                    <LoaderCircle v-if="opening.has(item.id)" :size="13" class="db-spin" />
                    <ChevronRight v-else-if="getSession(item)" :size="14" /><PlugZap v-else :size="14" />
                    {{ opening.has(item.id) ? '连接中' : getSession(item) ? '进入会话' : '连接' }}
                  </button>
                </div>
              </article>
            </div>
          </section>
        </template>
        <div v-else-if="loading" class="home-empty"><LoaderCircle class="db-spin" :size="24" />加载连接列表…</div>
        <div v-else-if="profiles.length" class="home-empty">
          <Search :size="24" /><h2>未找到匹配的连接</h2>
          <button class="db-btn" @click="search = selectedAgent = ''">清除筛选</button>
        </div>
        <div v-else class="home-empty new">
          <div class="route-visual" aria-hidden="true">
            <span><Laptop :size="26" /><small>工作台</small></span><ArrowRight :size="17" />
            <template v-if="!local"><span><Server :size="26" /><small>Agent</small></span><ArrowRight :size="17" /></template>
            <span><Database :size="26" /><small>数据库</small></span>
          </div>
          <h2>从第一个数据库连接开始</h2>
          <p>{{ local ? '选择数据库类型，按需安装驱动并测试连接。' : '选定 Agent 和数据库类型，按需安装驱动并测试连接。' }}<br />连接成功后即可浏览对象、编辑命令、查看和导出数据。</p>
          <button class="db-btn create-first" @click="edit()"><Plus :size="16" />新建数据库连接</button>
          <RouterLink v-if="!local" class="text-link" to="/agents"><Cable :size="14" />管理 Agent<ChevronRight :size="13" /></RouterLink>
        </div>
        <p class="home-note"><ShieldCheck :size="14" />{{ local ? 'JDBC 驱动需要 JDK 17 或更高版本。内置客户端无需 Java，脚本库离线可用。' : '由 Agent 发起连接。主机地址和文件路径以 Agent 所在环境为准。' }}</p>
      </div>
    </section>
    <SessionPanel v-for="item in sessions" :key="item.profile.id" v-show="current === item.profile.id"
      :active="active && current === item.profile.id" :agent="agentName(item.profile.agentId)" :session="item"
      @disconnect="disconnect(item)" @reconnect="open(item.profile, true)">
      <template #signature><ClientSignature v-if="expanded && current === item.profile.id" /></template>
    </SessionPanel>
    <ClientSignature v-if="expanded && !current" class="db-home-signature" />

    <ConnectionDialog v-if="dialog && active" :profile="editing" :agent-id="local ? localDatabaseID : selectedAgent || requested" @close="dialog = false" @saved="saved" />
    <ScriptLibrary v-if="library && active" :profile="library" @close="library = undefined" />
    <Modal v-if="confirm && active" :title="confirm.session ? '断开数据库连接' : '删除数据库连接'" :busy="removing || confirm.session?.closing" @close="confirm = undefined">
      <p class="db-warning" v-if="confirm.session">
        确定断开“{{ confirm.profile.name }}”？
        <template v-if="confirm.session.transaction || confirm.session.independentTransaction">尚未提交的事务可能回滚。</template>
        当前连接的草稿、已关闭脚本的临时编辑记录和执行历史将被清除。脚本库中保存的内容会保留。
      </p>
      <p class="db-warning" v-else>确定删除“{{ confirm.profile.name }}”及本地保存的凭据、脚本和 SQL 收藏？数据库中的数据不受影响。</p>
      <template #footer>
        <div class="db-warning-actions">
          <el-button :disabled="removing || confirm.session?.closing" @click="confirm = undefined">取消</el-button>
          <el-button type="danger" :loading="removing || confirm.session?.closing" @click="remove">{{ confirm.session ? '断开连接' : '删除连接' }}</el-button>
        </div>
      </template>
    </Modal>
  </div>
</template>

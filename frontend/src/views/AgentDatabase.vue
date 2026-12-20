<script setup lang="ts">
import { computed, markRaw, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute } from 'vue-router'
import {
  ArrowRight, Cable, ChevronRight, CircleAlert, Database, FolderOpen, GitBranch, Laptop, LoaderCircle,
  LockKeyhole, Pencil, Plus, PlugZap, RefreshCw, Search, Server, ShieldCheck, Trash2, X,
} from 'lucide-vue-next'
import { api, errorText, useStudio, type AgentNode } from '../studio'
import { db, type Profile } from '../database/api'
import { engineMatches, engineNames } from '../database/connection'
import type { Session } from '../database/workspace'
import Modal from '../components/Modal.vue'
import ConnectionDialog from '../database/ConnectionDialog.vue'
import SessionPanel from '../database/SessionPanel.vue'
import '../database/workbench.css'

const store = useStudio()
const route = useRoute()
const active = ref(true)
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
const sessionStrip = ref<HTMLElement>()
const getSession = (profile: Profile) => sessions.value.find(s => s.profile.id === profile.id)
const agentName = (id: string) => agents.value.find(node => node.id === id)?.name || id
const requested = computed(() => route.path === '/agent-database' && typeof route.query.agentId === 'string' ? route.query.agentId : '')
const groups = computed(() => {
  const values = new Map<string, Profile[]>()
  const needle = search.value.toLowerCase().trim()
  for (const item of profiles.value) {
    if (selectedAgent.value && item.agentId !== selectedAgent.value) continue
    if (needle && !engineMatches(item.engine, needle) && ![item.name, item.database, item.user, item.group, item.host, item.agentId, agentName(item.agentId)]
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
    const [items, nodes] = await Promise.all([db.profiles(), api.Agents().catch(() => null)])
    if (token !== serial) return
    profiles.value = items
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
  dialog.value = false
  if (selectedAgent.value && profile.agentId !== selectedAgent.value) selectedAgent.value = ''
  search.value = ''
  await refresh()
  if (connect) await open(profile)
  else { current.value = ''; store.tell('数据库连接已保存') }
}

async function open(profile: Profile, reconnect = false) {
  if (opening.value.has(profile.id)) return
  const existing = getSession(profile)
  if (existing && !reconnect) { current.value = profile.id; return }
  if (existing?.busy || existing?.closing) return
  error.value = ''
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
    } else {
      sessions.value.push({ profile, connection, transaction: connection.inTransaction,
        busy: '', expired: false, drafts: false, closing: false })
    }
    current.value = profile.id
  } catch (reason) { error.value = profile.name + ' · ' + errorText(reason) }
  finally { opening.value.delete(profile.id) }
}
function disconnect(session: Session) {
  if (session.busy || session.closing || opening.value.has(session.profile.id)) return
  if (session.transaction || session.drafts) confirm.value = { session, profile: session.profile }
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
    store.tell('已删除连接')
    await refresh()
  } catch (reason) { error.value = errorText(reason) }
  finally { removing.value = false; confirm.value = undefined }
}
watch(current, () => {
  sessionStrip.value?.querySelector('[aria-selected=true]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}, { flush: 'post' })
watch(requested, id => {
  if (!id) return
  if (!sessions.value.some(item => item.profile.id === current.value && item.profile.agentId === id)) current.value = ''
  selectedAgent.value = id
  search.value = ''
}, { immediate: true })
onMounted(() => {
  unsubscribe = db.onExpired(id => {
    const item = sessions.value.find(s => s.connection.sessionId === id)
    if (item) item.expired = true
  })
  void refresh()
})
onActivated(() => { if (!active.value) void refresh(); active.value = true })
onDeactivated(() => { active.value = false; confirm.value = undefined; dialog.value = false })
onBeforeUnmount(() => {
  disposed = true
  serial++
  unsubscribe?.()
  for (const item of sessions.value) {
    if (!item.expired && !item.closing) void db.close(item.connection.sessionId).catch(() => {})
  }
})
</script>

<template>
  <div class="database-studio">
    <header class="db-header">
      <button class="db-home" :class="{ selected: !current }" @click="current = ''" title="连接管理">
        <Database :size="17" />Agent 数据库<span v-if="sessions.length">{{ sessions.length }}</span>
      </button>
      <div ref="sessionStrip" role="tablist" aria-label="已打开的连接" class="session-strip">
        <div v-for="item in sessions" :key="item.profile.id" :aria-selected="item.profile.id === current"
          :title="[item.profile.name, agentName(item.profile.agentId), item.profile.driverId].join(' · ')"
          class="session-chip" tabindex="0" role="tab" @click="current = item.profile.id" @keydown.enter.self="current = item.profile.id">
          <LoaderCircle v-if="item.busy || item.closing" :size="13" class="db-spin" />
          <CircleAlert v-else-if="item.expired" :size="14" class="expired" />
          <i v-else class="session-dot" :style="{ backgroundColor: item.profile.color || '#159469' }" />
          <span class="truncate">{{ item.profile.name }}</span>
          <GitBranch v-if="item.transaction" class="transaction" :size="13" aria-label="事务中" />
          <button class="db-btn" :disabled="!!item.busy || item.closing" :aria-label="'断开 ' + item.profile.name" title="断开连接" @click.stop="disconnect(item)"><X :size="13" /></button>
        </div>
      </div>
      <button class="db-btn new-profile" @click="edit()"><Plus :size="15" />新建连接</button>
    </header>
    <div v-if="error" class="database-error" role="alert">
      <CircleAlert :size="16" /><span>{{ error }}</span><button class="db-btn" aria-label="关闭提示" @click="error = ''"><X :size="15" /></button>
    </div>
    <section v-show="!current" class="database-home">
      <div class="home-inner">
        <header class="home-title">
          <div><h1>数据库连接</h1><p>通过 Agent 访问远端数据库，支持同时打开多个独立会话。</p></div>
          <button class="db-btn" title="刷新连接列表" aria-label="刷新连接列表" :disabled="loading" @click="refresh"><RefreshCw :class="{ 'db-spin': loading }" :size="15" />刷新</button>
        </header>

        <div v-if="profiles.length" class="profile-tools">
          <label class="db-search">
            <Search :size="15" /><input v-model="search" placeholder="搜索连接、数据库、主机或 Agent" aria-label="搜索数据库连接" />
            <button v-if="search" class="db-btn" title="清空搜索" aria-label="清空搜索" @click="search = ''"><X :size="13" /></button>
          </label>
          <el-select v-if="active && !current" :model-value="selectedAgent || undefined" aria-label="筛选 Agent" filterable clearable placeholder="全部 Agent"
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
                <span class="profile-mark" :style="{ color: item.color || '#6959d0' }"><Database :size="22" /></span>
                <button class="profile-name" :title="item.driverId" @click="open(item)">
                  <b class="truncate">{{ item.name }} <LockKeyhole v-if="item.readOnly" :size="12" aria-label="只读" /></b>
                  <small class="truncate">{{ engineNames[item.engine] || item.engine }} · {{ item.database || item.host || '默认数据库' }}</small>
                </button>
                <div class="profile-agent">
                  <span class="truncate"><Server :size="13" />{{ agentName(item.agentId) }}</span>
                  <small class="truncate">{{ item.host ? (item.user ? item.user + '@' : '') + item.host + (item.port ? ':' + item.port : '') : item.user || item.driverId }}</small>
                </div>
                <div class="profile-actions">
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
            <span><Server :size="26" /><small>Agent</small></span><ArrowRight :size="17" />
            <span><Database :size="26" /><small>数据库</small></span>
          </div>
          <h2>从第一个数据库连接开始</h2>
          <p>选定 Agent 和数据库类型，安装驱动并测试连接。<br />连接成功后即可浏览对象、编辑 SQL、查看和导出数据。</p>
          <button class="db-btn create-first" @click="edit()"><Plus :size="16" />新建数据库连接</button>
          <RouterLink class="text-link" to="/agents"><Cable :size="14" />管理 Agent<ChevronRight :size="13" /></RouterLink>
        </div>
        <p class="home-note"><ShieldCheck :size="14" />由 Agent 加载数据库驱动并发起连接。主机地址和文件路径以 Agent 所在环境为准。</p>
      </div>
    </section>
    <SessionPanel v-for="item in sessions" :key="item.profile.id" v-show="current === item.profile.id"
      :active="active && current === item.profile.id" :agent="agentName(item.profile.agentId)" :session="item"
      @disconnect="disconnect(item)" @reconnect="open(item.profile, true)" />

    <ConnectionDialog v-if="dialog && active" :profile="editing" :agent-id="selectedAgent || requested" @close="dialog = false" @saved="saved" />
    <Modal v-if="confirm && active" :title="confirm.session ? '断开数据库连接' : '删除数据库连接'" :busy="removing || confirm.session?.closing" @close="confirm = undefined">
      <p class="db-warning" v-if="confirm.session">
        确定断开“{{ confirm.profile.name }}”？
        <template v-if="confirm.session.transaction">尚未提交的事务可能回滚。</template>
        当前标签、查询草稿和执行历史将被清除。
      </p>
      <p class="db-warning" v-else>确定删除“{{ confirm.profile.name }}”及本地保存的凭据和 SQL 收藏？数据库中的数据不受影响。</p>
      <template #footer>
        <div class="db-warning-actions">
          <el-button :disabled="removing || confirm.session?.closing" @click="confirm = undefined">取消</el-button>
          <el-button type="danger" :loading="removing || confirm.session?.closing" @click="remove">{{ confirm.session ? '断开连接' : '删除连接' }}</el-button>
        </div>
      </template>
    </Modal>
  </div>
</template>

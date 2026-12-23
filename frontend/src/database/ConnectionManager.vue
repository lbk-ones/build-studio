<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { Network, RefreshCw } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { errorText } from '../studio'
import { db, type ConnectionInfo } from './api'
import { poolCommand, releaseBlock, type PoolAction } from './connectionPool'

const props = defineProps<{ sessionId: string }>()
const emit = defineEmits<{ changed: []; stopping: [operationId: string] }>()
const labels = { cancelOperation: '停止', forceOperation: '强制终止', closeWorker: '释放' }
const open = ref(false)
const loading = ref(false)
const applying = ref(false)
const failure = ref('')
const notice = ref('')
const workers = shallowRef<ConnectionInfo[]>([])
const limit = ref(0)
const resetRequired = ref(false)
const pending = shallowRef<{ action: PoolAction; item: ConnectionInfo }>()
const command = computed(() => pending.value && !failure.value &&
  poolCommand(pending.value.action, pending.value.item, workers.value))
const running = computed(() => workers.value.filter(w => w.busy).length)
const idle = computed(() => workers.value.filter(w => !w.busy && !w.inTransaction && !w.cursors).length)
const transactions = computed(() => workers.value.filter(w => w.inTransaction).length)
const time = (ms: number) => ms ? new Date(ms).toLocaleString('zh-CN', { hour12: false }) : '—'
function lane(item: ConnectionInfo) {
  if (item.lane === 'meta') return '元数据'
  if (item.lane.startsWith('pin:')) return '独立连接'
  if (item.lane.startsWith('read:')) return '并行查询'
  return '共享连接'
}
function status(item: ConnectionInfo) {
  if (item.stopping) return '正在停止'
  if (item.busy) return '执行中'
  if (item.inTransaction) return '等待提交'
  if (item.cursors) return '等待翻页'
  return '空闲'
}

// Supersede stale snapshots on mutation, tab change, close and unmount.
let revision = 0
async function refresh() {
  if (!open.value || loading.value || applying.value) return
  const rev = ++revision
  loading.value = true
  try {
    const result = await db.run(props.sessionId, { action: 'connections' })
    if (rev !== revision) return
    workers.value = result.connections ?? []
    limit.value = result.maxConnections ?? 0
    resetRequired.value = !!result.lostLanes?.length
    failure.value = ''
  } catch (error) {
    if (rev === revision) failure.value = errorText(error)
  } finally {
    if (rev === revision) loading.value = false
  }
}
watch(() => props.sessionId, () => { open.value = false }, { flush: 'sync' })
watch(open, (visible, _, cleanup) => {
  workers.value = []
  pending.value = undefined
  limit.value = 0
  resetRequired.value = false
  notice.value = failure.value = ''
  loading.value = applying.value = false
  if (!visible) return
  void refresh()
  const timer = setInterval(() => { if (!document.hidden) void refresh() }, 2000)
  cleanup(() => { ++revision; clearInterval(timer) })
}, { flush: 'sync' })

function ask(item: ConnectionInfo, action: PoolAction) {
  pending.value = { action, item }
  notice.value = ''
}
async function apply() {
  const request = command.value
  if (!request || !pending.value || applying.value) return
  const rev = ++revision
  const action = pending.value.action
  loading.value = false
  applying.value = true
  try {
    if (request.operationId) emit('stopping', request.operationId)
    await db.run(props.sessionId, request)
    if (rev !== revision) return
    notice.value = action === 'closeWorker' ? '连接已释放' : '已请求' + labels[action] + '，请核对操作结果和事务状态。'
    emit('changed')
  } catch (error) {
    if (rev === revision) notice.value = errorText(error)
  } finally {
    if (rev === revision) {
      pending.value = undefined
      applying.value = false
      void refresh()
    }
  }
}
</script>

<template>
  <button type="button" class="db-btn" aria-label="连接管理" title="查看和管理当前工作区的数据库连接" @click="open = true">
    <Network :size="15" /><span class="label">连接管理</span>
  </button>
  <Modal v-if="open" title="连接管理" width="min(820px, calc(100vw - 36px))" :busy="applying" @close="open = false">
    <div class="pool">
      <header>
        <strong>连接 {{ workers.length }} / {{ limit || '—' }}</strong>
        <span>执行中 {{ running }}</span><span>空闲 {{ idle }}</span><span>事务中 {{ transactions }}</span>
        <small>每 2 秒更新</small>
        <button :disabled="loading || applying" @click="refresh"><RefreshCw :size="13" />刷新</button>
      </header>
      <p v-if="failure" role="alert">{{ failure }}</p>
      <p v-if="notice" role="status">{{ notice }}</p>
      <div v-if="!workers.length && !failure" class="empty">
        <template v-if="loading && !limit">正在读取连接信息…</template>
        <template v-else-if="resetRequired">连接已中断，请核对事务和执行结果后重置连接。</template>
        <template v-else>工作区已保留，当前未占用物理连接。下次操作时按需建立连接。</template>
      </div>
      <section v-else class="rows" aria-label="当前工作区连接">
        <article v-for="item in workers" :key="item.workerId" :class="{ selected: pending?.item.workerId === item.workerId }">
          <div class="identity">
            <strong :title="item.label || lane(item)">{{ item.label || lane(item) }}</strong>
            <small :title="'本地标识 ' + item.workerId">{{ lane(item) }} · 服务端 ID {{ item.serverId || '—' }}</small>
          </div>
          <div>
            <b :class="{ active: item.busy, warn: item.stopping }">{{ status(item) }}
              <template v-if="item.busy"> · {{ (item.elapsedMs / 1000).toFixed(1) }} 秒</template>
            </b>
            <small><span :class="{ warn: item.inTransaction }">{{ item.inTransaction ? '事务中' : '无事务' }}</span> · 游标 {{ item.cursors }}</small>
          </div>
          <div class="timestamps">
            <small>最近活动　{{ time(item.lastActive) }}</small>
            <small>建立时间　{{ time(item.createdAt) }}</small>
          </div>
          <div class="controls">
            <template v-if="item.busy">
              <button :disabled="!!pending || !!failure || !item.operationId || item.stopping" @click="ask(item, 'cancelOperation')">停止</button>
              <button class="danger" :disabled="!!pending || !!failure || !item.operationId" @click="ask(item, 'forceOperation')">强制终止</button>
            </template>
            <button v-else :title="releaseBlock(item) || '释放空闲连接'" :disabled="!!pending || !!failure || !!releaseBlock(item)"
              @click="ask(item, 'closeWorker')">释放</button>
          </div>
          <details v-if="item.sql" :key="item.operationId">
            <summary>SQL　<code>{{ item.sql }}</code></summary>
            <pre>{{ item.sql }}</pre>
          </details>
        </article>
      </section>
    </div>
    <template #footer>
      <div v-if="pending" class="confirm">
        <div>
          <strong v-if="!command">连接状态已变化或不可用，请重新选择操作。</strong>
          <template v-else>
            <strong>确认{{ labels[pending.action] }}「{{ pending.item.label || lane(pending.item) }}」？</strong>
            <p v-if="pending.action === 'closeWorker'">释放连接会丢失临时表和会话设置。</p>
            <p v-else-if="pending.action === 'forceOperation'">将立即断开此连接，原事务和游标无法继续。请核对写入结果。</p>
            <p v-else>停止操作不会撤销已提交的写入。若驱动响应超时，将断开此连接。</p>
          </template>
        </div>
        <el-button :disabled="applying" @click="pending = undefined">{{ command ? '取消' : '返回' }}</el-button>
        <el-button v-if="command" :type="pending.action === 'forceOperation' ? 'danger' : 'primary'" :loading="applying" @click="apply">
          确认{{ labels[pending.action] }}
        </el-button>
      </div>
      <el-button v-else type="primary" @click="open = false">完成</el-button>
    </template>
  </Modal>
</template>

<style scoped>
.pool, .confirm { font-size: 12px; color: var(--text); font-variant-numeric: tabular-nums; }
header, .controls, .confirm, .pool button { display: flex; align-items: center; }
header { gap: 12px; flex-wrap: wrap; padding-bottom: 10px; }
header small { margin-left: auto; }
strong { font-size: 13px; }
small { color: var(--muted); font-size: 11px; }
.empty { text-align: center; color: var(--muted); padding: 40px 0; }
.rows { overflow: auto; max-height: 51dvh; }
article { display: grid; grid-template-columns: minmax(0,1fr) 137px 200px 116px; align-items: center; gap: 7px 10px;
  padding: 11px 6px; border-top: 1px solid var(--line); }
article.selected, .pool button:enabled:hover, details { background: var(--canvas); }
article > div:not(.controls) { display: grid; gap: 5px; }
.identity > * { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.controls { justify-content: flex-end; }
.pool button { gap: 5px; color: var(--accent-dark); border: none; background: transparent; padding: 5px 6px; border-radius: 5px; }
.pool button:disabled { color: var(--muted); opacity: .55; cursor: default; }
.active { color: var(--ep-color-success-dark-2); }
.warn { color: var(--ep-color-warning-dark-2); }
.pool .danger, [role=alert] { color: var(--ep-color-danger-dark-2); }
details { grid-column: 1 / -1; min-width: 0; border-radius: 5px; }
summary { cursor: pointer; padding: 6px; color: var(--muted); white-space: nowrap; text-overflow: ellipsis; overflow: hidden; }
details[open] code { display: none; }
pre { margin: 0; max-height: 140px; padding: 0 8px 8px; white-space: pre-wrap; overflow: auto; user-select: text; overflow-wrap: anywhere; }
p { line-height: 1.6; max-height: 66px; overflow: auto; overflow-wrap: anywhere; }
.pool p { padding-bottom: 8px; }
.confirm div { text-align: left; min-width: 0; flex: 1; padding-right: 12px; overflow-wrap: anywhere; }
.confirm p { color: var(--muted); }
@media (max-width: 760px) {
  article { grid-template-columns: minmax(0,1fr) 118px 116px; }
  .timestamps { grid-column: 1 / -1; grid-row: 2; grid-template-columns: repeat(auto-fit, minmax(185px, 1fr)); }
}
</style>

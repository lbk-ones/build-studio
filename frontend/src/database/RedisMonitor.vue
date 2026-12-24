<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { Activity, ArrowDown, ArrowUp, Pause, Play, RefreshCw } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { errorText, formatBytes } from '../studio'
import type { Request, Response } from './api'
import { metric, snapshot, sparkline, summary, type Snapshot } from './redisMonitor'

const props = defineProps<{
  name: string
  mode?: string
  request: (q: Request) => Promise<Response>
  busy: boolean
}>()
defineEmits<{ close: [] }>()
const cluster = computed(() => props.mode === 'cluster')
const mode = computed(() => cluster.value ? 'Cluster' : props.mode === 'sentinel' ? 'Sentinel' : '单机')
const loading = ref(false)
const paused = ref(false)
const error = ref('')
const address = ref('')
const history = shallowRef<Snapshot[]>([])
const latest = computed(() => history.value.at(-1))
const series = computed(() => history.value.map(frame => summary(frame, address.value)))
const stats = computed(() => series.value.at(-1))
const bytes = (n: number) => Number.isFinite(n) ? formatBytes(n) : '—'
const cards = computed(() => [
  { key: 'ops', label: '每秒命令数', color: '#6252c6', format: (v: number) => metric(v, ' /s') },
  { key: 'memory', label: '已用内存', color: '#1474aa', format: bytes },
  { key: 'clients', label: '连接数', color: '#09836e', format: metric },
  { key: 'hitRate', label: '累计命中率', color: '#b36922', format: (v: number) => metric(v, '%') },
] as const)
let disposed = false
let timer: ReturnType<typeof setTimeout>
function schedule() {
  clearTimeout(timer)
  if (!disposed && !paused.value) timer = setTimeout(refresh, 5000)
}
async function refresh() {
  if (disposed || loading.value) return
  if (props.busy) return schedule()
  clearTimeout(timer)
  loading.value = true
  try {
    const response = await props.request({ action: 'nativeRead', sql: 'INFO', objectType: 'REDIS MONITOR', limit: 1000, timeout: 8 })
    if (disposed) return
    const frame = snapshot(response)
    if (!frame.nodes.some(node => node.node === address.value)) address.value = ''
    history.value = [...history.value.slice(-59), frame]
    error.value = ''
  } catch (reason) {
    if (!disposed) error.value = errorText(reason)
  } finally {
    loading.value = false
    schedule()
  }
}
watch(paused, value => { if (value) clearTimeout(timer); else void refresh() }, { immediate: true })
onBeforeUnmount(() => { disposed = true; clearTimeout(timer) })
</script>

<template>
  <Modal title="Redis 监控面板" width="min(900px, calc(100vw - 36px))" @close="$emit('close')">
    <div class="monitor" :aria-busy="loading">
      <header>
        <Activity :size="17" /><b class="truncate">{{ name }}</b><span>{{ mode }}</span>
        <select v-if="cluster && latest" v-model="address" aria-label="监控节点">
          <option value="">全部主节点（{{ latest.nodes.length }}）</option>
          <option v-for="node in latest.nodes" :key="node.node!" :value="node.node">{{ node.node }}</option>
        </select>
        <div class="controls">
          <button @click="paused = !paused"><Play v-if="paused" :size="13" /><Pause v-else :size="13" />{{ paused ? '继续' : '暂停' }}</button>
          <button :disabled="loading || busy" @click="refresh"><RefreshCw :size="13" :class="{ 'db-spin': loading }" />刷新</button>
        </div>
      </header>
      <p v-if="error" role="alert">{{ error }}{{ latest ? ' · 保留上次数据' : '' }}</p>
      <div v-if="stats && latest" class="metrics">
        <section v-for="card in cards" :key="card.key" :style="{ '--tone': card.color }">
          <span>{{ card.label }}</span><strong>{{ card.format(stats[card.key]) }}</strong>
          <svg viewBox="0 0 200 40" preserveAspectRatio="none" aria-hidden="true">
            <path d="M0 20 H200" stroke="#e1e5ef" stroke-dasharray="3 4" />
            <polyline v-if="series.length > 1" :points="sparkline(series.map(row => row[card.key]))" fill="none" stroke="currentColor" stroke-width="2" vector-effect="non-scaling-stroke" />
            <circle v-else-if="Number.isFinite(stats[card.key])" cx="100" cy="20" r="3" fill="currentColor" />
          </svg>
        </section>
      </div>
      <div v-if="stats" class="details">
        <span>键总数 <b>{{ metric(stats.keys) }}</b></span>
        <span>带过期时间 <b>{{ metric(stats.expires) }}</b></span>
        <span>累计淘汰 <b>{{ metric(stats.evicted) }}</b></span>
        <span>阻塞客户端 <b>{{ metric(stats.blocked) }}</b></span>
        <span><ArrowDown :size="13" />接收 <b>{{ metric(stats.input, ' KB/s') }}</b></span>
        <span><ArrowUp :size="13" />发送 <b>{{ metric(stats.output, ' KB/s') }}</b></span>
      </div>
      <div v-if="latest" class="nodes">
        <table aria-label="Redis 节点状态">
          <thead><tr><th>节点</th><th>版本</th><th>运行时间</th><th>副本</th><th>连接</th><th>键</th><th>内存 / 上限</th><th>OPS</th></tr></thead>
          <tbody><tr v-for="node in latest.nodes" :key="node.node!" :class="{ selected: address === node.node }">
            <td>{{ mode === 'Sentinel' ? '当前主节点' : node.node }} · {{ node.role }}</td>
            <td>{{ node.redis_version }}</td>
            <td>{{ Math.floor(Number(node.uptime_in_seconds) / 86400) }} 天 {{ Math.floor(Number(node.uptime_in_seconds) / 3600) % 24 }} 时</td>
            <td>{{ node.connected_slaves }}</td><td>{{ node.connected_clients }}</td><td>{{ node.keys }}</td>
            <td>{{ bytes(Number(node.used_memory)) }} / {{ node.maxmemory === '0' ? '无限制' : bytes(Number(node.maxmemory)) }}</td>
            <td>{{ node.instantaneous_ops_per_sec }}</td>
          </tr></tbody>
        </table>
      </div>
      <footer>
        <span>{{ paused ? '已暂停' : busy ? '等待连接空闲' : '每 5 秒采样' }} · {{ cluster ? '主节点' : '实例所有逻辑库' }} · 最近 {{ history.length }} 次</span>
        <span v-if="latest">更新于 {{ new Date(latest.time).toLocaleTimeString() }}</span>
        <span v-else-if="loading">正在读取 INFO…</span>
      </footer>
    </div>
  </Modal>
</template>

<style scoped>
.monitor { display: grid; gap: 15px; max-height: 70vh; overflow: auto; color: #414966; font-size: 12px; font-variant-numeric: tabular-nums; }
header, .controls, button, footer, .details span { display: flex; align-items: center; gap: 7px; }
header, footer { flex-wrap: wrap; }
header > svg { color: #087965; }
header b { max-width: 44%; font-size: 14px; }
.controls { margin-left: auto; }
button, select { font: inherit; color: inherit; border: 1px solid #dce0eb; border-radius: 6px; background: white; padding: 6px 10px; }
button:hover:enabled { background: #f1f0ff; }
.metrics, .details { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 10px; }
.metrics section { padding: 12px; border: 1px solid #e0e4ef; border-radius: 9px; }
.metrics strong { display: block; font-size: 19px; margin: 7px 0; overflow-wrap: anywhere; color: var(--tone); }
.metrics svg { width: 100%; height: 42px; color: var(--tone); }
.details { grid-template-columns: repeat(3, 1fr); padding: 12px; background: #f6f8fc; border-radius: 8px; }
.nodes { min-width: 0; max-height: 26vh; overflow: auto; }
table { width: 100%; border-collapse: collapse; white-space: nowrap; text-align: right; }
th, td { padding: 9px 7px; border-bottom: 1px solid #eceef5; }
th { position: sticky; top: 0; background: white; }
th:first-child, td:first-child { text-align: left; }
.selected { background: #f1f0ff; }
footer { justify-content: space-between; color: var(--muted); }
[role=alert] { color: #a12e42; margin: 0; overflow-wrap: anywhere; }
@media (max-width: 720px) { .metrics, .details { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
</style>

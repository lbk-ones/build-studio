<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Activity, ArrowUpRight, Boxes, ChartNoAxesCombined, CircleAlert, Clock3, Cpu, EthernetPort,
  Gauge, HardDrive, HardDriveDownload, Layers, MemoryStick, Network, RefreshCw, Server, Timer, Waypoints } from 'lucide-vue-next'
import HostTrend from '../components/HostTrend.vue'
import { api, errorText, formatBytes, useStudio, type AgentNode, type AgentSample } from '../studio'
import { highUsage, percent, uptime, utilization, warnings } from '../agentMonitor'

const router = useRouter()
const route = useRoute()
const store = useStudio()
const nodes = shallowRef<AgentNode[]>([])
const history = shallowRef<AgentSample[]>([])
const selected = computed(() => nodes.value.find(n => n.id === route.query.agent) ?? online.value[0] ?? nodes.value[0])
const online = computed(() => nodes.value.filter(n => n.connection === 'ONLINE'))
const alerts = computed(() => nodes.value.filter(n => warnings(n).length))
const health = computed(() => selected.value.health)
const resources = computed(() => health.value.resources)
const host = computed(() => health.value.host)
const live = computed(() => selected.value.connection === 'ONLINE' && !error.value)
const minutes = ref(5)
const samples = computed(() => {
  const end = history.value.at(-1)?.at ?? 0
  return history.value.filter(s => s.at >= end - minutes.value * 60000)
})
const error = ref('')
const chartError = ref('')
const loading = ref(true)
const ready = ref(false)
let request = 0
let timer: ReturnType<typeof setTimeout>
let refreshTimer: ReturnType<typeof setTimeout>

function select(id: string) {
  void router.replace({ path: '/agent-monitor', query: { agent: id } })
}

function status(n: AgentNode) {
  if (n.management === 'DISABLED') return '已禁用'
  if (n.management !== 'ENABLED') return '待配置'
  return n.connection === 'ONLINE' ? (warnings(n).length ? '高占用' : '在线') : '离线'
}

function dateTime(value: string) {
  return value ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '—'
}

async function refresh() {
  const id = ++request
  loading.value = true
  clearTimeout(timer)
  try {
    const result = await api.Agents()
    if (id !== request) return
    nodes.value = result ?? []
    // 选定后即使主机掉线也留在该主机的快照，避免跳到下一台在线主机。
    if (selected.value && route.query.agent !== selected.value.id) select(selected.value.id)
    error.value = ''
    ready.value = true
  } catch (e) {
    if (id === request) error.value = errorText(e)
  } finally {
    if (id === request) {
      loading.value = false
      timer = setTimeout(refresh, 16000)
    }
  }
}

watch(selected, async (node, last, onCleanup) => {
  let cancelled = false
  onCleanup(() => { cancelled = true })
  if (!node || node.id !== last?.id || node.connection !== 'ONLINE') history.value = []
  chartError.value = ''
  if (!node || node.connection !== 'ONLINE') return
  try {
    const points = await api.AgentMonitorHistory(node.id)
    if (!cancelled) history.value = points ?? []
  } catch (e) {
    if (!cancelled) {
      history.value = []
      chartError.value = errorText(e)
    }
  }
})

onMounted(refresh)
watch(() => store.revision, () => {
  clearTimeout(refreshTimer)
  refreshTimer = setTimeout(() => { if (!loading.value) void refresh() }, 300)
})
onUnmounted(() => {
  ++request
  clearTimeout(timer)
  clearTimeout(refreshTimer)
})

const meters = computed(() => {
  const r = resources.value
  const h = health.value
  const max = h.maxConcurrency || selected.value.maxConcurrency
  const cpu = r.cpuCount && (!live.value || history.value.length) ? r.cpuUsage : undefined
  const ram = utilization(r.memoryTotal, r.memoryAvailable)
  const disk = utilization(r.diskTotal, r.diskAvailable)
  const tasks = h.maxConcurrency ? h.runningTasks : undefined
  return [
    { title: 'CPU 使用率', icon: Cpu, color: '#6656db', usage: cpu, value: percent(cpu),
      detail: r.cpuCount ? r.cpuCount + ' 个逻辑核' : '等待上报' },
    { title: '物理内存', icon: MemoryStick, color: '#1386a1', usage: ram, value: percent(ram),
      detail: ram != null ? formatBytes(r.memoryAvailable) + ' 可用 / ' + formatBytes(r.memoryTotal) : '暂无容量数据' },
    { title: '工作区磁盘', icon: HardDrive, color: '#3575c8', usage: disk, value: percent(disk),
      detail: r.diskTotal || r.diskAvailable ? formatBytes(r.diskAvailable) + ' 可用' + (r.diskTotal ? ' / ' + formatBytes(r.diskTotal) : '') : '暂无容量数据' },
    { title: '本端并发任务', icon: Layers, color: '#168360', usage: tasks != null && max > 0 ? tasks / max * 100 : undefined,
      value: tasks != null ? tasks + ' / ' + max : '—', detail: tasks != null ? '剩余 ' + Math.max(0, max - tasks) + ' 个槽位' : '等待心跳' },
  ]
})
</script>

<template>
  <div class="page monitor">
    <header class="page-heading">
      <div>
        <h1>主机监控</h1>
        <p>共 {{ nodes.length }} 台主机 · {{ online.length }} 台在线 · <span :class="{ caution: alerts.length }">{{ alerts.length }} 台高占用</span></p>
      </div>
      <div class="row-actions">
        <el-select v-if="nodes.length" :model-value="selected.id" filterable aria-label="选择主机" placeholder="搜索主机" @change="select">
          <el-option v-for="n in nodes" :key="n.id" :value="n.id" :label="n.name + (n.capabilities.platform.hostname ? ' · ' + n.capabilities.platform.hostname : '')">
            <div class="host-option"><span class="truncate">{{ n.name }} · {{ n.capabilities.platform.hostname || n.address }}</span><small :class="{ caution: warnings(n).length }">{{ status(n) }}</small></div>
          </el-option>
        </el-select>
        <el-button :loading="loading" @click="refresh"><RefreshCw v-if="!loading" :size="15" />刷新</el-button>
      </div>
    </header>

    <div v-if="error" class="inline-error" role="alert">读取监控数据失败，已暂停实时显示。{{ error }}</div>
    <section v-if="!nodes.length && !error" class="card empty">
      <Server :size="34" />
      <h2>{{ ready ? '尚未添加 Agent 主机' : '正在读取主机列表' }}</h2>
      <RouterLink v-if="ready" to="/agents" class="text-link">前往远程 Agent 添加节点 <ArrowUpRight :size="15" /></RouterLink>
    </section>
    <template v-if="selected">
      <section class="card identity">
        <div class="host-name">
          <span class="icon-tile purple"><Server :size="20" /></span>
          <div class="name">
            <h2><span class="truncate" :title="selected.name">{{ selected.name }}</span>
              <el-tag size="small" :type="!live ? 'info' : warnings(selected).length ? 'warning' : 'success'">{{ error ? '未刷新' : status(selected) }}</el-tag>
            </h2>
            <small>{{ [selected.capabilities.platform.hostname, selected.capabilities.platform.os, selected.capabilities.platform.arch, selected.version && 'Agent ' + selected.version].filter(Boolean).join(' · ') || selected.address }}</small>
          </div>
          <RouterLink class="text-link" :to="{ path: '/agents', query: { agent: selected.id } }">节点详情<ArrowUpRight :size="15" /></RouterLink>
        </div>
        <div class="facts">
          <span><Clock3 />{{ live ? '最近上报' : '最后上报' }} {{ dateTime(selected.lastSeen) }}</span>
          <span><Timer />已运行 {{ uptime(host?.uptimeSeconds) }}</span>
          <span><Boxes />进程 {{ host?.processes ?? '—' }}</span>
          <span v-if="host?.loadAverage?.length" title="最近 1、5、15 分钟平均负载"><Gauge />平均负载 {{ host.loadAverage.map(n => n.toFixed(2)).join(' / ') }}</span>
        </div>
        <p v-if="!live" class="hint"><CircleAlert />{{ selected.lastSeen ? '仅显示最后一次上报的快照。' : '尚无主机数据。' }}{{ selected.connectionError }}</p>
        <p v-else-if="warnings(selected).length" class="hint caution"><CircleAlert />{{ warnings(selected).join('、') }} 占用已达 {{ highUsage }}% 或以上</p>
        <p v-if="live && !host && history.length" class="hint"><CircleAlert />未收到扩展指标，请检查 Agent 版本及系统采集权限。</p>
      </section>

      <section class="meters" aria-label="资源占用">
        <div v-for="meter in meters" :key="meter.title" class="card meter"
          :style="{ '--color': (meter.usage ?? 0) >= highUsage && meter.icon !== Layers ? '#c05a23' : meter.color }">
          <span><component :is="meter.icon" :size="16" />{{ meter.title }}</span>
          <strong>{{ meter.value }}</strong>
          <svg viewBox="0 0 40 40" aria-hidden="true">
            <circle cx="20" cy="20" r="17" stroke="#eceef5" />
            <circle v-if="meter.usage != null" cx="20" cy="20" r="17" stroke="var(--color)" pathLength="100" :stroke-dasharray="Math.min(100, meter.usage) + ' 100'" />
          </svg>
          <small>{{ meter.detail }}</small>
        </div>
      </section>

      <template v-if="live">
        <div class="list-toolbar">
          <h2><ChartNoAxesCombined :size="18" />实时趋势 <small>每 15 秒采样 · 本次连接</small></h2>
          <div class="ranges" role="group" aria-label="趋势时间范围">
            <button v-for="m in [5, 15, 30]" :key="m" :aria-pressed="minutes === m" @click="minutes = m">{{ m }} 分钟</button>
          </div>
        </div>
        <p v-if="chartError" class="inline-error" role="alert">读取趋势失败。{{ chartError }}</p>
        <section v-else class="trends">
          <HostTrend :samples="samples" kind="usage" title="CPU 与内存"><Activity :size="16" /></HostTrend>
          <HostTrend :samples="samples" kind="network" title="网络吞吐"><Waypoints :size="16"><title>各网卡收发速率合计，虚拟网络可能包含转发流量</title></Waypoints></HostTrend>
          <HostTrend :samples="samples" kind="disk" title="磁盘 I/O"><HardDriveDownload :size="16" /></HostTrend>
        </section>
      </template>
      <div v-if="host" class="devices">
        <section class="card">
          <h2><HardDrive :size="17" />磁盘空间</h2>
          <div class="rows">
            <div v-for="v in host.volumes" :key="v.mount" class="volume">
              <div><strong class="truncate" :title="v.mount">{{ v.mount }}</strong>
                <small>{{ formatBytes(v.available) }} 可用 / {{ formatBytes(v.total) }}</small>
              </div>
              <div :class="{ caution: (utilization(v.total, v.available) ?? 0) >= highUsage }">
                <progress :aria-label="v.mount + ' 占用'" :value="utilization(v.total, v.available)" max="100" />
                <b>{{ percent(utilization(v.total, v.available)) }}</b>
              </div>
            </div>
            <p v-if="!host.volumes?.length" class="muted">暂无磁盘容量数据</p>
          </div>
        </section>
        <section class="card">
          <h2><Network :size="17" />网卡累计流量</h2>
          <div class="rows">
            <table v-if="host.interfaces?.length">
              <thead><tr><th>网卡</th><th>接收</th><th>发送</th><th>错误</th><th>丢包</th></tr></thead>
              <tbody><tr v-for="nic in host.interfaces" :key="nic.name">
                <td><span :title="nic.name"><EthernetPort :size="14" /><strong class="truncate">{{ nic.name }}</strong></span></td>
                <td>{{ formatBytes(nic.received) }}</td><td>{{ formatBytes(nic.sent) }}</td>
                <td>{{ nic.errors }}</td><td>{{ nic.drops }}</td>
              </tr></tbody>
            </table>
            <p v-else class="muted">暂无网卡数据</p>
          </div>
        </section>
      </div>
    </template>
  </div>
</template>

<style scoped lang="scss">
.monitor { gap: 14px; font-variant-numeric: tabular-nums; grid-template-columns: minmax(0, 1fr); container-type: inline-size; }
.row-actions .ep-select { width: clamp(225px, 24vw, 350px); }
.host-option, .host-name, h2, .facts, .facts span, .meter span, .hint, td span, .volume > div { display: flex; align-items: center; gap: 8px; }
.host-option, .volume > div { justify-content: space-between; }
.host-option small { flex-shrink: 0; }
.empty { padding: 80px 20px; display: grid; justify-items: center; gap: 16px; color: var(--muted); }
.identity { padding: 16px 19px; }
.host-name { gap: 12px; }
h2 { font-size: 16px; }
small { font-size: 12px; font-weight: 400; }
.name { min-width: 0; margin-right: auto; overflow-wrap: anywhere; }
.name small { display: block; margin-top: 4px; }
.facts { flex-wrap: wrap; gap: 10px 26px; padding-top: 13px; }
.facts, .hint { font-size: 12px; color: var(--muted); }
.facts svg, .hint svg { width: 15px; height: 15px; flex-shrink: 0; }
.hint { margin-top: 12px; overflow-wrap: anywhere; }
.caution { color: #ad4c19; }
.meters, .trends, .devices { display: grid; gap: 13px; grid-template-columns: repeat(4, minmax(0, 1fr)); }
.meter { display: grid; gap: 6px; grid-template-columns: 1fr auto; align-items: center; padding: 15px 17px; }
.meter span { font-size: 13px; color: var(--muted); }
.meter span svg { color: var(--color); }
.meter strong { font-size: 25px; letter-spacing: -.03em; }
.meter > svg { grid-area: 1 / 2 / 3; width: 50px; height: 50px; fill: none; stroke-width: 4px; rotate: -90deg; }
.meter small { grid-column: 1 / -1; font-size: 11px; }
.list-toolbar { margin-top: 4px; }
.list-toolbar h2 small { margin-left: 5px; }
.ranges { display: flex; gap: 3px; background: white; border-radius: 8px; padding: 3px; border: 1px solid var(--line); }
.ranges button { font-size: 12px; color: var(--muted); padding: 5px 11px; border-radius: 5px; background: transparent; border: 0; }
.ranges button[aria-pressed=true] { background: #efedff; color: var(--accent-dark); font-weight: 600; }
.trends { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.devices { grid-template-columns: minmax(0, 2fr) minmax(0, 3fr); align-items: start; }
.devices section { padding: 16px 18px; }
.devices h2 { font-size: 14px; margin-bottom: 13px; }
.devices svg { color: var(--muted); flex-shrink: 0; }
.rows { max-height: 250px; overflow: auto; font-size: 12px; }
.volume small { white-space: nowrap; }
.volume + .volume { margin-top: 13px; }
.volume b { width: 52px; text-align: right; font-size: 11px; }
progress { height: 7px; min-width: 0; flex: 1; border: 0; appearance: none; }
progress::-webkit-progress-bar { border-radius: 4px; background-color: #eeeff6; }
progress::-webkit-progress-value { border-radius: 4px; background-color: #7667de; }
.caution progress::-webkit-progress-value { background-color: #d77431; }
table { border-spacing: 0; width: 100%; }
th, td { text-align: right; white-space: nowrap; padding: 8px 6px; border-bottom: 1px solid var(--line); }
th { position: sticky; top: 0; padding-top: 0; background: white; font-weight: 500; color: var(--muted); }
th:first-child, td:first-child { text-align: left; padding-left: 0; }
tr:last-child td { border-bottom: 0; }
td span { max-width: 16vw; }
@container (max-width: 880px) {
  .meter { padding: 13px 12px; }
  .meter > svg { width: 35px; height: 35px; }
  .meter span { font-size: 12px; gap: 5px; }
  .meter strong { font-size: 22px; }
  .meter small { line-height: 1.4; }
  .devices { grid-template-columns: minmax(0, 1fr); }
  .meters, .trends { gap: 9px; }
}
</style>

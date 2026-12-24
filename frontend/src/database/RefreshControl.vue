<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { Events } from '@wailsio/runtime'
import { Timer, Square, ChevronDown, RefreshCw } from 'lucide-vue-next'
import { ElDropdown, ElDropdownItem, ElDropdownMenu } from 'element-plus'
import Modal from '../components/Modal.vue'
import { errorText } from '../studio'
import { checkInterval, refreshTasks, stateLabels } from './refreshTasks'
import type { Result } from './paging'
import type { RefreshResult, Session, Tab } from './workspace'

const props = defineProps<{
  result: Result
  tab: Tab
  session: Session
  active: boolean
  busy: boolean
  editing: boolean
  cancelled?: boolean
  refresh: RefreshResult
}>()
const custom = ref(false)
const seconds = ref(15)
const job = computed(() => refreshTasks.current(props.result.id))
const manual = shallowRef<AbortController>()
const unavailable = computed(() => {
  const { session, result } = props
  const source = result.refresh
  if (!props.active || session.closing || session.expired) return '结果页已隐藏'
  const context = props.tab.context ?? session.connection
  if (!source || source.sessionId !== session.connection.sessionId ||
      source.catalog !== context.catalog || source.schema !== context.schema)
    return '连接或范围已改变，请重新查询'
  return ''
})
const reason = computed(() => {
  if (unavailable.value) return unavailable.value
  if (props.tab.mode === 'independent' ? props.tab.transaction : props.session.transaction) return '事务期间不定时刷新'
  return props.result.pages[props.result.page]?.number === 1 ? '' : '请回到第一页后启动'
})
const refreshing = computed(() => !!manual.value || job.value?.state === 'running')
const disabled = computed(() => !!unavailable.value || refreshing.value || props.busy || props.editing)
async function refreshNow() {
  if (disabled.value) return
  const scheduled = job.value
  if (scheduled && scheduled.state !== 'failed') {
    // Reuse the pending timer so its next tick cannot race a manual reload.
    await refreshTasks.runNow(scheduled)
    if (job.value?.state === 'failed' && job.value === scheduled) props.tab.notice = scheduled.detail
    return
  }
  const controller = new AbortController()
  manual.value = controller
  try {
    await props.refresh(props.result, controller.signal, () => props.editing, 'manual')
  } catch (error) {
    if (!controller.signal.aborted && !props.cancelled) props.tab.notice = errorText(error)
  } finally {
    manual.value = undefined
  }
}
defineExpose({ refreshNow })
function stop(why?: string) {
  if (job.value) refreshTasks.stop(job.value, why)
  custom.value = false
}
function start(interval: number) {
  if (reason.value || !checkInterval(interval)) return
  const entry = props.result
  const label = props.tab.title + ' · ' + entry.title
  refreshTasks.start(entry.id, props.session.profile.name, label, interval, signal => {
    if (reason.value || props.result !== entry || document.hidden) {
      stop(reason.value || '结果页已隐藏')
      return Promise.resolve(false)
    }
    if (props.busy) return Promise.resolve(false)
    return props.refresh(entry, signal, () => props.editing)
  })
  custom.value = false
}
watch(reason, value => { if (value) stop(value) }, { flush: 'sync' })
watch(unavailable, value => { if (value) manual.value?.abort() }, { flush: 'sync' })
watch(() => props.cancelled, flag => { if (flag && job.value?.state === 'running') stop() })
function hidden() { if (document.hidden) stop('窗口已隐藏') }
const off: (() => void)[] = []
onMounted(() => {
  document.addEventListener('visibilitychange', hidden)
  for (const name of ['common:WindowHide', 'common:WindowMinimise'])
    off.push(Events.On(name, () => stop('窗口已隐藏')))
})
onBeforeUnmount(() => {
  manual.value?.abort()
  document.removeEventListener('visibilitychange', hidden)
  off.forEach(remove => remove())
  stop('已切换或关闭结果')
})
</script>

<template>
  <button class="db-btn" aria-label="立即刷新" :aria-busy="refreshing" :disabled="disabled"
    :title="unavailable || (editing ? '请先完成编辑' : '重新执行当前结果的原查询并返回第一页')" @click="refreshNow">
    <RefreshCw :size="14" :class="{ 'db-spin': refreshing }" />立即刷新
  </button>
  <el-dropdown trigger="click" :disabled="!!reason">
    <button class="db-btn" :class="{ picked: job, failed: job?.state === 'failed' }" :disabled="!!reason"
      aria-label="定时刷新" :title="reason || job?.detail || '定时重新执行当前结果的查询，切换页面后自动停止'">
      <Timer :size="14" />{{ job ? (job.state === 'waiting' ? job.seconds + ' 秒' : stateLabels[job.state]) : '定时刷新' }}<ChevronDown :size="12" />
    </button>
    <template #dropdown>
      <el-dropdown-menu>
        <el-dropdown-item v-if="tab.kind === 'query'" disabled>仅用于可安全重复执行的查询</el-dropdown-item>
        <el-dropdown-item v-for="s in [5, 10, 30, 60, 300]" :key="s" @click="start(s)">
          {{ s >= 60 ? '每 ' + s/60 + ' 分钟' : '每 ' + s + ' 秒' }}
        </el-dropdown-item>
        <el-dropdown-item @click="seconds = job?.seconds ?? 15; custom = true">自定义间隔…</el-dropdown-item>
        <el-dropdown-item v-if="job" divided @click="stop()">停止定时刷新</el-dropdown-item>
      </el-dropdown-menu>
    </template>
  </el-dropdown>
  <button v-if="job" class="db-btn stop" title="停止定时刷新" aria-label="停止定时刷新" @click="stop()"><Square :size="12" /></button>
  <Modal v-if="custom" title="自定义刷新间隔" @close="custom = false">
    <form class="db-refresh-dialog" @submit.prevent="start(seconds)">
      <label>每 <el-input-number v-model="seconds" :min="1" :max="86400" :precision="0" aria-label="刷新间隔秒数" /> 秒刷新一次</label>
      <p class="muted">重新执行当前结果对应的查询。切换标签、翻页或收起结果时自动停止。</p>
    </form>
    <template #footer>
      <el-button @click="custom = false">取消</el-button>
      <el-button type="primary" :disabled="!!reason || !checkInterval(seconds)" @click="start(seconds)">启用刷新</el-button>
    </template>
  </Modal>
</template>

<style scoped>
.db-refresh-dialog p { margin-top: 14px; }
.db-btn.stop, .db-btn.failed { color: var(--ep-color-danger); }
</style>

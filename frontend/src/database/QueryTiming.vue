<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Activity } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { formatMs, queryStages, totalMs, type QuerySample } from './queryTiming'

const props = defineProps<{ samples: QuerySample[]; resultId: number; duration: number }>()
const open = ref(false)
const pinned = ref<QuerySample>()
watch(() => props.samples, items => {
  if (pinned.value && !items.includes(pinned.value)) pinned.value = undefined
})
const latest = computed(() => props.samples.find(s => s.resultId === props.resultId))
const selected = computed(() => pinned.value ?? latest.value ?? props.samples[0])
const stages = computed(() => queryStages(selected.value))
const peak = computed(() => stages.value.reduce((a, b) => b.ms > a.ms ? b : a))
const time = (s: QuerySample) => new Date(s.at).toLocaleTimeString('zh-CN', { hour12: false })
function show() {
  pinned.value = undefined
  open.value = true
}
</script>

<template>
  <button class="db-btn query-duration" aria-label="查询耗时明细" :title="'查询耗时明细 · 结果累计执行 ' + duration + ' ms'" @click="show">
    <Activity :size="14" /><span>{{ latest ? formatMs(totalMs(latest)) : duration }} ms</span>
  </button>
  <Modal v-if="open" title="查询耗时明细" wide @close="open = false">
    <div class="query-timing">
      <select aria-label="选择查询记录" :value="pinned ? samples.indexOf(pinned) : -1"
        @change="pinned = samples[Number(($event.target as HTMLSelectElement).value)]">
        <option :value="-1">跟随当前结果 · 本标签最近 {{ samples.length }} 次请求</option>
        <option v-for="(item, i) in samples" :key="item.started" :value="i">
          {{ time(item) }}　{{ item.label }}{{ item.failed ? ' · 失败' : '' }}　{{ formatMs(totalMs(item)) }} ms　{{ item.rows }} 行
        </option>
      </select>
      <div class="summary">
        <div>
          <strong>{{ formatMs(totalMs(selected)) }} ms</strong>
          <span>{{ selected.frame == null ? '已记录耗时' : '端到端耗时' }}</span>
        </div>
        <div>
          <b>{{ selected.label }} · {{ time(selected) }}</b>
          <span>{{ selected.failed ? '请求失败' : selected.rows + ' 行 × ' + selected.columns + ' 列' }}
            {{ selected.backend?.jdbc ? ' · JDBC 响应 ' + formatMs(selected.backend.jdbc.bytes / 1024) + ' KiB' : '' }}</span>
        </div>
        <div>
          <b>{{ peak.name }}</b>
          <span>最耗时 · {{ formatMs(peak.ms) }} ms</span>
        </div>
      </div>
      <div class="breakdown">
        <div v-for="stage in stages" :key="stage.name" :class="['stage', stage.group, { peak: stage === peak }]">
          <span>{{ stage.name }}</span>
          <div class="track"><div :style="{ width: (100 * stage.ms / (totalMs(selected) || 1)) + '%' }" /></div>
          <span>{{ formatMs(stage.ms) }} ms</span>
        </div>
      </div>
      <p>从发起执行到结果更新。首帧按浏览器绘制机会估算，后台或未显示的结果只计到可观测阶段。通信耗时通过往返时间扣除内部处理估算，包含序列化和调度。</p>
      <p v-if="selected.backend?.jdbc">JDBC 执行包含驱动等待。驱动可能在读取结果集时继续访问数据库。</p>
    </div>
  </Modal>
</template>

<style scoped>
.query-duration { font-size: 11px; flex: none; font-variant-numeric: tabular-nums; color: var(--accent-dark); }
@container (max-width: 620px) { .query-duration span { display: none; } }
.query-timing { font-size: 12px; font-variant-numeric: tabular-nums; color: var(--text); }
select { width: 100%; padding: 6px 8px; color: inherit; background: white; border: 1px solid var(--line); border-radius: 6px; }
.summary { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin: 14px 0; flex-wrap: wrap; }
.summary div { display: grid; gap: 4px; }
.summary strong { font-size: 20px; color: var(--accent-dark); }
.summary span, p { color: var(--muted); }
.breakdown { padding: 8px 0; border-block: 1px solid var(--line); max-height: 46vh; overflow-y: auto; }
.stage { display: grid; grid-template-columns: minmax(128px, 31%) 1fr minmax(80px, auto); align-items: center; padding: 5px; gap: 8px; }
.stage span:last-child { text-align: right; }
.peak { font-weight: 600; background: #f4f3ff; border-radius: 4px; }
.track { border-radius: 5px; height: 7px; background: #edf0f5; overflow: hidden; }
.track div { background: #7660dc; height: 100%; border-radius: inherit; }
.jdbc .track div { background: #149385; }
.go .track div { background: #4180cf; }
.bridge .track div { background: #c78632; }
p { font-size: 11px; line-height: 1.6; margin: 8px 0 0; }
</style>

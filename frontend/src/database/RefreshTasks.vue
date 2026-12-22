<script setup lang="ts">
import { computed, ref } from 'vue'
import { ListChecks } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { refreshTasks as manager, stateLabels, checkInterval, type RefreshJob } from './refreshTasks'

const open = ref(false)
const count = computed(() => manager.active.value.length)
const time = (n: number) => n ? new Date(n).toLocaleTimeString() : '—'
function update(job: RefreshJob, event: Event) {
  const input = event.target as HTMLInputElement
  if (checkInterval(input.valueAsNumber)) manager.setIntervalSeconds(job, input.valueAsNumber)
  input.value = String(job.seconds)
}
</script>

<template>
  <button class="db-btn tasks" :class="{ picked: count }" aria-label="定时任务" title="查看或管理定时刷新" @click="open = true">
    <ListChecks :size="15" />定时任务 <b v-if="count">{{ count }}</b>
  </button>
  <Modal v-if="open" title="定时刷新任务" width="min(760px, calc(100vw - 36px))" @close="open = false">
    <div class="db-refresh-dialog">
      <p>汇总本地与 Agent 数据库的任务。仅当前结果可持续刷新，离开后需手动重新启用。</p>
      <div v-if="!manager.jobs.length" class="empty">暂无任务，可从查询结果上方的「定时刷新」启用。</div>
      <article v-for="job in manager.jobs" :key="job.id" :class="job.state">
        <div class="target">
          <strong>{{ job.connection }} · {{ job.label }}</strong>
          <small>已刷新 {{ job.runs }} 次　上次成功 {{ time(job.last) }}　下次 {{ time(job.next) }}</small>
          <small v-if="job.detail">{{ job.detail }}</small>
        </div>
        <span class="state">{{ stateLabels[job.state] }}</span>
        <label v-if="job.state !== 'stopped'">
          <input type="number" :value="job.seconds" min="1" max="86400" step="1" aria-label="调整间隔秒数"
            @change="update(job, $event)" @keydown.enter="($event.target as HTMLInputElement).blur()" /> 秒
        </label>
        <span v-else>{{ job.seconds }} 秒</span>
        <div v-if="job.state !== 'stopped'" class="controls">
          <button :disabled="job.state === 'running'" @click="manager.runNow(job)">立即刷新</button>
          <button v-if="job.state === 'paused' || job.state === 'failed'" @click="manager.resume(job)">恢复</button>
          <button v-else @click="manager.pause(job)">暂停</button>
          <button @click="manager.stop(job)">停止</button>
        </div>
      </article>
    </div>
    <template #footer>
      <el-button :disabled="count === manager.jobs.length" @click="manager.clear()">清除停止记录</el-button>
      <el-button :disabled="!count" @click="manager.stopAll()">全部停止</el-button>
      <el-button type="primary" @click="open = false">完成</el-button>
    </template>
  </Modal>
</template>

<style scoped>
.tasks b { color: var(--accent-dark); }
.db-refresh-dialog { max-height: 56vh; overflow: auto; font-size: 12px; color: #4b536a; }
p { margin: 0 0 14px; color: var(--muted); }
.empty { padding: 40px 0; text-align: center; }
article { display: grid; grid-template-columns: minmax(0,1fr) 68px 94px 158px; align-items: center; gap: 8px; padding: 12px 0; border-top: 1px solid var(--line); }
.target { display: grid; gap: 5px; overflow-wrap: anywhere; }
strong { font-size: 13px; }
small { color: var(--muted); font-size: 11px; }
.state { color: #157465; }
.failed .state, .failed small:last-child { color: #bf3652; }
.stopped .state, .paused .state { color: var(--muted); }
.controls { display: flex; justify-content: flex-end; gap: 5px; }
.controls button { padding: 4px; background: none; color: var(--accent-dark); border: none; font-size: 12px; }
.controls button:disabled { opacity: .4; }
.controls button:last-child { color: #b23753; }
input { width: 70px; padding: 5px; border-radius: 5px; border: 1px solid var(--line); font-size: 12px; }
</style>

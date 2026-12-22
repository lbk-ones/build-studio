import { computed, reactive, shallowReactive } from 'vue'

export type RefreshState = 'waiting' | 'running' | 'paused' | 'failed' | 'stopped'
export type RefreshJob = {
  id: number
  label: string
  connection: string
  seconds: number
  state: RefreshState
  detail: string
  runs: number
  last: number
  next: number
}
type Runner = (signal: AbortSignal) => Promise<boolean>
type Handle = { timer?: ReturnType<typeof setTimeout>, running?: AbortController, run: Runner }

export function checkInterval(seconds: number) {
  return Number.isInteger(seconds) && seconds >= 1 && seconds <= 86400
}

// Only live jobs hold a reference to the workspace. Keep short diagnostic
// history across database pages, without retaining SQL, rows or credentials.
export function createRefreshManager() {
  const jobs = shallowReactive<RefreshJob[]>([])
  const handles = new Map<number, Handle>()
  const active = computed(() => jobs.filter(j => j.state !== 'stopped'))
  const current = (id: number) => active.value.find(j => j.id === id)
  function schedule(job: RefreshJob, handle: Handle) {
    clearTimeout(handle.timer)
    job.state = 'waiting'
    job.next = Date.now() + job.seconds * 1000
    handle.timer = setTimeout(() => void runNow(job), job.seconds * 1000)
  }
  async function runNow(job: RefreshJob) {
    const handle = handles.get(job.id)
    if (!handle || current(job.id) !== job) return
    if (handle.running) {
      // A resume can race cancellation of the previous JDBC call.
      if (job.state === 'waiting') schedule(job, handle)
      return
    }
    const paused = job.state === 'paused'
    clearTimeout(handle.timer)
    const controller = new AbortController()
    handle.running = controller
    job.next = 0
    job.state = 'running'
    job.detail = ''
    try {
      const done = await handle.run(controller.signal)
      if (controller.signal.aborted) return
      if (done) {
        job.runs++
        job.last = Date.now()
      } else job.detail = '连接正在使用，已跳过本次刷新'
      // Count from completion. A slow query never overlaps the next tick.
      if (paused) job.state = 'paused'
      else schedule(job, handle)
    } catch (error) {
      if (!controller.signal.aborted) {
        job.state = 'failed'
        job.detail = (error instanceof Error ? error.message : String(error)).slice(0, 240)
      }
    } finally {
      if (handle.running === controller) handle.running = undefined
    }
  }
  function pause(job: RefreshJob) {
    const handle = handles.get(job.id)
    if (!handle || current(job.id) !== job) return
    clearTimeout(handle.timer)
    handle.running?.abort()
    job.next = 0
    job.state = 'paused'
    job.detail = ''
  }
  function stop(job: RefreshJob, detail = '手动停止') {
    if (current(job.id) !== job) return
    pause(job)
    handles.delete(job.id)
    job.state = 'stopped'
    job.detail = detail
    for (const stale of jobs.filter(j => j.state === 'stopped').slice(30)) jobs.splice(jobs.indexOf(stale), 1)
  }
  function setIntervalSeconds(job: RefreshJob, seconds: number) {
    const handle = handles.get(job.id)
    if (!handle || current(job.id) !== job || !checkInterval(seconds)) return
    job.seconds = seconds
    if (job.state === 'waiting') schedule(job, handle)
  }
  function resume(job: RefreshJob) {
    const handle = handles.get(job.id)
    if (handle && current(job.id) === job && (job.state === 'paused' || job.state === 'failed')) {
      job.detail = ''
      schedule(job, handle)
    }
  }
  function start(id: number, connection: string, label: string, seconds: number, run: Runner) {
    if (!checkInterval(seconds)) throw new Error('刷新间隔应为 1 至 86400 秒的整数')
    const previous = current(id)
    if (previous) { setIntervalSeconds(previous, seconds); resume(previous); return }
    const stale = jobs.findIndex(j => j.id === id)
    if (stale >= 0) jobs.splice(stale, 1)
    const job = reactive<RefreshJob>({ id, connection, label, seconds, state: 'waiting', detail: '', runs: 0, last: 0, next: 0 })
    const handle: Handle = { run }
    jobs.unshift(job)
    handles.set(id, handle)
    schedule(job, handle)
  }
  function stopAll(reason?: string) { for (const job of active.value) stop(job, reason) }
  function clear() {
    for (let i = jobs.length - 1; i >= 0; i--) if (jobs[i].state === 'stopped') jobs.splice(i, 1)
  }
  return { jobs, active, current, start, pause, resume, stop, stopAll, clear, runNow, setIntervalSeconds }
}
export const refreshTasks = createRefreshManager()
export const stateLabels: Record<RefreshState, string> = {
  waiting: '等待中', running: '刷新中', paused: '已暂停', failed: '刷新失败', stopped: '已停止',
}

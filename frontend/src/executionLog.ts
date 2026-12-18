import { ref, watch, type Ref } from 'vue'
import type { LogPage } from './studio'

const displayLimit = 400_000

export function useExecutionLog(
  executionId: Readonly<Ref<string>>,
  active: Readonly<Ref<boolean>>,
  read: (id: string, offset: number) => Promise<LogPage>,
) {
  const logs = ref('')
  const truncated = ref(false)
  const error = ref('')
  const retry = ref(0)
  let offset = 0

  // 切换执行时丢弃上一条请求。任务进入终态时沿用偏移，再读一次以收齐最后的输出。
  watch([executionId, active, retry], ([id, following], [previous], onCleanup) => {
    if (id !== previous) {
      logs.value = ''
      truncated.value = false
      offset = 0
    }
    error.value = ''
    if (!id) return
    let stale = false
    let timer: ReturnType<typeof setTimeout>
    onCleanup(() => {
      stale = true
      clearTimeout(timer)
    })

    async function tail() {
      let more = false
      try {
        for (let page = 0; page < 8; page++) {
          const result = await read(id, offset)
          if (stale) return
          error.value = ''
          more = result.offset > offset && result.offset < result.size
          if (result.offset === offset) break
          logs.value += result.text
          offset = result.offset
          if (logs.value.length > displayLimit) {
            logs.value = logs.value.slice(-displayLimit).replace(/^[\uDC00-\uDFFF]/, '')
            truncated.value = true
          }
          if (!more) break
        }
      } catch (reason) {
        if (stale) return
        error.value = reason instanceof Error ? reason.message : String(reason)
        more = false
      }
      if (more || following) timer = setTimeout(tail, more ? 0 : 550)
    }
    void tail()
  }, { immediate: true })
  return { logs, truncated, error, retry: () => { retry.value++ } }
}

import { defineStore } from 'pinia'
import { ref } from 'vue'
import { Clipboard } from '@wailsio/runtime'
import type { FormItemRule } from 'element-plus'
import * as api from '../bindings/build-studio/internal/desktop/service'
import type { DesktopInfo } from '../bindings/build-studio/internal/desktop/models'
import type { Overview, RunRequest } from '../bindings/build-studio/internal/studio/models'

export { api }
export type * from '../bindings/build-studio/internal/studio/models'

export function errorText(error: unknown) {
  return error instanceof Error ? error.message : String(error)
}

export function requiredField(label: string): FormItemRule {
  return { required: true, whitespace: true, message: '请填写' + label, trigger: 'blur' }
}

export const activeStatus = ['QUEUED', 'PREPARING', 'RUNNING', 'CANCELLING']
export const defaultTagID = 'dev'
export const statuses: Record<string, string> = {
  QUEUED: '排队中', PREPARING: '准备中', RUNNING: '运行中', CANCELLING: '取消中',
  SUCCEEDED: '成功', FAILED: '失败', CANCELLED: '已取消', INTERRUPTED: '已中断',
  TIMED_OUT: '超时', SKIPPED: '已跳过',
}
export const kinds: Record<string, string> = {
  go: 'Go', maven: 'Java / Maven', gradle: 'Java / Gradle', npm: 'Node.js / npm',
  pnpm: 'Node.js / pnpm', yarn: 'Node.js / Yarn', task: 'Task', flutter: 'Flutter', cargo: 'Rust',
  dotnet: '.NET', cmake: 'C / C++', python: 'Python', docker: 'Docker', make: 'Make', custom: '通用',
  pipeline: '流水线项目',
}

export const scriptTools: Partial<Record<string, string>> = {
  'js-script': 'node', 'python-script': 'python', 'shell-script': 'bash', 'groovy-script': 'groovy', taskfile: 'task',
}

export const credentialKinds: Record<string, string> = {
  ssh: 'SSH / SFTP', git: 'Git HTTP / HTTPS', registry: 'Harbor / 镜像仓库', ftp: 'FTP / FTPS', s3: 'S3', smtp: 'SMTP 邮件', generic: '通用密文',
}

export function formatBytes(value: number) {
  if (value < 1024) return value + ' B'
  const units = ['KB', 'MB', 'GB', 'TB']
  let index = 0
  value /= 1024
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024
    index++
  }
  return value.toLocaleString('zh-CN', { maximumFractionDigits: 1 }) + ' ' + units[index]
}

export function formatTime(value: string) {
  if (!value) return '—'
  return new Intl.DateTimeFormat('zh-CN', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }).format(new Date(value))
}

export function duration(start: string, end: string) {
  if (!start) return '—'
  const seconds = Math.max(0, Math.floor(((end ? Date.parse(end) : Date.now()) - Date.parse(start)) / 1000))
  return seconds < 60 ? seconds + ' 秒' : Math.floor(seconds / 60) + ' 分 ' + seconds % 60 + ' 秒'
}

export function pairText(values: Record<string, string | undefined> | null | undefined,
  comments?: Record<string, string | undefined> | null) {
  return Object.entries(values ?? {}).map(([key, value]) => {
    const assignment = key + '=' + (value ?? '')
    const comment = comments?.[key]
    return comment ? `# ${comment}\n${assignment}` : assignment
  }).join('\n')
}

export function copyText(text: string) { return Clipboard.SetText(text) }

export function parameterLines(text: string) {
  return text.split(/\r\n|\n|\r/).filter(line => line.length > 0 && !line.trimStart().startsWith('#'))
}

export function parsePairs(text: string) {
  const result: Record<string, string> = Object.create(null)
  for (const line of parameterLines(text)) {
    if (!line.trim()) continue
    const equals = line.indexOf('=')
    const key = line.slice(0, equals).trim()
    if (equals < 1 || !/^[\w.-]+$/.test(key)) throw new Error('请输入每行一项的 名称=值')
    // Preserve values as entered, including version suffixes and leading zeros.
    result[key] = line.slice(equals + 1)
  }
  return result
}

export const useStudio = defineStore('studio', () => {
  const info = ref<DesktopInfo>()
  const overview = ref<Overview>()
  const notice = ref('')
  const error = ref('')
  const revision = ref(0)
  const importOpen = ref(false)
  const closeRequest = ref<'window' | 'quit'>()
  const runRequest = ref<RunRequest>()
  const groupExecutions = ref(true)
  const executionProject = ref('')
  const executionPage = ref(1)
  const executionStatus = ref('')
  const executionSearch = ref('')
  const executionCounts = ref<Record<string, number | undefined>>({})
  const groupArtifacts = ref(false)
  const artifactProject = ref('')
  const artifactSearch = ref('')
  const projectSearch = ref('')
  const groupProjectsByTag = ref(true)
  const projectTagFilter = ref('')
  const groupPipelinesByTag = ref(true)
  const pipelineTagFilter = ref('')
  let timer: ReturnType<typeof setTimeout>

  function tell(message: string) {
    notice.value = message
    clearTimeout(timer)
    timer = setTimeout(() => { notice.value = '' }, 3800)
  }

  async function refresh() {
    try {
      overview.value = await api.Overview()
      error.value = ''
      revision.value++
    } catch (reason) {
      error.value = errorText(reason)
    }
  }

  function run(projectId: string, rerunId = '', pipelineId = '') {
    runRequest.value = { projectId, pipelineId, rerunId, params: {}, approval: '' }
  }

  function runPipeline(pipelineId: string) {
    run('', '', pipelineId)
  }

  function runWorkflow(executionId: string) {
    runRequest.value = { projectId: '', pipelineId: '', rerunId: '', workflowSourceId: executionId, params: {}, approval: '' }
  }

  return {
    info, overview, notice, error, revision, importOpen, closeRequest, runRequest,
    groupExecutions, executionProject, executionPage, executionStatus, executionSearch, executionCounts,
    groupArtifacts, artifactProject, artifactSearch, projectSearch, groupProjectsByTag, projectTagFilter, groupPipelinesByTag, pipelineTagFilter,
    tell, refresh, run, runPipeline, runWorkflow,
  }
})

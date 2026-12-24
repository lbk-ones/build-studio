import { computed, markRaw, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { errorText } from '../studio'
import { db, DatabaseError, type DBObject, type Profile, type Request, type Response, type Script } from './api'
import { operationID, useDatabaseJobs, type Job } from './databaseJobs'
import { beginQuery, recordQuery, type QuerySample } from './queryTiming'
import { completeColumns, createDescriptionCache } from './descriptionCache'
import { dialect, objectKey, quote, scopeNames, sqlEngine, tableSQL } from './dialect'
import { nativeEngine } from './engineTemplate'
import { nativeCreateCommand, type NativeCreate } from './nativeCreate'
import { capabilities, relationKind, type Scope } from './metadata'
import { appendPage, defaultPageSize, dropCursor, makeResult, resizeCachedPages, touch, trimResults, type Result } from './paging'
import { parseOrder } from './gridSql'
import { splitSQL, type RunMode, type Statement } from './sqlScript'
import { confirmationText, tableCommand, type TableOperation } from './tableActions'

export { completeColumns }

export interface Session {
  profile: Profile
  connection: Response
  busy: string
  expired: boolean
  transaction: boolean
  independentTransaction?: boolean
  unconfirmed?: boolean
  reconnecting?: boolean
  drafts: boolean
  closing: boolean
}
export function canAutoReconnect(session: Session) {
  return session.expired && !session.closing && !session.busy && !session.transaction && !session.independentTransaction &&
    !session.unconfirmed && !session.profile.pool?.disableReconnect && session.profile.database !== ':memory:'
}

export interface QueryLog {
  sql: string
  scope: string
  inTransaction: boolean
  time: number
  duration: number
  error: string
  mode: string
}
export type Detail = 'columns' | 'indexes' | 'foreignKeys' | 'ddl'
export type ConnectionMode = 'auto' | 'shared' | 'independent'
export type RefreshResult = (entry: Result, signal: AbortSignal, editing: () => boolean, mode?: 'timer' | 'manual') => Promise<boolean>
type ResultOrigin = { tabId: number; resultId?: number; page?: number; fullscreen: boolean }
export type Tab = {
  timings?: QuerySample[]
  mode?: ConnectionMode
  transaction?: boolean
  context?: { catalog: string, schema: string }
  notice?: string
  id: number
  title: string
  origin: string
  kind: 'query' | 'table' | 'object'
  sql: string
  script?: Script
  split?: boolean
  resultsCollapsed?: boolean
  sourceScriptId?: number
  sourceResult?: ResultOrigin
  table?: DBObject
  tableSessionId?: string
  detail: Detail
  focusColumn?: string
  metadataRevision?: number
  description?: Response
  columnsError?: string
  loadingColumns?: boolean
  ddl?: Response
  results: Result[]
  selected: number
  filter: string
  order: string
  error: string
}

export function hasDraft(item: Tab) {
  return item.kind === 'query' && (item.script ? item.sql !== item.script.sql : !!item.sql.trim())
}

export type CloseMode = 'current' | 'left' | 'right' | 'others' | 'nonScripts' | 'all'
export function closeTargets(tabs: Tab[], item: Tab, mode: CloseMode) {
  const index = tabs.indexOf(item)
  if (index < 0) return []
  switch (mode) {
    case 'current': return [item]
    case 'left': return tabs.slice(0, index)
    case 'right': return tabs.slice(index + 1)
    case 'others': return tabs.filter(t => t !== item)
    case 'nonScripts': return tabs.filter(t => t.kind !== 'query')
    case 'all': return tabs.slice()
  }
}

export function objectRequest(table: DBObject) {
  return { table: table.name, catalog: table.catalog, schema: table.schema, objectType: table.type,
    ...(table.ownerTable && { ownerTable: table.ownerTable }), ...(table.specificName && { specificName: table.specificName }) }
}

export function sessionScope(session: Session) {
  return scopeNames(sqlEngine(session.profile), session.connection).join(' / ') || session.profile.database || ''
}

export function useWorkspace(session: Session, visible = () => true) {
  const engine = computed(() => sqlEngine(session.profile, session.connection.compatibility))
  const tabs = ref<Tab[]>([])
  // Keep the same document object so CodeMirror can restore selections, undo
  // history and both scroll positions. Drafts never enter browser storage.
  const closedScripts = ref<Tab[]>([])
  const scripts = computed(() => tabs.value.filter(item => item.kind === 'query'))
  const sessionScripts = computed(() => [...scripts.value, ...closedScripts.value])
  const savedScripts = shallowRef<Awaited<ReturnType<typeof db.scripts>>>([])
  const hiddenScripts = ref(new Set<string>())
  // The saved group represents the library independently of the editor tabs.
  // Keep the compact dropdown's previous deduplication and recency limit.
  const availableScripts = computed(() => savedScripts.value
    .filter(item => !hiddenScripts.value.has(item.id))
    .sort((a, b) => (b.sidebarAt ?? b.updatedAt) - (a.sidebarAt ?? a.updatedAt)))
  const recentScripts = computed(() => {
    const known = new Set(sessionScripts.value.map(t => t.script?.id))
    return savedScripts.value.filter(item => !known.has(item.id) && !hiddenScripts.value.has(item.id)).slice(0, 10)
  })
  const current = ref(0)
  const tab = computed(() => tabs.value.find(item => item.id === current.value))
  const sourceScript = computed(() => sessionScripts.value.find(item => item.id === tab.value?.sourceScriptId))
  const result = computed(() => tab.value?.results[tab.value.selected])
  const page = computed(() => result.value?.pages[result.value.page])
  const history = ref<QueryLog[]>([])
  const pageSize = ref(defaultPageSize)
  const timeout = ref(60)
  const { jobs, busy: running, mainBusy, currentJob, gridBusy, pooled, parallel, navigationBlocked, metadataBlocked,
    cancelled, refreshing, issue, task, cancelJob, stop, setGridBusy: gridRunning } = useDatabaseJobs(session, tab)
  const metadataBusy = ref(0)
  const metadataLocked = computed(() => !parallel.value && !!metadataBusy.value)
  const objectsRevision = ref(0)
  const descriptions = createDescriptionCache()
  const descriptionFor = descriptions.get
  const waiting = shallowRef<Tab>()
  const readOnly = computed(() => session.profile.readOnly || session.connection.readOnly)
  const allResults = () => [...tabs.value, ...closedScripts.value].flatMap(item => item.results)
  const metaLane = computed(() => parallel.value ? 'meta' : '')
  const sharedContext = ref(false)
  const defaultContext = () => ({ catalog: session.connection.catalog, schema: session.connection.schema })
  const initialContext = shallowRef({ ...defaultContext(), metadata: session.connection.metadata })
  const changingTransaction = ref(false)
  const lost = ref(new Set<string>())
  const pendingTableChanges = new Set<string>()
  const transactionLane = (item?: Tab) => parallel.value && item?.mode === 'independent' ? 'pin:' + item.id : ''
  const activeLane = computed(() => transactionLane(tab.value))
  const busy = computed(() => running.value || (!activeLane.value && tab.value?.kind !== 'object' && changingTransaction.value))
  const transactionLost = computed(() => lost.value.has(activeLane.value))
  const inTransaction = computed(() => activeLane.value ? !!tab.value?.transaction : session.transaction)
  const transactionBlocked = computed(() => busy.value || transactionLost.value || (!activeLane.value && mainBusy.value))
  watch(() => scripts.value.some(item => item.transaction), value => { session.independentTransaction = value }, { flush: 'sync' })
  let nextID = 0, nextQuery = 0
  let disposed = false
  let queue: Promise<void> | undefined

  function newTab(kind: Tab['kind'], sql = '', table?: DBObject, title = '', origin = '') {
    const id = ++nextID
    tabs.value.push({
      id, kind, table, title: title || table?.name || '查询 ' + ++nextQuery, sql, results: [], selected: 0,
      resultsCollapsed: kind === 'query',
      filter: '', order: '', detail: 'columns', error: '', origin: origin || (sql ? sessionScope(session) : ''),
    })
    current.value = id
    return tab.value!
  }
  newTab('query')
  const editor = shallowRef<Tab | undefined>(tab.value)

  function scriptTab(script: Script) {
    hiddenScripts.value.delete(script.id)
    // Reuse a matching draft without overwriting its unsaved edits. A newer
    // library revision can coexist with an older, still-open draft.
    const existing = sessionScripts.value.find(item => item.script?.id === script.id && item.script.revision === script.revision)
    if (existing) return existing
    const item = newTab('query', script.sql, undefined, script.name, script.scope)
    item.script = script
    return item
  }

  // Table tabs can predate the current editor. Switching between them must
  // keep the latest script, while a structure tab remembers its exact caller.
  const backTarget = computed(() => {
    const item = tab.value
    if (!item || item.kind === 'query') return
    const origin = item.sourceResult
    if (origin) {
      const source = tabs.value.find(t => t.id === origin.tabId)
      const entry = source?.results.find(r => r.id === origin.resultId)
      // A table can still be waiting for its first page when opened.
      if (source && (entry || source.kind === 'table')) return { kind: 'result' as const, tab: source, entry, origin }
    }
    const script = item.kind === 'table' ? editor.value ?? sourceScript.value : sourceScript.value
    if (script) return { kind: 'script' as const, tab: script }
  })

  function goBack() {
    const target = backTarget.value
    if (!target || gridBusy.value) return
    if (target.kind === 'script') {
      void activateTab(target.tab)
    } else {
      // Use the saved result ID rather than its mutable index. Avoid browse()
      // here: back navigation must never submit SQL or move a JDBC cursor.
      const { tab: source, entry, origin } = target
      if (entry) {
        source.selected = source.results.indexOf(entry)
        const pageIndex = entry.pages.findIndex(p => p.number === origin.page)
        if (pageIndex >= 0) entry.page = pageIndex
      }
      source.resultsCollapsed = false
      waiting.value = undefined
      current.value = source.id
    }
    return target
  }

  watch(tab, item => {
    if (item?.kind === 'query') editor.value = item
    if (result.value) touch(result.value)
  }, { flush: 'sync' })
  watch(() => sessionScripts.value.some(hasDraft),
    value => { session.drafts = value }, { flush: 'sync' })

  function invalidateLane(lane: string, reason: string) {
    for (const result of allResults()) {
      if ((result.lane || '') !== lane) continue
      dropCursor(result, reason)
      result.refresh = undefined
    }
  }
  function connectionLost(lane: string) {
    lost.value.add(lane)
    invalidateLane(lane, '连接已失效，旧游标无法继续翻页')
  }
  function updateState(lane: string, response: Response, release = false) {
    if (response.invalidCursors?.length) {
      const invalid = new Set(response.invalidCursors)
      for (const item of allResults()) if (item.cursor && invalid.has(item.cursor))
        dropCursor(item, '原连接已释放游标，请重新查询后继续翻页')
    }
    if (response.resetRequired) {
      connectionLost(lane.startsWith('pin:') ? lane : '')
      return
    }
    if (release) return
    if (lane === 'meta' || lane.startsWith('read:')) return
    if (response.transactionLost || (response.lost && (lane || session.transaction || sharedContext.value))) {
      connectionLost(lane)
      return
    }
    if (response.lost) {
      invalidateLane(lane, '连接已失效，请重新查询')
      sharedContext.value = false
      session.connection = markRaw({ ...session.connection, ...initialContext.value })
      return
    }
    if (lane) {
      const owner = scripts.value.find(t => transactionLane(t) === lane)
      if (owner) owner.transaction = response.inTransaction
    } else session.transaction = response.inTransaction
  }
  // Legacy Agents expose one serial connection. New Agents own the physical
  // queues and route all cursor operations by the opaque cursor ID.
  function request(req: Request, job?: Job, signal?: AbortSignal, sample?: QuerySample) {
    if (sample) sample.queued = performance.now()
    const sessionId = session.connection.sessionId
    const lane = req.lane ?? job?.lane ?? ''
    const send = async () => {
      if (disposed || session.expired || session.closing || sessionId !== session.connection.sessionId)
        throw new Error('会话已关闭，请重新连接')
      if (signal?.aborted || job?.cancelled) throw new Error('已停止执行')
      if (req.action !== 'release' && lost.value.has(lane)) throw new Error('原连接已失效，请核对事务状态后恢复连接')
      const abort = () => { if (job) void cancelJob(job) }
      const operationId = pooled.value ? operationID() : undefined
      if (job) job.operationId = operationId
      signal?.addEventListener('abort', abort, { once: true })
      try {
        if (sample) sample.sent = performance.now()
        const response = await db.run(sessionId, pooled.value ? { ...req, lane, operationId,
          label: job?.item?.title?.slice(0, 100) || job?.label || (lane === 'meta' ? '对象浏览器' : '释放游标') } : req,
          sample ? () => { sample.received = performance.now() } : undefined)
        if (sample) {
          sample.received ??= performance.now()
          sample.backend = response.timing ?? undefined
          sample.rows = response.rows.length
          sample.columns = response.columns.length
        }
        if (sessionId !== session.connection.sessionId || disposed || session.expired) throw new Error('会话已失效')
        updateState(response.lane ?? lane, response, req.action === 'release')
        if (!response.compatibility && session.connection.compatibility)
          return markRaw({ ...response, compatibility: session.connection.compatibility })
        return markRaw(response)
      } catch (error) {
        if (sample) {
          sample.received ??= performance.now()
          sample.failed = true
          if (error instanceof DatabaseError) sample.backend = error.result.timing ?? undefined
        }
        if (job?.write && !(error instanceof DatabaseError)) session.unconfirmed = true
        if (error instanceof DatabaseError && sessionId === session.connection.sessionId && !session.expired)
          updateState(error.result.lane ?? lane, error.result, req.action === 'release')
        throw error
      } finally {
        if (job) job.operationId = undefined
        signal?.removeEventListener('abort', abort)
      }
    }
    if (parallel.value) return send()
    // Dispatch immediately when idle. Waiting on an already resolved promise
    // puts the request behind Vue's entire busy-state render.
    const pending = queue ? queue.then(send) : send()
    const clear = () => { if (queue === tail) queue = undefined }
    const tail = pending.then(clear, clear)
    queue = tail
    return pending
  }

  async function metadata(req: Request) {
    if (metadataBlocked.value) throw new Error('会话正在使用，请稍后刷新')
    metadataBusy.value++
    try { return await request(metaLane.value ? { ...req, lane: 'meta' } : req) }
    finally { metadataBusy.value-- }
  }
  function transactionChanged(value: boolean, lane = '') {
    if (!lane) session.transaction = value
    for (const item of allResults()) {
      if ((item.lane || '') === lane) dropCursor(item, '事务已切换，请重新查询后继续翻页')
    }
  }
  function setGridBusy(running: boolean) {
    gridRunning(running)
    if (!running && pooled.value && !session.expired) void checkConnections()
  }
  function stopping(id: string) {
    for (const job of jobs.values()) if (id && job.operationId === id) job.cancelled = true
  }
  async function checkConnections() {
    const sessionId = session.connection.sessionId
    try {
      const info = await db.run(sessionId, { action: 'connections' })
      if (sessionId !== session.connection.sessionId) return
      for (const lane of info.lostLanes ?? []) connectionLost(lane)
    } catch (error) { issue.value = errorText(error) }
  }
  async function resetLane() {
    const lane = activeLane.value
    if (!lost.value.has(lane) || busy.value) return
    await task('恢复连接', async job => {
      await db.run(session.connection.sessionId, { action: 'resetLane', lane })
      lost.value.delete(lane)
      pendingTableChanges.delete(lane)
      if (lane && job.item) {
        job.item.transaction = false
        job.item.context = undefined
      } else {
        session.transaction = false
        sharedContext.value = false
        session.connection = markRaw({ ...session.connection, ...initialContext.value })
      }
      resetMetadata()
    }, false, lane)
  }

  function release(cursor: string) {
    if (!cursor || session.expired) return
    void request({ action: 'release', cursor }).catch(() => {})
  }
  function discard(items: Result[]) { items.forEach(item => release(item.cursor)) }
  function enforceLimits() { trimResults(allResults()).forEach(release) }

  function releaseIndependent(item: Tab) {
    const lane = transactionLane(item)
    if (!lane || session.expired) return
    void db.run(session.connection.sessionId, { action: 'releaseLane', lane })
      .catch(error => { issue.value = errorText(error) })
  }
  function changeMode(item: Tab, mode: ConnectionMode) {
    if (item.kind !== 'query' || item.transaction || jobs.has(item.id) || !parallel.value ||
        mode === (item.mode ?? 'auto') || lost.value.has(transactionLane(item))) return
    if (!transactionLane(item)) discard(item.results)
    for (const entry of item.results) {
      dropCursor(entry, '连接模式已切换，请重新查询后继续翻页')
      entry.refresh = undefined
    }
    releaseIndependent(item)
    item.mode = mode
    item.context = undefined
  }

  function closeTab(item: Tab) {
    const index = tabs.value.indexOf(item)
    if (index < 0 || item.transaction) return
    if (!transactionLane(item)) discard(item.results)
    releaseIndependent(item)
    item.context = undefined
    if (item.kind === 'query') {
      for (const entry of item.results) {
        dropCursor(entry, '脚本已重新打开，请重新执行以继续翻页')
        if (transactionLane(item)) entry.refresh = undefined
      }
      closedScripts.value.unshift(item)
    }
    if (tab.value === item) current.value = tabs.value[index + 1]?.id ?? tabs.value[index - 1]?.id ?? 0
    tabs.value.splice(index, 1)
    if (editor.value === item) editor.value = scripts.value[0]
  }
  function forgetScript(item: Tab) {
    const index = closedScripts.value.indexOf(item)
    if (index >= 0) closedScripts.value.splice(index, 1)
  }
  function closeResult(item: Tab, index: number) {
    discard(item.results.splice(index, 1))
    if (item.selected > index) item.selected--
    else item.selected = Math.max(0, Math.min(item.selected, item.results.length - 1))
  }

  function invalidateDescriptions(matches: (table: DBObject) => boolean) {
    descriptions.invalidate(matches)
    for (const item of tabs.value) {
      if (!item.table || !matches(item.table)) continue
      item.metadataRevision = (item.metadataRevision ?? 0) + 1
      item.ddl = undefined
      item.description = undefined
      item.columnsError = ''
      if (item.kind === 'object') item.error = ''
    }
  }
  function invalidateObject(table: DBObject) {
    const key = objectKey(table)
    invalidateDescriptions(other => objectKey(other) === key)
  }
  function invalidateFolder(kind: string, scope?: Scope) {
    const defaults = session.connection
    const catalog = scope?.catalog || defaults.catalog
    const schema = scope?.schema || defaults.schema
    const { kinds } = capabilities(engine.value, defaults.metadata)
    const matches = (table: DBObject) => {
      // An index may also be present in a relation's describe response. A
      // paged directory cannot identify the owner of a deleted index.
      if (kind !== 'INDEX' && (relationKind(table, kinds) ?? table.type) !== kind) return false
      return !scope || ((!catalog || (table.catalog || defaults.catalog) === catalog) &&
        (!schema || (table.schema || defaults.schema) === schema))
    }
    invalidateDescriptions(matches)
    if (tab.value?.table && matches(tab.value.table)) return restoreVisibleMetadata()
  }
  function resetMetadata() {
    invalidateDescriptions(() => true)
    objectsRevision.value++
    return restoreVisibleMetadata()
  }
  function syncContext(response: Response) {
    const { catalog, schema } = response
    const info = session.connection
    if ((!response.metadata && !catalog && !schema) ||
        (catalog === info.catalog && schema === info.schema &&
          (!response.metadata || JSON.stringify(response.metadata) === JSON.stringify(info.metadata)))) return false
    session.connection = markRaw({ ...info, catalog, schema, metadata: response.metadata ?? info.metadata })
    return true
  }

  function readDescription(table: DBObject, job?: Job) {
    return descriptions.load(table, () => {
      const req = { action: 'describe', ...objectRequest(table) }
      return job ? request({ ...req, ...(metaLane.value && { lane: 'meta' }) }, job) : metadata(req)
    })
  }
  async function loadDescription(table: DBObject, force = false) {
    if (navigationBlocked.value || disposed) throw new Error('会话不可用，请稍后刷新')
    if (force) {
      if (metadataBlocked.value) throw new Error('会话正在使用，请稍后刷新')
      invalidateObject(table)
    }
    const response = await readDescription(table)
    if (force && descriptionFor(table) === response) {
      const key = objectKey(table)
      for (const item of tabs.value) {
        if (!item.table || objectKey(item.table) !== key) continue
        if (item.tableSessionId && item.tableSessionId !== session.connection.sessionId) continue
        item.description = response
        if (item === tab.value && item.kind === 'object' && item.detail === 'ddl') void inspect(item)
      }
    }
    return response
  }
  async function describe(tables: DBObject[]) {
    const revision = objectsRevision.value
    for (const table of tables) {
      if (metadataBlocked.value || revision !== objectsRevision.value) break
      if (descriptionFor(table)) continue
      try { await loadDescription(table) }
      catch { /* Completion is optional, surface errors on explicit inspection. */ }
    }
    return descriptions.columns.value
  }

  async function readColumns(item: Tab, job: Job, force = false) {
    const table = item.table
    if (!table || item.kind !== 'table') return
    if (force) invalidateObject(table)
    const revision = item.metadataRevision
    const stale = () => revision !== item.metadataRevision || disposed || item.table !== table || !tabs.value.includes(item)
    item.description = undefined
    item.columnsError = ''
    item.loadingColumns = true
    try {
      const response = await readDescription(table, job)
      if (stale()) return
      if (!completeColumns(response))
        throw new Error(response.message || '驱动返回的列定义不完整，请检查字段权限或元数据大小')
      item.description = response
    } catch (error) {
      if (stale()) return
      item.columnsError = errorText(error)
      if (tab.value === item) issue.value = '读取表结构失败，暂时只能浏览数据。' + item.columnsError
    } finally {
      item.loadingColumns = false
    }
  }

  // Reload only metadata for a retained page. Never re-run its SELECT, apply
  // unsent filters or rewind/release its cursor during tab navigation.
  async function reloadColumns(item: Tab) {
    if (item !== tab.value || item.kind !== 'table' || item.loadingColumns || busy.value) return
    if (item.tableSessionId && item.tableSessionId !== session.connection.sessionId) return
    await task('读取列定义', job => readColumns(item, job), false, metaLane.value, item)
  }
  function restoreVisibleMetadata() {
    const item = tab.value
    if (item?.kind === 'object' && !item.error && !(item.detail === 'ddl' ? item.ddl : item.description))
      return inspect(item)
    if (!item || item.kind !== 'table' || !page.value || item.columnsError || completeColumns(item.description)) return
    return reloadColumns(item)
  }

  async function inspect(item: Tab, detail: Detail = item.detail, force = false) {
    if (!item.table || busy.value) return
    item.detail = detail
    const ddl = detail === 'ddl'
    if (!force && (ddl ? item.ddl : item.description)) { item.error = ''; return }
    const table = item.table
    await task(ddl ? '读取 DDL' : '读取表结构', async job => {
      if (force) invalidateObject(table)
      const revision = item.metadataRevision
      const stale = () => revision !== item.metadataRevision || disposed || item.table !== table || !tabs.value.includes(item)
      item.error = ''
      try {
        const response = ddl ? await request({ action: 'ddl', ...objectRequest(table) }, job) : await readDescription(table, job)
        if (stale()) return
        if (ddl) item.ddl = response
        else item.description = response
      } catch (error) { if (!stale()) item.error = errorText(error) }
    }, false, metaLane.value, item)
  }

  function log(sql: string, duration: number, error: string, mode: string, scope: string, inTransaction: boolean) {
    history.value.unshift({ sql, time: Date.now(), duration, error, mode, scope, inTransaction })
    let size = 0
    const cut = history.value.findIndex((row, i) => (size += row.sql.length) > 1_000_000 || i >= 100)
    if (cut >= 0) history.value.splice(Math.max(1, cut))
  }

  // Keep context-changing SQL and multi-statement scripts together. After a
  // shared SET, USE or temporary object, even an unqualified SELECT must see
  // the same connection. Explicitly pinned editors never lend their connection.
  function executionLane(item: Tab, statements: Statement[]) {
    if (!parallel.value) return ''
    if (item.mode === 'independent') return transactionLane(item)
    if (session.transaction || lost.value.has('') || item.mode === 'shared' || sharedContext.value || statements.length !== 1) return ''
    const stmt = statements[0]
    if (stmt.write || stmt.unsafeReplay || !/^(SELECT|WITH)$/.test(stmt.verb) ||
        /[@#]|\b(?:LAST_INSERT_ID|IDENT_CURRENT|SCOPE_IDENTITY|CURRVAL|LASTVAL|ROW_COUNT|FOUND_ROWS|LAST_INSERT_ROWID|CURRENT_SETTING)\b/i.test(stmt.sql)) return ''
    return 'read:' + item.id
  }
  function rememberContext(stmt: Statement) {
    if (/^(?:USE|SWITCH|SET|RESET|DECLARE|PREPARE|ATTACH|BEGIN|START|ALTER|PRAGMA|EXEC|EXECUTE|CALL|DO|OPEN|LOCK)$/.test(stmt.verb) ||
      /\b(?:TEMP|TEMPORARY|SET_CONFIG|NEXTVAL|SETVAL|PG_(?:TRY_)?ADVISORY_\w+|GET_LOCK)\b|[@#]/i.test(stmt.sql))
      sharedContext.value = true
  }
  function contextFor(item?: Tab) {
    return item?.mode === 'independent' ? item.context ?? initialContext.value : session.connection
  }

  function record(item: Tab, sample: QuerySample) {
    const id = session.connection.sessionId
    recordQuery(item, sample, () => !disposed && visible() && session.connection.sessionId === id &&
      tab.value === item && !item.resultsCollapsed && result.value?.id === sample.resultId)
  }

  async function execute(item: Tab, statements: Statement[], mode: RunMode,
    applied = { filter: item.filter, order: item.order, fields: [] as string[] }, dispatched = performance.now()) {
    if (busy.value || !statements.length || lost.value.has(transactionLane(item))) return
    if (item.kind === 'query') item.resultsCollapsed = false
    const total = statements.length
    const action = mode === 'explain' ? 'explain' : 'query'
    let changed = false
    const lane = executionLane(item, statements)
    await task('执行 SQL', async job => {
      // SELECT * may return no rows. Describe separately to retain constraints,
      // key identity and generated-column flags for inserts into empty tables.
      const previous = item.results[item.selected]
      const limit = item.kind === 'table' && previous ? previous.pageSize : pageSize.value
      if (item.kind === 'table' && item.table) item.description ??= descriptionFor(item.table)
      const cachedColumns = item.kind === 'table' && completeColumns(item.description,
        previous?.appliedFields?.length ? undefined : previous?.pages[previous.page]?.response)
      let describeMs = 0
      if (item.kind === 'table' && item.table && !cachedColumns) {
        const start = performance.now()
        await readColumns(item, job, !!item.description)
        describeMs = performance.now() - start
        if (job.cancelled || (waiting.value && waiting.value !== item)) return
      }
      discard(item.results)
      item.results = []
      item.selected = 0
      for (let i = 0; i < total && !job.cancelled; i++) {
        const { sql, verb, write } = statements[i]
        const context = contextFor(item)
        const scope = scopeNames(engine.value, context).join(' / ') || session.profile.database || ''
        const inTransaction = lane.startsWith('pin:') ? !!item.transaction : session.transaction
        job.label = (action === 'explain' ? '执行计划' : '执行 SQL') + (total > 1 ? ` ${i + 1} / ${total}` : '')
        const title = mode === 'explain' ? '执行计划' : total > 1 ? `${i + 1} · ${verb}` : '结果'
        const started = performance.now()
        const entry = makeResult(title, sql)
        const sample = beginQuery(item.kind === 'table' ? '浏览表' : job.label, entry.id, i === 0 ? dispatched : started)
        if (i === 0 && describeMs) sample.describeMs = describeMs
        entry.pageSize = limit
        entry.lane = lane
        if (item.kind === 'table') {
          entry.appliedFilter = applied.filter
          entry.appliedOrder = applied.order
          entry.appliedFields = applied.fields
        }
        if (item.kind === 'query') {
          const { catalog, schema } = contextFor(item)
          entry.scope = { catalog, schema }
          entry.references = statements[i].references
        }
        try {
          // Keep the editable/exportable statement separate from server paging.
          // pgJDBC streams a single snapshot inside an explicit transaction.
          const operation: Request = { action: nativeEngine(engine.value) && !write ? 'nativeRead' : action, sql, limit, timeout: timeout.value }
          if (mode === 'statement' && item.kind === 'table' && item.table &&
              !(engine.value === 'postgresql' && inTransaction)) {
            // The worker validates a canonical quoted projection and target.
            // Only replace the generated prefix, never user filter/order text.
            const prefix = tableSQL(engine.value, item.table, applied.fields)
            if (!sql.startsWith(prefix)) throw new Error('浏览语句与当前表结构不匹配，请刷新后重试')
            operation.sql = tableSQL(engine.value, item.table, applied.fields, true) + sql.slice(prefix.length)
            Object.assign(operation, objectRequest(item.table), { action: 'browse' })
            if (engine.value !== 'postgresql') {
              const columns = item.description?.columns ?? []
              const sorted = parseOrder(engine.value, applied.order, columns)
              // Implicit tie-breakers keep pagination stable, but aren't fields
              // chosen by the user and don't belong in a projected SELECT.
              const keys = sorted && columns.filter((c, i) => c.primaryKey && !sorted.some(t => t.index === i))
              if (keys?.length) operation.sql += (sorted?.length ? ', ' : '\nORDER BY ') + keys.map(c => quote(engine.value, c.name)).join(', ')
            }
          }
          if (!lane && mode !== 'explain') {
            rememberContext(statements[i])
            if (pooled.value && sharedContext.value) operation.sticky = true
          }
          job.write = write && mode !== 'explain'
          const response = await request(operation, job, undefined, sample)
          job.write = false
          appendPage(entry, response)
          if (item.kind === 'table') {
            item.tableSessionId = session.connection.sessionId
            if (!applied.fields.length && cachedColumns && !job.cancelled && !completeColumns(item.description, response)) {
              const start = performance.now()
              await readColumns(item, job, true)
              sample.reloadMs = performance.now() - start
            }
          }
          if (lane.startsWith('pin:') && (response.catalog || response.schema))
            item.context = { catalog: response.catalog, schema: response.schema }
          if (action === 'query' && !write && !statements[i].unsafeReplay && /^(SELECT|WITH)$/.test(verb) && response.columns.length) {
            const { sessionId } = session.connection
            const { catalog, schema } = contextFor(item)
            entry.refresh = { operation, sessionId, catalog, schema }
          }
          if (write && mode !== 'explain' && !/^(INSERT|DELETE|UPDATE|MERGE|UPSERT|REPLACE)$/.test(verb)) {
            changed = true
            // DDL visible inside the transaction can disappear on rollback.
            // A pooled reader may instead have cached the pre-commit schema.
            if (response.inTransaction) pendingTableChanges.add(lane)
          }
          if (!lane && syncContext(response)) {
            sharedContext.value = true
            changed = true
          }
        } catch (error) {
          entry.error = errorText(error)
          entry.duration = Math.round(performance.now() - started)
        }
        if (item.kind === 'query') log(sql, entry.duration, entry.error, mode, scope, inTransaction)
        item.results.push(entry)
        if (item.results.length > 32) discard(item.results.splice(0, 1))
        item.selected = item.results.length - 1
        enforceLimits()
        sample.failed = !!entry.error
        record(item, sample)
        if (entry.error) {
          if (i + 1 < total) item.notice = `第 ${i + 1} 条语句失败，剩余 ${total - i - 1} 条未执行`
          break
        }
      }
      if (job.cancelled) item.notice = '已请求停止，请检查已完成的语句及事务状态'
      if (total > 32 && !item.notice) item.notice = '仅保留最近 32 个结果集，可在历史中查看执行记录'
    }, false, lane, item)
    if (changed) await resetMetadata()
  }

  async function resizeResult(entry: Result, limit: number) {
    if (entry !== result.value || gridBusy.value || busy.value || metadataLocked.value ||
        !Number.isInteger(limit) || limit < 1 || limit > 1000 || limit === entry.pageSize) return
    issue.value = ''
    if (!entry.refresh) {
      resizeCachedPages(entry, limit)
      enforceLimits()
      return
    }
    try {
      await refreshResult(entry, new AbortController().signal, () => false, 'resize', limit)
    } catch (error) {
      if (!cancelled.value && entry === result.value) issue.value = errorText(error)
    }
  }

  async function refreshResult(entry: Result, signal: AbortSignal, editing: () => boolean,
      mode: 'timer' | 'manual' | 'resize' = 'timer', limit = entry.pageSize) {
    if (busy.value || metadataLocked.value || editing() || signal.aborted) return false
    const source = entry.refresh
    const { sessionId } = session.connection
    const stale = () => {
      const { catalog, schema } = contextFor(tab.value)
      return signal.aborted || disposed || session.expired || session.closing || session.connection.sessionId !== sessionId ||
        entry !== result.value || !source || source !== entry.refresh || source.sessionId !== sessionId ||
        source.catalog !== catalog || source.schema !== schema ||
        (mode === 'timer' && (inTransaction.value || entry.pages[entry.page]?.number !== 1))
    }
    if (!source || stale()) throw new Error('连接或查询范围已改变，请重新查询')
    // Use only the original result's request, including server paging and
    // implicit key order. Preserve the last successful page on errors.
    let updatedResult = false
    const lane = !activeLane.value && (session.transaction || sharedContext.value) ? '' : entry.lane || ''
    if (!lane && mainBusy.value && mode === 'timer') return false
    const label = { timer: '定时刷新', manual: '刷新结果', resize: '调整每页行数' }[mode]
    const sample = beginQuery(label, entry.id)
    await task(label, async job => {
      job.refreshing = mode !== 'resize'
      let operation = { ...source.operation, limit, timeout: timeout.value }
      const table = tab.value?.table
      // pgJDBC needs the current transaction mode, even when the cached page
      // predates a commit. Never replay an unbounded SELECT in auto-commit.
      if (table && engine.value === 'postgresql') {
        operation = { action: 'query', sql: entry.sql, limit, timeout: timeout.value }
        if (!session.transaction) Object.assign(operation, objectRequest(table), { action: 'browse' })
      }
      const response = await request(operation, job, signal, sample).catch(error => {
        if (job.item && !stale()) record(job.item, sample)
        throw error
      })
      if (stale() || editing() || job.cancelled || !response.columns.length) {
        release(response.cursor)
        if (!response.columns.length) {
          sample.failed = true
          if (job.item && !stale()) record(job.item, sample)
          throw new Error('查询没有返回结果集，已保留上次结果')
        }
        return
      }
      const previous = entry.cursor
      const updated = makeResult(entry.title, entry.sql)
      appendPage(updated, response)
      entry.page = 0
      entry.pageSize = limit
      source.operation = operation
      entry.lane = lane
      entry.duration = updated.duration
      entry.cursor = updated.cursor
      entry.warning = entry.error = ''
      entry.touched = updated.touched
      entry.pages = updated.pages
      if (previous !== entry.cursor) release(previous)
      const item = tab.value
      if (item?.kind === 'table' && !entry.appliedFields?.length && item.description && !completeColumns(item.description, response)) {
        const start = performance.now()
        await readColumns(item, job, true)
        sample.reloadMs = performance.now() - start
      }
      enforceLimits()
      updatedResult = true
      if (item && !stale()) record(item, sample)
    }, true, lane)
    return updatedResult
  }

  async function browse(item: Tab, appliedFilter = item.filter, appliedOrder = item.order, fields: string[] = []) {
    if (!item.table || busy.value) return
    const started = performance.now()
    const sql = tableSQL(engine.value, item.table, fields) +
      (appliedFilter.trim() ? '\nWHERE ' + appliedFilter.trim() : '') +
      (appliedOrder.trim() ? '\nORDER BY ' + appliedOrder.trim() : '')
    const statements = splitSQL(sql, dialect(engine.value).language)
    if (statements.length !== 1 || statements[0].write || statements[0].verb !== 'SELECT') {
      issue.value = '筛选和排序仅支持单条 SELECT 表达式，复杂语句请在查询页运行'
      return
    }
    item.sql = statements[0].sql
    await execute(item, statements, 'statement', { filter: appliedFilter, order: appliedOrder, fields }, started)
  }
  // Coalesce rapid navigation only when a legacy Agent or the shared
  // transaction must finish first. A running tab already owns its request.
  async function activateTab(item: Tab) {
    if (gridBusy.value) return
    if (!tabs.value.includes(item)) {
      if (!closedScripts.value.includes(item)) return
      tabs.value.push(item)
      forgetScript(item)
    }
    current.value = item.id
    waiting.value = undefined
    if (navigationBlocked.value || item.kind === 'query') return
    if (item.kind === 'table' && result.value?.pages.length) {
      if (!completeColumns(item.description)) await reloadColumns(item)
      return
    }
    if (jobs.has(item.id)) return
    if (busy.value || (mainBusy.value && item.kind === 'table' && (session.transaction || sharedContext.value))) {
      waiting.value = item
      return
    }
    if (item.kind === 'object') await inspect(item)
    else await browse(item)
  }
  watch([busy, current, navigationBlocked, mainBusy], () => {
    const next = waiting.value
    if (!next) { void restoreVisibleMetadata(); return }
    if (navigationBlocked.value || current.value !== next.id) waiting.value = undefined
    else if (!busy.value && !mainBusy.value) void activateTab(next)
  })
  async function openObject(table: DBObject, target: Detail | 'data', fromResult?: { fullscreen: boolean }, column?: string) {
    if (navigationBlocked.value) return
    const previous = tab.value
    const source = previous?.kind === 'query' ? previous.id :
      previous?.kind === 'table' ? editor.value?.id ?? previous.sourceScriptId : previous?.sourceScriptId
    const kind = target === 'data' ? 'table' : 'object'
    // Capture before newTab changes the current tab. Follow foreign keys
    // back to the original result, without retaining the cached rows here.
    const sourceResult = previous && (fromResult || previous.kind === 'table')
      ? { tabId: previous.id, resultId: result.value?.id, page: page.value?.number, fullscreen: !!fromResult?.fullscreen }
      : previous?.sourceResult
    const existing = tabs.value.find(t => t.kind === kind && t.table && objectKey(t.table) === objectKey(table))
    const item = existing ?? newTab(kind, '', table)
    item.sourceScriptId = source
    item.sourceResult = kind === 'object' ? sourceResult : undefined
    item.focusColumn = target === 'columns' ? column : undefined
    if (target !== 'data') item.detail = target
    await activateTab(item)
  }
  async function flip(direction: 1 | -1) {
    const selected = result.value
    if (!selected || busy.value) return
    const index = selected.page + direction
    if (index < 0) return
    if (selected.pages[index]) {
      selected.page = index
      touch(selected)
      return
    }
    if (!selected.cursor) return
    const sample = beginQuery('读取下一页', selected.id)
    await task('读取下一页', async job => {
      try {
        const response = await request({ action: 'fetch', cursor: selected.cursor, limit: selected.pageSize, timeout: timeout.value }, job, undefined, sample)
        appendPage(selected, response)
        enforceLimits()
      } catch (error) {
        release(selected.cursor)
        dropCursor(selected, '读取失败，请重新执行以继续翻页')
        throw error
      } finally {
        if (job.item) record(job.item, sample)
      }
    }, false, selected.lane)
  }

  async function runStructureCommand(job: Job, sql: string, scope: string) {
    const started = performance.now()
    const transaction = session.transaction
    try {
      job.write = true
      const response = await request({ action: 'query', sql, timeout: timeout.value, limit: pageSize.value }, job)
      job.write = false
      log(sql, response.elapsedMs, '', 'statement', scope, transaction)
      if (response.cursor) release(response.cursor)
      return response
    } catch (error) {
      log(sql, Math.round(performance.now() - started), errorText(error), 'statement', scope, transaction)
      throw error
    }
  }

  async function createNative(op: NativeCreate) {
    if (session.busy || busy.value || metadataBusy.value) throw new Error('连接正在使用，请稍后重试')
    const kind = op.engine === 'mongodb' ? 'COLLECTION' : 'ES INDEX'
    const validate = () => {
      if (readOnly.value) throw new Error('当前连接为只读模式')
      if (op.sessionId !== session.connection.sessionId || op.engine !== engine.value)
        throw new Error('连接已变化，请重新选择创建位置')
      if (!session.connection.metadata?.kinds?.includes(kind)) throw new Error('当前连接不支持此类对象')
    }
    validate()
    const sql = nativeCreateCommand(op)
    await task(kind === 'COLLECTION' ? '创建集合' : '创建索引', async job => {
      // MongoDB may acknowledge create on an identical existing collection.
      // Check only the exact target for the form; raw commands retain their
      // server semantics. Never issue a write if the session changed meanwhile.
      if (kind === 'COLLECTION') {
        const found = await request({ action: 'objects', objectType: kind, catalog: op.catalog, table: op.name, limit: 1 }, job)
        if (found.objects.some(item => item.name === op.name)) throw new Error('目标数据库中已存在同名集合')
        validate()
      }
      await runStructureCommand(job, sql, op.catalog || sessionScope(session))
    }, true)
  }

  async function runTableOperation(op: TableOperation, confirmation: string) {
    if (session.busy || busy.value || metadataBusy.value) throw new Error('连接正在使用，请稍后重试')
    const { table, kind } = op
    if (kind !== 'copy' && confirmation !== confirmationText) throw new Error('请手动输入“我确认”')
    function validate() {
      const { sessionId, catalog, schema } = session.connection
      if (readOnly.value) throw new Error('当前连接为只读模式')
      if (sessionId !== op.sessionId || op.engine !== engine.value || op.catalog !== catalog ||
          op.schema !== schema || op.transaction !== session.transaction)
        throw new Error('连接、操作范围或事务已变化，请重新选择表')
    }
    validate()
    const sql = tableCommand(op)
    const related = tabs.value.filter(t => t.table && t.table.name === table.name &&
      t.table.catalog === table.catalog && t.table.schema === table.schema)
    const currentTable = tab.value
    const priorPage = result.value
    let notice = ''
    await task({ copy: '复制表', drop: '删除表', dropView: '删除视图', truncate: '清空表' }[kind], async job => {
      // Some drivers hold a schema lock until the table's cursor is closed.
      if (kind !== 'copy') {
        for (const entry of related.flatMap(t => t.results)) {
          if (!entry.cursor) continue
          await request({ action: 'release', cursor: entry.cursor })
          dropCursor(entry, '操作前已释放游标，请刷新后继续翻页')
        }
      }
      validate()
      const response = await runStructureCommand(job, sql, sessionScope(session))
      notice = response.message
      syncContext(response)
      if (kind === 'drop' || kind === 'dropView') {
        related.forEach(closeTab)
        resetMetadata()
      } else if (kind === 'truncate') {
        for (const item of related) {
          if (item.kind === 'table') { item.results = []; item.selected = 0 }
        }
      } else objectsRevision.value++
      if (session.transaction) pendingTableChanges.add('')
    }, true)
    if (kind === 'truncate' && currentTable && currentTable === tab.value &&
        currentTable.kind === 'table' && related.includes(currentTable))
      void browse(currentTable, priorPage?.appliedFilter ?? '', priorPage?.appliedOrder ?? '', priorPage?.appliedFields)
    return notice
  }

  async function transaction(action: 'begin' | 'commit' | 'rollback') {
    if (transactionBlocked.value) return
    const lane = activeLane.value
    let changed = false
    await task({ begin: '开启事务', commit: '提交事务', rollback: '回滚事务' }[action], async job => {
      job.write = true
      if (!lane) changingTransaction.value = true
      try {
        const response = await request({ action }, job)
        transactionChanged(response.inTransaction, lane)
        if (action !== 'begin') changed = pendingTableChanges.delete(lane)
        if (lane) return
        changed = syncContext(response) || changed
      } finally { if (!lane) changingTransaction.value = false }
      if (action !== 'begin') {
        for (const t of tabs.value) if (t.kind === 'table') t.results.forEach(r => {
          r.warning = '事务已结束，请刷新表数据'
        })
      }
    }, false, lane)
    if (changed) resetMetadata()
  }

  watch(() => session.expired, expired => {
    if (expired) {
      if (sharedContext.value || lost.value.size || scripts.value.some(item => item.mode === 'independent' && item.context))
        session.unconfirmed = true
      for (const item of allResults()) dropCursor(item, '会话已过期，请重新连接后执行')
    }
  }, { flush: 'sync' })
  watch(() => session.connection.sessionId, () => {
    for (const item of [...tabs.value, ...closedScripts.value]) item.timings = undefined
    pendingTableChanges.clear()
    waiting.value = undefined
    initialContext.value = { ...defaultContext(), metadata: session.connection.metadata }
    sharedContext.value = false
    lost.value.clear()
    for (const item of sessionScripts.value) {
      item.transaction = false
      item.context = undefined
      if (!parallel.value) item.mode = 'auto'
    }
    issue.value = ''
    resetMetadata()
  }, { flush: 'sync' })
  onScopeDispose(() => { disposed = true; for (const job of jobs.values()) job.cancelled = true })

  return { engine, tabs, tab, current, editor, result, page, history, pageSize, timeout, busy, readOnly, gridBusy, metadataBusy,
    jobs, mainBusy, currentJob, metadataLocked, metadataBlocked, pooled, parallel, transactionLost, transactionBlocked,
    inTransaction, cancelJob, stopping, checkConnections, changeMode, resetLane, contextFor,
    scripts, closedScripts, sessionScripts, forgetScript, sourceScript,
    savedScripts, hiddenScripts, availableScripts, recentScripts, scriptTab,
    activateTab, backTarget, goBack, navigationBlocked, waiting, refreshing, runTableOperation, createNative,
    issue, objectsRevision, cancelled, newTab, closeTab, closeResult, execute, inspect, openObject, browse, reloadColumns,
    metadata, describe, loadDescription, descriptionFor, flip, transaction, transactionChanged, setGridBusy, stop, resetMetadata, refreshResult, resizeResult, invalidateFolder }
}

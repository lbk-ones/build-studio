import { computed, markRaw, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { errorText } from '../studio'
import { db, DatabaseError, type Column, type DBObject, type Profile, type Request, type Response, type Script } from './api'
import { dialect, objectKey, quote, sqlEngine, tableSQL } from './dialect'
import { appendPage, defaultPageSize, dropCursor, makeResult, resizeCachedPages, touch, trimResults, type Result } from './paging'
import { parseOrder } from './gridSql'
import { splitSQL, type RunMode, type Statement } from './sqlScript'
import { confirmationText, tableCommand, type TableOperation } from './tableActions'

export interface Session {
  profile: Profile
  connection: Response
  busy: string
  expired: boolean
  transaction: boolean
  drafts: boolean
  closing: boolean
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
export type Tab = {
  id: number
  title: string
  origin: string
  kind: 'query' | 'table' | 'object'
  sql: string
  script?: Script
  split?: boolean
  resultsCollapsed?: boolean
  sourceScriptId?: number
  table?: DBObject
  tableSessionId?: string
  detail: Detail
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
  return { table: table.name, catalog: table.catalog, schema: table.schema, objectType: table.type }
}

// A result's labels alone have no primary-key, default or generated-column
// guarantees. Allow JDBC case folding only when it is unambiguous.
export function completeColumns(description?: Response, data?: Response) {
  if (!description?.columns?.length || description.error || description.truncated || description.more) return false
  const names = description.columns.map(c => c.name)
  const exact = new Set(names)
  if (exact.size !== names.length || names.some(name => !name)) return false
  if (!data) return true
  const fields = data.columns.map(c => c.name)
  if (fields.length !== names.length || fields.some(name => !name) || new Set(fields).size !== fields.length) return false
  if (fields.every(name => exact.has(name))) return true
  const folded = new Set(names.map(name => name.toLowerCase()))
  const labels = new Set(fields.map(name => name.toLowerCase()))
  return folded.size === names.length && labels.size === fields.length && [...labels].every(name => folded.has(name))
}

export function sessionScope(session: Session) {
  const { catalog, schema } = session.connection
  return [catalog, schema].filter(Boolean).join(' / ') || session.profile.database || ''
}

export function useWorkspace(session: Session) {
  const engine = computed(() => sqlEngine(session.profile, session.connection.compatibility))
  const tabs = ref<Tab[]>([])
  // Keep the same document object so CodeMirror can restore selections, undo
  // history and both scroll positions. Drafts never enter browser storage.
  const closedScripts = ref<Tab[]>([])
  const scripts = computed(() => tabs.value.filter(item => item.kind === 'query'))
  const sessionScripts = computed(() => [...scripts.value, ...closedScripts.value])
  const current = ref(0)
  const tab = computed(() => tabs.value.find(item => item.id === current.value))
  const sourceScript = computed(() => sessionScripts.value.find(item => item.id === tab.value?.sourceScriptId))
  const result = computed(() => tab.value?.results[tab.value.selected])
  const page = computed(() => result.value?.pages[result.value.page])
  const history = ref<QueryLog[]>([])
  const pageSize = ref(defaultPageSize)
  const timeout = ref(60)
  const gridBusy = ref(false)
  const cancelled = ref(false)
  const refreshing = ref(false)
  const metadataBusy = ref(0)
  const issue = ref('')
  const objectsRevision = ref(0)
  const columns = shallowRef(new Map<string, Column[]>())
  const busy = computed(() => !!session.busy || session.closing || session.expired)
  const navigationBlocked = computed(() => gridBusy.value || session.closing || session.expired)
  const waiting = shallowRef<Tab>()
  const readOnly = computed(() => session.profile.readOnly || session.connection.readOnly)
  const allResults = () => [...tabs.value, ...closedScripts.value].flatMap(item => item.results)
  let nextID = 0, nextQuery = 0
  let disposed = false
  let queue: Promise<unknown> = Promise.resolve()
  let cancelling: Promise<void> | undefined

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

  watch(tab, item => {
    if (item?.kind === 'query') editor.value = item
    if (result.value) touch(result.value)
  }, { flush: 'sync' })
  watch(() => sessionScripts.value.some(hasDraft),
    value => { session.drafts = value }, { flush: 'sync' })

  // Each connection owns a single JDBC session. Serialize metadata, cursor
  // cleanup and foreground requests without blocking work on other connections.
  function request(req: Request, signal?: AbortSignal) {
    const sessionId = session.connection.sessionId
    const send = async () => {
      if (disposed || session.expired || session.closing || sessionId !== session.connection.sessionId)
        throw new Error('会话已关闭，请重新连接')
      if (signal?.aborted || (cancelled.value && req.action !== 'release')) throw new Error('已停止执行')
      const abort = () => { void stop() }
      signal?.addEventListener('abort', abort, { once: true })
      try {
        const response = await db.run(sessionId, req)
        if (sessionId !== session.connection.sessionId || disposed || session.expired) throw new Error('会话已失效')
        session.transaction = response.inTransaction
        if (!response.compatibility && session.connection.compatibility)
          return markRaw({ ...response, compatibility: session.connection.compatibility })
        return markRaw(response)
      } catch (error) {
        if (error instanceof DatabaseError && sessionId === session.connection.sessionId) {
          session.transaction = error.result.inTransaction
        }
        throw error
      } finally { signal?.removeEventListener('abort', abort) }
    }
    const pending = queue.then(send)
    queue = pending.catch(() => {})
    return pending
  }

  async function metadata(req: Request) {
    if (busy.value) throw new Error('会话正在使用，请稍后刷新')
    metadataBusy.value++
    try { return await request(req) }
    finally { metadataBusy.value-- }
  }
  async function task(label: string, fn: () => Promise<void>, propagate = false) {
    if (busy.value) return
    session.busy = label
    cancelled.value = false
    issue.value = ''
    try { await fn() }
    catch (error) {
      if (propagate) throw error
      issue.value = errorText(error)
    }
    finally {
      // Cancel is scoped to the JDBC session, so do not start another query
      // until its acknowledgement has arrived.
      if (cancelling) await cancelling
      cancelling = undefined
      session.busy = ''
      cancelled.value = false
    }
  }
  async function stop() {
    if (!session.busy || gridBusy.value || cancelled.value) return
    cancelled.value = true
    const id = session.connection.sessionId
    cancelling = Promise.resolve().then(async () => { await db.cancel(id) })
      .catch(error => { issue.value = errorText(error) })
    await cancelling
  }
  function setGridBusy(running: boolean) {
    gridBusy.value = running
    session.busy = running ? '数据处理' : ''
  }
  function transactionChanged(value: boolean) {
    session.transaction = value
    for (const item of allResults()) dropCursor(item, '事务已切换，请重新查询后继续翻页')
  }
  function release(cursor: string) {
    if (!cursor || session.expired) return
    void request({ action: 'release', cursor }).catch(() => {})
  }
  function discard(items: Result[]) { items.forEach(item => release(item.cursor)) }
  function enforceLimits() { trimResults(allResults()).forEach(release) }

  function closeTab(item: Tab) {
    const index = tabs.value.indexOf(item)
    if (index < 0) return
    discard(item.results)
    if (item.kind === 'query') {
      for (const entry of item.results) dropCursor(entry, '脚本已重新打开，请重新执行以继续翻页')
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

  let columnRevision = 0
  function invalidateFolder(kind: string) {
    columnRevision++
    columns.value = new Map()
    for (const item of tabs.value) {
      if (!item.table || item.table.type.toUpperCase().replace(/^BASE TABLE$/, 'TABLE') !== kind) continue
      item.ddl = undefined
      item.description = undefined
      item.columnsError = ''
      if (item.kind === 'object' && item === tab.value) void inspect(item, item.detail, true)
    }
    return restoreVisibleColumns()
  }
  function resetMetadata() {
    columnRevision++
    columns.value = new Map()
    for (const item of tabs.value) {
      item.description = undefined
      item.columnsError = ''
      item.ddl = undefined
    }
    objectsRevision.value++
    return restoreVisibleColumns()
  }
  function syncContext(response: Response) {
    const { catalog, schema } = response
    const info = session.connection
    if ((!catalog && !schema) || (catalog === info.catalog && schema === info.schema)) return false
    session.connection = markRaw({ ...info, catalog, schema })
    return true
  }

  function cache(table: DBObject, response: Response) {
    if (!completeColumns(response)) return
    const next = new Map(columns.value)
    if (next.size >= 160) next.delete(next.keys().next().value!)
    next.set(objectKey(table), response.columns)
    columns.value = next
  }
  const probing = new Map<string, Promise<void>>()
  async function describe(tables: DBObject[]) {
    const revision = columnRevision
    for (const table of tables) {
      const key = objectKey(table)
      if (busy.value || revision !== columnRevision) break
      if (columns.value.has(key)) continue
      if (!probing.has(key)) {
        const job = metadata({ action: 'describe', ...objectRequest(table) })
          .then(response => { if (revision === columnRevision) cache(table, response) })
          .catch(() => { /* Completion is optional, surface errors on explicit inspection. */ })
          .finally(() => { probing.delete(key) })
        probing.set(key, job)
      }
      await probing.get(key)
    }
    return columns.value
  }

  async function readColumns(item: Tab) {
    const table = item.table
    if (!table || item.kind !== 'table') return
    const revision = columnRevision
    const stale = () => revision !== columnRevision || disposed || item.table !== table || !tabs.value.includes(item)
    item.description = undefined
    item.columnsError = ''
    item.loadingColumns = true
    try {
      const response = await request({ action: 'describe', ...objectRequest(table) })
      if (stale()) return
      if (!completeColumns(response))
        throw new Error(response.message || '驱动返回的列定义不完整，请检查字段权限或元数据大小')
      item.description = response
      cache(table, response)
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
    await task('读取列定义', () => readColumns(item))
  }
  function restoreVisibleColumns() {
    const item = tab.value
    if (!item || item.kind !== 'table' || !page.value || item.columnsError || completeColumns(item.description)) return
    return reloadColumns(item)
  }

  async function inspect(item: Tab, detail: Detail = item.detail, force = false) {
    if (!item.table || busy.value) return
    item.detail = detail
    const ddl = detail === 'ddl'
    if (!force && (ddl ? item.ddl : item.description)) { item.error = ''; return }
    const table = item.table
    await task(ddl ? '读取 DDL' : '读取表结构', async () => {
      item.error = ''
      try {
        const response = await request({ action: ddl ? 'ddl' : 'describe', ...objectRequest(table) })
        if (ddl) item.ddl = response
        else { item.description = response; cache(table, response) }
      } catch (error) { item.error = errorText(error) }
    })
  }

  function log(sql: string, duration: number, error: string, mode: string, scope: string, inTransaction: boolean) {
    history.value.unshift({ sql, time: Date.now(), duration, error, mode, scope, inTransaction })
    let size = 0
    const cut = history.value.findIndex((row, i) => (size += row.sql.length) > 1_000_000 || i >= 100)
    if (cut >= 0) history.value.splice(Math.max(1, cut))
  }

  async function execute(item: Tab, statements: Statement[], mode: RunMode, applied = { filter: item.filter, order: item.order, fields: [] as string[] }) {
    if (busy.value || !statements.length) return
    if (item.kind === 'query') item.resultsCollapsed = false
    const total = statements.length
    const action = mode === 'explain' ? 'explain' : 'query'
    let changed = false
    await task('执行 SQL', async () => {
      // SELECT * may return no rows. Describe separately to retain constraints,
      // key identity and generated-column flags for inserts into empty tables.
      const previous = item.results[item.selected]
      const limit = item.kind === 'table' && previous ? previous.pageSize : pageSize.value
      const cachedColumns = item.kind === 'table' && completeColumns(item.description,
        previous?.appliedFields?.length ? undefined : previous?.pages[previous.page]?.response)
      if (item.kind === 'table' && item.table && !cachedColumns) {
        await readColumns(item)
        if (waiting.value && waiting.value !== item) return
      }
      discard(item.results)
      item.results = []
      item.selected = 0
      for (let i = 0; i < total && !cancelled.value; i++) {
        const { sql, verb, write } = statements[i]
        const scope = sessionScope(session)
        const inTransaction = session.transaction
        session.busy = (action === 'explain' ? '执行计划' : '执行 SQL') + (total > 1 ? ` ${i + 1} / ${total}` : '')
        const title = mode === 'explain' ? '执行计划' : total > 1 ? `${i + 1} · ${verb}` : '结果'
        const started = performance.now()
        const entry = makeResult(title, sql)
        entry.pageSize = limit
        if (item.kind === 'table') {
          entry.appliedFilter = applied.filter
          entry.appliedOrder = applied.order
          entry.appliedFields = applied.fields
        }
        if (item.kind === 'query') {
          const { catalog, schema } = session.connection
          entry.scope = { catalog, schema }
          entry.references = statements[i].references
        }
        try {
          // Keep the editable/exportable statement separate from server paging.
          // pgJDBC streams a single snapshot inside an explicit transaction.
          const operation: Request = { action, sql, limit, timeout: timeout.value }
          if (mode === 'statement' && item.kind === 'table' && item.table &&
              !(engine.value === 'postgresql' && inTransaction)) {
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
          const response = await request(operation)
          appendPage(entry, response)
          if (item.kind === 'table') {
            item.tableSessionId = session.connection.sessionId
            if (!applied.fields.length && cachedColumns && !cancelled.value && !completeColumns(item.description, response)) await readColumns(item)
          }
          if (action === 'query' && !write && !statements[i].unsafeReplay && /^(SELECT|WITH)$/.test(verb) && response.columns.length) {
            const { sessionId, catalog, schema } = session.connection
            entry.refresh = { operation, sessionId, catalog, schema }
          }
          if (write && mode !== 'explain' && !/^(INSERT|DELETE|UPDATE|MERGE|UPSERT|REPLACE)$/.test(verb)) changed = true
          if (syncContext(response)) changed = true
        } catch (error) {
          entry.error = errorText(error)
          entry.duration = Math.round(performance.now() - started)
        }
        if (item.kind === 'query') log(sql, entry.duration, entry.error, mode, scope, inTransaction)
        item.results.push(entry)
        if (item.results.length > 32) discard(item.results.splice(0, 1))
        item.selected = item.results.length - 1
        enforceLimits()
        if (entry.error) {
          if (i + 1 < total) issue.value = `第 ${i + 1} 条语句失败，剩余 ${total - i - 1} 条未执行`
          break
        }
      }
      if (cancelled.value) issue.value = '已请求停止，请检查已完成的语句及事务状态'
      if (total > 32 && !issue.value) issue.value = '仅保留最近 32 个结果集，可在历史中查看执行记录'
    })
    if (changed) await resetMetadata()
  }

  async function resizeResult(entry: Result, limit: number) {
    if (entry !== result.value || gridBusy.value || busy.value || metadataBusy.value ||
        !Number.isInteger(limit) || limit < 1 || limit > 1000 || limit === entry.pageSize) return
    issue.value = ''
    if (!entry.refresh) {
      resizeCachedPages(entry, limit)
      enforceLimits()
      return
    }
    try {
      await refreshResult(entry, new AbortController().signal, () => false, limit)
    } catch (error) {
      if (!cancelled.value && entry === result.value) issue.value = errorText(error)
    }
  }

  async function refreshResult(entry: Result, signal: AbortSignal, editing: () => boolean, newLimit?: number) {
    if (busy.value || metadataBusy.value || editing() || signal.aborted) return false
    const source = entry.refresh
    const { sessionId, catalog, schema } = session.connection
    const stale = () => signal.aborted || entry !== result.value || (!newLimit && entry.pages[entry.page]?.number !== 1) ||
      disposed || session.expired || session.closing || session.connection.sessionId !== sessionId
    if (!source || stale() || (!newLimit && session.transaction) || source.sessionId !== sessionId ||
        source.catalog !== catalog || source.schema !== schema) throw new Error('连接或查询范围已改变，请重新查询')
    // Use only the original result's request, including server paging and
    // implicit key order. Preserve the last successful page on errors.
    refreshing.value = !newLimit
    session.busy = newLimit ? '调整每页行数' : '定时刷新'
    try {
      const limit = newLimit ?? entry.pageSize
      let operation = { ...source.operation, limit, timeout: timeout.value }
      const table = tab.value?.table
      // pgJDBC needs the current transaction mode, even when the cached page
      // predates a commit. Never replay an unbounded SELECT in auto-commit.
      if (table && engine.value === 'postgresql') {
        operation = { action: 'query', sql: entry.sql, limit, timeout: timeout.value }
        if (!session.transaction) Object.assign(operation, objectRequest(table), { action: 'browse' })
      }
      const response = await request(operation, signal)
      if (stale() || editing() || cancelled.value || !response.columns.length) {
        release(response.cursor)
        if (!response.columns.length) throw new Error('查询没有返回结果集，已暂停刷新')
        return false
      }
      const previous = entry.cursor
      const updated = makeResult(entry.title, entry.sql)
      appendPage(updated, response)
      entry.page = 0
      entry.pageSize = limit
      source.operation = operation
      entry.duration = updated.duration
      entry.cursor = updated.cursor
      entry.warning = entry.error = ''
      entry.touched = updated.touched
      entry.pages = updated.pages
      if (previous !== entry.cursor) release(previous)
      const item = tab.value
      if (item?.kind === 'table' && !entry.appliedFields?.length && item.description && !completeColumns(item.description, response)) await readColumns(item)
      enforceLimits()
      return true
    } finally {
      if (cancelling) await cancelling
      cancelling = undefined
      cancelled.value = false
      session.busy = ''
      refreshing.value = false
    }
  }

  async function browse(item: Tab, appliedFilter = item.filter, appliedOrder = item.order, fields: string[] = []) {
    if (!item.table || busy.value) return
    const sql = tableSQL(engine.value, item.table, fields) +
      (appliedFilter.trim() ? '\nWHERE ' + appliedFilter.trim() : '') +
      (appliedOrder.trim() ? '\nORDER BY ' + appliedOrder.trim() : '')
    const statements = splitSQL(sql, dialect(engine.value).language)
    if (statements.length !== 1 || statements[0].write || statements[0].verb !== 'SELECT') {
      issue.value = '筛选和排序仅支持单条 SELECT 表达式，复杂语句请在查询页运行'
      return
    }
    item.sql = statements[0].sql
    await execute(item, statements, 'statement', { filter: appliedFilter, order: appliedOrder, fields })
  }
  // One physical connection can execute one statement at a time. Switch
  // immediately and coalesce rapid clicks without cancelling SQL or a transaction.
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
    if (busy.value) { waiting.value = item; return }
    if (item.kind === 'object') await inspect(item)
    else await browse(item)
  }
  watch([busy, current, navigationBlocked], () => {
    const next = waiting.value
    if (!next) { void restoreVisibleColumns(); return }
    if (navigationBlocked.value || current.value !== next.id) waiting.value = undefined
    else if (!busy.value) void activateTab(next)
  })
  async function openObject(table: DBObject, target: Detail | 'data') {
    if (navigationBlocked.value) return
    const source = tab.value?.kind === 'query' ? tab.value.id : tab.value?.sourceScriptId
    const kind = target === 'data' ? 'table' : 'object'
    const existing = tabs.value.find(t => t.kind === kind && t.table && objectKey(t.table) === objectKey(table))
    const item = existing ?? newTab(kind, '', table)
    if (source !== undefined) item.sourceScriptId = source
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
    await task('读取下一页', async () => {
      try {
        const response = await request({ action: 'fetch', cursor: selected.cursor, limit: selected.pageSize, timeout: timeout.value })
        appendPage(selected, response)
        enforceLimits()
      } catch (error) {
        release(selected.cursor)
        dropCursor(selected, '读取失败，请重新执行以继续翻页')
        throw error
      }
    })
  }

  let pendingTableChange = false
  async function runTableOperation(op: TableOperation, confirmation: string) {
    if (busy.value || metadataBusy.value) throw new Error('连接正在使用，请稍后重试')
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
    await task({ copy: '复制表', drop: '删除表', dropView: '删除视图', truncate: '清空表' }[kind], async () => {
      // Some drivers hold a schema lock until the table's cursor is closed.
      if (kind !== 'copy') {
        for (const entry of related.flatMap(t => t.results)) {
          if (!entry.cursor) continue
          await request({ action: 'release', cursor: entry.cursor })
          dropCursor(entry, '操作前已释放游标，请刷新后继续翻页')
        }
      }
      validate()
      const started = performance.now()
      const scope = sessionScope(session)
      try {
        const response = await request({ action: 'query', sql, timeout: timeout.value, limit: pageSize.value })
        log(sql, response.elapsedMs, '', 'statement', scope, op.transaction)
        notice = response.message
        if (response.cursor) release(response.cursor)
        syncContext(response)
      } catch (error) {
        log(sql, Math.round(performance.now() - started), errorText(error), 'statement', scope, op.transaction)
        throw error
      }
      if (kind === 'drop' || kind === 'dropView') {
        related.forEach(closeTab)
        resetMetadata()
      } else if (kind === 'truncate') {
        for (const item of related) {
          if (item.kind === 'table') { item.results = []; item.selected = 0 }
        }
      } else objectsRevision.value++
      if (session.transaction) pendingTableChange = true
    }, true)
    if (kind === 'truncate' && currentTable && currentTable === tab.value &&
        currentTable.kind === 'table' && related.includes(currentTable))
      void browse(currentTable, priorPage?.appliedFilter ?? '', priorPage?.appliedOrder ?? '', priorPage?.appliedFields)
    return notice
  }

  async function transaction(action: 'begin' | 'commit' | 'rollback') {
    let changed = false
    await task({ begin: '开启事务', commit: '提交事务', rollback: '回滚事务' }[action], async () => {
      const response = await request({ action })
      transactionChanged(response.inTransaction)
      changed = syncContext(response)
      if (action !== 'begin') {
        if (pendingTableChange) { changed = true; pendingTableChange = false }
        for (const t of tabs.value) if (t.kind === 'table') t.results.forEach(r => {
          r.warning = '事务已结束，请刷新表数据'
        })
      }
    })
    if (changed) resetMetadata()
  }

  watch(() => session.expired, expired => {
    if (expired) {
      cancelled.value = true
      for (const item of allResults()) dropCursor(item, '会话已过期，请重新连接后执行')
    }
  })
  watch(() => session.connection.sessionId, () => {
    pendingTableChange = false
    waiting.value = undefined
    cancelled.value = false
    issue.value = ''
    resetMetadata()
  })
  onScopeDispose(() => { disposed = true; cancelled.value = true })

  return { engine, tabs, tab, current, editor, result, page, history, pageSize, timeout, busy, readOnly, gridBusy, metadataBusy,
    scripts, closedScripts, sessionScripts, forgetScript, sourceScript,
    activateTab, navigationBlocked, waiting, refreshing, runTableOperation,
    issue, objectsRevision, cancelled, newTab, closeTab, closeResult, execute, inspect, openObject, browse, reloadColumns,
    metadata, describe, flip, transaction, transactionChanged, setGridBusy, stop, resetMetadata, refreshResult, resizeResult, invalidateFolder }
}

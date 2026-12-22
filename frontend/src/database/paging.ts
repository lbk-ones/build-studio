import type { Request, Response } from './api'

// JDBC cursors are forward-only. Cache server pages without issuing a second
// SELECT on Previous. A row/byte cap keeps large BLOBs from accumulating.
export interface ResultPage {
  response: Response
  bytes: number
  number: number
}
export interface Result {
  id: number
  sql: string
  references?: string[][]
  // Re-run the original read only. Editor text and filter drafts may have changed.
  refresh?: { operation: Request; sessionId: string; catalog: string; schema: string }
  appliedFilter?: string
  appliedOrder?: string
  scope?: { catalog: string, schema: string }
  title: string
  pages: ResultPage[]
  page: number
  cursor: string
  warning: string
  error: string
  duration: number
  touched: number
}

let sequence = 0
export function makeResult(title: string, sql: string, error = ''): Result {
  return { id: ++sequence, sql, title, pages: [], page: 0, cursor: '', warning: '', error,
    duration: 0, touched: sequence }
}
export function touch(result: Result) { result.touched = ++sequence }

export function appendPage(result: Result, response: Response) {
  let bytes = 0
  for (const col of response.columns)
    bytes += 120 + 2 * ((col.name?.length || 0) + (col.type?.length || 0) + (col.comment?.length || 0))
  for (const row of response.rows) {
    bytes += 32 + row.length * 16
    for (const cell of row) if (cell !== null) bytes += cell.length * 2
  }
  const previous = result.pages.at(-1)
  if (previous && !response.columns.length) response.columns = previous.response.columns
  result.pages.push({ number: (previous?.number ?? 0) + 1, response, bytes })
  result.page = result.pages.length - 1
  result.cursor = response.more ? response.cursor || result.cursor : ''
  result.duration += response.elapsedMs
  touch(result)
}

export function dropCursor(result: Result, reason: string) {
  if (!result.cursor) return
  result.cursor = ''
  const last = result.pages.at(-1)
  if (last) last.response.more = false
  result.warning = reason
}

// Return IDs to release out-of-band. Reserve two of the eight Agent cursors
// for exports, parameterized grid operations and new requests.
export function trimResults(results: Result[], maxBytes = 32 * 1024 * 1024, maxCursors = 6) {
  const lru = results.slice().sort((a, b) => a.touched - b.touched)
  const release: string[] = []
  const cursors = lru.filter(r => r.cursor)
  for (const result of cursors.slice(0, Math.max(0, cursors.length - maxCursors))) {
    release.push(result.cursor)
    dropCursor(result, '游标已释放，可重新执行以继续翻页')
  }

  let size = 0
  for (const result of lru) {
    for (const page of result.pages) size += page.bytes
  }
  for (const result of lru) {
    // Never evict unread forward pages or the selected page in any tab here.
    while (result.page > 0 && (size > maxBytes || result.pages.length > 12)) {
      size -= result.pages.shift()!.bytes
      result.page--
    }
  }
  for (const result of lru.slice(0, -1)) {
    if (size <= maxBytes) break
    if (!result.pages.length) continue
    if (result.cursor) release.push(result.cursor)
    for (const page of result.pages) size -= page.bytes
    result.pages.length = result.page = 0
    result.cursor = ''
    result.warning = '此结果已从内存中清理，请重新执行'
  }
  return release
}

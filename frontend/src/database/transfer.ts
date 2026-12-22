import type { DatabaseExport } from '../studio'
import type { Cell, Column, DBObject, Response } from './api'
import { analytical, dialect, tableSQL } from './dialect'
import { generated, validateField } from './gridEdit'
import { splitSQL } from './sqlScript'

export interface DataSlice { columns: string[], rows: Cell[][] }
export type ExportRange = 'page' | 'selection' | 'query' | 'table'
export type FileOptions = DatabaseExport['options']
export type ImportPolicy = 'atomic' | 'current' | 'direct'

export function importPolicy(engine: string, inTransaction: boolean): ImportPolicy {
  if (inTransaction) return 'current'
  return analytical.has(engine) ? 'direct' : 'atomic'
}

// Deliberately reject arbitrary scripts, non-SELECT statements and SELECT
// INTO/FOR UPDATE. Whole-result exports open a new cursor on the Agent.
export function replaySQL(engine: string, source: string) {
  if (!/^\s*SELECT\s+/i.test(source)) return ''
  const items = splitSQL(source, dialect(engine).language)
  if (items.length !== 1 || items[0].verb !== 'SELECT' || items[0].write) return ''
  return items[0].sql.replace(/^SELECT\s+/i, 'SELECT ')
}

export function exportRequest(
  sessionId: string, engine: string, table: DBObject | undefined,
  source: string, page: Response, selection: DataSlice, options: FileOptions,
  range: ExportRange, confirmed: boolean,
): DatabaseExport {
  const req: DatabaseExport = {
    sessionId, options: { ...options }, name: table?.name || 'query_result',
    columns: [], rows: [], sql: '', truncated: page.truncated,
  }
  if (range === 'query' || range === 'table') {
    if (!confirmed) throw new Error('请确认重新执行查询')
    const query = range === 'query' ? replaySQL(engine, source) : table ? tableSQL(engine, table) : ''
    if (!query) throw new Error('全量导出需要可重新执行的单条 SELECT 查询')
    req.sql = query
    if (page.lane?.startsWith('pin:')) {
      if (!page.workerId || page.sessionId !== sessionId) throw new Error('原独立连接已失效，请重新查询后再导出')
      req.lane = page.lane
      req.workerId = page.workerId
    }
    return req
  }
  if (page.truncated) throw new Error('当前页包含被截断的值，不能完整导出，请调整查询字段')
  const { columns, rows } = range === 'page'
    ? { columns: page.columns.map(column => column.name), rows: page.rows } : selection
  if (!columns.length || (range === 'selection' && !rows.length)) throw new Error('没有可导出的选区')
  if (options.format === 'json' && new Set(columns).size !== columns.length)
    throw new Error('JSON 不支持重复列名，请使用列别名或 CSV 格式')
  req.columns = columns
  req.rows = rows
  return req
}

export interface MappingReport {
  errors: Map<number, string>
  missing: string[]
  mapped: number
  skipped: number
  used: Map<string, number>
}

export function inspectMapping(engine: string, columns: Column[], mapping: string[], rows: Cell[][]): MappingReport {
  const targets = new Map(columns.map(c => [c.name, c]))
  const errors = new Map<number, string>()
  const used = new Map<string, number>()
  let skipped = 0
  for (let i = 0; i < mapping.length; i++) {
    const name = mapping[i]
    if (!name) { skipped++; continue }
    const column = targets.get(name)
    if (!column || generated(engine, column)) { errors.set(i, '目标列不存在或为生成列'); continue }
    if (used.has(name)) {
      errors.set(i, '目标列重复')
      errors.set(used.get(name)!, '目标列重复')
      continue
    }
    used.set(name, i)
    for (let n = 0; n < rows.length; n++) {
      const value = rows[n][i]
      // The desktop shortens preview cells to 256 bytes. Do not validate
      // truncated JSON/decimal/hex prefixes as though they were complete input.
      if (value?.endsWith('…')) continue
      const message = validateField(engine, {
        column, text: value ?? '', kind: value == null ? 'null' : 'value',
      })
      if (message) { errors.set(i, `第 ${n + 1} 行 · ${message}`); break }
    }
  }
  const missing = columns.filter(c => !generated(engine, c) && !c.nullable && !c.default && !c.autoIncrement && !used.has(c.name))
    .map(c => c.name)
  return { errors, missing, skipped, used, mapped: mapping.length - skipped }
}

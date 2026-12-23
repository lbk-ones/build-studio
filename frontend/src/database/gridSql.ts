import type { Cell, Column, DBObject } from './api'
import { dialect, forceQuote, qualified, quote } from './dialect.ts'
import { numericColumn, type GridSort, type SortDirection } from './grid.ts'

// Only offer a SELECT list for unambiguous column names. Expressions remain
// valid in the free-form ORDER BY box but are never copied into SELECT.
export function parseOrder(engine: string, clause: string, columns: Column[]): GridSort[] | undefined {
  const terms: GridSort[] = []
  let rest = clause.trim()
  while (rest) {
    const part = /^("(?:""|[^"])+"|\[(?:\]\]|[^\]])+\]|`(?:``|[^`])+`|[\p{L}_$][\p{L}\p{N}_$]*)(?:\s+(ASC|DESC))?\s*(,|$)/iu.exec(rest)
    if (!part) return
    const token = part[1]
    const raw = /^[\p{L}_$]/u.test(token)
    let index = columns.findIndex(c => (raw ? c.name : forceQuote(engine, c.name)) === token)
    if (raw && index < 0) {
      const matches = columns.flatMap((c, i) => c.name.toLowerCase() === token.toLowerCase() ? [i] : [])
      if (matches.length === 1) index = matches[0]
    }
    if (index < 0 || terms.some(t => t.index === index)) return
    terms.push({ index, direction: part[2]?.toUpperCase() === 'DESC' ? 'DESC' : 'ASC' })
    rest = rest.slice(part[0].length).trimStart()
    if (!rest && part[3]) return
  }
  return terms
}

export function updateOrder(terms: GridSort[], index: number, direction?: SortDirection): GridSort[] {
  if (!direction) return terms.filter(term => term.index !== index)
  if (!terms.some(term => term.index === index)) return [...terms, { index, direction }]
  return terms.map(term => term.index === index ? { index, direction } : term)
}

export function formatOrder(engine: string, terms: GridSort[], columns: Column[]) {
  return terms.map(t => quote(engine, columns[t.index].name) + ' ' + t.direction).join(', ')
}

// Browsing runs a new bounded server query. Stabilize equal values across
// OFFSET pages whenever the table has a primary key.
export function tableOrder(engine: string, name: string, direction: SortDirection, metadata: Column[]) {
  const keys = metadata.filter(c => c.primaryKey && c.name !== name)
  return [quote(engine, name) + ' ' + direction, ...keys.map(c => quote(engine, c.name))].join(', ')
}

export function appliedOrder(engine: string, sql: string, columns: Column[]) {
  const marker = '\nORDER BY '
  const at = sql.lastIndexOf(marker)
  if (at < 0) return
  const clause = sql.slice(at + marker.length)
  for (let index = 0; index < columns.length; index++) {
    const name = /^["`\[]/.test(clause) ? forceQuote(engine, columns[index].name) : columns[index].name
    if (!clause.startsWith(name)) continue
    const match = /^\s+(ASC|DESC)(?:\s*,|$)/i.exec(clause.slice(name.length))
    if (match) return { index, direction: match[1].toUpperCase() as SortDirection }
  }
}

type Target = Pick<DBObject, 'catalog' | 'schema' | 'name'> | string[]
const utf8 = new TextEncoder()

function literal(engine: string, column: Column, value: Cell) {
  if (value === null) return 'NULL'
  const language = dialect(engine).language
  const pg = language === 'postgresql' || language === 'opengauss' || language === 'opengauss-b'
  const mysql = language === 'mysql' || language === 'mariadb' || language === 'tidb'
  const type = (column.type || '').toUpperCase()
  if ([-2, -3, -4, 2004].includes(column.jdbcType) || /^(?:BYTEA|BLOB|BINARY|VARBINARY|RAW|IMAGE)\b/.test(type)) {
    if (!/^0x(?:[\da-f]{2})*$/i.test(value)) throw new Error('二进制字段不是完整的十六进制数据')
    const hex = value.slice(2)
    if (pg) return "decode('" + hex + "', 'hex')"
    if (engine === 'sqlserver') return '0x' + hex
    if (engine === 'oracle' || engine === 'dm') return "HEXTORAW('" + hex + "')"
    if (engine === 'clickhouse' || engine === 'hive') return "unhex('" + hex + "')"
    return "X'" + hex + "'"
  }
  if (pg && /^(?:BIT|VARBIT|BIT VARYING)\b/.test(type) && /^[01]+$/.test(value)) return "B'" + value + "'"
  if (column.jdbcType === 16 || column.jdbcType === -7 || /^(?:BOOL|BOOLEAN|BIT)$/.test(type)) {
    if (/^(?:true|false|t|f|0|1)$/i.test(value)) {
      const truthy = /^(?:true|t|1)$/i.test(value)
      if (engine === 'sqlserver' || engine === 'sqlite' || mysql) return truthy ? '1' : '0'
      return truthy ? 'TRUE' : 'FALSE'
    }
  }
  if (numericColumn(column) && /^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$/.test(value)) return value

  // MySQL's NO_BACKSLASH_ESCAPES setting is session-dependent. UTF-8 hex
  // avoids silently changing a path, a backslash followed by a quote or NUL.
  if (mysql && /[\\\0]/.test(value)) {
    const hex = Array.from(utf8.encode(value), b => b.toString(16).padStart(2, '0')).join('')
    return "CONVERT(X'" + hex + "' USING utf8mb4)"
  }
  if (value.includes('\0')) throw new Error('文本含 NUL 字符，无法生成无损的 INSERT 语句')
  let prefix = engine === 'sqlserver' ? 'N' : ''
  if (engine === 'oracle' || engine === 'dm') {
    if (column.jdbcType === 91) prefix = 'DATE '
    if (column.jdbcType === 93) prefix = 'TIMESTAMP '
  }
  if (pg && value.includes('\\')) prefix = 'E'
  if (pg || ['clickhouse', 'doris', 'starrocks', 'hive'].includes(engine)) value = value.replaceAll('\\', '\\\\')
  return prefix + "'" + value.replaceAll("'", "''") + "'"
}

// Each row is a standalone statement, including on engines without multi-row
// VALUES. The target is always an identifier path, never a raw SQL fragment.
export function copyInserts(engine: string, target: Target, fields: Column[], rows: Cell[][], truncated = false) {
  const path = Array.isArray(target) ? target : [target.name]
  if (!path.length || path.some(s => !s || s.includes('\0'))) throw new Error('请填写目标表名')
  const name = Array.isArray(target) ? path.map(s => quote(engine, s)).join('.') : qualified(engine, target)
  const selected = fields.map((column, index) => ({ column, index }))
    .filter(({ column }) => !column.generated && !(engine === 'sqlserver' && column.autoIncrement))
  if (!rows.length || !selected.length) throw new Error('请选择可插入的列和行，生成列无法直接插入')
  const names = selected.map(({ column }) => column.name)
  if (names.some(s => !s || s.includes('\0')) || new Set(names).size !== names.length)
    throw new Error('所选列有空列名或重名，请设置不同的别名后再复制')
  const prefix = 'INSERT INTO ' + name + ' (' + names.map(s => quote(engine, s)).join(', ') + ') VALUES ('
  const lines: string[] = []
  let remaining = 8 << 20
  for (const row of rows) {
    const values = selected.map(({ column, index }) => {
      const value = row[index]
      if (value === undefined || (truncated && value?.endsWith('…[已截断]')))
        throw new Error('选区有缺失或截断的值，请缩小查询范围后重新复制')
      return literal(engine, column, value)
    })
    const line = prefix + values.join(', ') + ');'
    remaining -= utf8.encode(line).length + 1
    if (remaining < 0) throw new Error('INSERT 语句超过 8 MB，请分批选择较少的行或列')
    lines.push(line)
  }
  return { sql: lines.join('\n'), omitted: fields.length - selected.length }
}

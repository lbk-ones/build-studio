import type { Cell, Column } from './api'

export type Point = { row: number; col: number }
export type Rect = { top: number; left: number; bottom: number; right: number }
export type CopyFormat = 'value' | 'header' | 'tsv' | 'csv' | 'json'
export type LayoutColumn = { index: number; order: number; left: number; width: number; column: Column }
export type SortDirection = 'ASC' | 'DESC'
export type GridSort = { index: number; direction: SortDirection }
export const gutter = 50
export const headerHeight = 40
export const rowHeight = 28

export function rectangle(a: Point, b: Point): Rect {
  return { top: Math.min(a.row, b.row), bottom: Math.max(a.row, b.row),
    left: Math.min(a.col, b.col), right: Math.max(a.col, b.col) }
}
export function inside(rect: Rect, row: number, col: number) {
  return row >= rect.top && row <= rect.bottom && col >= rect.left && col <= rect.right
}

function textWidth(s: string) {
  let units = 0
  for (const char of s.slice(0, 75)) units += char.charCodeAt(0) > 255 ? 14 : 7.6
  return Math.ceil(units)
}

export function measuredWidth(column: Column, rows: Cell[][], index: number, max = 310) {
  let width = Math.max(textWidth(column.name) + 50, textWidth(column.type) + 40, 96)
  for (const row of rows) {
    width = Math.max(width, textWidth(row[index] ?? 'NULL') + 22)
    if (width >= max) return max
  }
  return Math.min(max, width)
}

export function gridLayout(columns: Column[], widths: number[], hidden: Set<number>, pin: number, viewport = Infinity) {
  let left = gutter
  const fields: LayoutColumn[] = []
  function add(index: number) {
    const preferred = widths[index] || 135
    const width = index === pin ? Math.min(preferred, Math.max(74, (viewport - gutter) * 0.55)) : preferred
    fields.push({ column: columns[index], index, order: fields.length, left, width })
    left += width
  }
  if (pin >= 0 && columns[pin] && !hidden.has(pin)) add(pin)
  for (let i = 0; i < columns.length; i++) if (!hidden.has(i) && i !== pin) add(i)
  return { fields, width: left }
}

// Only materialize the visible row and column ranges. Column offsets are
// monotone, so even a multi-thousand-column table only requires a binary search.
export function columnWindow(fields: LayoutColumn[], left: number, width: number, pin: number) {
  let lo = 0, hi = fields.length
  while (lo < hi) {
    const mid = (lo + hi) >>> 1
    if (fields[mid].left + fields[mid].width < left - 140) lo = mid + 1
    else hi = mid
  }
  const out: LayoutColumn[] = []
  if (lo && fields[0]?.index === pin) out.push(fields[0])
  for (let i = lo; i < fields.length && fields[i].left < left + width + 150; i++) out.push(fields[i])
  return out
}

export function rowWindow(count: number, top: number, height: number, size = rowHeight, overscan = 5) {
  // A shorter refresh can arrive before the browser clamps its scroll offset.
  if (top >= count * size) top = Math.max(0, count * size - height)
  const start = Math.max(0, Math.floor(top / size) - overscan)
  const limit = Math.min(count, Math.ceil((top + height) / size) + overscan)
  return Array.from({ length: Math.max(0, limit - start) }, (_, i) => i + start)
}

// Tile the available width with complete records, expanding single records
// to fill the space. Only the two visible index ranges are transposed.
export function transposedLayout(fields: LayoutColumn[], count: number, pin: number,
  pos: { left: number; top: number; width: number; height: number }) {
  const label = Math.min(210, Math.max(108, Math.round(pos.width * 0.28)))
  const space = Math.max(0, pos.width - label)
  const slots = Math.max(1, Math.min(count, Math.floor(space / 180)))
  const width = Math.max(132, Math.floor(space / slots))
  const indexes = rowWindow(fields.length, pos.top, pos.height, headerHeight)
  if (indexes[0] > 0 && fields[0]?.index === pin) indexes.unshift(0)
  return {
    label, width, fields: indexes.map(index => fields[index]),
    records: rowWindow(count, pos.left, space, width, 2),
  }
}

export function revealOffset(scroll: number, viewport: number, start: number, size: number, fixed: number) {
  if (start < scroll + fixed) return Math.max(0, start - fixed)
  if (start + size > scroll + viewport) return Math.max(0, Math.min(start - fixed, start + size - viewport))
  return scroll
}

export function numericColumn(column: Column) {
  return [-6, 5, 4, -5, 2, 3, 6, 7, 8].includes(column.jdbcType) ||
    /^(?:Nullable\()?(?:U?Int\d*|TinyInt|SmallInt|Integer|BigInt|LargeInt|Number|Numeric|Decimal\d*|Double|Real|Float\d*)\b/i.test(column.type)
}

const natural = new Intl.Collator('zh-CN', { numeric: true })
const decimal = /^([+-]?)(\d*)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$/

// Compare signed decimal strings without rounding 64-bit integers or expanding exponents.
function numberKey(raw: string) {
  const parts = decimal.exec(raw.trim())
  if (!parts || !(parts[2] || parts[3])) return
  const digits = (parts[2] + (parts[3] || '')).replace(/^0+/, '')
  if (!digits) return { sign: 0, exponent: 0, digits: '' }
  const exponent = digits.length - (parts[3]?.length ?? 0) + Number(parts[4] || 0)
  if (!Number.isSafeInteger(exponent)) return
  let end = digits.length
  while (digits[end - 1] === '0') end--
  return { sign: parts[1] === '-' ? -1 : 1, exponent, digits: digits.slice(0, end) }
}

// Never mutate the cursor's page. Repeated clicks can restore its original order
// and navigation keeps using the server's cursor, even for non-replayable SQL.
export function sortedPage(rows: Cell[][], columns: Column[], sort?: GridSort | GridSort[]): Cell[][] {
  // Stable sorts from the least to the most significant column preserve ties.
  if (Array.isArray(sort)) return sort.reduceRight((page, term) => sortedPage(page, columns, term), rows)
  if (!sort || !columns[sort.index]) return rows
  const { index, direction } = sort
  const numeric = numericColumn(columns[index])
  const items = rows.map(row => {
    const value = row[index]
    return { row, value, key: numeric && value != null ? numberKey(value) : undefined }
  })
  items.sort((a, b) => {
    if (a.value == null || b.value == null) return Number(a.value == null) - Number(b.value == null)
    const x = a.key, y = b.key
    const order = x && y ? x.sign - y.sign || x.sign * (x.exponent - y.exponent ||
      (x.digits < y.digits ? -1 : x.digits > y.digits ? 1 : 0)) :
      x || y ? (x ? -1 : 1) : natural.compare(a.value, b.value)
    return direction === 'ASC' ? order : -order
  })
  return items.map(item => item.row)
}

export function searchRows(rows: Cell[][], fields: LayoutColumn[], keyword: string) {
  const q = keyword.toLowerCase()
  const matches: Point[] = []
  if (q) rows.forEach((row, r) => {
    for (const f of fields) {
      const text = row[f.index] ?? 'NULL'
      if (text.toLowerCase().includes(q)) matches.push({ row: r, col: f.order })
    }
  })
  return matches
}

function separated(values: Cell[], sep: string) {
  return values.map(value => {
    if (value === null) return '\\N'
    const text = value.startsWith('\\') ? '\\' + value : value
    if (text.includes(sep) || /[\r\n"]/.test(text) || text === '') return '"' + text.replaceAll('"', '""') + '"'
    return text
  }).join(sep)
}
export function copyRange(rows: Cell[][], fields: LayoutColumn[], range: Rect, format: CopyFormat) {
  const selected = fields.slice(range.left, range.right + 1)
  const names = selected.map(field => field.column.name)
  if (format === 'header') return names.join(', ')
  const values = rows.slice(range.top, range.bottom + 1).map(row => selected.map(f => row[f.index]))
  if (format === 'value' && values.length === 1 && selected.length === 1) return values[0][0] ?? 'NULL'
  if (format === 'json') {
    if (new Set(names).size !== names.length) throw new Error('所选列有重名，请设置别名或使用 TSV 格式')
    return JSON.stringify(values.map(row => Object.fromEntries(names.map((key, i) => [key, row[i]]))), null, 2)
  }
  const sep = format === 'csv' ? ',' : '\t'
  if (format !== 'value') values.unshift(names)
  return values.map(row => separated(row, sep)).join('\r\n')
}

export function importMapping(source: string[], columns: Column[], byPosition: boolean) {
  const available = columns.filter(c => !c.generated)
  if (byPosition) return source.map((_, i) => available[i]?.name ?? '')
  const exact = new Set(available.map(c => c.name))
  const folded = new Map<string, string>()
  for (const { name } of available) {
    const key = name.toLowerCase()
    folded.set(key, folded.has(key) ? '' : name)
  }
  // A case-insensitive match must never steal a later exact match.
  const reserved = new Set(source.filter(name => exact.has(name)))
  const matched = new Set<string>()
  return source.map(name => {
    const target = exact.has(name) ? name : folded.get(name.trim().toLowerCase())
    if (!target || matched.has(target) || (name !== target && reserved.has(target))) return ''
    matched.add(target)
    return target
  })
}

// Parse only to validate. Reformat whitespace between tokens so numeric
// literals, escape sequences and duplicate object keys stay byte-for-byte intact.
export function prettyJSON(raw: string) {
  raw = raw.trim()
  if (!raw.startsWith('{') && !raw.startsWith('[')) return ''
  try { JSON.parse(raw) } catch { return '' }
  let level = 0, output = '', previous = ''
  for (const [token] of raw.matchAll(/"(?:[^"\\]|\\.)*"|[{}[\],:]|[^\s{}[\],:"]+/g)) {
    const close = token === '}' || token === ']'
    const opened = previous === '{' || previous === '['
    if (close) level--
    if (previous === ',' || close !== opened) output += '\n' + '  '.repeat(level)
    output += token === ':' ? ': ' : token
    if (token === '{' || token === '[') level++
    if (level > 64 || output.length > 2 * 1024 * 1024) return ''
    previous = token
  }
  return output
}

function decimalText(value: bigint, scale: number) {
  const sign = value < 0n ? '-' : ''
  const digits = (value < 0n ? -value : value).toString().padStart(scale + 1, '0')
  return sign + (scale ? (digits.slice(0, -scale) + '.' + digits.slice(-scale)).replace(/\.?0+$/, '') : digits)
}

// Calculate only when requested. Decimal arithmetic avoids rounding 64-bit IDs
// and amounts through Number. Bound exponents and length for arbitrary text cells.
export function selectionStats(rows: Cell[][]) {
  let total = 0, nulls = 0, blanks = 0, numeric = 0
  let scale = 0, sum = 0n, min = 0n, max = 0n
  for (const row of rows) for (const cell of row) {
    total++
    if (cell == null) { nulls++; continue }
    const s = cell.trim()
    if (!s) { blanks++; continue }
    if (s.length > 256) continue
    const m = decimal.exec(s)
    if (!m || !(m[2] || m[3]) || Math.abs(Number(m[4] || 0)) > 256) continue
    const places = (m[3]?.length ?? 0) - Number(m[4] || 0)
    if (places > scale) {
      const factor = 10n ** BigInt(places - scale)
      sum *= factor; min *= factor; max *= factor
      scale = places
    }
    const value = (m[1] === '-' ? -1n : 1n) * BigInt(m[2] + (m[3] || '')) * 10n ** BigInt(scale - places)
    if (!numeric || value < min) min = value
    if (!numeric || value > max) max = value
    sum += value
    numeric++
  }
  return { total, nulls, blanks, numeric, sum: decimalText(sum, scale),
    min: numeric ? decimalText(min, scale) : '', max: numeric ? decimalText(max, scale) : '' }
}
// Only populate an editable WHERE draft. Refuse data whose interpretation
// depends on a driver's binary literal or backslash escape settings.
export function filterDraft(engine: string, name: string, column: Column, cells: Cell[]) {
  const unique = new Set(cells)
  if (!unique.size || unique.size > 100) throw new Error('请选取同一列中最多 100 个不同的值')
  const includeNull = unique.delete(null)
  if (!unique.size) return name + ' IS NULL'
  const numeric = [-6, 5, 4, -5, 2, 3, 6, 7, 8].includes(column.jdbcType)
  const binary = [-2, -3, -4, 2004].includes(column.jdbcType)
  const values: string[] = []
  for (const cell of unique) {
    const raw = cell!
    if (binary || raw.length > 512 || /[\x00-\x1f\\]/.test(raw))
      throw new Error('长文本、二进制或含换行及反斜杠的值请手动填写条件')
    if (numeric && /^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$/.test(raw)) values.push(raw)
    else values.push((engine === 'sqlserver' ? "N'" : "'") + raw.replaceAll("'", "''") + "'")
  }
  const match = name + (values.length === 1 ? ' = ' + values[0] : ' IN (' + values.join(', ') + ')')
  return includeNull ? '(' + match + ' OR ' + name + ' IS NULL)' : match
}

import type { Cell, Column, DBObject, Request, Response } from './api'
import { analytical, baseTable, dialect, qualified, quote } from './dialect.ts'
import { columnType } from './structurePreview.ts'

export type EditMode = 'insert' | 'duplicate' | 'update' | 'delete'
export type GridField = {
  column: Column
  original?: Cell
  kind: 'value' | 'null' | 'default'
  text: string
}
export type RowEdit = {
  engine: string
  mode: EditMode
  table: DBObject
  columns: Column[]
  result: Response
  row: number
}
const mysql = new Set(['mysql', 'mariadb', 'oceanbase', 'tidb'])
const gauss = new Set(['gaussdb', 'gaussdb-b', 'opengauss', 'opengauss-b'])
const binary = /^(BLOB|BINARY|VARBINARY|BINARY VARYING|LONGVARBINARY|BYTEA|RAW|LONG RAW|IMAGE|TINYBLOB|MEDIUMBLOB|LONGBLOB|BINARY LARGE OBJECT)$/
const integral = /^(INTEGER|INT|INT2|INT4|INT8|SMALLINT|TINYINT|MEDIUMINT|BIGINT|INT16|INT32|INT64|SERIAL|BIGSERIAL|U?INT(8|16|32|64|128|256))(\s+UNSIGNED)?$/
const decimal = /^(NUMERIC|DECIMAL|NUMBER|MONEY|DECFLOAT|FLOAT|REAL|DOUBLE|DOUBLE PRECISION|FLOAT(4|8|32|64))$/
const dateTime = /^(TIMESTAMP|DATETIME|DATETIME2|TIMESTAMP WITHOUT TIME ZONE)$/
const bool = /^(BOOL|BOOLEAN|BIT)$/

function baseType(column: Column) {
  let name = columnType(column).trim().toUpperCase()
  if (name.startsWith('NULLABLE(') && name.endsWith(')')) name = name.slice(9, -1)
  return name.replace(/\([^)]*\)/g, '').trim()
}
export function paramType(column: Column, engine: string) {
  const type = baseType(column)
  // SQL Server TIMESTAMP is a row-version byte sequence, not a date.
  if (binary.test(type) || [-2, -3, -4, 2004].includes(column.jdbcType) ||
      (engine === 'sqlserver' && /^(TIMESTAMP|ROWVERSION)$/.test(type))) return 'BINARY'
  if (type === 'DATE' && column.jdbcType === 93) return 'TIMESTAMP'
  if (['DEC', 'FIXED', 'LARGEINT', 'DECIMALV2', 'DECIMALV3'].includes(type)) return 'DECIMAL'
  if (type === 'DATETIMEV2') return 'DATETIME'
  if (type === 'DATEV2') return 'DATE'
  if (/^U?INT\d*$/.test(type) && engine === 'clickhouse') return 'DECIMAL'
  if (type) return type
  return ({ 4: 'INTEGER', 5: 'SMALLINT', '-5': 'BIGINT', 2: 'NUMERIC', 3: 'DECIMAL',
    91: 'DATE', 92: 'TIME', 93: 'TIMESTAMP', 16: 'BOOLEAN' } as Record<number, string>)[column.jdbcType] || 'VARCHAR'
}

function valuesFor(columns: Column[], result: Response, row: number) {
  const values = result.rows[row]
  if (!values || !columns.length || result.columns.length !== values.length) return undefined
  const positions = new Map<string, number>()
  const folded = new Map<string, number>()
  result.columns.forEach((column, index) => {
    const name = column.name
    positions.set(name, positions.has(name) ? -1 : index)
    const key = name.toLowerCase()
    folded.set(key, folded.has(key) ? -1 : index)
  })
  const seen = new Set<number>()
  const aligned: Cell[] = []
  for (const column of columns) {
    const at = positions.get(column.name) ?? folded.get(column.name.toLowerCase())
    if (at === undefined || at < 0 || seen.has(at) || values[at] === undefined) return undefined
    seen.add(at)
    aligned.push(values[at])
  }
  return aligned
}

// Only real database-enforced keys are safe for a single-row mutation.
// Require a complete snapshot, including composite keys in their original order.
export function editBlock(engine: string, columns: Column[], result: Response, row: number): string {
  if (result.readOnly) return '当前连接只读'
  if (engine === 'hive') return 'Hive 主键不保证唯一，不支持直接修改或删除已有行'
  if (analytical.has(engine)) return '该分析库的排序键不保证唯一，不支持直接修改或删除已有行'
  if (result.truncated) return '当前页存在截断值，请缩小查询范围后重试'
  if (!columns.some(c => c.primaryKey)) return '未找到数据库主键，无法安全定位单行'
  const values = valuesFor(columns, result, row)
  if (!values) return '结果缺少完整主键或原始列值，请刷新表数据'
  if (columns.some((c, i) => c.primaryKey && values[i] == null)) return '主键包含 NULL，无法唯一定位该行'
  return ''
}

export function generated(engine: string, column: Column) {
  return column.generated || ((engine === 'iris' || engine === 'dm') && column.autoIncrement) ||
    (engine === 'sqlserver' && /^(TIMESTAMP|ROWVERSION)$/.test(baseType(column)))
}
export function locked(engine: string, mode: EditMode, column: Column) {
  return mode === 'delete' || generated(engine, column) || (mode === 'update' && (column.primaryKey || column.autoIncrement))
}

export function fieldsFor(edit: RowEdit): GridField[] {
  const { mode, engine, columns, result, row } = edit
  const values = mode === 'insert' ? undefined : valuesFor(columns, result, row)
  return columns.map((column, index) => {
    const original = values?.[index]
    const omit = generated(engine, column) || column.autoIncrement || !!column.default
    const initial = mode === 'insert' || (mode === 'duplicate' && (column.autoIncrement || generated(engine, column)))
    return {
      column, original, kind: initial ? omit ? 'default' : column.nullable ? 'null' : 'value'
        : original === null ? 'null' : 'value',
      text: initial ? '' : original ?? '',
    }
  })
}

export function fieldChanged(field: GridField) {
  return field.kind === 'default' || (field.kind === 'null' ? null : field.text) !== field.original
}
function pgBits(type: string, engine: string) {
  return (engine === 'postgresql' || gauss.has(engine)) && /^(BIT|VARBIT|BIT VARYING)$/.test(type)
}

export function fieldHint(type: string, engine = '') {
  if (type === 'BINARY') return '0x 后接十六进制，例如 0x4869'
  if (type === 'UUID') return 'xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx'
  if (type.endsWith('[]') || type.startsWith('_')) return '数组字面量，例如 {1,2,3}'
  if (type === 'TIMETZ' || type === 'TIME WITH TIME ZONE') return 'HH:mm:ss[.fff]+08:00'
  if (type === 'JSON' || type === 'JSONB') return 'JSON 值，例如 {"key":"value"}'
  if (type === 'INET' || type === 'CIDR') return 'IP 地址或网络，例如 192.0.2.0/24'
  if (pgBits(type, engine)) return '位串，例如 01011'
  if (type === 'DATE') return 'YYYY-MM-DD'
  if (type === 'DATEA') return 'YYYY-MM-DD HH:mm:ss，例如 2024-02-29 20:21:22 AD'
  if (dateTime.test(type)) return 'YYYY-MM-DD HH:mm:ss[.fff]'
  if (type.startsWith('TIME') && !type.startsWith('TIMESTAMP')) return 'HH:mm:ss[.fff]'
  if (bool.test(type)) return 'true / false，或 1 / 0'
  if (integral.test(type)) return '整数'
  if (decimal.test(type)) return '十进制数'
  if (type === 'TIMESTAMPTZ' || type === 'DATETIMEOFFSET' || type === 'TIMESTAMP WITH TIME ZONE') return 'YYYY-MM-DD HH:mm:ss+08:00'
  return '输入值，留空表示空字符串'
}

function validDate(text: string) {
  if (!/^\d{4}-\d\d-\d\d$/.test(text)) return false
  const date = new Date(text)
  return Number.isFinite(date.valueOf()) && date.toISOString().slice(0, 10) === text
}
const localTime = /^(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,9})?$/
const offsetTime = /^(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,9})? ?(?:Z|[+-](?:0\d|1[0-5])(?::?[0-5]\d)?)$/

function timePrecision(engine: string, column: Column, type: string, text: string) {
  if (!gauss.has(engine) && engine !== 'dm') return ''
  // DM TIMESTAMP(9) round-trips nanoseconds. TIME tops out at microseconds.
  // GaussDB and openGauss can report TIME(0) and TIMESTAMP(0). This is
  // distinct from older Agents omitting scale in the response.
  const limit = engine === 'dm' && (type.startsWith('TIMESTAMP') || type === 'DATETIME') ? 9 : 6
  const scale = column.scale != null && Number.isInteger(column.scale) && column.scale >= 0
    ? Math.min(limit, column.scale) : limit
  const fraction = text.match(/\.(\d+)/)?.[1]?.replace(/0+$/, '') || ''
  if ((type === 'DATEA' || scale === 0) && fraction) return type + ' 只保留到秒，请移除小数秒'
  return fraction.length > scale ? `小数秒精度不能超过 ${scale} 位` : ''
}

export function validateField(engine: string, field: GridField): string {
  const { column, kind, text } = field
  if (kind === 'null') return !column.nullable ? '该列不可为 NULL' : ''
  if (kind === 'default') return ''
  const type = paramType(column, engine)
  if (engine === 'hive' && /^(ARRAY|MAP|STRUCT|UNIONTYPE)(?:\b|<)/.test(type))
    return 'Hive 复杂类型请在 SQL 编辑器中使用原生表达式写入'
  if (pgBits(type, engine)) {
    if (!/^[01]*$/.test(text)) return '位串只能包含 0 和 1'
    if (column.size > 0 && type === 'BIT' && text.length !== column.size) return `位串需要 ${column.size} 位`
    if (column.size > 0 && text.length > column.size) return `位串长度不能超过 ${column.size} 位`
    return ''
  }
  if (type === 'UUID' && !/^[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}$/i.test(text)) return '请输入有效的 UUID'
  const nativeDates = engine === 'dm' || gauss.has(engine)
  if ((nativeDates || engine === 'postgresql') && /^(?:TIMESTAMPTZ|TIMETZ|TIME(STAMP)? WITH TIME ZONE)$/.test(type)) {
    const stamp = type.startsWith('TIMESTAMP')
    const time = stamp ? text.slice(11) : text
    if ((stamp && (!validDate(text.slice(0, 10)) || !/[ T]/.test(text[10]))) || !offsetTime.test(time))
      return '请填写带时区的' + (stamp ? '时间戳，例如 2026-01-01 12:00:00+08:00' : '时间，例如 12:00:00+08:00')
    if (engine === 'dm') {
      const zone = time.match(/([+-])(\d{2})(?::?(\d{2}))?$/)
      if (zone) {
        const minutes = (zone[1] === '-' ? -1 : 1) * (Number(zone[2]) * 60 + Number(zone[3] || 0))
        if (minutes <= -13 * 60 || minutes > 14 * 60) return '达梦时区偏移范围为 -12:59 至 +14:00'
      }
    }
    return timePrecision(engine, column, type, text)
  }
  if (nativeDates) {
    if (type === 'DATE') return validDate(text) ? '' : '请填写有效日期 YYYY-MM-DD'
    if (/^(TIME|TIME WITHOUT TIME ZONE)$/.test(type))
      return localTime.test(text) ? timePrecision(engine, column, type, text) : '请填写有效时间 HH:mm:ss'
    if (type === 'DATEA' || dateTime.test(type)) {
      // GaussDB A-mode DATE is a date with a clock and may include the era.
      const stamp = type === 'DATEA' ? text.replace(/ AD$/i, '') : text
      if (!validDate(stamp.slice(0, 10)) ||
          (stamp.length > 10 && (!/[ T]/.test(stamp[10]) || !localTime.test(stamp.slice(11)))))
        return '请填写有效日期时间 YYYY-MM-DD HH:mm:ss'
      return timePrecision(engine, column, type, stamp)
    }
  }
  if (type === 'BINARY' && !/^0x(?:[\da-f]{2})*$/i.test(text)) return '需要 0x 开头的偶数位十六进制字节'
  if (integral.test(type) && !/^[+-]?\d+$/.test(text)) return '请输入整数'
  if ((type.startsWith('UINT') || type.endsWith('UNSIGNED')) && text.startsWith('-')) return '请填写非负整数'
  if (decimal.test(type) && !/^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$/.test(text)) return '请输入有效数值'
  if (bool.test(type) && !/^(?:0|1|true|false|t|f|yes|no)$/i.test(text)) return '请输入布尔值'
  if (type === 'DATE' && engine !== 'sqlite' && !/^\d{4}-\d\d-\d\d$/.test(text)) return '日期格式为 YYYY-MM-DD'
  if (dateTime.test(type) && engine !== 'sqlite' && !/^\d{4}-\d\d-\d\d(?:[ T]\d\d:\d\d:\d\d(?:\.\d{1,9})?)?$/.test(text))
    return '时间戳格式为 YYYY-MM-DD HH:mm:ss'
  if (/^JSONB?$/.test(type)) {
    try { JSON.parse(text) } catch { return '无效的 JSON' }
  }
  return ''
}

function compareOriginal(engine: string, column: Column, bind: (type: string) => string) {
  const key = quote(engine, column.name)
  const type = paramType(column, engine)
  if (engine === 'dm' && ([2004, 2005].includes(column.jdbcType) || /^(BLOB|CLOB)$/.test(baseType(column))))
    return `DBMS_LOB.COMPARE(${key}, ${bind(type)}) = 0`
  if (['postgresql', 'opengauss', 'opengauss-b'].includes(dialect(engine).language) && (type === 'JSON' || column.jdbcType === 2002))
    return `CAST(${key} AS TEXT) = ${bind('VARCHAR')}`
  if (mysql.has(engine) && /^(VAR)?CHAR|TEXT|ENUM|SET|JSON/.test(type))
    return `CAST(${key} AS BINARY) = CAST(${bind('VARCHAR')} AS BINARY)`
  if (engine === 'sqlserver' && /^(N?TEXT|XML)$/.test(type))
    return `CONVERT(NVARCHAR(MAX), ${key}) = ${bind('VARCHAR')}`
  if (engine === 'sqlserver' && baseType(column) === 'IMAGE')
    return `CONVERT(VARBINARY(MAX), ${key}) = ${bind(type)}`
  return key + ' = ' + bind(type)
}

export function deleteRowsPlan(edit: RowEdit, rows: number[]) {
  const { engine, table, columns, result } = edit
  if (edit.mode !== 'delete' || !baseTable(table)) throw new Error('仅允许删除基础表的记录')
  if (rows.length < 2 || rows.length > 1000) throw new Error('批量删除仅支持当前页的 2 至 1000 条记录')
  if (columns.length !== result.columns.length) throw new Error('结果列与表结构不一致，请先刷新表数据')
  const keys = columns.flatMap((column, i) => column.primaryKey ? [i] : [])
  const seen = new Set<string>()
  const identities: { row: number, values: Cell[] }[] = []
  const originals = rows.map(row => {
    const reason = editBlock(engine, columns, result, row)
    if (reason) throw new Error(`第 ${row + 1} 行 · ${reason}`)
    const values = valuesFor(columns, result, row)!
    const key = keys.map(i => values[i])
    const encoded = JSON.stringify(key)
    if (seen.has(encoded)) throw new Error('选区存在重复主键，请刷新表数据后重新选择')
    seen.add(encoded)
    identities.push({ row, values: key })
    return values
  })
  const batch: Cell[][] = rows.map(() => [])
  const paramTypes: string[] = []
  const predicates = columns.map((column, i) => {
    const isNull = quote(engine, column.name) + ' IS NULL'
    if (originals.every(values => values[i] === null)) return isNull
    const equal = compareOriginal(engine, column, type => {
      paramTypes.push(type)
      originals.forEach((values, j) => batch[j].push(values[i]))
      return '?'
    })
    if (originals.every(values => values[i] !== null)) return equal
    // A separate integer flag avoids an untyped "? IS NULL" on PostgreSQL.
    // Keep a single statement shape across different null patterns.
    paramTypes.push('INTEGER')
    originals.forEach((values, j) => batch[j].push(values[i] === null ? '1' : '0'))
    return `(${equal} OR (${isNull} AND ? = 1))`
  })
  const request: Request = {
    action: 'deleteRows', table: table.name, catalog: table.catalog, schema: table.schema,
    sql: `DELETE FROM ${qualified(engine, table, true)} WHERE ${predicates.join(' AND ')}`, batch, paramTypes,
  }
  if (paramTypes.length > 4096 || paramTypes.length * rows.length > 100000 ||
      new TextEncoder().encode(JSON.stringify(request)).length > 2800 * 1024)
    throw new Error('选区超过单次删除上限，请减少选择的行数')
  return { request, identities, keys: keys.map(i => columns[i].name) }
}

export function editRequest(edit: RowEdit, fields: GridField[]): Request {
  const { engine, mode, table, columns, result, row } = edit
  const name = qualified(engine, table)
  const inserting = mode === 'insert' || mode === 'duplicate'
  if (result.readOnly) throw new Error('当前连接只读')
  if (!baseTable(table)) throw new Error('仅允许编辑基础表')
  if (!columns.length || columns.length !== fields.length || fields.some((field, i) => field.column.name !== columns[i].name))
    throw new Error('表结构已发生变化，请刷新后重试')
  const originals = mode === 'insert' ? undefined : valuesFor(columns, result, row)
  if (!inserting) {
    const reason = editBlock(engine, columns, result, row)
    if (reason) throw new Error(reason)
  }
  if (mode === 'duplicate' && (!originals || result.truncated)) throw new Error('无法复制不完整的原始数据')
  const params: Cell[] = []
  const paramTypes: string[] = []
  function bind(column: Column, value: Cell, type = paramType(column, engine)) {
    params.push(value)
    paramTypes.push(type)
    return '?'
  }
  const names: string[] = []
  const values: string[] = []
  if (mode !== 'delete') {
    for (let i = 0; i < fields.length; i++) {
      const field = fields[i]
      const column = columns[i]
      if (locked(engine, mode, column)) continue
      if (inserting && field.kind === 'default') continue
      if (mode === 'update' && !fieldChanged(field)) continue
      if (mode === 'update' && field.kind === 'default' && engine === 'sqlite') throw new Error('SQLite 不支持 UPDATE SET DEFAULT')
      const reason = validateField(engine, field)
      if (reason) throw new Error(column.name + ' · ' + reason)
      names.push(quote(engine, column.name))
      values.push(field.kind === 'default' ? 'DEFAULT' : bind(column, field.kind === 'null' ? null : field.text))
    }
    if (mode === 'duplicate' && columns.some(c => c.primaryKey) && !fields.some(f => f.column.primaryKey && fieldChanged(f)))
      throw new Error('复制行时至少需要更改一个主键字段')
  }

  let sql = ''
  if (inserting) {
    if (names.length) sql = `INSERT INTO ${name} (${names.join(', ')}) VALUES (${values.join(', ')})`
    else if (mysql.has(engine)) sql = `INSERT INTO ${name} () VALUES ()`
    else if (analytical.has(engine)) throw new Error('请至少填写一个字段')
    else if (dialect(engine).language === 'plsql') {
      const field = columns.find(c => !generated(engine, c))
      if (!field) throw new Error('没有可写字段')
      sql = `INSERT INTO ${name} (${quote(engine, field.name)}) VALUES (DEFAULT)`
    } else sql = `INSERT INTO ${name} DEFAULT VALUES`
  } else {
    if (mode === 'update' && !names.length) throw new Error('未修改任何字段')
    const set = names.map((key, i) => key + ' = ' + values[i]).join(', ')
    const verb = mode === 'delete' ? `DELETE FROM ${name}` : `UPDATE ${name} SET ${set}`
    // Compare the complete original row, not just the key. Concurrent changes
    // result in zero affected rows instead of overwriting a newer value.
    const predicates = columns.map((column, i) => {
      const old = originals![i]
      if (old === null) return quote(engine, column.name) + ' IS NULL'
      return compareOriginal(engine, column, type => bind(column, old, type))
    })
    sql = `${verb} WHERE ${predicates.join(' AND ')}`
  }
  if (params.length > 4096) throw new Error('单次编辑参数超过 4096 个')
  const request: Request = inserting && (engine === 'doris' || engine === 'hive') ? { action: 'batch', sql, batch: [params], paramTypes }
    : { action: 'query', sql, params, paramTypes }
  if (new TextEncoder().encode(JSON.stringify(request)).length > 2800 * 1024) throw new Error('数据超过单次请求上限')
  return request
}

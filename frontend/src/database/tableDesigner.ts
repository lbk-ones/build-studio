import type { qualified, quote } from './dialect'
import type { Column, DBObject, Response } from './api'

// All identifiers are rendered with the editor's dialect rules. The designer
// accepts typed literals and a small set of expressions, never free-form SQL.
type Identifiers = { quote: typeof quote; qualified: typeof qualified }
export type Target = { engine: string; catalog: string; schema: string }
export type DefaultMode = 'none' | 'literal' | 'null' | 'now' | 'today' | 'identity'
export const defaultLabels: Record<DefaultMode, string> = {
  none: '无', literal: '固定值', null: 'NULL', now: '当前时间', today: '当前日期', identity: '自增',
}
export type Field = {
  id: number
  name: string
  type: string
  size: string
  scale: string
  nullable: boolean
  key: boolean
  mode: DefaultMode
  value: string
}
export type Design = {
  name: string
  fields: Field[]
  model: 'primary' | 'duplicate'
  bucketKey: number
  buckets: string
  replicas: string
  monthKey: number
  storage: 'ORC' | 'PARQUET' | 'TEXTFILE'
  partition: number
}
export type DesignResult = { sql: string; issue: string; fieldId?: number }

const mysql = 'BIGINT INT SMALLINT TINYINT DECIMAL DOUBLE FLOAT VARCHAR CHAR TEXT LONGTEXT DATE DATETIME TIMESTAMP TIME BOOLEAN JSON BLOB'
const pg = 'BIGINT INTEGER SMALLINT NUMERIC DOUBLE_PRECISION REAL VARCHAR CHAR TEXT BOOLEAN DATE TIMESTAMP TIME BYTEA'
const postgresql = pg + ' UUID JSON JSONB TIMESTAMPTZ TIMETZ INET CIDR TEXT[] INTEGER[] BIGINT[] UUID[]'
const olap = 'BIGINT INT SMALLINT TINYINT LARGEINT DECIMAL DOUBLE FLOAT VARCHAR CHAR STRING DATE DATETIME BOOLEAN JSON'
const types: Record<string, string> = {
  mysql, mariadb: mysql, tidb: mysql, oceanbase: mysql,
  doris: olap, starrocks: olap,
  opengauss: pg, 'opengauss-b': pg + ' DATETIME JSON JSONB', kingbase: pg, vastbase: pg,
  gaussdb: pg + ' JSON JSONB', 'gaussdb-b': pg + ' JSON JSONB',
  postgres: postgresql, postgresql,
  hive: 'BIGINT INT SMALLINT TINYINT DECIMAL DOUBLE FLOAT STRING VARCHAR CHAR DATE TIMESTAMP BOOLEAN BINARY',
  iris: 'BIGINT INTEGER SMALLINT TINYINT NUMERIC DOUBLE_PRECISION REAL VARCHAR CHAR DATE TIME TIMESTAMP BIT VARBINARY',
  clickhouse: 'UInt64 UInt32 UInt16 UInt8 Int64 Int32 Int16 Int8 Float32 Float64 Decimal String Bool Date DateTime UUID',
  oracle: 'NUMBER INTEGER BINARY_FLOAT BINARY_DOUBLE VARCHAR2 NVARCHAR2 CHAR DATE TIMESTAMP CLOB BLOB RAW',
  dm: 'BIGINT INT INTEGER SMALLINT DECIMAL DOUBLE VARCHAR VARCHAR2 CHAR BIT DATE TIME DATETIME TIMESTAMP CLOB BLOB',
  db2: 'BIGINT INTEGER SMALLINT DECIMAL DOUBLE REAL VARCHAR CHAR DATE TIMESTAMP TIME CLOB BLOB',
  h2: 'BIGINT INTEGER SMALLINT DECIMAL DOUBLE REAL VARCHAR CHAR BOOLEAN DATE TIME TIMESTAMP UUID CLOB BLOB',
  sqlserver: 'BIGINT INT SMALLINT TINYINT DECIMAL FLOAT REAL NVARCHAR VARCHAR CHAR NCHAR BIT DATE DATETIME2 TIME UNIQUEIDENTIFIER VARBINARY',
  sqlite: 'INTEGER TEXT REAL NUMERIC BLOB',
  gbase: 'BIGINT INTEGER SMALLINT DECIMAL FLOAT VARCHAR CHAR DATE DATETIME_YEAR_TO_SECOND TEXT BYTE',
  shenzhou: 'BIGINT INTEGER SMALLINT DECIMAL REAL VARCHAR CHAR DATE TIMESTAMP TIME BLOB CLOB',
}
const generic = 'INTEGER BIGINT SMALLINT DECIMAL VARCHAR CHAR DATE TIMESTAMP'
const typeLists = new Map([...Object.values(types), generic].map(list =>
  [list, list.split(' ').map(s => s.replaceAll('_', ' '))]))
export function fieldTypes(engine: string): readonly string[] {
  return typeLists.get(Object.hasOwn(types, engine) ? types[engine] : generic)!
}
export function isOlap(engine: string) { return engine === 'doris' || engine === 'starrocks' }
export function isDolphin(engine: string) { return engine === 'opengauss-b' || engine === 'gaussdb-b' }

export function templateNote(engine: string) {
  if (!Object.hasOwn(types, engine)) return '通用 SQL 模板，请按数据库语法核对类型和约束。'
  if (engine === 'oceanbase') return 'MySQL 租户模板，请核对当前租户的兼容模式。'
  if (engine === 'hive') return 'Hive 表默认允许空值。主键不保证唯一，不生成主键和默认值约束。'
  if (isDolphin(engine)) return 'B 兼容模式使用反引号限定模式名、表名和列名。自增列使用 AUTO_INCREMENT。'
  if (engine === 'dm') return '达梦自增列使用 IDENTITY(1,1)，支持 INT、INTEGER 和 BIGINT。'
  if (engine === 'iris') return '使用当前 IRIS 命名空间中的 SQL 模式。IDENTITY 由服务器生成。'
  if (['gbase', 'shenzhou', 'kingbase', 'vastbase'].includes(engine))
    return '方言模板，请按实例版本和兼容模式核对字段类型、默认值及约束。'
  return ''
}

const integer = /^(?:TINYINT|SMALLINT|BIGINT|INT|INTEGER|U?Int(?:8|16|32|64)|LARGEINT)$/
const decimal = /^(?:DECIMAL|NUMERIC|NUMBER|Decimal)$/
const floating = /^(?:BINARY_)?(?:REAL|DOUBLE(?: PRECISION)?|FLOAT|Float32|Float64)$/
const boolean = /^(?:BOOLEAN|Bool|BIT)$/
const datetime = /^(?:TIMESTAMP|TIMESTAMPTZ|DATETIME2?|DATETIME YEAR TO SECOND|DateTime)$/
const large = /^(?:BLOB|CLOB|LONGTEXT|TEXT|BYTEA|BYTE|JSONB?|VARBINARY|RAW)$/

// Use conservative portable bounds within a dialect. Server limits such as
// total row width, encoded key bytes and character set still apply.
export function dimensions(engine: string, type: string) {
  if (decimal.test(type)) {
    const wide = ['mysql', 'mariadb', 'tidb', 'oceanbase'].includes(engine)
    const max = wide ? 65 : engine === 'db2' ? 31 : engine === 'gbase' ? 32 : engine === 'clickhouse' ? 76 : 38
    return { max, scaleMax: wide ? 30 : max }
  }
  let max = 0
  if (type === 'VARCHAR') {
    max = engine === 'gbase' ? 255 : engine === 'db2' ? 32672 : engine === 'sqlserver' ? 8000 : 65535
  } else if (type === 'VARCHAR2' || type === 'NVARCHAR') max = 4000
  else if (type === 'NVARCHAR2' || type === 'RAW') max = 2000
  else if (type === 'CHAR' || type === 'NCHAR') max = engine === 'db2' ? 254 : 255
  else if (type === 'VARBINARY') max = 8000
  return { max, scaleMax: 0 }
}

export function keyAllowed(engine: string, type: string) {
  if (engine === 'hive') return false
  if (isOlap(engine)) return integer.test(type) || /^(?:VARCHAR|CHAR|DATETIME|DATE)$/.test(type)
  if (engine === 'sqlite') return true
  if (engine === 'postgresql' || engine === 'postgres') return type !== 'JSON'
  return !large.test(type) && !floating.test(type)
}

export function setFieldType(engine: string, field: Field, type: string) {
  const { max, scaleMax } = dimensions(engine, type)
  field.type = type
  field.size = scaleMax ? (type === 'NUMBER' ? '19' : '18') : max ? (/^N?CHAR$/.test(type) ? '1' : '128') : ''
  field.scale = scaleMax ? (type === 'NUMBER' ? '0' : '2') : ''
  if (!keyAllowed(engine, type)) field.key = false
  field.mode = 'none'
  field.value = ''
}

export function newField(engine: string, id: number, primary = false): Field {
  const options = fieldTypes(engine)
  const field: Field = {
    id, name: primary ? 'id' : '', type: '', size: '', scale: '',
    key: primary && engine !== 'hive', nullable: !primary || engine === 'hive', mode: 'none', value: '',
  }
  setFieldType(engine, field, primary ? options[0] :
    options.find(t => ['VARCHAR', 'VARCHAR2', 'NVARCHAR', 'String', 'STRING'].includes(t)) ?? options[1])
  return field
}

export function newDesign(engine: string): Design {
  return {
    name: '', fields: [newField(engine, 1, true)], model: 'primary', bucketKey: 0,
    buckets: '8', replicas: '', monthKey: 0, storage: 'ORC', partition: 0,
  }
}

export function defaultModes(engine: string, field: Field): DefaultMode[] {
  const { type, key, nullable } = field
  const options: DefaultMode[] = ['none']
  if (engine === 'hive') return options
  const pgLiteral = (engine === 'postgresql' || engine === 'postgres') && /^(TEXT|JSONB?)$/.test(type)
  if (large.test(type) && !pgLiteral && !(engine === 'sqlite' && type === 'TEXT')) return options
  options.push('literal')
  if (!key && nullable) options.push('null')
  if (datetime.test(type)) options.push('now')
  if ((type === 'Date' || type === 'DATE') &&
      ['sqlite', 'h2', 'postgres', 'postgresql', 'opengauss', 'opengauss-b', 'gaussdb', 'gaussdb-b', 'kingbase', 'vastbase', 'clickhouse', 'db2', 'doris', 'dm'].includes(engine))
    options.push('today')
  if (key && (
    (integer.test(type) && ['mysql', 'mariadb', 'tidb', 'oceanbase', 'opengauss-b', 'gaussdb', 'gaussdb-b', 'sqlite', 'h2', 'sqlserver', 'db2', 'postgresql', 'postgres', 'iris'].includes(engine)) ||
    (engine === 'dm' && /^(?:INT|INTEGER|BIGINT)$/.test(type)) ||
    (engine === 'oracle' && type === 'NUMBER' && field.scale === '0')
  )) options.push('identity')
  return options
}

export function canPartitionByMonth(field: Field) {
  return !field.nullable && (field.type === 'Date' || field.type === 'DateTime')
}

function isWhole(value: string, min: number, max: number) {
  return /^\d+$/.test(value) && Number.isSafeInteger(Number(value)) && +value >= min && +value <= max
}

function invalidIdentifier(name: string) {
  return !name.trim() || name.trim() !== name || /[\u0000-\u001f\u007f\\]/u.test(name)
}

function maxNameSize(engine: string) {
  if (['mysql', 'mariadb', 'tidb', 'oceanbase'].includes(engine)) return 64
  if (engine === 'sqlserver') return 128
  return 0
}

function identifierIssue(engine: string, name: string) {
  if (isDolphin(engine) && name.includes('`')) return 'B 兼容模式下名称不能包含反引号'
  if (invalidIdentifier(name)) return '名称不能留空，不能含首尾空白、换行或反斜杠'
  const max = maxNameSize(engine)
  if (max && Array.from(name).length > max) return `名称不能超过 ${max} 个字符`
  if (['postgres', 'postgresql', 'opengauss', 'opengauss-b', 'gaussdb', 'gaussdb-b', 'vastbase'].includes(engine) &&
      new TextEncoder().encode(name).length > 63) return '名称的 UTF-8 长度不能超过 63 字节'
  return ''
}

function literal(engine: string, field: Field): string {
  const { type, value } = field
  if (/[\u0000-\u001f\u007f\\]/u.test(value)) throw new Error('默认值不能含控制字符或反斜杠')
  if (integer.test(type)) {
    if (!/^-?\d+$/.test(value)) throw new Error('请填写整数默认值')
    const unsigned = type.startsWith('U') || (engine === 'sqlserver' && type === 'TINYINT')
    const bits = type === 'LARGEINT' ? 128 : type === 'BIGINT' ? 64 : type === 'SMALLINT' ? 16 :
      type === 'TINYINT' ? 8 : type === 'INTEGER' && engine === 'sqlite' ? 64 : Number(type.match(/\d+$/)?.[0] ?? 32)
    const edge = 1n << BigInt(unsigned ? bits : bits - 1)
    if (BigInt(value) < (unsigned ? 0n : -edge) || BigInt(value) >= edge) throw new Error('默认值超出整数范围')
    return isOlap(engine) ? `'${value}'` : value
  }
  if (decimal.test(type) || floating.test(type)) {
    if (!/^-?\d+(?:\.\d+)?$/.test(value)) throw new Error('请填写有效数值')
    if (decimal.test(type)) {
      const [whole, fraction = ''] = value.replace(/^-/, '').split('.')
      if (fraction.length > +field.scale || whole.replace(/^0+/, '').length > +field.size - +field.scale)
        throw new Error('默认值超出设置的精度或小数位数')
    }
    return isOlap(engine) ? `'${value}'` : value
  }
  if (boolean.test(type)) {
    if (!/^(?:true|false|0|1)$/i.test(value)) throw new Error('布尔默认值请填写 true、false、1 或 0')
    const yes = /^(?:true|1)$/i.test(value)
    if (type === 'BIT') return yes ? '1' : '0'
    if (isOlap(engine)) return yes ? "'1'" : "'0'"
    return yes ? 'TRUE' : 'FALSE'
  }
  if (/^(?:UUID|UNIQUEIDENTIFIER)$/.test(type) && !/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(value))
    throw new Error('默认值不是有效的 UUID')
  if (/^JSONB?$/.test(type)) {
    try { JSON.parse(value) } catch { throw new Error('默认值不是有效的 JSON') }
  }
  if (type === 'TIMETZ' || type === 'TIMESTAMPTZ') {
    const time = type === 'TIMETZ' ? value : value.slice(11)
    if (!/^([01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,6})?(?:[+-](?:0\d|1[0-5]):[0-5]\d|Z)$/.test(time))
      throw new Error('请填写带时区的时间，例如 12:00:00+08:00')
  }
  if (type === 'DATE' || type === 'Date' || datetime.test(type)) {
    const date = value.slice(0, 10)
    if (!/^\d{4}-\d{2}-\d{2}$/.test(date) || !Number.isFinite(Date.parse(date)) ||
        new Date(date).toISOString().slice(0, 10) !== date) throw new Error('请填写有效日期 YYYY-MM-DD')
    if (type === 'TIMESTAMPTZ' ? !/^[ T]$/.test(value[10] || '') :
        datetime.test(type) ? !/^ ([01]\d|2[0-3]):[0-5]\d:[0-5]\d$/.test(value.slice(10)) : value.length !== 10)
      throw new Error(datetime.test(type) ? '时间格式为 YYYY-MM-DD HH:mm:ss' : '日期格式为 YYYY-MM-DD')
    if (engine === 'oracle') return `${type} '${value}'`
  }
  if (type === 'TIME' && !/^([01]\d|2[0-3]):[0-5]\d:[0-5]\d$/.test(value)) throw new Error('时间格式为 HH:mm:ss')
  if (field.size && Array.from(value).length > +field.size) throw new Error('默认值长度超过字段长度')
  const prefix = engine === 'sqlserver' && /^N/.test(type) ? 'N' : ''
  return prefix + "'" + value.replaceAll("'", "''") + "'"
}

function defaultSQL(engine: string, field: Field) {
  switch (field.mode) {
    case 'none': return ''
    case 'literal': return ' DEFAULT ' + literal(engine, field)
    case 'null': return ' DEFAULT NULL'
    case 'now': return ' DEFAULT ' + (engine === 'clickhouse' ? 'now()' : engine === 'db2' ? 'CURRENT TIMESTAMP' :
      engine === 'oracle' ? 'SYSTIMESTAMP' : engine === 'gbase' ? 'CURRENT YEAR TO SECOND' : 'CURRENT_TIMESTAMP')
    case 'today': return ' DEFAULT ' + (engine === 'clickhouse' ? 'today()' : engine === 'db2' ? 'CURRENT DATE' : 'CURRENT_DATE')
    case 'identity':
      if (engine === 'sqlite') return ' PRIMARY KEY AUTOINCREMENT'
      if (engine === 'sqlserver' || engine === 'dm') return ' IDENTITY(1,1)'
      if (engine === 'iris') return ' IDENTITY'
      if (['mysql', 'mariadb', 'tidb', 'oceanbase', 'opengauss-b', 'gaussdb-b'].includes(engine)) return ' AUTO_INCREMENT'
      return ' GENERATED BY DEFAULT AS IDENTITY'
  }
}

// CREATE and ALTER must validate and render identical types, literals and
// dimensions. Some drivers require a different order for ADD constraints.
function columnDefinition(engine: string, field: Field, ids: Identifiers, adding = false): DesignResult {
  const { type, key, size, scale, mode } = field
  const fail = (issue: string) => ({ sql: '', issue })
  if (!fieldTypes(engine).includes(type)) return fail('请从字段类型列表中选择')
  if (engine === 'hive' && !field.nullable) return fail('此 Hive 模板不生成非空约束')
  if (key && !keyAllowed(engine, type)) return fail('该类型不能用作键列')
  const { max, scaleMax } = dimensions(engine, type)
  if (max && !isWhole(size, 1, max)) return fail(`${scaleMax ? '精度' : '长度'}应在 1 到 ${max} 之间`)
  if (scaleMax && !isWhole(scale, 0, Math.min(+size, scaleMax)))
    return fail(`小数位应在 0 到 ${Math.min(+size, scaleMax)} 之间`)
  let sqlType = type
  if (max) sqlType += `(${+size}${scaleMax ? ', ' + Number(scale) : ''})`
  if (!defaultModes(engine, field).includes(mode)) return fail('默认值方式与字段类型或约束不匹配')
  let defaults: string
  try { defaults = defaultSQL(engine, field) }
  catch (error) { return fail((error as Error).message) }
  const nullable = !key && field.nullable
  const name = ids.quote(engine, field.name)
  if (engine === 'clickhouse') {
    if (nullable) sqlType = `Nullable(${sqlType})`
    return { sql: name + ' ' + sqlType + defaults, issue: '' }
  }
  const olap = isOlap(engine)
  const explicitNull = olap || engine === 'sqlserver' ||
    (type === 'TIMESTAMP' && ['mysql', 'mariadb', 'tidb', 'oceanbase'].includes(engine))
  const constraint = nullable ? (explicitNull ? ' NULL' : '') : ' NOT NULL'
  if (adding && engine === 'db2' && defaults) defaults = ' WITH' + defaults
  const constraintFirst = olap || ['mysql', 'mariadb', 'tidb', 'oceanbase', 'opengauss-b', 'gaussdb-b'].includes(engine) ||
    (adding && (engine === 'db2' || engine === 'sqlserver'))
  const suffix = constraintFirst ? constraint + defaults : defaults + constraint
  return { sql: name + ' ' + sqlType + suffix, issue: '' }
}

// An invalid design never returns partially executable SQL. The component may
// render a separate sample while the table name is still empty.
export function buildTableDDL(target: Target, design: Design, ids: Identifiers): DesignResult {
  const engine = target.engine.toLowerCase()
  const { fields, model } = design
  const fail = (issue: string, fieldId?: number) => ({ issue, fieldId, sql: '' })
  const tableIssue = identifierIssue(engine, design.name)
  if (tableIssue) return fail('表名 · ' + tableIssue)
  if (isDolphin(engine) && target.schema.includes('`')) return fail('B 兼容模式下模式名不能包含反引号')
  if ([target.catalog, target.schema].some(value => value && /[\u0000-\u001f\u007f\\]/u.test(value)))
    return fail('当前库或模式名称含特殊字符，请在查询编辑器中手动核对')
  if (!fields.length) return fail('请至少添加一个字段')
  const seen = new Set<string>()
  const definitions: string[] = []
  const keyFields = fields.filter(f => f.key)
  const ident = (f: Field) => ids.quote(engine, f.name)
  const olap = isOlap(engine)
  let identity = false
  for (const [index, field] of fields.entries()) {
    const { name, key, mode } = field
    const problem = (message: string) => fail(`第 ${index + 1} 列 · ${message}`, field.id)
    const badName = identifierIssue(engine, name)
    if (badName) return problem(badName)
    const folded = name.normalize('NFC').toLowerCase()
    if (seen.has(folded)) return problem('字段名称重复')
    seen.add(folded)
    if (key && olap && index >= keyFields.length) return problem('键列须排在表的最前面，请上移该字段')
    const definition = columnDefinition(engine, field, ids)
    if (definition.issue) return problem(definition.issue)
    if (mode === 'identity') {
      if (identity) return problem('仅允许一个自增字段')
      if (keyFields[0] !== field) return problem('自增字段须为主键的第一列')
      if (engine === 'sqlite' && keyFields.length !== 1) return problem('SQLite 自增列不能使用组合主键')
      identity = true
    }
    definitions.push(definition.sql)
  }

  const keys = keyFields.map(ident).join(', ')
  let storage = ''
  if (olap) {
    if (!keys) return fail('请选择至少一个键列，用于排序和分桶')
    if (!isWhole(design.buckets, 1, 1024)) return fail('请填写 1 到 1024 之间的分桶数')
    if (design.replicas && !isWhole(design.replicas, 1, 32767)) return fail('副本数应为 1 到 32767 之间的整数')
    if (!['primary', 'duplicate'].includes(model)) return fail('请选择受支持的表模型')
    const modelSQL = model === 'duplicate' ? 'DUPLICATE' : engine === 'doris' ? 'UNIQUE' : 'PRIMARY'
    const hash = design.bucketKey ? keyFields.find(f => f.id === design.bucketKey) : keyFields[0]
    if (!hash) return fail('请选择有效的分桶键')
    storage = `\nENGINE = OLAP\n${modelSQL} KEY (${keys})\nDISTRIBUTED BY HASH (${ident(hash)}) BUCKETS ${+design.buckets}`
    if (design.replicas) storage += `\nPROPERTIES ("replication_num" = "${+design.replicas}")`
  } else if (engine === 'hive') {
    if (!['ORC', 'PARQUET', 'TEXTFILE'].includes(design.storage)) return fail('请选择有效的 Hive 存储格式')
    if (design.partition) {
      const index = fields.findIndex(f => f.id === design.partition)
      if (index < 0 || fields[index].type === 'BINARY') return fail('请选择有效的 Hive 分区列')
      if (fields.length < 2) return fail('分区列之外至少还需要一个数据列')
      storage = '\nPARTITIONED BY (' + definitions.splice(index, 1)[0] + ')'
    }
    storage += '\nSTORED AS ' + design.storage
  } else if (engine === 'clickhouse') {
    storage = '\nENGINE = MergeTree()'
    if (design.monthKey) {
      const month = fields.find(f => f.id === design.monthKey)
      if (!month || !canPartitionByMonth(month)) return fail('按月分区须选择非空的 Date 或 DateTime 字段')
      storage += `\nPARTITION BY toYYYYMM(${ident(month)})`
    }
    storage += '\nORDER BY ' + (keys ? `(${keys})` : 'tuple()')
  } else if (keys && !(engine === 'sqlite' && identity)) {
    definitions.push(`PRIMARY KEY (${keys})`)
  }
  const table = ids.qualified(engine, { catalog: target.catalog, schema: target.schema, name: design.name })
  return { sql: `CREATE TABLE ${table} (\n  ${definitions.join(',\n  ')}\n)${storage};`, issue: '' }
}

export type ChangeTarget = {
  engine: string
  version?: string
  table: DBObject
  description?: Response
  ddl?: Response
  readOnly: boolean
  busy: boolean
  error?: string
}
export type ChangeKind = 'add' | 'index' | 'rename'
export type TableChange = {
  kind: ChangeKind
  field: Field
  index: { name: string; unique: boolean; columns: string[] }
  rename: { from: string; to: string }
}

const relational = new Set([
  'mysql', 'mariadb', 'tidb', 'oceanbase', 'sqlite', 'h2', 'db2', 'oracle', 'sqlserver',
  'opengauss', 'opengauss-b', 'postgresql', 'postgres', 'kingbase', 'gaussdb', 'gaussdb-b', 'dm', 'iris',
])
const renameColumn = new Set(['db2', 'h2', 'oracle', 'opengauss', 'opengauss-b', 'gaussdb', 'gaussdb-b', 'postgresql', 'postgres', 'dm'])
const fold = (s: string) => s.normalize('NFC').toLowerCase()

export function newChange(engine: string, selected: string[] = []): TableChange {
  return {
    kind: 'add', field: newField(engine, 1),
    index: { name: '', unique: false, columns: [...selected] },
    rename: { from: selected.length === 1 ? selected[0] : '', to: '' },
  }
}

export function changeIssue(target: ChangeTarget) {
  const { table, description: meta, engine, ddl } = target
  if (target.readOnly || meta?.readOnly) return '当前连接为只读模式'
  if (target.busy) return '请等待当前操作完成'
  if (!/^(?:BASE )?TABLE$/i.test(table.type)) return '仅支持普通表，不能变更视图或系统对象'
  if (!relational.has(engine) && !isOlap(engine) && engine !== 'clickhouse' && engine !== 'hive')
    return '当前方言尚未验证结构变更语法，请在查询编辑器中编写 DDL'
  if (target.error || !meta?.columns?.length || meta.error || meta.more || meta.truncated)
    return '请先在列页签刷新完整的表结构'
  if (isDolphin(engine) && [table.schema, table.name, ...meta.columns.map(c => c.name)].some(s => s?.includes('`')))
    return 'B 兼容模式下名称不能包含反引号'
  if (invalidIdentifier(table.name) || [table.schema, table.catalog].some(s => s && invalidIdentifier(s)))
    return '目标表或命名空间含特殊字符，请手动核对'
  if (meta.columns.some(c => !c.name || invalidIdentifier(c.name) || !c.type?.trim()) ||
      new Set(meta.columns.map(c => c.name)).size !== meta.columns.length)
    return '列名或类型信息不完整，请刷新表结构'
  // The worker only marks OLAP columns as primary for unique/primary models.
  // Aggregate tables also require an aggregation function for value columns.
  if (isOlap(engine) && !meta.columns.some(c => c.primaryKey)) {
    if (!ddl?.nativeDdl || ddl.truncated || !ddl.ddl) return '请先查看原生 DDL，确认表的键模型'
    if (!/^\s*(?:DUPLICATE|PRIMARY|UNIQUE)\s+KEY\s*\(/im.test(ddl.ddl))
      return '聚合表或未知键模型需按表定义配置聚合方式，请手动编写 DDL'
  }
  return ''
}

function renameIssue(engine: string, version = '') {
  if (renameColumn.has(engine)) return ''
  if (engine === 'sqlserver') return 'SQL Server 需要使用 sp_rename 并核对依赖对象'
  const match = /^(\d+)\.(\d+)(?:\.(\d+))?/.exec(version.replace(/^5\.5\.5-(?=\d+\.\d+.*MariaDB)/i, ''))
  const atLeast = (major: number, minor: number, patch = 0) => {
    if (!match) return false
    if (+match[1] !== major) return +match[1] > major
    if (+match[2] !== minor) return +match[2] > minor
    return Number(match[3] || 0) >= patch
  }
  if (engine === 'mysql') return atLeast(8, 0) ? '' : '需要 MySQL 8.0 及以上版本'
  if (engine === 'mariadb') return atLeast(10, 5, 3) ? '' : '需要 MariaDB 10.5.3 及以上版本'
  if (engine === 'sqlite') return atLeast(3, 25) ? '' : '需要 SQLite 3.25 及以上版本'
  return '当前方言的字段重命名需核对版本、列定义和依赖关系'
}

export function operationIssue(target: ChangeTarget, kind: ChangeKind) {
  const { description, engine } = target
  if (kind === 'add') return ''
  if (kind === 'index') {
    if (!relational.has(engine)) return '当前引擎使用专用索引，不支持此类普通或唯一索引'
    if (!description?.indexes || description.message?.includes('索引') ||
        description.indexes.some(i => !i.name?.trim() || !i.columns?.length))
      return '未获取完整索引信息，请查看原生 DDL'
    return ''
  }
  if (kind !== 'rename') return '未知的结构变更操作'
  if (description?.message) return '驱动未提供完整约束信息，请在原生 DDL 中核对字段依赖'
  return renameIssue(engine, target.version)
}

export function indexColumnIssue(engine: string, column: Column) {
  if (engine === 'sqlite') return ''
  const type = column.type.toUpperCase().split(/[ (]/)[0]
  if (['mysql', 'mariadb', 'tidb', 'oceanbase'].includes(engine) && /(?:TEXT|BLOB|JSON|GEOMETRY)$/.test(type))
    return '此列需要索引前缀、表达式或专用索引'
  if (engine === 'sqlserver' && (/^(?:N?TEXT|IMAGE|XML|GEOGRAPHY|GEOMETRY)$/.test(type) ||
      (/^(?:N?VARCHAR|VARBINARY)$/.test(type) && (column.size > 8000 || column.size === -1 || /\(MAX\)/i.test(column.type)))))
    return '此类型不能用作普通索引的键列'
  if (/^(?:BLOB|N?CLOB|LONG|XML|JSON)$/.test(type)) return '此类型需专用索引或表达式'
  return ''
}

export function addColumnModes(engine: string, field: Field) {
  return defaultModes(engine, field).filter(mode =>
    mode !== 'identity' && !(engine === 'sqlite' && (mode === 'now' || mode === 'today')))
}

export function buildChangeDDL(target: ChangeTarget, change: TableChange, ids: Identifiers): DesignResult {
  const { engine, table, description } = target
  const fail = (issue: string) => ({ sql: '', issue })
  const issue = changeIssue(target) || operationIssue(target, change.kind)
  if (issue || !description) return fail(issue || '缺少表结构')
  const columns = description.columns
  const existing = (name: string) => columns.some(c => fold(c.name) === fold(name))
  const columnIssue = (name: string) => identifierIssue(engine, name) || (existing(name) ? '字段名称已存在' : '')
  const quoteName = (name: string) => ids.quote(engine, name)
  const name = ids.qualified(engine, table)
  const alter = (body: string) => ({ issue: '', sql: `ALTER TABLE ${name} ${body};` })

  if (change.kind === 'add') {
    const field = change.field
    const bad = columnIssue(field.name)
    if (bad) return fail('新字段 · ' + bad)
    if (field.key || !addColumnModes(engine, field).includes(field.mode)) return fail('不支持此键或默认值方式')
    if (!field.nullable && (field.mode === 'none' || (engine === 'oracle' && field.mode === 'literal' && !field.value)))
      return fail('非空字段需提供有效默认值，以兼容已有数据')
    const definition = columnDefinition(engine, field, ids, true)
    if (definition.issue) return definition
    if (engine === 'oracle') return alter('ADD (' + definition.sql + ')')
    if (engine === 'hive') return alter('ADD COLUMNS (' + definition.sql + ')')
    return alter((engine === 'sqlserver' ? 'ADD ' : 'ADD COLUMN ') + definition.sql)
  }
  if (change.kind === 'rename') {
    const { from, to } = change.rename
    if (!columns.some(c => c.name === from)) return fail('请选择现有字段')
    const bad = columnIssue(to)
    if (bad) return fail('新字段名 · ' + bad)
    return alter(`RENAME COLUMN ${quoteName(from)} TO ${quoteName(to)}`)
  }

  const index = change.index
  const bad = identifierIssue(engine, index.name)
  if (bad) return fail('索引名 · ' + bad)
  if (description.indexes.some(i => fold(i.name) === fold(index.name))) return fail('该表已有同名索引')
  if (engine === 'sqlite' && /^sqlite_/i.test(index.name)) return fail('SQLite 保留 sqlite_ 前缀')
  if (!index.columns.length) return fail('请至少选择一个索引字段')
  if (new Set(index.columns).size !== index.columns.length) return fail('索引字段不能重复')
  const byName = new Map(columns.map(c => [c.name, c]))
  for (const key of index.columns) {
    const column = byName.get(key)
    if (!column) return fail('所选字段不存在，请重新选择')
    const problem = indexColumnIssue(engine, column)
    if (problem) return fail(key + ' · ' + problem)
  }
  // SQLite attaches the schema to the index only. PostgreSQL-family
  // databases derive the index schema from the qualified table.
  const qualifiedIndex = ['sqlite', 'oracle', 'db2', 'h2', 'dm'].includes(engine)
  const indexName = qualifiedIndex ? ids.qualified(engine, { ...table, name: index.name }) : quoteName(index.name)
  const on = engine === 'sqlite' ? quoteName(table.name) : name
  const keys = index.columns.map(quoteName).join(', ')
  return { issue: '', sql: `CREATE ${index.unique ? 'UNIQUE ' : ''}INDEX ${indexName} ON ${on} (${keys});` }
}

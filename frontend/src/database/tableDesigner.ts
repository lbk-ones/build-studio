import type { qualified, quote } from './dialect'
import type { Column, DBObject, Response } from './api'
import { olapIndexIssue, olapLayout, olapModifyColumn, olapTypeChoices, type OlapColumnEdit } from './olapAlter.ts'

// All identifiers are rendered with the editor's dialect rules. The designer
// accepts typed literals and a small set of expressions, never free-form SQL.
export type Identifiers = { quote: typeof quote; qualified: typeof qualified }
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
  duckdb: 'BIGINT INTEGER SMALLINT TINYINT DECIMAL DOUBLE REAL VARCHAR BOOLEAN DATE TIME TIMESTAMP UUID BLOB',
  trino: 'BIGINT INTEGER SMALLINT TINYINT DECIMAL DOUBLE REAL VARCHAR CHAR BOOLEAN DATE TIME TIMESTAMP',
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
  if (engine === 'trino') return 'Trino 的建表和非空约束支持取决于连接器。此模板不生成主键和默认值。'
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
  if (engine === 'hive' || engine === 'trino') return false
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
    key: primary && keyAllowed(engine, options[0]), nullable: !primary || !keyAllowed(engine, options[0]), mode: 'none', value: '',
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
  if (engine === 'hive' || engine === 'trino') return options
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
function sqlTypeOf(engine: string, field: Field): DesignResult {
  const { type, size, scale } = field
  const fail = (issue: string) => ({ sql: '', issue })
  if (!fieldTypes(engine).includes(type)) return fail('请从字段类型列表中选择')
  const { max, scaleMax } = dimensions(engine, type)
  if (max && !isWhole(size, 1, max)) return fail(`${scaleMax ? '精度' : '长度'}应在 1 到 ${max} 之间`)
  if (scaleMax && !isWhole(scale, 0, Math.min(+size, scaleMax)))
    return fail(`小数位应在 0 到 ${Math.min(+size, scaleMax)} 之间`)
  let sqlType = type
  if (max) sqlType += `(${+size}${scaleMax ? ', ' + Number(scale) : ''})`
  return { sql: sqlType, issue: '' }
}

function columnDefinition(engine: string, field: Field, ids: Identifiers, adding = false): DesignResult {
  const { type, key, mode } = field
  const fail = (issue: string) => ({ sql: '', issue })
  const validation = sqlTypeOf(engine, field)
  if (validation.issue) return validation
  let sqlType = validation.sql
  if (engine === 'hive' && !field.nullable) return fail('此 Hive 模板不生成非空约束')
  if (key && !keyAllowed(engine, type)) return fail('该类型不能用作键列')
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
  if (['duckdb', 'trino'].includes(engine) && (!target.catalog || !target.schema)) return fail('请先选择目录和模式')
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
  standardTemplate?: boolean
  version?: string
  table: DBObject
  description?: Response
  ddl?: Response
  readOnly: boolean
  busy: boolean
  error?: string
}
export type ChangeKind = 'add' | 'index' | 'rename' | 'tableName' | 'tableComment' | 'type' | 'nullable' | 'comment' | 'default' | 'drop'
export type TableChange = {
  kind: ChangeKind
  field: Field
  index: { name: string; unique: boolean; columns: string[] }
  rename: { from: string; to: string }
  tableName: string
  tableComment: string
  comment: string
  modify: Field
}

const relational = new Set([
  'mysql', 'mariadb', 'tidb', 'oceanbase', 'sqlite', 'h2', 'duckdb', 'db2', 'oracle', 'sqlserver',
  'opengauss', 'opengauss-b', 'postgresql', 'postgres', 'kingbase', 'gaussdb', 'gaussdb-b', 'dm', 'iris',
])
const renameColumn = new Set(['db2', 'h2', 'duckdb', 'oracle', 'opengauss', 'opengauss-b', 'gaussdb', 'gaussdb-b', 'postgresql', 'postgres', 'dm'])
const fold = (s: string) => s.normalize('NFC').toLowerCase()
const mysqlFamily = new Set(['mysql', 'mariadb', 'tidb', 'oceanbase'])
const pgFamily = new Set(['postgresql', 'postgres', 'opengauss', 'opengauss-b', 'gaussdb', 'gaussdb-b', 'kingbase'])

export function newChange(engine: string, selected: string[] = []): TableChange {
  return {
    kind: 'add', field: newField(engine, 1),
    index: { name: '', unique: false, columns: [...selected] },
    rename: { from: selected.length === 1 ? selected[0] : '', to: '' },
    tableName: '', tableComment: '', comment: '', modify: newField(engine, 2),
  }
}

export function needsStandardTemplate(engine: string) {
  return !relational.has(engine) && !isOlap(engine) && engine !== 'clickhouse' && engine !== 'hive'
}

// Both entry points can open before column metadata is fetched.
export function changeTargetIssue(target: ChangeTarget) {
  const { table, description: meta, engine } = target
  if (target.readOnly || meta?.readOnly || target.ddl?.readOnly) return '当前连接为只读模式'
  if (target.busy) return '请等待当前操作完成'
  if (!/^(?:BASE )?TABLE$/i.test(table.type)) return '仅支持普通表，不能变更视图或系统对象'
  if (needsStandardTemplate(engine) && !target.standardTemplate)
    return '当前方言尚未验证结构变更语法，请在查询编辑器中编写 DDL'
  return ''
}

export function changeIssue(target: ChangeTarget, olap = isOlap(target.engine) ? olapLayout(target) : undefined) {
  const { table, description: meta, engine } = target
  const blocked = changeTargetIssue(target)
  if (blocked) return blocked
  if (target.error || !meta?.columns?.length || meta.error || meta.more || meta.truncated)
    return '请先在列页签刷新完整的表结构'
  if (isDolphin(engine) && [table.schema, table.name, ...meta.columns.map(c => c.name)].some(s => s?.includes('`')))
    return 'B 兼容模式下名称不能包含反引号'
  if (invalidIdentifier(table.name) || [table.schema, table.catalog].some(s => s && invalidIdentifier(s)))
    return '目标表或命名空间含特殊字符，请手动核对'
  if (meta.columns.some(c => !c.name || invalidIdentifier(c.name) || !c.type?.trim()) ||
      new Set(meta.columns.map(c => c.name)).size !== meta.columns.length)
    return '列名或类型信息不完整，请刷新表结构'
  if (olap?.external) return '外部表需按实际存储引擎变更，请核对原生 DDL'
  return ''
}

function versionAtLeast(version = '', major: number, minor: number, patch = 0) {
  const match = /^(\d+)\.(\d+)(?:\.(\d+))?/.exec(version.replace(/^5\.5\.5-(?=\d+\.\d+.*MariaDB)/i, ''))
  if (!match) return false
  if (+match[1] !== major) return +match[1] > major
  if (+match[2] !== minor) return +match[2] > minor
  return Number(match[3] || 0) >= patch
}

function renameIssue(engine: string, version = '') {
  if (renameColumn.has(engine) || engine === 'sqlserver') return ''
  if (engine === 'mysql') return versionAtLeast(version, 8, 0) ? '' : '需要 MySQL 8.0 及以上版本'
  if (engine === 'mariadb') return versionAtLeast(version, 10, 5, 3) ? '' : '需要 MariaDB 10.5.3 及以上版本'
  if (engine === 'sqlite') return versionAtLeast(version, 3, 25) ? '' : '需要 SQLite 3.25 及以上版本'
  return '当前方言的字段重命名需核对版本、列定义和依赖关系'
}

export function operationIssue(target: ChangeTarget, kind: ChangeKind,
  olap = isOlap(target.engine) ? olapLayout(target) : undefined) {
  const { description, engine } = target
  const standard = target.standardTemplate && needsStandardTemplate(engine)
  if (olap) {
    const { model, hasKeyClause, lightDisabled } = olap
    const doris = engine === 'doris'
    const version = target.version?.match(/\d+\.\d+(?:\.\d+)?/)?.[0]
    if (kind === 'tableName') return ''
    if (kind === 'tableComment') return !doris && version && !versionAtLeast(version, 3, 1) ? '表注释需要 StarRocks 3.1 及以上版本' : ''
    if (kind === 'comment') return description?.message?.includes('已省略全部字段注释') ? '字段注释过大，请手动核对原始注释' : ''
    if (kind === 'rename') {
      if (doris && lightDisabled) return '重命名字段需要开启 light_schema_change'
      if (version && !(doris ? versionAtLeast(version, 1, 2) : versionAtLeast(version, 3, 3, 2)))
        return doris ? '需要 Doris 1.2 及以上版本' : '需要 StarRocks 3.3.2 及以上版本'
      return ''
    }
    if (kind === 'default' && doris) return 'Doris 修改字段需保留原有默认值'
    if (!model) return '请先查看原生 DDL，确认表的键模型'
    if (kind === 'add') return model === 'AGGREGATE' ? '聚合表新增值列需明确聚合方式，请按原生 DDL 添加' : ''
    if (kind === 'index' || kind === 'drop') {
      if (kind === 'index' && doris && version && !versionAtLeast(version, 2, 0)) return '倒排索引需要 Doris 2.0 及以上版本'
      if (!description?.indexes || description.message?.includes('索引') || description.indexes.some(i => !i.name?.trim() || !i.columns?.length))
        return '未获取完整索引信息，请查看原生 DDL'
      if (kind === 'index') return ''
    }
    return hasKeyClause ? '' : '修改或删除字段需要完整的原生建表语句'
  }
  if (kind === 'add') return ''
  if (kind === 'index') {
    if (!standard && !relational.has(engine)) return '当前引擎使用专用索引，不支持此类普通或唯一索引'
    if (!description?.indexes || description.message?.includes('索引') ||
        description.indexes.some(i => !i.name?.trim() || !i.columns?.length))
      return '未获取完整索引信息，请查看原生 DDL'
    return ''
  }
  if (engine === 'sqlserver' && !target.table.schema) return '请先明确 SQL Server 的表架构'
  if (kind === 'tableName') return standard || relational.has(engine) && engine !== 'iris' || engine === 'clickhouse' ? '' : '此方言需手动核对表重命名语法'
  if (kind === 'comment' || kind === 'tableComment') {
    if (kind === 'comment' && description?.message?.includes('已省略全部字段注释'))
      return '字段注释过大，当前未加载，请手动核对原始注释'
    if (!standard && !mysqlFamily.has(engine) && !pgFamily.has(engine) && !['h2', 'oracle', 'dm', 'db2', 'sqlserver', 'clickhouse'].includes(engine))
      return '此方言没有可用的注释变更模板'
    if (kind === 'tableComment') return ''
  }
  if (kind === 'default') return standard || pgFamily.has(engine) || mysqlFamily.has(engine) || engine === 'h2' || engine === 'duckdb' ? '' :
    '此方言修改默认值需核对默认约束或完整列定义'
  if (kind === 'rename' || kind === 'drop') {
    if (description?.message && /约束|索引|外键/.test(description.message))
      return '驱动未提供完整约束信息，请在原生 DDL 中核对字段依赖'
    if (standard) return ''
    if (kind === 'rename') return renameIssue(engine, target.version)
    if (engine === 'sqlite' && !versionAtLeast(target.version, 3, 35)) return '删除列需要 SQLite 3.35 及以上版本'
    return relational.has(engine) && engine !== 'iris' || engine === 'clickhouse' ? '' : '此方言需手动核对删除列语法及键模型'
  }
  if (kind !== 'type' && kind !== 'nullable' && kind !== 'comment') return '未知的结构变更操作'
  if (engine === 'sqlite') return kind === 'type' ? 'SQLite 修改字段类型需要重建表' :
    versionAtLeast(target.version, 3, 53) ? '' : '修改空值约束需要 SQLite 3.53 及以上版本'
  if (mysqlFamily.has(engine)) {
    const ddl = target.ddl
    if (!ddl?.nativeDdl || !ddl.ddl || ddl.truncated || ddl.error || ddl.more)
      return '修改字段需要完整的原生建表语句，以保留原有列属性'
    return ''
  }
  if (standard || kind === 'comment' || pgFamily.has(engine) || ['sqlserver', 'oracle', 'dm', 'db2', 'h2', 'duckdb'].includes(engine)) return ''
  return '此方言修改字段定义需手动核对类型和特殊属性'
}

export function indexColumnIssue(engine: string, column: Column) {
  if (engine === 'sqlite') return ''
  const type = column.type.toUpperCase().split(/[ (]/)[0]
  if (isOlap(engine)) {
    if (column.generated || column.autoIncrement) return '请先核对生成列或自增列的索引限制'
    if (!/^(?:TINYINT|SMALLINT|INT|INTEGER|BIGINT|LARGEINT|BOOLEAN|DECIMAL(?:V[23])?|CHAR|VARCHAR|STRING|DATE(?:TIME)?(?:V2)?)$/.test(type))
      return engine === 'doris' ? '此类型不适用倒排索引' : '此类型不适用位图索引'
    return ''
  }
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

// Populate only the attributes that JDBC actually reports. A custom type
// must never silently turn into the default type for newly added columns.
export function fieldForChange(engine: string, column: Column): Field {
  const field = newField(engine, 2)
  const aliases = new Map([['INT2', 'SMALLINT'], ['INT4', 'INTEGER'], ['INT8', 'BIGINT'], ['FLOAT4', 'REAL'],
    ['FLOAT8', 'DOUBLE PRECISION'], ['BPCHAR', 'CHAR'], ['CHARACTER VARYING', 'VARCHAR'], ['CHARACTER', 'CHAR'],
    ['BOOL', 'BOOLEAN'], ['NUMERIC', 'DECIMAL'], ['INTEGER', 'INT'], ['INT', 'INTEGER']])
  let name = column.type.toUpperCase().replace(/\s*(?:\(.*|\bUNSIGNED\b.*)$/, '').trim()
  if (isOlap(engine)) name = name.replace(/^(DATE|DATETIME|DECIMAL)V[23]$/, '$1')
  const types = fieldTypes(engine)
  const type = types.find(t => t.toUpperCase() === name) ?? types.find(t => t === aliases.get(name)) ?? ''
  setFieldType(engine, field, type)
  field.name = column.name
  field.nullable = !!column.nullable
  const dims = dimensions(engine, type)
  const nativeDims = isOlap(engine) && /\((\d+)(?:,\s*(\d+))?\)/.exec(column.type)
  if (dims.max) field.size = column.size > 0 ? String(column.size) : nativeDims ? nativeDims[1] : ''
  if (dims.scaleMax) field.scale = column.scale != null ? String(column.scale) : nativeDims && nativeDims[2] || ''
  return field
}

const sqlString = (text: string) => "'" + text.replaceAll("'", "''") + "'"
const invalid = (issue: string): DesignResult => ({ issue, sql: '' })
const statement = (sql: string): DesignResult => ({ issue: '', sql: sql + ';' })

// SQL Server's system procedures resolve @objname inside the database in
// which the procedure runs. Qualify both the procedure and the object.
function sqlServerProcedure(table: DBObject, ids: Identifiers, name: string) {
  return 'EXEC ' + (table.catalog ? ids.quote('sqlserver', table.catalog) + '.' : '') + 'sys.' + name
}
function sqlServerRename(table: DBObject, ids: Identifiers, to: string, column?: string) {
  const from = [table.schema, table.name, ...(column ? [column] : [])].map(n => ids.quote('sqlserver', n)).join('.')
  return statement(sqlServerProcedure(table, ids, 'sp_rename') +
    ' @objname=N' + sqlString(from) + ', @newname=N' + sqlString(to) + ", @objtype=N'" + (column ? 'COLUMN' : 'OBJECT') + "'")
}

function changeComment(target: ChangeTarget, ids: Identifiers, comment: string, column?: Column) {
  const { engine, table } = target
  const previous = (column ?? table).comment || ''
  if (previous === comment) return invalid('注释尚未更改')
  if (/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f\\]/u.test(comment)) return invalid('注释不能含控制字符或反斜杠')
  const value = sqlString(comment)
  const name = ids.qualified(engine, table)
  const col = column && ids.quote(engine, column.name)
  if (isOlap(engine)) {
    const clause = col ? 'MODIFY COLUMN ' + col + ' COMMENT ' : engine === 'doris' ? 'MODIFY COMMENT ' : 'COMMENT = '
    return statement('ALTER TABLE ' + name + ' ' + clause + value)
  }
  if (engine === 'sqlserver') {
    if (comment.length > 3750) return invalid('SQL Server 扩展属性不能超过 7500 字节')
    const action = !comment ? 'drop' : previous ? 'update' : 'add'
    return statement(sqlServerProcedure(table, ids, 'sp_' + action + 'extendedproperty') +
      " @name=N'MS_Description'" + (comment ? ', @value=N' + value : '') +
      ",\n  @level0type=N'SCHEMA', @level0name=N" + sqlString(table.schema) +
      ",\n  @level1type=N'TABLE', @level1name=N" + sqlString(table.name) +
      (column ? ",\n  @level2type=N'COLUMN', @level2name=N" + sqlString(column.name) : ''))
  }
  if (mysqlFamily.has(engine)) {
    if (Array.from(comment).length > (column ? 1024 : 2048)) return invalid('注释超过数据库允许的长度')
    if (column) return mysqlModify(target, ids, column, { comment })
    return statement('ALTER TABLE ' + name + ' COMMENT = ' + value)
  }
  if (engine === 'clickhouse') return statement('ALTER TABLE ' + name + (col ? ' COMMENT COLUMN ' + col : ' MODIFY COMMENT') + ' ' + value)
  const text = !comment && (pgFamily.has(engine) || engine === 'h2') ? 'NULL' : value
  return statement('COMMENT ON ' + (col ? 'COLUMN ' + name + '.' + col : 'TABLE ' + name) + ' IS ' + text)
}

// MODIFY replaces the entire column. Accept only a complete, recognized
// SHOW CREATE TABLE line, preserving signedness, collation, defaults and
// ON UPDATE. Never splice a free-form SQL fragment or a generated expression.
const mysqlColumn = new RegExp([
  /^(?<type>(?:tinyint|smallint|mediumint|int|bigint|decimal|float|double|char|varchar|text|longtext|binary|varbinary|blob|date|time|datetime|timestamp|json)(?:\(\d+(?:,\d+)?\))?)/,
  /(?<flags>(?: unsigned)?(?: zerofill)?(?: CHARACTER SET \w+)?(?: COLLATE \w+)?)/,
  /(?<null> (?:NOT )?NULL)?/,
  /(?<defaults> DEFAULT (?:NULL|CURRENT_TIMESTAMP(?:\(\d*\))?|[-+]?\d+(?:\.\d+)?|'(?:[^'\\]|'')*'))?/,
  /(?<update> ON UPDATE CURRENT_TIMESTAMP(?:\(\d*\))?)?/,
  /(?<remark> COMMENT '(?:[^'\\]|'')*')?$/,
].map(re => re.source).join(''), 'i')

function mysqlModify(target: ChangeTarget, ids: Identifiers, column: Column,
    edit: { type?: string; nullable?: boolean; comment?: string }): DesignResult {
  const { table, engine } = target
  const ddl = target.ddl?.ddl ?? ''
  const quoted = ids.quote(engine, column.name, true)
  const rows = ddl.trim().split(/\r?\n/)
  const names = [ids.quote(engine, table.name, true), ids.qualified(engine, table, true)]
  const matches = rows.filter(line => line.trimStart().startsWith(quoted + ' '))
  if (!names.some(name => rows[0] === 'CREATE TABLE ' + name + ' (') || matches.length !== 1)
    return invalid('无法在原生建表语句中确认该列的完整定义，请手动核对')
  const original = matches[0].trim().slice(quoted.length + 1).replace(/,$/, '')
  const parts = mysqlColumn.exec(original)?.groups
  if (!parts) return invalid('该列含特殊属性，不能安全保留完整定义，请在原生 DDL 中核对')
  const { type, flags, defaults = '', update = '', remark = '' } = parts
  if (edit.type && ((/unsigned|zerofill/i.test(flags) && !/^(?:TINYINT|SMALLINT|INT|BIGINT|DECIMAL|DOUBLE|FLOAT)\b/i.test(edit.type)) ||
      (/character set|collate/i.test(flags) && !/^(?:CHAR|VARCHAR|TEXT|LONGTEXT)\b/i.test(edit.type)) ||
      (update && !/^(?:DATETIME|TIMESTAMP)$/i.test(edit.type))))
    return invalid('新类型与原有无符号、字符集或自动更新时间属性不兼容')
  const constraint = edit.nullable == null ? parts.null ?? '' : edit.nullable ? ' NULL' : ' NOT NULL'
  const defaultSQL = edit.nullable === false && /^ DEFAULT NULL$/i.test(defaults) ? '' : defaults
  const comment = edit.comment == null ? remark : edit.comment ? ' COMMENT ' + sqlString(edit.comment) : ''
  return statement('ALTER TABLE ' + ids.qualified(engine, table) + ' MODIFY COLUMN ' + ids.quote(engine, column.name) + ' ' +
    (edit.type ?? type) + flags + constraint + defaultSQL + update + comment)
}

export function buildChangeDDL(target: ChangeTarget, change: TableChange, ids: Identifiers): DesignResult {
  const { engine, table, description } = target
  const fail = (issue: string) => ({ sql: '', issue })
  const olap = isOlap(engine) ? olapLayout(target) : undefined
  const issue = changeIssue(target, olap) || operationIssue(target, change.kind, olap)
  if (issue || !description) return fail(issue || '缺少表结构')
  const columns = description.columns
  const existing = (name: string) => columns.some(c => fold(c.name) === fold(name))
  const columnIssue = (name: string) => identifierIssue(engine, name) || (existing(name) ? '字段名称已存在' : '')
  const quoteName = (name: string) => ids.quote(engine, name)
  const name = ids.qualified(engine, table)
  const alter = (body: string) => ({ issue: '', sql: `ALTER TABLE ${name} ${body};` })

  if (change.kind === 'tableName') {
    const to = change.tableName
    const bad = identifierIssue(engine, to)
    if (bad) return fail('新表名 · ' + bad)
    if (fold(to) === fold(table.name)) return fail('请输入不同的新表名')
    if (engine === 'sqlite' && /^sqlite_/i.test(to)) return fail('SQLite 保留 sqlite_ 前缀')
    if (engine === 'sqlserver') return sqlServerRename(table, ids, to)
    if (olap) return alter('RENAME ' + quoteName(to))
    if (engine === 'db2') return statement('RENAME TABLE ' + name + ' TO ' + quoteName(to))
    if (mysqlFamily.has(engine) || engine === 'clickhouse')
      return statement('RENAME TABLE ' + name + ' TO ' + ids.qualified(engine, { ...table, name: to }))
    return alter('RENAME TO ' + quoteName(to))
  }
  if (change.kind === 'tableComment') return changeComment(target, ids, change.tableComment)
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
  if (change.kind !== 'index') {
    const { from, to } = change.rename
    const column = columns.find(c => c.name === from)
    if (!column) return fail('请选择现有字段')
    const col = quoteName(from)
    if (change.kind === 'rename') {
      const bad = columnIssue(to)
      if (bad) return fail('新字段名 · ' + bad)
      if (engine === 'sqlserver') return sqlServerRename(table, ids, to, from)
      if (olap) return alter('RENAME COLUMN ' + col + ' ' + quoteName(to))
      return alter('RENAME COLUMN ' + col + ' TO ' + quoteName(to))
    }
    if (change.kind === 'comment' && !mysqlFamily.has(engine)) return changeComment(target, ids, change.comment, column)
    if (column.generated || column.autoIncrement) return fail('生成列或自增列需核对生成表达式和依赖关系，请手动变更')
    if (change.kind === 'comment') return changeComment(target, ids, change.comment, column)
    if (column.primaryKey) return fail('主键列需要同时处理键约束，请手动变更')
    const modifyOlap = olap && ((edit: OlapColumnEdit) => olapModifyColumn(target, olap, column, ids, edit))
    if (change.kind === 'drop') {
      if (columns.length === 1) return fail('不能删除表中最后一个字段')
      const refers = (c: string) => fold(c) === fold(from)
      if (description.indexes?.some(i => i.columns?.some(refers))) return fail('此列已用于索引，请先处理相关索引')
      if (description.foreignKeys?.some(fk => fk.columns?.some(refers))) return fail('此列已用于外键，请先处理相关约束')
      return modifyOlap ? modifyOlap({ drop: true }) : alter('DROP COLUMN ' + col)
    }
    const current = fieldForChange(engine, column)
    const prefix = 'ALTER COLUMN ' + col + ' '
    if (change.kind === 'default') {
      const { mode, value } = change.modify
      if (!current.type || !addColumnModes(engine, current).includes(mode)) return fail('原字段类型与默认值方式不匹配')
      if (modifyOlap) {
        if (mode === 'none' && !column.default) return fail('请选择新默认值')
        try { return modifyOlap({ defaults: defaultSQL(engine, { ...current, mode, value }) }) }
        catch (error) { return fail((error as Error).message) }
      }
      if (mode === 'none') return column.default ? alter(prefix + 'DROP DEFAULT') : fail('请选择新默认值')
      try { return alter(prefix + 'SET' + defaultSQL(engine, { ...current, mode, value })) }
      catch (error) { return fail((error as Error).message) }
    }
    const type = sqlTypeOf(engine, change.modify)
    const changingType = change.kind === 'type'
    const nullable = changingType ? column.nullable : change.modify.nullable
    if (changingType) {
      if (olap && current.type !== 'VARCHAR' && olapTypeChoices(engine, current.type).length < 2)
        return fail('当前类型没有可安全自动生成的转换，请核对原生 DDL')
      if (type.issue) return type
      if (type.sql === sqlTypeOf(engine, current).sql) return fail('字段类型、长度和精度尚未更改')
    } else if (olap && column.nullable) return fail('此字段已允许空值，当前引擎不支持改为非空')
    else if (nullable === column.nullable) return fail('空值约束尚未更改')
    if (modifyOlap) return modifyOlap(changingType ? { type: type.sql } : { nullable })
    if (mysqlFamily.has(engine)) return mysqlModify(target, ids, column, changingType ? { type: type.sql } : { nullable })
    const constraint = nullable ? 'NULL' : 'NOT NULL'
    if (engine === 'sqlserver') {
      let definition = type.sql
      if (!changingType) {
        definition = sqlTypeOf(engine, current).sql
        if (/^(?:N?VARCHAR|VARBINARY)$/.test(current.type) && (column.size === -1 || column.size >= 1073741823))
          definition = current.type + '(MAX)'
        if (!definition || /^(?:DATETIME2|TIME)$/.test(current.type))
          return fail('无法完整还原 SQL Server 字段类型及精度，请按原生定义变更')
      }
      return alter(prefix + definition + ' ' + constraint)
    }
    if (engine === 'oracle' || engine === 'dm') return alter('MODIFY (' + col + ' ' + (changingType ? type.sql : constraint) + ')')
    return alter(prefix + (changingType ? 'SET DATA TYPE ' + type.sql : nullable ? 'DROP NOT NULL' : 'SET NOT NULL'))
  }

  const index = change.index
  const bad = identifierIssue(engine, index.name)
  if (bad) return fail('索引名 · ' + bad)
  if (description.indexes.some(i => fold(i.name) === fold(index.name))) return fail('该表已有同名索引')
  if (engine === 'sqlite' && /^sqlite_/i.test(index.name)) return fail('SQLite 保留 sqlite_ 前缀')
  if (!index.columns.length) return fail('请至少选择一个索引字段')
  if (olap && (index.unique || index.columns.length !== 1)) return fail('此专用索引只支持单个字段，不能指定唯一索引')
  if (new Set(index.columns).size !== index.columns.length) return fail('索引字段不能重复')
  const byName = new Map(columns.map(c => [c.name, c]))
  for (const key of index.columns) {
    const column = byName.get(key)
    if (!column) return fail('所选字段不存在，请重新选择')
    const problem = indexColumnIssue(engine, column) || (olap && olapIndexIssue(olap, column))
    if (problem) return fail(key + ' · ' + problem)
  }
  // SQLite attaches the schema to the index only. PostgreSQL-family
  // databases derive the index schema from the qualified table.
  const qualifiedIndex = ['sqlite', 'oracle', 'db2', 'h2', 'dm'].includes(engine)
  const indexName = qualifiedIndex ? ids.qualified(engine, { ...table, name: index.name }) : quoteName(index.name)
  const on = engine === 'sqlite' ? quoteName(table.name) : name
  const keys = index.columns.map(quoteName).join(', ')
  if (olap) return statement(`CREATE INDEX ${indexName} ON ${on} (${keys}) USING ${engine === 'doris' ? 'INVERTED' : 'BITMAP'}`)
  return { issue: '', sql: `CREATE ${index.unique ? 'UNIQUE ' : ''}INDEX ${indexName} ON ${on} (${keys});` }
}

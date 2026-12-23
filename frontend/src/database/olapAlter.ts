import type { Column } from './api'
import type { ChangeTarget, DesignResult, Identifiers } from './tableDesigner'

// DUPLICATE and AGGREGATE keys are sorting/grouping keys, not primary keys.
// Do not infer that a column is safe to drop from its JDBC primaryKey flag.
export function olapLayout(target: ChangeTarget) {
  const { engine, ddl, description } = target
  const source = ddl?.nativeDdl && !ddl.error && !ddl.truncated && !ddl.more ? ddl.ddl || '' : ''
  // Ignore quoted values so a comment cannot be mistaken for a key clause.
  const structure = source.replace(/'(?:''|\\.|[^'\\])*'|"(?:""|\\.|[^"\\])*"/g, "''")
  const key = /\b(DUPLICATE|PRIMARY|UNIQUE|AGGREGATE)\s+KEY\s*\(([^()]*)\)/i.exec(structure)
  const keys = new Set(description?.columns.filter(c => c.primaryKey).map(c => c.name.toLowerCase()))
  // The JDBC flag represents both UNIQUE and PRIMARY on StarRocks. When the
  // native model is unavailable, use the more restrictive UNIQUE rules.
  const model = key?.[1].toUpperCase() || (keys.size ? 'UNIQUE' : '')
  const token = /`(?:``|[^`])+`|[\p{L}\p{N}_$]+/gu
  const names = (text: string) => Array.from(text.matchAll(token), m => m[0].replace(/^`|`$/g, '').replaceAll('``', '`').toLowerCase())
  if (key) names(key[2]).forEach(k => keys.add(k))
  const protectedColumns = new Set<string>()
  // Include expression-based partitioning, hash distribution and sort keys.
  // Only inspect clauses following the table's key, never column definitions.
  const clauses = key ? structure.slice(key.index + key[0].length).split(/\bPROPERTIES\s*\(/i)[0] : ''
  for (const match of clauses.matchAll(/\b(?:PARTITION\s+BY|DISTRIBUTED\s+BY\s+HASH|(?:ORDER|CLUSTER)\s+BY)\s*[^()\n]*\(((?:[^()]|\([^()]*\))*)\)/gi))
    names(match[1]).forEach(k => protectedColumns.add(k))
  const properties = /\bPROPERTIES\s*\(([^()]*)\)\s*;?\s*$/i.exec(source)?.[1] || ''
  const mergeOnWrite = /(?:^|,)\s*"enable_unique_key_merge_on_write"\s*=\s*"true"\s*(?:,|$)/i.test(properties)
  return {
    source, model, keys, protectedColumns, hasKeyClause: !!key,
    indexed: new Set(description?.indexes?.flatMap(i => i.columns ?? []).map(k => k.normalize('NFC').toLowerCase())),
    external: /\bENGINE\s*=\s*(?!OLAP\b)\w+/i.test(structure),
    lightDisabled: /(?:^|,)\s*"light_schema_change"\s*=\s*"false"\s*(?:,|$)/i.test(properties),
    keyIndexOnly: model === 'AGGREGATE' || model === 'UNIQUE' && (engine === 'starrocks' || !mergeOnWrite),
  }
}

export function olapIndexIssue(layout: ReturnType<typeof olapLayout>, column: Column) {
  if (!layout.model) return '请先获取原生 DDL，核对表的键模型'
  if (layout.keyIndexOnly && !layout.keys.has(column.name.toLowerCase())) return '当前键模型仅支持在键列创建此索引'
  if (layout.indexed.has(column.name.normalize('NFC').toLowerCase())) return '此列已配置索引，请先核对现有索引'
  return ''
}

// A full MODIFY COLUMN must retain the existing aggregation, NULL constraint,
// default and comment. Accept only scalar columns and literal attributes from
// SHOW CREATE TABLE. Expressions, escapes and unknown attributes fail closed.
const definition = new RegExp([
  /^(?<type>(?:TINYINT|SMALLINT|INT|BIGINT|LARGEINT)(?:\(\d+\))?|BOOLEAN|FLOAT|DOUBLE|STRING|DATE(?:V2)?|DATETIME(?:V2)?(?:\(\d+\))?|(?:VAR)?CHAR\(\d+\)|DECIMAL(?:V[23])?\(\d+,\s*\d+\))/,
  /(?<agg> (?:SUM|MAX|MIN|REPLACE|REPLACE_IF_NOT_NULL))?/,
  / (?<constraint>(?:NOT )?NULL)/,
  /(?<defaults> DEFAULT (?:NULL|CURRENT_TIMESTAMP(?:\(\d*\))?|CURRENT_DATE(?:\(\))?|[-+]?\d+(?:\.\d+)?|'(?:[^'\\]|'')*'|"(?:[^"\\]|"")*"))?/,
  /(?<comment> COMMENT (?:'(?:[^'\\]|'')*'|"(?:[^"\\]|"")*"))?$/,
].map(re => re.source).join(''), 'i')

export function olapTypeChoices(engine: string, original: string) {
  const integers = ['TINYINT', 'SMALLINT', 'INT', 'BIGINT']
  if (engine === 'doris') integers.push('LARGEINT')
  if (integers.includes(original)) return integers.slice(integers.indexOf(original))
  if (original === 'FLOAT') return ['FLOAT', 'DOUBLE']
  if (original === 'DATE') return ['DATE', 'DATETIME']
  return [original]
}

export type OlapColumnEdit = { type?: string; nullable?: boolean; defaults?: string; drop?: boolean }

export function olapModifyColumn(target: ChangeTarget, layout: ReturnType<typeof olapLayout>, column: Column,
  ids: Identifiers, edit: OlapColumnEdit): DesignResult {
  const invalid = (issue: string) => ({ issue, sql: '' })
  const { source, model, keys, protectedColumns, hasKeyClause } = layout
  if (!hasKeyClause) return invalid('请先获取完整的原生建表语句，核对表的键模型')
  const key = column.name.toLowerCase()
  if (keys.has(key) || protectedColumns.has(key)) return invalid('键列、分区列、分桶列和排序列需在原生 DDL 中核对')
  const { table, engine } = target
  const qualifiedTable = ids.qualified(engine, table)
  const quotedTable = ids.quote(engine, table.name, true)
  const originalColumn = ids.quote(engine, column.name, true)
  const quotedColumn = ids.quote(engine, column.name)
  const lines = source.trim().split(/\r?\n/)
  const rows = lines.filter(line => line.trimStart().startsWith(originalColumn + ' '))
  if (![quotedTable, ids.qualified(engine, table, true)].some(id => lines[0] === 'CREATE TABLE ' + id + ' (') || rows.length !== 1)
    return invalid('无法在原生 DDL 中确认表名和完整字段定义')
  if (edit.drop) return { issue: '', sql: 'ALTER TABLE ' + qualifiedTable + ' DROP COLUMN ' + quotedColumn + ';' }
  const parts = definition.exec(rows[0].trim().slice(originalColumn.length + 1).replace(/,$/, ''))?.groups
  if (!parts || (model === 'AGGREGATE') !== !!parts.agg)
    return invalid('字段包含特殊属性或未知聚合方式，无法安全保留原有定义')
  const { type, constraint, agg = '', defaults = '', comment = '' } = parts
  const baseType = (s: string) => s.toUpperCase().split('(')[0].trim().replace(/^(DATE|DATETIME|DECIMAL)V[23]$/, '$1')
    .replace(/^INTEGER$/, 'INT').replace(/^BOOL$/, 'BOOLEAN')
  const base = baseType(type)
  if (base !== baseType(column.type) || (constraint.toUpperCase() === 'NULL') !== !!column.nullable ||
    (column.default && !defaults) || (column.comment && !comment))
    return invalid('列信息与原生定义不一致，请刷新表结构')
  if (edit.nullable === false) return invalid('当前引擎不支持将允许空值改为非空')
  if (edit.type) {
    const next = edit.type.split('(')[0]
    if (base === 'VARCHAR' && next === 'VARCHAR') {
      if (parseInt(edit.type.slice(8)) <= parseInt(type.slice(8))) return invalid('仅支持扩大 VARCHAR 长度')
    } else if (next === base || !olapTypeChoices(engine, base).includes(next))
      return invalid('仅支持整数扩宽、FLOAT 转 DOUBLE、DATE 转 DATETIME 或扩大 VARCHAR 长度')
  }
  return { issue: '', sql: 'ALTER TABLE ' + qualifiedTable + ' MODIFY COLUMN ' + quotedColumn + ' ' +
    (edit.type ?? type) + agg + ' ' + (edit.nullable ? 'NULL' : constraint) + (edit.defaults ?? defaults) + comment + ';' }
}

import type { DBObject } from './api'
import { baseTable, qualified } from './dialect.ts'

export type TableMutation = 'copy' | 'drop' | 'dropView' | 'truncate'
export type TableAction = TableMutation | 'view' | 'alter'
export type TableOperation = {
  kind: TableMutation
  table: DBObject
  includeRows: boolean
  sessionId: string
  engine: string
  catalog: string
  schema: string
  transaction: boolean
}
export const confirmationText = '我确认'

export function copyTarget(table: DBObject) {
  return { ...table, name: table.name + '_copy' }
}

export function isView(table?: DBObject) {
  return !!table && /^(MATERIALIZED )?VIEW$/i.test(table.type)
}

// Keep each action to one server statement. In particular, never follow a
// failed CREATE with an INSERT into a previously existing _copy table.
export function tableCommand({ engine, table, kind, includeRows, catalog }: TableOperation) {
  if (kind === 'dropView') {
    if (!isView(table) || !table.name) throw new Error('仅可删除视图或物化视图')
  } else if (!baseTable(table) || !table.name) throw new Error('仅可操作普通数据表')
  for (const part of [table.catalog, table.schema, table.name]) {
    if (!part) continue
    if (/[\u0000-\u001f\u007f\u202a-\u202e\u2066-\u2069]/.test(part) ||
        (engine === 'hive' && part.includes('${')) || (engine === 'clickhouse' && part.includes('\\')) ||
        (engine.endsWith('-b') && part.includes('`')))
      throw new Error('对象名含特殊字符，请在编辑器中核对后操作')
  }
  if (kind === 'dropView') {
    // SQL Server accepts only [schema].[view] in the current database.
    if (engine === 'sqlserver' && table.catalog && table.catalog !== catalog)
      throw new Error('请先连接目标数据库 ' + table.catalog + ' 后再删除视图')
    const name = qualified(engine, engine === 'sqlserver' ? { ...table, catalog: '' } : table)
    const materialized = engine !== 'clickhouse' && table.type.toUpperCase() === 'MATERIALIZED VIEW'
    return (materialized ? 'DROP MATERIALIZED VIEW ' : 'DROP VIEW ') + name
  }
  const source = qualified(engine, table)
  if (kind === 'drop') return 'DROP TABLE ' + source
  if (kind === 'truncate') {
    if (engine === 'sqlite') return 'DELETE FROM ' + source
    return 'TRUNCATE TABLE ' + source + (engine === 'db2' ? ' IMMEDIATE' : '')
  }
  if (kind !== 'copy') throw new Error('未知的表操作')
  const dest = copyTarget(table)
  if ((engine === 'postgresql' || engine === 'postgres') && new TextEncoder().encode(dest.name).length > 63)
    throw new Error('副本名称超过 PostgreSQL 的 63 字节限制，请在编辑器中指定短名称')
  const target = qualified(engine, dest)
  const from = ' FROM ' + source + (includeRows ? '' : ' WHERE 1 = 0')
  if (engine === 'sqlserver') return 'SELECT * INTO ' + target + from
  const create = 'CREATE TABLE ' + target
  if (engine === 'db2') return create + ' AS (SELECT * FROM ' + source + ')' + (includeRows ? ' WITH DATA' : ' WITH NO DATA')
  if (!includeRows && ['mysql', 'mariadb', 'tidb', 'oceanbase', 'doris', 'starrocks', 'hive'].includes(engine))
    return create + ' LIKE ' + source
  const storage = engine === 'clickhouse' ? ' ENGINE = MergeTree ORDER BY tuple()' : ''
  return create + storage + ' AS SELECT *' + from
}

import type { DBObject, DBForeignKey } from './api'
import type { SqlLanguage } from 'sql-formatter'

// Keep the editor, generated SQL and data editor on the same identifier rules.
// JDBC catalogs can name a server-side connection, rather than a SQL namespace.
export type Namespace = 'catalog' | 'schema' | 'both'
export type EditorLanguage = SqlLanguage | 'doris' | 'starrocks' | 'iris' | 'dm' | 'opengauss' | 'opengauss-b'
type Dialect = {
  language: EditorLanguage
  namespace: Namespace
  quote?: string
}

const backtick = '`'
const mysql: Dialect = { language: 'mysql', namespace: 'catalog', quote: backtick }
const postgres: Dialect = { language: 'postgresql', namespace: 'schema' }
const opengauss: Dialect = { ...postgres, language: 'opengauss' }
const dolphin: Dialect = { ...opengauss, language: 'opengauss-b', quote: backtick }
const oracle: Dialect = { language: 'plsql', namespace: 'schema' }
const standard: Dialect = { language: 'sql', namespace: 'schema' }

const dialects: Record<string, Dialect> = {
  mysql, mariadb: { ...mysql, language: 'mariadb' },
  doris: { ...mysql, language: 'doris' }, starrocks: { ...mysql, language: 'starrocks' },
  oceanbase: mysql, tidb: { ...mysql, language: 'tidb' },
  clickhouse: { ...mysql, language: 'clickhouse' }, gbase: standard,
  hive: { ...mysql, language: 'hive' }, iris: { language: 'iris', namespace: 'schema' },
  postgres, postgresql: postgres, opengauss, kingbase: postgres, vastbase: postgres, gaussdb: opengauss,
  'opengauss-b': dolphin, 'gaussdb-b': dolphin,
  oracle, dm: { language: 'dm', namespace: 'schema' }, h2: standard, shenzhou: standard,
  sqlite: { language: 'sqlite', namespace: 'catalog', quote: backtick },
  db2: { language: 'db2', namespace: 'schema' },
  sqlserver: { language: 'transactsql', namespace: 'both', quote: '[' },
}

export function dialect(engine: string) {
  return dialects[engine.toLowerCase()] ?? standard
}

// Dolphin changes SQL syntax at the database level. Never persist this
// session-specific key as a driver engine or use the catalog to address a table.
export function sqlEngine(engine: string, compatibility?: string) {
  return (engine === 'opengauss' || engine === 'gaussdb') && compatibility?.toUpperCase() === 'B'
    ? engine + '-b' : engine
}

export const analytical = new Set(['doris', 'starrocks', 'clickhouse', 'hive'])

export function quote(engine: string, name: string) {
  const start = dialect(engine).quote ?? '"'
  const end = start === '[' ? ']' : start
  return start + name.replaceAll(end, end + end) + end
}

export function qualified(engine: string, table: Pick<DBObject, 'catalog' | 'schema' | 'name'>) {
  const { catalog, schema, name } = table
  switch (dialect(engine).namespace) {
    case 'catalog':
      return [catalog || schema, name].filter(Boolean).map(part => quote(engine, part)).join('.')
    case 'both':
      return (catalog ? quote(engine, catalog) + '.' : '') +
        (schema ? quote(engine, schema) + '.' : catalog ? '.' : '') + quote(engine, name)
    default: return [schema, name].filter(Boolean).map(part => quote(engine, part)).join('.')
  }
}

export function tableSQL(engine: string, table: DBObject, columns: string[] = []) {
  const fields = columns.length ? columns.map(name => quote(engine, name)).join(', ') : '*'
  return `SELECT ${fields} FROM ${qualified(engine, table)}`
}

export function objectKey(table: DBObject) {
  return JSON.stringify([table.catalog, table.schema, table.name, table.type])
}

export function baseTable(table?: DBObject) {
  return !!table && /^(BASE )?TABLE$/i.test(table.type)
}

export function viewKind(table: DBObject) {
  if (/MATERIALIZED VIEW/i.test(table.type)) return '物化视图'
  return /VIEW/i.test(table.type) ? '视图' : ''
}

export function referencedTable(source: DBObject, key: DBForeignKey): DBObject {
  return {
    name: key.table,
    catalog: key.catalog || source.catalog,
    schema: key.schema || (!key.catalog || key.catalog === source.catalog ? source.schema : ''),
    type: 'TABLE', comment: '',
  }
}

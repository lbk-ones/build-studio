import type { DBObject, DBForeignKey } from './api'
import { dialect } from './engineTemplate.ts'
export { analytical, dialect, sqlEngine, type EditorLanguage, type Namespace } from './engineTemplate.ts'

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
  return JSON.stringify([table.catalog, table.schema, table.name, table.type, table.ownerTable || '', table.specificName || ''])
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

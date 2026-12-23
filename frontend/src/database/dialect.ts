import type { DBObject, DBForeignKey } from './api'
import { dialectKeywords } from './dialectKeywords.ts'
import { dialect, engineTemplate } from './engineTemplate.ts'
export { analytical, dialect, sqlEngine, type EditorLanguage, type Namespace } from './engineTemplate.ts'

// Keep exact metadata names across dialects that fold unquoted identifiers.
// Formatter keywords are dialect specific, unlike the editor's vocabulary
// (which also includes functions, snippets and non-reserved type names).
declare const __DIALECT_KEYWORDS__: ReturnType<typeof dialectKeywords>
// Direct Node consumers do not go through Vite's build-time substitution.
const words = typeof __DIALECT_KEYWORDS__ === 'undefined' ? dialectKeywords() : __DIALECT_KEYWORDS__
const keywords = new Map<string, Set<string>>()
const syntaxWords = new Set((
  'SELECT FROM WHERE TABLE COLUMN INDEX ORDER GROUP BY AS INTO LIMIT OFFSET JOIN VALUES NULL DEFAULT TRUE FALSE ' +
  'CREATE ALTER RENAME TRUNCATE DROP INSERT UPDATE DELETE MERGE REPLACE UPSERT CALL EXEC EXECUTE COPY LOCK GRANT ' +
  'REVOKE SET NEXTVAL SETVAL CURRENT_DATE CURRENT_TIME CURRENT_TIMESTAMP CURRENT_USER SESSION_USER CURRENT_SCHEMA'
).split(' '))

export function needsQuote(engine: string, name: string) {
  if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name)) return true
  const { language, formatter } = dialect(engine)
  const word = name.toUpperCase()
  if (syntaxWords.has(word)) return true
  if ((language === 'postgresql' || language.startsWith('opengauss')) && name !== name.toLowerCase()) return true
  if (language === 'plsql' || language === 'dm' || language === 'db2' || engine === 'h2') {
    if (word !== name || /^(USER|DATE|ROWID|NUMBER|SIZE|LEVEL|ROWNUM|SYSDATE|TIMESTAMP)$/.test(word)) return true
    if (engine === 'h2' && /^(KEY|VALUE|DAY|MONTH|YEAR|ROW|_ROWID_)$/.test(word)) return true
  }
  if (language === 'opengauss-b' && word === 'USER') return true
  let reserved = keywords.get(formatter)
  if (!reserved) {
    reserved = new Set(words[formatter])
    // Some formatter grammars also list ordinary column names.
    for (const token of ['NAME', 'COUNT', 'DATA', 'TYPE', 'TIME']) reserved.delete(token)
    if (formatter === 'plsql') reserved.delete('VALUE')
    keywords.set(formatter, reserved)
  }
  return reserved.has(word)
}

export function forceQuote(engine: string, name: string) {
  const start = dialect(engine).quote ?? '"'
  const end = start === '[' ? ']' : start
  return start + name.replaceAll(end, end + end) + end
}

export function quote(engine: string, name: string, force = false) {
  return force || needsQuote(engine, name) ? forceQuote(engine, name) : name
}

// MySQL-compatible JDBC calls the database "catalog". Its independent
// parent travels in the otherwise unused schema field for these adapters.
export function hasCatalogParent(engine: string) {
  return engineTemplate(engine).scope === 'catalogDatabase'
}

export function scopeNames(engine: string, { catalog, schema }: Pick<DBObject, 'catalog' | 'schema'>) {
  return (hasCatalogParent(engine) ? [schema, catalog] : [catalog, schema]).filter(Boolean)
}

export function qualified(engine: string, table: Pick<DBObject, 'catalog' | 'schema' | 'name'>, force = false) {
  const { catalog, schema, name } = table
  const part = (s: string) => quote(engine, s, force)
  if (hasCatalogParent(engine) && catalog && schema)
    return [schema, catalog, name].map(part).join('.')
  switch (dialect(engine).namespace) {
    case 'catalog':
      return [catalog || schema, name].filter(Boolean).map(part).join('.')
    case 'both':
      return (catalog ? part(catalog) + '.' : '') +
        (schema ? part(schema) + '.' : catalog ? '.' : '') + part(name)
    default: return [schema, name].filter(Boolean).map(part).join('.')
  }
}

export function tableSQL(engine: string, table: DBObject, columns: string[] = [], force = false) {
  const fields = columns.length ? columns.map(name => quote(engine, name, force)).join(', ') : '*'
  return `SELECT ${fields} FROM ${qualified(engine, table, force)}`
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

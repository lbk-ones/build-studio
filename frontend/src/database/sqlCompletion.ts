import type { Completion, CompletionContext, CompletionSource } from '@codemirror/autocomplete'
import { syntaxTree } from '@codemirror/language'
import { MariaSQL, MSSQL, MySQL, PLSQL, PostgreSQL, SQLite, StandardSQL, schemaCompletionSource, type SQLNamespace } from '@codemirror/lang-sql'
import type { Column, DBObject } from './api'
import { dialect, objectKey, qualified, quote } from './dialect'
import { atCursor, splitSQL } from './sqlScript'

export function parserFor(engine: string) {
  return ({
    mysql: MySQL, mariadb: MariaSQL, tidb: MySQL, sqlite: SQLite,
    postgresql: PostgreSQL, plsql: PLSQL, transactsql: MSSQL,
  } as Record<string, typeof StandardSQL>)[dialect(engine).language] ?? StandardSQL
}

// The stock schema provider accepts explicit requests inside strings and
// comments. Don't fetch metadata or propose SQL snippets in these positions.
export function codeOnly(source: CompletionSource): CompletionSource {
  return context => {
    const token = syntaxTree(context.state).resolveInner(context.pos, -1)
    return /^(String|LineComment|BlockComment|Bits|Bytes)$/.test(token.name) ? null : source(context)
  }
}

function unquote(text: string) {
  if (!/^["`\[]/.test(text)) return text
  const end = text[0] === '[' ? ']' : text[0]
  return text.slice(1, text.length > 1 && text.endsWith(end) ? -1 : undefined).replaceAll(end + end, end)
}

// A dot after FROM db. requests tables in that database. A dot after SELECT
// alias. requests columns. Use the syntax tree so a dot inside quotes is data.
function qualifiedPrefix({ state, pos }: CompletionContext) {
  const token = syntaxTree(state).resolveInner(pos, -1)
  const parent = token.parent
  if (parent?.name !== 'CompositeIdentifier') return
  const verb = parent.prevSibling
  const table = verb?.name === 'Keyword' && /^(FROM|JOIN|INTO|UPDATE)$/i.test(state.sliceDoc(verb.from, verb.to))
  const names: string[] = []
  let current = '', from = pos
  for (let node = parent.firstChild; node && node.from < pos; node = node.nextSibling) {
    if (node.name === '.') {
      names.push(current)
      current = ''
      from = node.to
    } else if (node.name.endsWith('Identifier')) {
      current = unquote(state.sliceDoc(node.from, Math.min(pos, node.to)))
      from = node.from
    }
  }
  if (names.length) return { table, path: names.concat(current), from, to: Math.max(pos, token.to) }
}

export type Hints = {
  tables: () => DBObject[] | undefined
  describe?: (tables: DBObject[]) => Promise<Map<string, Column[]>>
  lookup?: (path: string[]) => Promise<DBObject[]>
  connection?: () => { catalog: string, schema: string } | undefined
}

export function metadataSource(engine: string, hints: Hints): CompletionSource {
  const parser = parserFor(engine)
  const { namespace, language } = dialect(engine)
  let cachedTables: DBObject[] | undefined
  let cachedColumns: Map<string, Column[]> | undefined
  let cachedKey = ''
  let source: CompletionSource | undefined

  function pathFor(table: DBObject) {
    const parents = namespace === 'catalog' ? [table.catalog || table.schema]
      : namespace === 'both' ? [table.catalog, table.schema] : [table.schema]
    return [...parents.filter(Boolean), table.name]
  }
  function option(table: DBObject, scoped = false): Completion {
    return { label: table.name, type: 'class', detail: table.type,
      apply: scoped ? quote(engine, table.name) : qualified(engine, table), info: table.comment || undefined, boost: 12 }
  }
  function property(col: Column): Completion {
    return { label: col.name, apply: quote(engine, col.name), type: 'property',
      detail: col.type, info: col.comment || undefined, boost: 20 }
  }
  function namespaceFor(tables: DBObject[], columns: Map<string, Column[]>, referenced: DBObject[]) {
    const keys = new Set(referenced.map(objectKey))
    const key = JSON.stringify([...keys])
    if (source && cachedTables === tables && cachedColumns === columns && key === cachedKey) return source
    cachedTables = tables
    cachedColumns = columns
    cachedKey = key
    const schema: Record<string, SQLNamespace> = Object.create(null)
    const escape = (name: string) => name.replaceAll('.', '\\.')
    const projected = new Map<string, Completion | null>()
    for (const table of tables) {
      const id = objectKey(table)
      const fields = (columns.get(id) || []).map(property)
      if (keys.has(id)) {
        for (const field of fields) {
          // Only suggest unqualified columns that identify one joined table.
          // Shared names remain available through their table aliases.
          const identifier = field.label.toLowerCase()
          projected.set(identifier, projected.has(identifier) ? null :
            { ...field, detail: field.detail + ' · ' + table.name })
        }
      }
      const name = escape(table.name)
      schema[name] = { self: option(table), children: fields }
      const parts = pathFor(table).map(escape)
      for (let i = 0; i < parts.length - 1; i++) {
        const path = parts.slice(i).join('.')
        schema[path] = { self: option(table, true), children: fields }
      }
    }
    const available = [...projected.values()].filter((c): c is Completion => c !== null)
    return source = schemaCompletionSource({ dialect: parser, schema, tables: available })
  }
  return codeOnly(async context => {
    const tables = hints.tables()
    if (!tables) return null
    const prefix = qualifiedPrefix(context)
    if (prefix?.table && hints.lookup) {
      const matches = await hints.lookup(prefix.path)
      if (context.aborted || tables !== hints.tables()) return null
      if (matches.length) return { from: prefix.from, to: prefix.to, filter: false,
        options: matches.map(table => option(table, true)) }
    }
    const doc = context.state.doc
    const pos = context.pos
    // Bound the parsing cost for multi-megabyte scripts.
    const start = Math.max(0, pos - 32_768)
    const visible = doc.sliceString(start, Math.min(doc.length, pos + 32_768))
    const statement = atCursor(splitSQL(visible, language), pos - start)
    const refs = statement?.references ?? []
    const alias = prefix && !prefix.table && prefix.path.length === 2
      ? statement?.aliases?.find(item => item.name.toLowerCase() === prefix.path[0].toLowerCase()) : undefined
    let aliasTarget: DBObject | undefined
    const referenced: DBObject[] = []
    const extra = new Map<string, DBObject>()
    const seen = new Set(tables.map(objectKey))
    const wantsColumns = !!context.matchBefore(/\.\w*$/)
    const partial = context.matchBefore(/[\p{L}_][\p{L}\p{N}_]*$/u)?.text
    const defaults = hints.connection?.()
    let lookups = 0
    for (const ref of alias ? [alias.path] : refs) {
      const full = ref.length === 1 && defaults
        ? pathFor({ ...defaults, type: '', name: ref[0], comment: '' }) : ref
      const path = JSON.stringify(full).toLowerCase()
      const same = (table: DBObject) => JSON.stringify(pathFor(table).slice(-full.length)).toLowerCase() === path
      let match = tables.find(same)
      if (!match && hints.lookup && lookups < 3 && (context.explicit || wantsColumns || (partial && partial === ref.at(-1) && partial.length >= 3))) {
        lookups++
        const more = await hints.lookup(full)
        if (context.aborted || tables !== hints.tables()) return null
        for (const table of more) if (!seen.has(objectKey(table))) extra.set(objectKey(table), table)
        match = more.find(same)
      }
      if (alias && match) aliasTarget = match
      if (match && !referenced.includes(match)) referenced.push(match)
      if (referenced.length >= 4) break
    }
    const columns = await hints.describe?.(referenced) ?? new Map()
    if (context.aborted || tables !== hints.tables()) return null
    if (prefix && aliasTarget) {
      const part = prefix.path[1].toLowerCase()
      const fields = columns.get(objectKey(aliasTarget)) ?? []
      return { from: prefix.from, to: prefix.to, filter: false,
        options: fields.filter(c => c.name.toLowerCase().includes(part)).map(property) }
    }
    return namespaceFor(extra.size ? tables.concat([...extra.values()]) : tables, columns, referenced)(context)
  })
}

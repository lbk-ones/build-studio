import type { Completion, CompletionContext, CompletionSource } from '@codemirror/autocomplete'
import { syntaxTree } from '@codemirror/language'
import { MariaSQL, MSSQL, MySQL, PLSQL, PostgreSQL, SQLDialect, SQLite, StandardSQL, schemaCompletionSource, type SQLNamespace } from '@codemirror/lang-sql'
import type { Column, DBObject } from './api'
import { engineTemplate } from './engineTemplate.ts'
import { dialect, forceQuote, hasCatalogParent, objectKey, quote } from './dialect.ts'
import { identifierAt, sqlContext } from './sqlScript.ts'

// Use native language tokens for both highlighting and keyword completion.
// In Doris -- begins a comment even when no whitespace follows the dashes.
const coreKeywords = 'add all alter and any as asc avg between by case cast check column comment commit constraint count' +
  ' create cross current_date current_timestamp database default delete desc describe distinct drop else end escape except' +
  ' exists explain fetch first for foreign from full function group having in index inner insert intersect into is join key' +
  ' left like limit max min natural next not null nulls offset on only or order outer over partition primary procedure' +
  ' range references rename replace right rollback row rows schema select set sum table then to truncate union unique update' +
  ' using values view when where window with'
const coreTypes = 'bigint binary bit boolean char character date decimal double float int integer numeric precision real' +
  ' smallint time timestamp varchar varying'
const doris = SQLDialect.define({
  ...MySQL.spec,
  spaceAfterDashes: false,
  backslashEscapes: true,
  keywords: MySQL.spec.keywords + ' aggregate auto buckets build cluster complete deferred distributed duplicate' +
    ' dynamic_partition immediate manual materialized olap partitions properties random refresh rollup routine' +
    ' schedule storage tablet tablets verbose async sync broker catalogs colocate inverted',
  types: MySQL.spec.types + ' bitmap datev2 datetimev2 decimalv3 hll ipv4 ipv6 json jsonb largeint map quantile_state string struct variant',
  builtin: MySQL.spec.builtin + ' bitmap_union bitmap_union_count date_floor date_trunc explode hll_union' +
    ' json_extract mv_infos numbers partition_values set_var to_bitmap window_funnel',
})
const starrocks = SQLDialect.define({
  ...MySQL.spec, spaceAfterDashes: false, backslashEscapes: true,
  keywords: MySQL.spec.keywords + ' aggregate buckets distributed duplicate materialized olap partitions properties' +
    ' random refresh rollup routine storage tablet tablets verbose async sync broker catalogs colocate inverted',
  types: MySQL.spec.types + ' bitmap hll json largeint map percentile string struct',
  builtin: MySQL.spec.builtin + ' bitmap_union bitmap_union_count date_trunc explode hll_union to_bitmap unnest',
})
const gauss = SQLDialect.define({
  ...PostgreSQL.spec,
  keywords: PostgreSQL.spec.keywords + ' orientation distribute column row compression tablespace tablesample' +
    ' nodegroup partition subpartition rownum nologging',
  types: PostgreSQL.spec.types + ' varchar2 nvarchar2 binary_integer blob clob number raw',
  builtin: 'pg_get_tabledef pg_get_viewdef pg_get_indexdef nvl decode sysdate',
})
const dolphin = SQLDialect.define({
  ...MySQL.spec, spaceAfterDashes: false, backslashEscapes: false, doubleDollarQuotedStrings: true,
  keywords: MySQL.spec.keywords + ' auto_increment duplicate orientation distribute separator',
  types: MySQL.spec.types + ' bytea text numeric json jsonb',
  builtin: MySQL.spec.builtin + ' ifnull group_concat pg_get_tabledef pg_get_viewdef pg_get_indexdef',
})
function gaussDBParser(base: SQLDialect) {
  return SQLDialect.define({
    ...base.spec,
    keywords: base.spec.keywords?.replace(/\borientation\b/g, '') + ' partition range maxvalue less than identity generated',
    types: base.spec.types?.replace(/\bdatetime\b/g, '') + ' json jsonb timetz timestamptz varbit',
    builtin: base.spec.builtin + ' nvl decode sysdate',
  })
}
const gaussdb = gaussDBParser(gauss)
const gaussdbB = gaussDBParser(dolphin)
const dm = SQLDialect.define({
  ...PLSQL.spec, identifierQuotes: '"', doubleQuotedStrings: false,
  keywords: PLSQL.spec.keywords + ' top explain rownum identity',
  types: PLSQL.spec.types + ' bigint bit datetime time clob blob',
  builtin: PLSQL.spec.builtin + ' all_tab_columns user_tab_columns dbms_lob nvl sysdate dateadd datediff',
})
const hive = SQLDialect.define({
  ...StandardSQL.spec, identifierQuotes: '`', doubleQuotedStrings: true, backslashEscapes: true,
  keywords: coreKeywords + ' buckets clustered databases dfs distribute explode' +
    ' extended external fields files formatted functions grouped inpath lateral load location mapjoin msck overwrite' +
    ' partition partitioned partitions repair rowformat serde serdeproperties show sort sorted stored tables tblproperties' +
    ' terminated transform unbounded use views',
  types: coreTypes + ' array map string struct tinyint uniontype',
  builtin: 'array_contains collect_list collect_set concat_ws date_format from_unixtime get_json_object input__file__name' +
    ' json_tuple nvl posexplode regexp_extract size split to_date unix_timestamp',
})
const iris = SQLDialect.define({
  ...StandardSQL.spec, operatorChars: '*+-<>!=&|~^/', specialVar: '?%$',
  keywords: coreKeywords + ' top identity idkey sqlname fieldprocedure computed rowversion classname collate selectmode classnameprefix',
  types: coreTypes + ' datetime longvarbinary longvarchar tinyint varbinary',
  builtin: 'dateadd datediff datepart getdate isnull list listagg now string sysdate timestampadd timestampdiff',
})
const irisTerms: Completion[] = [
  { label: '%ID', detail: '行标识符', type: 'property' },
  { label: '%CLASSNAME', detail: '类名', type: 'function' },
  { label: '%EXACT', detail: '精确比较', type: 'function' },
  { label: '%STARTSWITH', detail: '前缀匹配', type: 'keyword' },
  { label: '%INLIST', detail: '列表匹配', type: 'keyword' },
  { label: '$LENGTH', detail: '字符串长度', type: 'function' },
  { label: '$PIECE', detail: '按分隔符取子串', type: 'function' },
]
export function irisCompletion(context: CompletionContext) {
  const field = context.matchBefore(/[%$]\w*$/)
  return field ? { from: field.from, options: irisTerms.filter(item => item.label[0] === field.text[0]), validFor: /^[%$]\w*$/ } : null
}
const clickhouse = SQLDialect.define({
  ...StandardSQL.spec, identifierQuotes: '"`', hashComments: true, backslashEscapes: true, doubleDollarQuotedStrings: true,
  keywords: coreKeywords + ' codec databases engine final format global materialized merge' +
    ' mergetree mutations partition prewhere sample settings show system tables ttl',
  types: coreTypes + ' array bool date32 datetime datetime64 decimal32 decimal64 enum8 enum16 float32 float64' +
    ' int8 int16 int32 int64 ipv4 ipv6 lowcardinality map nullable string tuple uint8 uint16 uint32 uint64 uuid',
  builtin: 'arrayjoin countif currentdatabase grouparray now quantile sumif todate toyyyymm uniq uniqexact',
})

const parsers = new Map<string, SQLDialect>(Object.entries({
  mysql: MySQL, mariadb: MariaSQL, sqlite: SQLite, doris, starrocks, opengauss: gauss, 'opengauss-b': dolphin,
  gaussdb, 'gaussdb-b': gaussdbB, hive, iris, clickhouse, postgresql: PostgreSQL, plsql: PLSQL, dm, transactsql: MSSQL,
}))
const extensions = new Map<string, SQLDialect>()

export function parserFor(engine: string) {
  const base = parsers.get(dialect(engine).parser) ?? StandardSQL
  const { keywords, types, builtin, backslashEscapes } = engineTemplate(engine)
  if (!keywords && !types && !builtin && backslashEscapes === undefined) return base
  let parser = extensions.get(engine)
  if (!parser) {
    const add = (current = '', extra = '') => (current + ' ' + extra).trim()
    parser = SQLDialect.define({ ...base.spec, backslashEscapes: backslashEscapes ?? base.spec.backslashEscapes,
      keywords: add(base.spec.keywords ?? coreKeywords, keywords),
      types: add(base.spec.types ?? coreTypes, types), builtin: add(base.spec.builtin, builtin) })
    extensions.set(engine, parser)
  }
  return parser
}

// StandardSQL uses the built-in word list and exposes an empty spec.
// Always include the core grammar, even for a sparse vendor extension.
export function sqlReservedWords(engine: string) {
  const { keywords, types } = parserFor(engine).spec
  const extra = 'true false returning interval recursive last qualify exclude filter lateral top merge matched materialized' +
    ' current_user current_schema localtime localtimestamp session_user escape conflict do nothing'
  return new Set([coreKeywords, coreTypes, extra, keywords, types].join(' ').toUpperCase().split(/\s+/))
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
function qualifiedPrefix({ state, pos }: CompletionContext, fold: (name: string) => string) {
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
      if (node.name === 'Identifier') current = fold(current)
      from = node.from
    }
  }
  // An unfinished quote can make the parser consume the rest of the script.
  // Only absorb a closing delimiter directly after the caret in this case.
  const to = token.name === 'QuotedIdentifier' ? quotedEnd(state, pos, token.from) : Math.max(pos, token.to)
  if (names.length) return { table, path: names.concat(current), from, to }
}

function quotedEnd(state: CompletionContext['state'], pos: number, from: number) {
  const open = state.sliceDoc(from, from + 1)
  return pos + (state.sliceDoc(pos, pos + 1) === (open === '[' ? ']' : open) ? 1 : 0)
}

export type Hints = {
  tables: () => DBObject[] | undefined
  describe?: (tables: DBObject[]) => Promise<Map<string, Column[]>>
  lookup?: (path: string[], exact?: boolean, source?: { catalog: string, schema: string }) => Promise<DBObject[]>
  connection?: () => { catalog: string, schema: string } | undefined
}

function naming(engine: string) {
  const { namespace, language } = dialect(engine)
  const catalogParent = hasCatalogParent(engine)
  const pg = language === 'postgresql' || language === 'opengauss' || language === 'opengauss-b'
  const fold = (value: string) => pg ? value.toLowerCase() : language === 'dm' ? value.toUpperCase() : value
  // splitSQL folds bare identifiers, but quoted ones remain case-sensitive.
  const comparable = (value: string) => pg || language === 'dm' ? value : value.toLowerCase()
  function pathFor(table: Pick<DBObject, 'catalog' | 'schema' | 'name'>) {
    const parents = catalogParent ? [table.schema, table.catalog]
      : namespace === 'catalog' ? [table.catalog || table.schema]
      : namespace === 'both' ? [table.catalog, table.schema] : [table.schema]
    return [...parents.filter(Boolean), table.name]
  }
  function target(ref: string[], defaults?: { catalog: string, schema: string }) {
    // A two-part name in Doris/StarRocks is relative to the session's
    // current catalog. The explorer can contain the same database in many.
    const noDatabase = catalogParent && defaults?.schema && !defaults.catalog && ref.length === 1
    const full = noDatabase ? [] : ref.length === 2 && catalogParent && defaults?.schema ? [defaults.schema, ...ref]
      : ref.length === 2 && namespace === 'both' && defaults?.catalog ? [defaults.catalog, ...ref]
      : ref.length === 1 && defaults ? pathFor({ ...defaults, name: ref[0] }) : ref
    const path = comparable(JSON.stringify(full))
    const same = (table: DBObject) => full.length > 0 && comparable(JSON.stringify(pathFor(table).slice(-full.length))) === path
    function match(tables: DBObject[] = []) {
      const matches = tables.filter(same)
      if (matches.length < 2) return matches[0]
      // Prefer the complete, case-preserving path, even on a dialect where
      // bare identifiers normally allow a case-insensitive fallback.
      const exact = matches.filter(item => pathFor(item).slice(-full.length).every((name, i) => name === full[i]))
      if (exact.length === 1) return exact[0]
    }
    return { full, same, match }
  }
  return { language, fold, comparable, pathFor, target, catalogParent }
}

export async function resolveTable(engine: string, hints: Hints, ref: string[]) {
  const source = hints.connection?.()
  const { full, match: resolve } = naming(engine).target(ref, source)
  const match = full.length && (resolve(hints.tables()) ?? resolve(await hints.lookup?.(full, true, source)))
  if (!match) throw new Error('未找到表或视图「' + ref.join('.') + '」，请核对名称和默认范围')
  return match
}

export type IdentifierInfo = { from: number, to: number, table: DBObject, column?: Column, clickable: boolean }

export async function identifierInfo(engine: string, hints: Hints, text: string, pos: number): Promise<IdentifierInfo | undefined> {
  const token = identifierAt(text, dialect(engine).language, pos)
  if (token) return resolveIdentifier(engine, hints, token)
}

// A synchronous miss leaves modified mouse gestures on whitespace, strings,
// comments and operators to CodeMirror. Reuse the same scan for both targets.
export function identifierJump(engine: string, hints: Hints, text: string, pos: number):
  Promise<IdentifierInfo | { from: number, to: number } | undefined> | undefined {
  const { language, comparable } = naming(engine)
  const token = identifierAt(text, language, pos)
  if (!token) return
  return resolveIdentifier(engine, hints, token, true)
    .catch(() => undefined)
    .then(match => match ?? token.local(comparable))
}

async function resolveIdentifier(engine: string, hints: Hints, token: NonNullable<ReturnType<typeof identifierAt>>,
  explicit = false): Promise<IdentifierInfo | undefined> {
  const { comparable } = naming(engine)
  const { from, to } = token
  if ('table' in token) {
    const table = await resolveTable(engine, hints, token.table)
    return { from, to, table, clickable: true }
  }
  const { owner, sources, column } = token
  // Bare table names and DDL outside FROM/JOIN are worth an exact lookup
  // on click. Do not probe the server for each word on hover.
  if (explicit && !sources.length) {
    const table = await resolveTable(engine, hints, column ? [...owner, column] : owner).catch(() => undefined)
    if (table) return { from, to, table, clickable: true }
    // With no FROM clause a two-part name can also be a table and field.
    if (!column || !owner.length) return
    const source = await resolveTable(engine, hints, owner)
    const fields = (await hints.describe?.([source]))?.get(objectKey(source))
    const field = fields?.find(item => comparable(item.name) === comparable(column))
    if (field) return { from, to, table: source, column: field, clickable: true }
    return
  }
  const matches = owner.length ? sources.filter(({ ref, alias }) => {
    const parts = alias ? [alias] : ref
    return owner.length <= parts.length && owner.every((name, i) =>
      comparable(name) === comparable(parts[parts.length - owner.length + i]))
  }) : sources
  // Bound speculative requests. A missing table or duplicate field makes
  // inferring the owner of a bare name unsafe.
  if (!matches.length || (!explicit && matches.length > 4) || (owner.length && matches.length !== 1)) return
  const tables = await Promise.all(matches.map(({ ref }) => resolveTable(engine, hints, ref)))
  if (!column) return { from, to, table: tables[0], clickable: true }
  const columns = await hints.describe?.(tables)
  let match: IdentifierInfo | undefined
  for (const table of tables) {
    const fields = columns?.get(objectKey(table))
    if (!fields?.length) return
    const field = fields.find(c => comparable(c.name) === comparable(column))
    if (field) {
      if (match) return
      match = { from, to, table, column: field, clickable: true }
    }
  }
  return match
}

export async function expandStar(engine: string, hints: Hints, text: string, pos: number) {
  const { language, comparable } = naming(engine)
  const { star, statement } = sqlContext(text, language, pos)
  if (!star || !statement) throw new Error('请将光标放在 SELECT * 或 别名.* 的星号旁')
  const alias = (path: string[]) => statement.aliases?.find(a => a.path === path)?.name
  const sources = star.owner ? star.sources.filter(path =>
    comparable(alias(path) ?? path.at(-1)!) === comparable(star.owner!)) : star.sources
  if (!sources.length || (star.owner && sources.length !== 1)) throw new Error('无法确定星号对应的表，请核对 FROM 和别名')
  const tables = await Promise.all(sources.map(path => resolveTable(engine, hints, path)))
  const columns = await hints.describe?.(tables)
  const fields = tables.flatMap((table, i) => {
    const list = columns?.get(objectKey(table))
    if (!list?.length) throw new Error('未能读取「' + table.name + '」的字段，请在连接空闲时重试')
    const prefix = star.qualifier || (tables.length > 1 ? quote(engine, alias(sources[i]) ?? table.name) + '.' : '')
    return list.map(c => prefix + quote(engine, c.name))
  })
  return { from: star.from - star.qualifier.length, to: star.from + 1, insert: fields.join(', ') }
}

export function metadataSource(engine: string, hints: Hints): CompletionSource {
  const parser = parserFor(engine)
  const { language, fold, comparable, pathFor, target, catalogParent } = naming(engine)
  let cachedTables: DBObject[] | undefined
  let cachedColumns: Map<string, Column[]> | undefined
  let cachedKey = ''
  let source: CompletionSource | undefined

  function option(table: DBObject): Completion {
    return { label: table.name, type: 'class', detail: table.type,
      apply: quote(engine, table.name), info: table.comment || undefined, boost: 12 }
  }
  function property(col: Column): Completion {
    return { label: col.name, apply: quote(engine, col.name), type: 'property',
      detail: col.type, info: col.comment || undefined, boost: 20 }
  }
  function namespaceFor(tables: DBObject[], columns: Map<string, Column[]>, referenced: DBObject[]) {
    const keys = new Set(referenced.map(objectKey))
    const defaults = hints.connection?.()
    const key = JSON.stringify([defaults?.catalog, defaults?.schema, ...keys])
    if (source && cachedTables === tables && cachedColumns === columns && key === cachedKey) return source
    cachedTables = tables
    cachedColumns = columns
    cachedKey = key
    const schema: Record<string, SQLNamespace> = Object.create(null)
    const escape = (name: string) => name.replaceAll('.', '\\.')
    const projected = new Map<string, Completion | null>()
    // Register the statement's actual sources last so cached pages from
    // another catalog cannot overwrite their unqualified column lists.
    for (const table of [...tables.filter(t => !keys.has(objectKey(t))), ...referenced]) {
      const id = objectKey(table)
      const fields = (columns.get(id) || []).map(property)
      if (keys.has(id)) {
        for (const field of fields) {
          // Only suggest unqualified columns that identify one joined table.
          // Shared names remain available through their table aliases.
          const identifier = comparable(field.label)
          projected.set(identifier, projected.has(identifier) ? null :
            { ...field, detail: field.detail + ' · ' + table.name })
        }
      }
      const parts = pathFor(table)
      const item = { self: option(table), children: fields }
      for (let i = 0; i < parts.length; i++) {
        const path = parts.slice(i)
        if (i && defaults && !keys.has(id) && !target(path, defaults).same(table)) continue
        schema[path.map(escape).join('.')] = item
      }
    }
    const available = [...projected.values()].filter((c): c is Completion => c !== null)
    return source = schemaCompletionSource({ dialect: parser, schema, tables: available })
  }
  return codeOnly(async context => {
    const tables = hints.tables()
    if (!tables) return null
    const prefix = qualifiedPrefix(context, fold)
    // Preserve an explicitly opened identifier even for simple names.
    const token = syntaxTree(context.state).resolveInner(context.pos, -1)
    const quoted = token.name === 'QuotedIdentifier'
    const codeOption = (c: Completion) => quoted ? { ...c, apply: forceQuote(engine, c.label) } : c
    if (prefix?.table && hints.lookup) {
      const matches = await hints.lookup(prefix.path, false, hints.connection?.())
      if (context.aborted || tables !== hints.tables()) return null
      if (matches.length) return { from: prefix.from, to: prefix.to, filter: false,
        options: matches.map(table => codeOption(option(table))) }
    }
    const doc = context.state.doc
    const pos = context.pos
    // Bound the parsing cost for multi-megabyte scripts.
    const start = Math.max(0, pos - 32_768)
    const visible = doc.sliceString(start, Math.min(doc.length, pos + 32_768))
    const { statement, clause } = sqlContext(visible, language, pos - start)
    const condition = clause === 'WHERE' || clause === 'ON' || clause === 'HAVING'
    const refs = statement?.references ?? []
    const alias = prefix && !prefix.table && prefix.path.length === 2
      ? statement?.aliases?.find(item => comparable(item.name) === comparable(prefix.path[0])) : undefined
    let aliasTarget: DBObject | undefined
    const referenced: DBObject[] = []
    const sources: { table: DBObject, name: string }[] = []
    const extra = new Map<string, DBObject>()
    const seen = new Set(tables.map(objectKey))
    const wantsColumns = condition || !!context.matchBefore(/\.\w*$/)
    const partial = context.matchBefore(/[\p{L}_][\p{L}\p{N}_]*$/u)?.text
    const defaults = hints.connection?.()
    // A newly opened editor has no explorer pages yet. Complete table
    // positions on demand without forcing the sidebar open or reading schemas.
    if (!tables.length && !prefix && hints.lookup && defaults && (!catalogParent || defaults.catalog) &&
        context.matchBefore(/\b(?:FROM|JOIN|UPDATE|INTO)\s+[\p{L}\p{N}_]*$/iu)) {
      const matches = await hints.lookup([partial ?? ''], false, defaults)
      if (context.aborted || tables !== hints.tables()) return null
      if (matches.length) return { from: pos - (partial?.length ?? 0), options: matches.map(option) }
    }
    let lookups = 0
    for (const ref of alias ? [alias.path] : refs) {
      const { full, match: resolve } = target(ref, defaults)
      if (!full.length) continue
      let match = resolve(tables)
      if (!match && hints.lookup && lookups < 3 && (context.explicit || wantsColumns || (partial && partial === ref.at(-1) && partial.length >= 3))) {
        lookups++
        const more = await hints.lookup(full, wantsColumns, defaults)
        if (context.aborted || tables !== hints.tables()) return null
        for (const table of more) if (!seen.has(objectKey(table))) extra.set(objectKey(table), table)
        match = resolve(more)
      }
      if (!match) continue
      if (alias) aliasTarget = match
      sources.push({ table: match, name: statement?.aliases?.find(a => a.path === ref)?.name ?? match.name })
      if (!referenced.includes(match)) referenced.push(match)
      if (referenced.length >= 4) break
    }
    const columns = await hints.describe?.(referenced) ?? new Map()
    if (context.aborted || tables !== hints.tables()) return null
    if (prefix && aliasTarget) {
      const part = prefix.path[1].toLowerCase()
      const fields = columns.get(objectKey(aliasTarget)) ?? []
      return { from: prefix.from, to: prefix.to, filter: false,
        options: fields.filter(c => c.name.toLowerCase().includes(part)).map(c => codeOption(property(c))) }
    }
    if (!prefix && condition && (partial || context.explicit || /\s$/.test(visible.slice(0, pos - start)))) {
      const fields = sources.flatMap(({ table, name }) => (columns.get(objectKey(table)) ?? [])
        .map(col => ({ col, name, key: comparable(col.name) })))
      if (fields.length) {
        const counts = new Map<string, number>()
        for (const { key } of fields) counts.set(key, (counts.get(key) ?? 0) + 1)
        const options = fields.map(({ col, name, key }) => {
          const qualified = counts.get(key)! > 1
          const label = qualified ? name + '.' + col.name : col.name
          const apply = (qualified ? quote(engine, name) + '.' : '') + (quoted ? forceQuote : quote)(engine, col.name)
          return { ...property(col), label, apply, detail: col.type + ' · ' + name, boost: 99 }
        })
        if (quoted) {
          const part = unquote(context.state.sliceDoc(token.from, pos)).toLowerCase()
          return { from: token.from, to: quotedEnd(context.state, pos, token.from), filter: false,
            options: options.filter(item => item.label.toLowerCase().includes(part)) }
        }
        return { from: pos - (partial?.length ?? 0), options, validFor: /^[\p{L}\p{N}_$]*$/u }
      }
    }
    const result = await namespaceFor(extra.size ? tables.concat([...extra.values()]) : tables, columns, referenced)(context)
    if (!quoted || !result) return result
    // CodeMirror wraps the label but does not escape delimiters inside it.
    return { ...result, options: result.options.map(item => ({
      ...item, apply: forceQuote(engine, item.label.slice(1, -1)),
    })) }
  })
}

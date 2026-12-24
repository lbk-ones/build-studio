import type { EditorLanguage } from './dialect'

export interface Statement {
  sql: string
  from: number
  to: number
  end: number
  verb: string
  write: boolean
  unsafeReplay?: boolean
  references: string[][]
  aliases?: { name: string, path: string[] }[]
}

const read = /^(SELECT|VALUES|SHOW|DESCRIBE|DESC|EXPLAIN|TABLE|WITH)$/
const mutation = /^(CREATE|ALTER|RENAME|TRUNCATE|DROP|INSERT|UPDATE|DELETE|MERGE|REPLACE|UPSERT|CALL|EXEC|EXECUTE|COPY|INTO|LOCK|GRANT|REVOKE|SET|NEXTVAL|SETVAL)$/
// A SELECT can change session state, take locks, use a sequence or write files.
// This guard is for automatic repeats. It does not restrict deliberate runs.
const sideEffect = /^(NEXTVAL|SETVAL|PG_(?:TRY_)?ADVISORY_\w+|PG_NOTIFY|PG_CANCEL_BACKEND|PG_TERMINATE_BACKEND|SET_CONFIG|GET_LOCK|RELEASE_LOCK|RELEASE_ALL_LOCKS|UPDLOCK|XLOCK|HOLDLOCK|FILE_WRITE|CSVWRITE|WRITEFILE|LOAD_EXTENSION|RUNSCRIPT|SHUTDOWN|OUTFILE|DUMPFILE)$/
const hiveUnsafe = /^(TRANSFORM|USING|REFLECT|REFLECT2|JAVA_METHOD|IN_FILE|DFS|EXPORT|IMPORT|OVERWRITE)$/
const ident = /[\p{L}_][\p{L}\p{N}_$#]*/uy
const hashCommentIdent = /[\p{L}_][\p{L}\p{N}_$]*/uy
const irisIdent = /%?[\p{L}_][\p{L}\p{N}_$#]*/uy
const tag = /\$(?:[\p{L}_][\p{L}\p{N}_]*)?\$/uy
const endFrom = /^(WHERE|GROUP|HAVING|ORDER|LIMIT|OFFSET|UNION|INTERSECT|EXCEPT|RETURNING|FETCH|FOR|WINDOW|QUALIFY|SET|VALUES)$/
const joinKeyword = /^(JOIN|INNER|CROSS|LEFT|RIGHT|FULL|OUTER|NATURAL|ON|USING|WITH|PARTITION|USE|FORCE|IGNORE)$/
// Only the SHOW prefix may introduce these inspection commands. All later
// words are still checked for mutations and the worker enforces read-only mode.
const olapInspection = /^SHOW (?:CREATE (?:TABLE|VIEW|MATERIALIZED VIEW|DATABASE|SCHEMA|CATALOG|FUNCTION|ROUTINE LOAD)|ALTER TABLE|DELETE|LOAD|ANALYZE|BACKUP|(?:STREAM|ROUTINE) LOAD)(?: |$)/

function showCreateObject(token: string, language: EditorLanguage) {
  return /^(TABLE|VIEW|DATABASE|SCHEMA)\b/i.test(token) ||
    ((language === 'mysql' || language === 'mariadb') && /^(PROCEDURE|FUNCTION|EVENT|TRIGGER)\b/i.test(token)) ||
    ((language === 'mariadb' || language === 'tidb') && /^SEQUENCE\b/i.test(token))
}

// Offsets use UTF-16, like CodeMirror. Statement delimiters are consumed locally,
// never sent to JDBC. Preserve comments for optimizer hints and escaped literals.
type Token = { from: number, to: number, depth: number, word: string, name?: string, path?: string[], aliasOf?: string[] }
export function splitSQL(text: string, language: EditorLanguage = 'sql', tokens?: Token[]): Statement[] {
  return scanSQL(text, language, tokens)
}

type ScanVisitor = {
  lineComment?: (from: number, to: number) => void
  quotedName?: (from: number, to: number) => void
}

function scanSQL(text: string, language: EditorLanguage, tokens?: Token[], visitor?: ScanVisitor): Statement[] {
  const olap = language === 'doris' || language === 'starrocks'
  const dolphin = language === 'opengauss-b'
  const mysql = dolphin || olap || language === 'mysql' || language === 'mariadb' || language === 'tidb'
  const clickhouse = language === 'clickhouse'
  const hive = language === 'hive'
  // When cleaning SQL a # adjacent to an identifier still consumes the rest of
  // the line in MySQL and ClickHouse. Leave normal statement tokenization alone.
  const names = language === 'iris' ? irisIdent : dolphin || (visitor && (mysql || clickhouse)) ? hashCommentIdent : ident
  const lineComment = visitor?.lineComment
  const gauss = dolphin || language === 'opengauss'
  const postgres = language === 'postgresql' || language === 'duckdb' || gauss
  const oracle = language === 'plsql' || language === 'dm'
  const tsql = language === 'transactsql' || language === 'tsql'
  const db2 = language === 'db2'
  const sqlite = language === 'sqlite'
  const statements: Statement[] = []
  let start = 0, i = 0, delimiter = ';'
  let words: string[] = [], refs: string[][] = []
  let aliases: Statement['aliases']
  let depth = 0
  const fromDepths = new Set<number>()
  let path: string[] | undefined
  let component = false, executable = false, writes = false, block = false, level = 0
  let routine = false, afterEnd = false
  let unsafeReplay = false, nextWord = false
  let inspection = false, gaussDefinition = false
  let readArgument: 'function' | 'object' | 'column' | undefined

  function finish(to: number, end: number) {
    const raw = visitor && !tokens ? '' : text.slice(start, to)
    const sql = raw.trim()
    if (executable && sql) {
      const from = start + raw.length - raw.trimStart().length
      const adminCheck = words[0] === 'ADMIN' && (
        (language === 'tidb' && ((words[1] === 'CHECK' && /^(TABLE|INDEX)$/.test(words[2])) ||
          (words[1] === 'CHECKSUM' && words[2] === 'TABLE') || (words[1] === 'SHOW' && words[2] === 'DDL'))) ||
        (olap && words[1] === 'SHOW' && words[2] === 'REPLICA' && /^(STATUS|DISTRIBUTION)$/.test(words[3])))
      statements.push({ sql, from, to: from + sql.length, end, verb: words[0] || 'SQL',
        write: writes || (!!readArgument && readArgument !== 'column') || (!read.test(words[0]) && !adminCheck) || (inspection && !olapInspection.test(words.join(' '))) ||
          (hive && sql.includes('${')),
        references: refs.filter(parts => parts.length), aliases })
      if (unsafeReplay) statements[statements.length - 1].unsafeReplay = true
    }
    start = i = end
    unsafeReplay = nextWord = false
    executable = writes = block = component = inspection = gaussDefinition = false
    readArgument = undefined
    words = []
    refs = []
    aliases = undefined
    depth = 0
    fromDepths.clear()
    level = 0
    routine = afterEnd = false
    path = undefined
  }
  function startReference() {
    if (refs.length >= 16) return
    path = []
    refs.push(path)
    component = true
  }
  function compoundWord(word: string) {
    // Bare BEGIN in a transaction command must not capture later SQL.
    // SQL Server and Db2 also allow anonymous compound statements.
    if (!routine) {
      const head = words.join(' ')
      if (tsql) routine = /^(?:CREATE (?:OR ALTER )?|ALTER )(?:PROC|PROCEDURE|FUNCTION|TRIGGER)(?: |$)/.test(head) ||
        (words[0] === 'BEGIN' && word === 'BEGIN')
      else if (db2) routine = /^CREATE (?:OR REPLACE )?(?:PROCEDURE|FUNCTION|TRIGGER)(?: |$)/.test(head) ||
        (words[0] === 'BEGIN' && word === 'BEGIN')
      else if (mysql) routine = /^CREATE (?:OR REPLACE )?(?:DEFINER (?:\w+ ){0,2})?(?:PROCEDURE|FUNCTION|TRIGGER|EVENT)(?: |$)/.test(head)
      else if (sqlite) routine = /^CREATE (?:TEMP(?:ORARY)? )?TRIGGER(?: |$)/.test(head)
    }
    if (!routine) return
    if ((tsql || db2) && words.length === 2 && words[0] === 'BEGIN' && /^(?:TRAN|TRANSACTION|DISTRIBUTED|DIALOG|CONVERSATION)$/.test(word)) {
      level = 0
      routine = false
      return
    }
    if (afterEnd) {
      afterEnd = false
      if (word === 'CASE') return
      // END IF and END LOOP close control structures, not the outer BEGIN.
      if ((db2 || mysql) && /^(IF|FOR|LOOP|WHILE|REPEAT)$/.test(word)) { level++; return }
    }
    if (word === 'BEGIN' || (level && word === 'CASE')) level++
    else if (level && word === 'END') { level--; afterEnd = true }
  }
  function identifier(name: string, from: number, to: number, quoted = false) {
    const word = name.toUpperCase()
    unsafeReplay ||= (nextWord && word === 'VALUE') || sideEffect.test(word)
    nextWord = word === 'NEXT'
    // PostgreSQL folds bare names to lower case and preserves quoted ones.
    // Keep the distinction when both "Orders" and orders are present.
    if (postgres && language !== 'duckdb' && !quoted) name = name.toLowerCase()
    if (language === 'dm' && !quoted) name = word
    tokens?.push({ from, to, depth, name, word: quoted ? '' : word, path: component ? path : undefined })
    if (path && component && path.length < 3) {
      path.push(name)
      component = false
    } else if (path?.length && !component && !quoted && word === 'AS') return
    else {
      if (path?.length && !component && (quoted || !(endFrom.test(word) || joinKeyword.test(word)))) {
        aliases ??= []
        aliases.push({ name, path })
        if (tokens) tokens[tokens.length - 1].aliasOf = path
      }
      path = undefined
    }
    if (quoted) return
    if (words.length < 6) words.push(word)
    // DM's EXPLAIN FOR records a plan. Plain EXPLAIN returns it directly.
    if (language === 'dm' && words.length === 2 && words[0] === 'EXPLAIN' && /^(AS|FOR)$/.test(word)) writes = true
    if (olap && words[0] === 'SHOW' && words.length === 2 && /^(STREAM|ROUTINE)$/.test(word)) inspection = true
    if (hive && hiveUnsafe.test(word)) writes = true
    if (mutation.test(word) || (olap && /^(LOAD|BACKUP|ANALYZE)$/.test(word))) {
      if (word === 'REPLACE' && words.length > 1) readArgument = 'function'
      else if (olap && words[0] === 'SHOW' && words.length === 2 && /^(CREATE|ALTER|DELETE|LOAD|BACKUP|ANALYZE)$/.test(word)) inspection = true
      else if (language === 'doris' && word === 'ANALYZE' && words.join(' ') === 'SHOW AUTO ANALYZE') return
      else if (inspection && word === 'LOAD' && /^SHOW (?:CREATE ROUTINE|ROUTINE|STREAM) LOAD$/.test(words.join(' '))) return
      else if ((mysql || hive || clickhouse) && word === 'CREATE' && words.length === 2 && words[0] === 'SHOW') readArgument = 'object'
      else writes = true
    }
    if (word === 'FROM') fromDepths.add(depth)
    else if (endFrom.test(word)) fromDepths.delete(depth)
    if (/^(FROM|JOIN|UPDATE|INTO)$/.test(word)) startReference()
    if (oracle && !block) {
      block = /^(BEGIN|DECLARE)$/.test(words[0]) ||
        /^CREATE (OR REPLACE )?((NON)?EDITIONABLE )?(FUNCTION|PROCEDURE|TRIGGER|PACKAGE|TYPE BODY)( |$)/.test(words.join(' '))
    }
    if (gauss && !block) {
      // A procedure with a bare PL/SQL body ends at the slash separator.
      // The same CREATE syntax can introduce a PostgreSQL dollar-quoted body.
      block = gaussDefinition || /^(BEGIN|DECLARE)$/.test(words[0])
      gaussDefinition = /^(AS|IS)$/.test(word) &&
        /^CREATE (OR REPLACE )?(FUNCTION|PROCEDURE|TRIGGER|PACKAGE)( |$)/.test(words.join(' '))
    }
    if ((tsql || db2 || mysql || sqlite) && (routine || /^(BEGIN|CREATE|ALTER)$/.test(words[0]))) compoundWord(word)
  }

  while (i < text.length) {
    const c = text[i]
    const next = text[i + 1]
    if ((i === 0 || text[i - 1] === '\n') && (mysql || db2 || tsql || oracle || (gauss && block))) {
      const lineEnd = text.indexOf('\n', i)
      const end = lineEnd < 0 ? text.length : lineEnd + 1
      const line = text.slice(i, end).trim()
      // SQL*Plus accepts this directive without a semicolon. Keep it
      // separate from the following DECLARE/BEGIN block on the same session.
      if (!executable && language === 'plsql' && /^SET\s+SERVEROUTPUT\s+(?:ON|OFF)(?:\s+SIZE\s+(?:UNLIMITED|\d+))?$/i.test(line)) {
        executable = writes = true
        words.push('SET')
        finish(end, end)
        continue
      }
      const command = !executable && (db2 ? /^--#SET\s+TERMINATOR\s+(\S+)\s*$/i.exec(line)
        : mysql && /^DELIMITER\s+(\S+)\s*$/i.exec(line))
      if (command || (tsql && /^GO(?:\s+--.*)?$/i.test(line)) || ((oracle || gauss) && /^\/(?:\s*--.*)?$/.test(line))) {
        if (command) delimiter = command[1]
        else if (lineComment && line.includes('--')) {
          const stop = lineEnd < 0 ? text.length : lineEnd
          lineComment(text.indexOf('--', i), text[stop - 1] === '\r' ? stop - 1 : stop)
        }
        finish(i, end)
        continue
      }
    }
    if (/\s/.test(c)) { i++; continue }
    if (c === ';') afterEnd = false
    if (!block && !level && text.startsWith(delimiter, i)) {
      finish(i, i + delimiter.length)
      continue
    }
    if ((c === '-' && next === '-' && (olap || dolphin || !mysql || !text[i + 2] || /\s/.test(text[i + 2]))) || ((mysql || clickhouse) && c === '#')) {
      const from = i
      while (i < text.length && text[i] !== '\r' && text[i] !== '\n') i++
      if (lineComment && c === '-') lineComment(from, i)
      continue
    }
    if (c === '/' && next === '*') {
      if (mysql && /^\/\*(?:M)?!/.test(text.slice(i, i + 4))) executable = writes = true
      if (language === 'tidb' && /^\/\*T!/i.test(text.slice(i, i + 4))) executable = writes = true
      i += 2
      let depth = 1
      while (depth && i < text.length) {
        if ((postgres || tsql) && text.startsWith('/*', i)) { depth++; i += 2 }
        else if (text.startsWith('*/', i)) { depth--; i += 2 }
        else i++
      }
      continue
    }

    // Skip intervening comments, then distinguish REPLACE(...) and
    // SHOW CREATE TABLE/VIEW from similarly named writes, as the Agent does.
    if (readArgument) {
      if (readArgument === 'column') writes ||= c === '('
      else if (readArgument === 'function' ? c !== '(' : !showCreateObject(text.slice(i, i + 12), language)) writes = true
      readArgument = undefined
    }
    executable = true
    if (c === '$' && (postgres || clickhouse || language === 'sql')) {
      tag.lastIndex = i
      const token = tag.exec(text)?.[0]
      if (token) {
        gaussDefinition = false
        const end = text.indexOf(token, i + token.length)
        tokens?.push({ from: i, to: end < 0 ? text.length : end + token.length, depth, word: '' })
        i = end < 0 ? text.length : end + token.length
        path = undefined
        continue
      }
    }
    if (oracle && /[qQ]/.test(c) && next === "'" && text[i + 2]) {
      const open = text[i + 2]
      const close = ({ '{': '}', '(': ')', '[': ']', '<': '>' } as Record<string, string>)[open] || open
      const end = text.indexOf(close + "'", i + 3)
      tokens?.push({ from: i, to: end < 0 ? text.length : end + 2, depth, word: '' })
      i = end < 0 ? text.length : end + 2
      path = undefined
      continue
    }
    if (c === "'" || c === '"' || (c === '`' && (mysql || hive || clickhouse || sqlite || visitor)) ||
        (c === '[' && (tsql || sqlite || (visitor && pastedBracket(text, i))))) {
      gaussDefinition = false
      const close = c === '[' ? ']' : c
      const escapes = clickhouse || (((mysql && !dolphin) || hive) && c !== '`') ||
        (postgres && c === "'" && /[eE]/.test(text[i - 1] || ''))
      const from = ++i
      while (i < text.length) {
        if (text[i] === close) {
          if (text[i + 1] === close) i += 2
          else { i++; break }
        } else if (escapes && text[i] === '\\' && i + 1 < text.length) i += 2
        else i++
      }
      // In MySQL and Hive, double quotes may delimit literal values. Only
      // treat them as names in an unambiguous table or qualified path.
      if (visitor?.quotedName && c !== "'" && text[i - 1] === close &&
          (c !== '"' || !(mysql || hive) || (component && path) || text[from - 2] === '.' || text[i] === '.'))
        visitor.quotedName(from - 1, i)
      if (c !== "'" && !(dolphin && c === '"')) {
        const name = text.slice(from, i - 1).replaceAll(close + close, close)
        identifier(name, from - 1, i, true)
        if (hive && c === '`' && hiveUnsafe.test(name.toUpperCase())) readArgument = 'column'
      }
      else {
        tokens?.push({ from: from - 1, to: i, depth, word: '' })
        path = undefined
      }
      continue
    }
    names.lastIndex = i
    let name = names.exec(text)?.[0]
    if (name) {
      // A custom delimiter may also be legal in unquoted MySQL identifiers.
      if (delimiter !== ';') {
        const pos = text.slice(i, i + name.length + delimiter.length).indexOf(delimiter)
        if (pos > 0 && pos < name.length) name = name.slice(0, pos)
      }
      identifier(name, i, i + name.length)
      i += name.length
    } else {
      tokens?.push({ from: i, to: i + 1, depth, word: c })
      if (c === '.' && path?.length) component = true
      else path = undefined
      if (c === '(') depth++
      else if (c === ')') { fromDepths.delete(depth); depth = Math.max(0, depth - 1) }
      else if (c === ',' && fromDepths.has(depth)) startReference()
      i++
    }
  }
  finish(text.length, text.length)
  return statements
}

type Span = { from: number, to: number }
type Edit = Span & { insert: string }
const namePart = /[\p{L}\p{N}\p{M}_$#]/u
const bracketName = /\[[\p{L}_][\p{L}\p{M}\p{N}_$]*\]/uy

// Pasted SQL may use a different quoting style. Do not turn array
// subscripts or ARRAY[...] constructors into SQL identifiers.
function pastedBracket(text: string, from: number) {
  bracketName.lastIndex = from
  if (!bracketName.test(text)) return false
  let end = from
  while (end && /\s/.test(text[end - 1])) end--
  if (!end) return true
  if (/[)\]"'`]/.test(text[end - 1])) return false
  if (!namePart.test(text[end - 1])) return true
  return /\b(?:SELECT|DISTINCT|AS|BY|FROM|JOIN|INTO|UPDATE|SET|TABLE|WHERE|ON|AND|OR|WHEN|THEN|ELSE|RETURNING)$/i
    .test(text.slice(Math.max(0, end - 12), end))
}

// Scan the whole document even for a selection: its first character may be
// inside a string, a procedural body or a multi-line comment. All offsets
// remain in the original document for a single undoable CodeMirror change.
function containingRange(text: string, ranges?: readonly Span[]) {
  const selected = ranges ?? [{ from: 0, to: text.length }]
  let index = 0
  return (from: number, to: number) => {
    while (index < selected.length && selected[index].to <= from) index++
    const range = selected[index]
    return range && from >= range.from && to <= range.to ? range : undefined
  }
}

function autoEscape(tokens: Token[], i: number, verb: string, language: EditorLanguage, keywords: ReadonlySet<string>) {
  const { word, path } = tokens[i]
  const prev = tokens[i - 1]?.word, next = tokens[i + 1]?.word
  if (/^(NEXTVAL|CURRVAL|ROWID|ROWNUM|LEVEL|SYSDATE|SYSTIMESTAMP|DUAL|CURRENT_DATE|CURRENT_TIME|CURRENT_TIMESTAMP)$/.test(word)) return false
  if (next === '(' && !(path && /^(INSERT|REPLACE)$/.test(verb)) && prev !== 'WITH') return false
  if (prev === 'COLLATE' || (next === 'BY' && /^(GROUP|ORDER|PARTITION|CONNECT|DISTRIBUTE|SORT|CLUSTER)$/.test(word))) return false
  if (prev === '.' || next === '.') return true
  // FROM and UPDATE may be followed by modifiers or another clause
  // instead of the table name (e.g. ON CONFLICT ... DO UPDATE SET).
  if (path) return !/^(LATERAL|ONLY|SET|LOW_PRIORITY|IGNORE|OUTFILE|DUMPFILE)$/.test(word)
  if (/^(DATE|TIME|TIMESTAMP|INTERVAL)$/.test(word) && next === '') return false
  if (/^(YEAR|MONTH|DAY|HOUR|MINUTE|SECOND)$/.test(word) && (next === 'FROM' || prev === '' || /\d/.test(prev))) return false
  if (/^(KEY|DUPLICATE)$/.test(word) && (prev === 'DUPLICATE' || next === 'KEY')) return false
  if (word === 'USER' && /^(mysql|mariadb|tidb|doris|starrocks)$/.test(language)) return true
  if ((word === 'DESC' || word === 'ASC') && (prev === 'SELECT' || prev === ',')) return true
  // Some dialects include common names such as ID and NAME in the keyword
  // list. Allow these in expressions, while leaving type casts intact.
  if (/^(ID|NAME|DATA|VALUE|KEY|ORDER|GROUP|ROLE|STATUS|TYPE|COMMENT|DESCRIPTION|DATE|TIME|NUMBER|YEAR|MONTH|DAY|COUNT|SIZE|POSITION|RANK|SYSTEM|ADMIN)$/.test(word))
    return !(prev === 'AS' && /^(DATE|TIME|NUMBER)$/.test(word))
  return !keywords.has(word)
}

// Work from the script scanner rather than splitting on punctuation. In
// particular the same-looking word can be a comment, bind name or literal.
export function sqlEscapeEdits(text: string, language: EditorLanguage, ranges: readonly Span[] | undefined,
  wrap: (name: string, manual: boolean) => string, keywords: ReadonlySet<string>): Edit[] {
  const tokens: Token[] = []
  const statements = scanSQL(text, language, tokens, {})
  const edits: Edit[] = []
  const selected = containingRange(text, ranges)
  let index = 0
  for (const statement of statements) {
    const automatic = /^(SELECT|WITH|INSERT|UPDATE|DELETE|REPLACE|MERGE|VALUES|EXPLAIN)$/.test(statement.verb)
    while (index < tokens.length && tokens[index].from < statement.to) {
      const i = index++
      const { from, to, name, word } = tokens[i]
      if (!name || !word || from < statement.from) continue
      const range = selected(from, to)
      if (!range) continue
      // Don't touch bind variables, numeric exponents, literal introducers,
      // temporary names or parts of a placeholder such as ${column}.
      if (/[:@$#%{\d]/.test(text[from - 1] ?? '') || /['"}]/.test(text[to] ?? '') || word.startsWith('%')) continue
      const manual = !!ranges && from === range.from && to === range.to
      if (!manual && (!automatic || !autoEscape(tokens, i, statement.verb, language, keywords))) continue
      edits.push({ from, to, insert: wrap(text.slice(from, to), manual) })
    }
  }
  return edits
}

export function sqlIdentifierQuoteEdits(text: string, language: EditorLanguage, ranges?: readonly Span[],
    allow?: (name: string, from: number, to: number) => boolean): Edit[] {
  const edits: Edit[] = []
  if (!/["`\[]/.test(text) || ranges?.length === 0) return edits
  const selected = containingRange(text, ranges)
  const plain = language === 'transactsql' || language === 'tsql'
    ? /^(?:##?)?[\p{L}_][\p{L}\p{M}\p{N}_$#]*$/u : /^[\p{L}_][\p{L}\p{M}\p{N}_$]*$/u
  scanSQL(text, language, undefined, { quotedName(from, to) {
    // Leave names with whitespace, embedded delimiters or dots quoted.
    const name = text.slice(from + 1, to - 1)
    if (!selected(from, to) || !plain.test(name) || (allow && !allow(name, from, to))) return
    // Edit only the delimiters so a caret inside a name stays on that letter.
    // Keep adjacent tokens separate in compact SQL such as SELECT[id]FROM[t].
    edits.push({ from, to: from + 1, insert: namePart.test(text[from - 1] ?? '') ? ' ' : '' },
      { from: to - 1, to, insert: namePart.test(text[to] ?? '') ? ' ' : '' })
  } })
  return edits
}

export function sqlLineCommentEdits(text: string, language: EditorLanguage, ranges?: readonly Span[]): Edit[] {
  const edits: Edit[] = []
  if (!text.includes('--') || ranges?.length === 0) return edits
  const selected = containingRange(text, ranges)
  scanSQL(text, language, undefined, { lineComment(from, to) {
    // Optimizer hints and Db2 client directives can change execution.
    if (text[from + 2] === '+' || (language === 'db2' && text[from + 2] === '#')) return
    const range = selected(from, to)
    if (!range) return

    while (from > range.from && /[^\S\r\n\uFEFF]/.test(text[from - 1])) from--
    if (!from || text[from - 1] === '\n' || text[from - 1] === '\r' || (from === 1 && text[0] === '\uFEFF')) {
      // Combine adjacent whole lines so the final comment at EOF can use
      // the break before the entire group, without overlapping edits.
      const previous = edits.at(-1)
      if (previous?.to === from && previous.from >= range.from) {
        from = previous.from
        edits.pop()
      }
      const end = to + (text.startsWith('\r\n', to) ? 2 : 1)
      if (end <= range.to) to = end
      else if (text[from - 1] === '\r' || text[from - 1] === '\n') {
        const start = from - (from >= 2 && text.startsWith('\r\n', from - 2) ? 2 : 1)
        if (start >= range.from) from = start
      }
    }
    edits.push({ from, to, insert: '' })
  } })
  return edits
}

export function atCursor(statements: Statement[], pos: number) {
  return statements.find((stmt, index) => pos < stmt.end ||
    (pos === stmt.end && statements[index + 1]?.from !== pos)) ?? statements[statements.length - 1]
}

// Only search SQL tokens, never text inside a literal or comment. Prefer a
// declaration in this statement (CTE, projection or table alias), then the
// nearest other occurrence. Keep offsets in the unsplit editor document.
function localIdentifier(tokens: Token[], statement: Statement, token: Token, comparable: (name: string) => string,
  literal: (part: Token) => boolean): Span | undefined {
  const name = comparable(token.name!)
  let best: Token | undefined
  let rank = Infinity
  for (let i = 0; i < tokens.length; i++) {
    const part = tokens[i]
    if (part === token || !part.name || literal(part) || comparable(part.name) !== name) continue
    const prev = tokens[i - 1]?.word, next = tokens[i + 1]?.word
    const definition = part.aliasOf || prev === 'AS' || prev === ')' ||
      /^(TABLE|VIEW|DECLARE)$/.test(prev) ||
      (/^(WITH|RECURSIVE|,)$/.test(prev) && (next === 'AS' || next === '('))
    const same = part.from >= statement.from && part.to <= statement.to
    const score = (same ? 0 : 4) + (definition ? 0 : 2) + (part.depth === token.depth ? 0 : 1)
    if (score < rank || (score === rank && best && Math.abs(part.from - token.from) < Math.abs(best.from - token.from))) {
      rank = score
      best = part
    }
  }
  if (best) return { from: best.from, to: best.to }
}

// Resolve only the query block containing the pointed character. Sibling
// SELECTs and subqueries may use the same aliases for unrelated tables.
export function identifierAt(text: string, language: EditorLanguage, pos: number) {
  const tokens: Token[] = []
  const statement = atCursor(splitSQL(text, language, tokens), pos)
  if (!statement) return
  const parts = tokens.filter(t => t.from >= statement.from && t.to <= statement.to)
  const index = parts.findIndex(t => t.from <= pos && pos < t.to)
  const token = parts[index]
  if (!token?.name) return
  const quotedStrings = /^(mysql|mariadb|tidb|hive|doris|starrocks)$/.test(language)
  const literal = (part: Token) => quotedStrings && text[part.from] === '"'
  if (literal(token)) return
  const span = { from: token.from, to: token.to,
    local: (comparable: (name: string) => string) => localIdentifier(tokens, statement, token, comparable, literal) }
  if (token.path || token.aliasOf)
    return { ...span, table: token.path ?? token.aliasOf! }
  if ((parts[index + 1]?.word === '(' && !/^(TABLE|VIEW|WITH|RECURSIVE)$/.test(parts[index - 1]?.word)) ||
      endFrom.test(token.word) || joinKeyword.test(token.word) ||
      /^(SELECT|FROM|INTO|INSERT|UPDATE|DELETE|AS|BY|AND|OR|NOT|IN|IS|NULL|TRUE|FALSE|CASE|WHEN|THEN|ELSE|END|DISTINCT|ALL|ASC|DESC|LIKE|BETWEEN|EXISTS|CREATE|TABLE|VIEW|ALTER|DROP|TRUNCATE|DESCRIBE|RECURSIVE)$/.test(token.word)) return
  const path = [token.name]
  for (let i = index; parts[i - 1]?.word === '.' && parts[i - 2]?.name; i -= 2)
    path.unshift(parts[i - 2].name!)
  const qualifier = parts[index + 1]?.word === '.'
  if (qualifier) {
    for (let i = index; parts[i + 1]?.word === '.' && parts[i + 2]?.name && parts[i + 3]?.word === '.'; i += 2)
      path.push(parts[i + 2].name!)
  }
  const column = qualifier ? undefined : path.pop()
  let start = index, depth = token.depth
  for (; start >= 0; start--) {
    const part = parts[start]
    if (part.depth > depth) continue
    depth = part.depth
    if (/^(SELECT|UPDATE|INSERT|DELETE)$/.test(part.word)) break
  }
  const sources = new Set<string[]>()
  for (let i = Math.max(0, start); i < parts.length; i++) {
    const part = parts[i]
    if (part.depth < depth || (part.depth === depth && /^(UNION|INTERSECT|EXCEPT|\))$/.test(part.word))) break
    if (part.depth === depth && part.path?.length) sources.add(part.path)
  }
  return { ...span, owner: path, column, sources: [...sources].map(ref => ({
    ref, alias: statement.aliases?.find(a => a.path === ref)?.name,
  })) }
}

// Reuse the dialect-aware scanner for source spans. The same path object is
// shared by every component and its alias, including quoted names with dots.
export function sqlContext(text: string, language: EditorLanguage, pos: number) {
  const tokens: Token[] = []
  const statement = atCursor(splitSQL(text, language, tokens), pos)
  if (!statement) return {}
  const parts = tokens.filter(t => t.from >= statement.from && t.to <= statement.to)
  const clicked = parts.find(t => t.path && t.from <= pos && pos <= t.to)?.path
  const index = parts.findIndex(t => t.word === '*' && (t.from === pos || t.to === pos))
  const before = parts.filter(t => t.to <= pos)
  const clause = before.findLast(t => /^(SELECT|FROM|JOIN|WHERE|ON|HAVING|GROUP|ORDER|LIMIT|UNION|RETURNING)$/.test(t.word))?.word
  if (index < 0) return { statement, clicked, clause }
  const star = parts[index]
  let previous = index - 1
  let qualifier = ''
  let owner: string | undefined
  if (parts[previous]?.word === '.') {
    owner = parts[previous - 1]?.name
    if (!owner) return { statement, clicked, clause }
    previous -= 2
    while (parts[previous]?.word === '.' && parts[previous - 1]?.name) previous -= 2
    qualifier = text.slice(parts[previous + 1].from, star.from)
  }
  if (!/^(SELECT|DISTINCT|ALL|,)$/.test(parts[previous]?.word)) return { statement, clicked, clause }
  const head = parts.slice(0, index).findLast(t => t.depth === star.depth &&
    /^(SELECT|FROM|WHERE|HAVING|ORDER|GROUP|RETURNING|\()$/.test(t.word))
  if (head?.word !== 'SELECT') return { statement, clicked, clause }
  const sources = new Set<string[]>()
  for (const t of parts.slice(index + 1)) {
    if (t.depth < star.depth || (t.depth === star.depth && /^(UNION|INTERSECT|EXCEPT|\))$/.test(t.word))) break
    if (t.depth === star.depth && /^(WHERE|GROUP|HAVING|ORDER|LIMIT|OFFSET|RETURNING)$/.test(t.word)) break
    if (t.depth === star.depth && t.path?.length) sources.add(t.path)
  }
  return { statement, clicked, clause, star: { from: star.from, owner, qualifier, sources: [...sources] } }
}

export type RunMode = 'statement' | 'script' | 'explain'
export function selectSQL(text: string, language: EditorLanguage, from: number, to: number, mode: RunMode) {
  if (mode === 'script') return splitSQL(text, language)
  if (from !== to) {
    return splitSQL(text.slice(from, to), language).map(stmt => ({
      ...stmt, from: stmt.from + from, to: stmt.to + from, end: stmt.end + from,
    }))
  }
  const selected = atCursor(splitSQL(text, language), from)
  return selected ? [selected] : []
}

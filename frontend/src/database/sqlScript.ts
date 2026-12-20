import type { SqlLanguage } from 'sql-formatter'

export interface Statement {
  sql: string
  from: number
  to: number
  end: number
  verb: string
  write: boolean
  references: string[][]
  aliases?: { name: string, path: string[] }[]
}

const read = /^(SELECT|VALUES|SHOW|DESCRIBE|DESC|EXPLAIN|TABLE|WITH)$/
const mutation = /^(CREATE|ALTER|RENAME|TRUNCATE|DROP|INSERT|UPDATE|DELETE|MERGE|REPLACE|UPSERT|CALL|EXEC|EXECUTE|COPY|INTO|LOCK|GRANT|REVOKE|SET|NEXTVAL|SETVAL)$/
const ident = /[\p{L}_][\p{L}\p{N}_$#]*/uy
const tag = /\$(?:[\p{L}_][\p{L}\p{N}_]*)?\$/uy
const endFrom = /^(WHERE|GROUP|HAVING|ORDER|LIMIT|OFFSET|UNION|INTERSECT|EXCEPT|RETURNING|FETCH|FOR|WINDOW|QUALIFY|SET|VALUES)$/
const joinKeyword = /^(JOIN|INNER|CROSS|LEFT|RIGHT|FULL|OUTER|NATURAL|ON|USING|WITH|PARTITION|USE|FORCE|IGNORE)$/

// Offsets use UTF-16, like CodeMirror. Statement delimiters are consumed locally,
// never sent to JDBC. Preserve comments for optimizer hints and escaped literals.
export function splitSQL(text: string, language: SqlLanguage = 'sql'): Statement[] {
  const mysql = language === 'mysql' || language === 'mariadb' || language === 'tidb'
  const postgres = language === 'postgresql'
  const oracle = language === 'plsql'
  const tsql = language === 'transactsql' || language === 'tsql'
  const sqlite = language === 'sqlite'
  const statements: Statement[] = []
  let start = 0, i = 0, delimiter = ';'
  let words: string[] = [], refs: string[][] = []
  let aliases: Statement['aliases']
  let depth = 0
  const fromDepths = new Set<number>()
  let path: string[] | undefined
  let component = false, executable = false, writes = false, block = false, triggerLevel = 0
  let readArgument: 'function' | 'object' | undefined

  function finish(to: number, end: number) {
    const raw = text.slice(start, to)
    const sql = raw.trim()
    if (executable && sql) {
      const from = start + raw.length - raw.trimStart().length
      statements.push({ sql, from, to: from + sql.length, end, verb: words[0] || 'SQL',
        write: writes || !!readArgument || !read.test(words[0]), references: refs.filter(parts => parts.length), aliases })
    }
    start = i = end
    executable = writes = block = component = false
    readArgument = undefined
    words = []
    refs = []
    aliases = undefined
    depth = 0
    fromDepths.clear()
    triggerLevel = 0
    path = undefined
  }
  function startReference() {
    if (refs.length >= 16) return
    path = []
    refs.push(path)
    component = true
  }
  function identifier(name: string, quoted = false) {
    const word = name.toUpperCase()
    if (path && component && path.length < 3) {
      path.push(name)
      component = false
    } else if (path?.length && !component && !quoted && word === 'AS') return
    else {
      if (path?.length && !component && (quoted || !(endFrom.test(word) || joinKeyword.test(word)))) {
        aliases ??= []
        aliases.push({ name, path })
      }
      path = undefined
    }
    if (quoted) return
    if (words.length < 6) words.push(word)
    if (mutation.test(word)) {
      if (word === 'REPLACE' && words.length > 1) readArgument = 'function'
      else if (mysql && word === 'CREATE' && words.length === 2 && words[0] === 'SHOW') readArgument = 'object'
      else writes = true
    }
    if (word === 'FROM') fromDepths.add(depth)
    else if (endFrom.test(word)) fromDepths.delete(depth)
    if (/^(FROM|JOIN|UPDATE|INTO)$/.test(word)) startReference()
    if (oracle && !block) {
      block = /^(BEGIN|DECLARE)$/.test(words[0]) ||
        /^CREATE (OR REPLACE )?((NON)?EDITIONABLE )?(FUNCTION|PROCEDURE|TRIGGER|PACKAGE|TYPE BODY)( |$)/.test(words.join(' '))
    }
    if (sqlite && /^CREATE (TEMP(ORARY)? )?TRIGGER( |$)/.test(words.join(' '))) {
      if (word === 'BEGIN' || word === 'CASE') triggerLevel++
      if (word === 'END') triggerLevel = Math.max(0, triggerLevel - 1)
    }
  }

  while (i < text.length) {
    const c = text[i]
    const next = text[i + 1]
    if ((i === 0 || text[i - 1] === '\n') && (mysql || tsql || oracle)) {
      const lineEnd = text.indexOf('\n', i)
      const end = lineEnd < 0 ? text.length : lineEnd + 1
      const line = text.slice(i, end).trim()
      const command = mysql && !executable && /^DELIMITER\s+(\S+)\s*$/i.exec(line)
      if (command || (tsql && /^GO(?:\s+--.*)?$/i.test(line)) || (oracle && line === '/')) {
        if (command) delimiter = command[1]
        finish(i, end)
        continue
      }
    }
    if (/\s/.test(c)) { i++; continue }
    if (!block && !triggerLevel && text.startsWith(delimiter, i)) {
      finish(i, i + delimiter.length)
      continue
    }
    if ((c === '-' && next === '-' && (!mysql || !text[i + 2] || /\s/.test(text[i + 2]))) || (mysql && c === '#')) {
      const end = text.indexOf('\n', i + 1)
      i = end < 0 ? text.length : end + 1
      continue
    }
    if (c === '/' && next === '*') {
      if (mysql && /^\/\*(?:M)?!/.test(text.slice(i, i + 4))) executable = writes = true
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
      if (readArgument === 'function' ? c !== '(' : !/^(TABLE|VIEW|DATABASE|SCHEMA)\b/i.test(text.slice(i, i + 10))) writes = true
      readArgument = undefined
    }
    executable = true
    if (c === '$' && (postgres || language === 'sql')) {
      tag.lastIndex = i
      const token = tag.exec(text)?.[0]
      if (token) {
        const end = text.indexOf(token, i + token.length)
        i = end < 0 ? text.length : end + token.length
        path = undefined
        continue
      }
    }
    if (oracle && /[qQ]/.test(c) && next === "'" && text[i + 2]) {
      const open = text[i + 2]
      const close = ({ '{': '}', '(': ')', '[': ']', '<': '>' } as Record<string, string>)[open] || open
      const end = text.indexOf(close + "'", i + 3)
      i = end < 0 ? text.length : end + 2
      path = undefined
      continue
    }
    if (c === "'" || c === '"' || ((mysql || sqlite) && c === '`') || ((tsql || sqlite) && c === '[')) {
      const close = c === '[' ? ']' : c
      const escapes = mysql || (postgres && c === "'" && /[eE]/.test(text[i - 1] || ''))
      const from = ++i
      while (i < text.length) {
        if (text[i] === close) {
          if (text[i + 1] === close) i += 2
          else { i++; break }
        } else if (escapes && text[i] === '\\' && i + 1 < text.length) i += 2
        else i++
      }
      if (c !== "'") identifier(text.slice(from, i - 1).replaceAll(close + close, close), true)
      else path = undefined
      continue
    }
    ident.lastIndex = i
    let name = ident.exec(text)?.[0]
    if (name) {
      // A custom delimiter may also be legal in unquoted MySQL identifiers.
      if (delimiter !== ';') {
        const pos = text.slice(i, i + name.length + delimiter.length).indexOf(delimiter)
        if (pos > 0 && pos < name.length) name = name.slice(0, pos)
      }
      identifier(name)
      i += name.length
    } else {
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

export function atCursor(statements: Statement[], pos: number) {
  return statements.find(stmt => pos <= stmt.end) ?? statements[statements.length - 1]
}

export type RunMode = 'statement' | 'script' | 'explain'
export function selectSQL(text: string, language: SqlLanguage, from: number, to: number, mode: RunMode) {
  if (mode === 'script') return splitSQL(text, language)
  if (from !== to) {
    return splitSQL(text.slice(from, to), language).map(stmt => ({
      ...stmt, from: stmt.from + from, to: stmt.to + from, end: stmt.end + from,
    }))
  }
  const selected = atCursor(splitSQL(text, language), from)
  return selected ? [selected] : []
}

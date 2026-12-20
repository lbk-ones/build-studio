import { dialect } from './dialect'
import { parserFor } from './sqlCompletion'
import { splitSQL } from './sqlScript'

// PostgreSQL function bodies, string escapes and Doris hints must not change
// when a formatter encounters syntax it doesn't recognize. Compare parsed
// tokens, preserving literal/comment bytes as well as statement boundaries.
function tokens(text: string, parser: ReturnType<typeof parserFor>) {
  const result: string[] = []
  let endString = -1
  parser.language.parser.parse(text).iterate({
    enter(node) {
      if (node.node.firstChild || node.from === node.to) return
      const raw = text.slice(node.from, node.to)
      const token = /^(Keyword|Type|Bool|Null)$/.test(node.name) ? raw.toUpperCase() : raw
      // PostgreSQL concatenates adjacent string literals separated by a newline.
      if (endString >= 0 && node.name === 'String')
        result.push(/[\r\n]/.test(text.slice(endString, node.from)) ? 'newline' : 'space')
      result.push(node.name, token)
      endString = node.name === 'String' ? node.to : -1
    },
  })
  return result
}

export function compatibleFormat(engine: string, source: string, formatted: string) {
  const { language } = dialect(engine)
  const original = splitSQL(source, language)
  const proposed = splitSQL(formatted, language)
  if (original.length !== proposed.length || original.some((s, i) =>
    s.write !== proposed[i].write || s.verb !== proposed[i].verb)) return false
  const parser = parserFor(engine)
  const left = tokens(source, parser), right = tokens(formatted, parser)
  return left.length === right.length && left.every((token, i) => token === right[i])
}

// MySQL formatters tend to collapse the native OLAP table definition into
// one line. Reflow only top-level clauses, never property strings or hints.
function olapLayout(engine: string, text: string) {
  if (!/\bCREATE\b/i.test(text)) return text
  const tree = parserFor(engine).language.parser.parse(text)
  const chunks: string[] = []
  let start = 0
  for (const statement of tree.topNode.getChildren('Statement')) {
    if (!/^CREATE\s+(?:EXTERNAL\s+)?(?:TABLE|MATERIALIZED\s+VIEW)\b/i.test(text.slice(statement.from, statement.from + 80))) continue
    for (let item = statement.firstChild; item; item = item.nextSibling) {
      if (item.name !== 'Keyword') continue
      const key = text.slice(item.from, item.to).toUpperCase()
      if (key === 'SELECT' || key === 'WITH') break
      if (!/^(ENGINE|DUPLICATE|UNIQUE|AGGREGATE|PRIMARY|PARTITION|DISTRIBUTED|PROPERTIES|BUILD|REFRESH|AS)$/.test(key)) continue
      chunks.push(text.slice(start, item.from).trimEnd(), '\n')
      start = item.from
    }
  }
  return chunks.length ? chunks.join('') + text.slice(start) : text
}

export async function formatSQL(engine: string, input: string) {
  const { language } = dialect(engine)
  const { format } = await import('sql-formatter')
  const formatter = language === 'doris' || language === 'starrocks' || language === 'opengauss-b' ? 'mysql'
    : language === 'iris' ? 'sql' : language === 'opengauss' ? 'postgresql' : language === 'dm' ? 'plsql' : language
  for (const keywordCase of ['upper', 'preserve'] as const) {
    const formatted = format(input, { language: formatter, keywordCase, tabWidth: 2,
      // IRIS %ID and %Dictionary.ClassDefinition are single identifiers.
      ...(language === 'iris' ? { paramTypes: { custom: [{ regex: '[%$][A-Za-z_][A-Za-z0-9_]*' }] } } : {}),
    })
    const text = language === 'doris' || language === 'starrocks' ? olapLayout(engine, formatted) : formatted
    if (compatibleFormat(engine, input, text)) return text
  }
  throw new Error('格式化会改变 SQL 内容，请缩小选区或手动调整')
}

import type { DBObject } from './api'
import { dialect, needsQuote, qualified } from './dialect.ts'
import { sqlIdentifierQuoteEdits } from './sqlScript.ts'

// Keep server text intact for schema changes, which match the native DDL.
// Only simplify actual identifier tokens in the display/editor copy. In
// particular, MySQL account names and quoted string values must survive.
export function displayDefinition(engine: string, sql: string) {
  const { language, quote } = dialect(engine)
  if (!sql.includes(quote)) return sql
  const edits = sqlIdentifierQuoteEdits(sql, language, undefined, (name, from, to) =>
    sql[from] === quote && sql[from - 1] !== '@' && sql[to] !== '@' && !needsQuote(engine, name))
  if (!edits.length) return sql
  const parts: string[] = []
  let at = 0
  for (const edit of edits) {
    parts.push(sql.slice(at, edit.from), edit.insert)
    at = edit.to
  }
  return parts.join('') + sql.slice(at)
}

// Preserve the original DDL. Only transform the editable draft for dialects
// that have an in-place replacement statement.
export function definitionDraft(engine: string, object: DBObject, sql: string, version = '') {
  if (engine === 'sqlserver')
    return sql.replace(/^(\s*)CREATE\s+(?:OR\s+ALTER\s+)?(?=(?:PROC(?:EDURE)?|FUNCTION|TRIGGER)\b)/i, '$1ALTER ')
  if ((engine === 'mariadb' && Number.parseInt(version) >= 10 && /^(FUNCTION|PROCEDURE|TRIGGER|EVENT)$/.test(object.type)) ||
      (engine === 'postgresql' && object.type === 'TRIGGER' && Number.parseInt(version) >= 14) ||
      (engine === 'clickhouse' && object.type === 'FUNCTION'))
    return sql.replace(/^(\s*)CREATE\s+(?!OR\b)/i, '$1CREATE OR REPLACE ')
  if ((['mysql', 'oceanbase'].includes(engine) && /^(FUNCTION|PROCEDURE|TRIGGER|EVENT)$/.test(object.type)) ||
      (engine === 'sqlite' && /^(TRIGGER|INDEX)$/.test(object.type))) {
    // Keep the optional DROP commented out even for unusual names.
    const name = qualified(engine, object)
    if (!/[\r\n\u2028\u2029]/.test(name)) {
      return '-- 修改前请备份并核对当前库、权限和依赖。需要重建时，请手动取消下行注释，再运行整个脚本。\n-- DROP ' +
        object.type + ' ' + name + ';\n' + sql
    }
  }
  return sql
}

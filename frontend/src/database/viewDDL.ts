import type { Column, DBObject } from './api'
import { dialect, qualified, quote } from './dialect.ts'

const utf8 = new TextEncoder()

// Leave space for the prefix even when the original name is at the server's
// limit. Count Unicode code points unless this family limits UTF-8 bytes.
function fitName(engine: string, name: string) {
  const language = dialect(engine).language
  const bytes = ['postgresql', 'opengauss', 'opengauss-b'].includes(language) ? 63 : engine === 'oracle' ? 128 : 0
  if (bytes) {
    let size = 0, result = ''
    for (const char of name) {
      size += utf8.encode(char).length
      if (size > bytes) break
      result += char
    }
    return result
  }
  const limit = ['mysql', 'mariadb', 'tidb'].includes(language) ? 64 : engine === 'sqlserver' ? 128 : 0
  return limit ? Array.from(name).slice(0, limit).join('') : name
}

export function defaultViewName(engine: string, source: string) {
  return fitName(engine, 'v_' + source)
}

// Keep untrusted remarks inside one SQL line. In Hive even a comment can
// contain a variable expression that is expanded before parsing.
function note(engine: string, value = '') {
  const text = value.replace(/[\u0000-\u001f\u007f-\u009f\u2028\u2029]+/gu, ' ').trim()
  return engine === 'hive' ? text.replaceAll('${', '$ {') : text
}

function commentKind(engine: string) {
  if (['postgres', 'postgresql', 'opengauss', 'gaussdb'].includes(engine)) return 'VIEW'
  if (['h2', 'oracle', 'db2'].includes(engine)) return 'TABLE'
  return ''
}

export function buildViewDDL(engine: string, table: DBObject, columns: readonly Column[],
  name = defaultViewName(engine, table.name), nativeComments = true) {
  const identifier = (value: string) => value && !/[\x00-\x1f\x7f\u2028\u2029]/u.test(value)
    && !(engine === 'hive' && value.includes('${'))
    && !(engine === 'clickhouse' && value.includes('\\'))
  const invalid = (issue: string) => ({ sql: '', issue, comments: 0 })
  if (!identifier(name) || name !== name.trim()) return invalid('请输入有效的视图名，不能带首尾空白、换行或控制字符')
  if (name === table.name) return invalid('视图名不能与源表名相同')
  if (name !== fitName(engine, name)) return invalid('视图名超过当前数据库的长度限制，请缩短名称')
  if (!columns.length) return invalid('没有可用字段，请重新读取表结构')
  if ([table.catalog, table.schema].some(value => value && !identifier(value)) || columns.some(c => !identifier(c.name)))
    return invalid('模式、库名或字段名无法安全写入当前数据库的 DDL')
  if (new Set(columns.map(c => c.name)).size !== columns.length) return invalid('表结构包含重名字段，请核对后重试')

  // SQL Server accepts schema.view in the current database. Do not switch
  // databases or introduce USE / GO before the CREATE VIEW batch.
  const target = qualified(engine, { ...table, name, catalog: engine === 'sqlserver' ? '' : table.catalog })
  const sql: string[] = []
  const comments: string[] = []
  const kind = commentKind(engine)
  function comment(subject: string, value: string) {
    if (!kind || !value) return
    const escaped = value.replaceAll("'", "''")
    const literal = kind === 'VIEW' && escaped.includes('\\')
      ? "E'" + escaped.replaceAll('\\', '\\\\') + "'" : "'" + escaped + "'"
    comments.push('COMMENT ON ' + subject + ' IS ' + literal + ';')
  }
  if (engine === 'sqlserver' && table.catalog) sql.push('-- 目标数据库 ' + note(engine, table.catalog))
  const description = note(engine, table.comment)
  if (description) sql.push('-- ' + description)
  comment(kind + ' ' + target, description)
  sql.push('CREATE VIEW ' + target + ' AS', 'SELECT')
  columns.forEach((column, index) => {
    const alias = quote(engine, column.name)
    const description = note(engine, column.comment)
    const comma = index + 1 < columns.length ? ',' : ''
    sql.push('  NULL AS ' + alias + comma + (description ? ' -- ' + description : ''))
    comment('COLUMN ' + target + '.' + alias, description)
  })
  if (engine === 'oracle' || engine === 'dm') sql.push('FROM DUAL')
  if (engine === 'db2') sql.push('FROM SYSIBM.SYSDUMMY1')
  if (engine === 'gbase') sql.push('FROM systables')
  sql.push('WHERE 1 = 0;')
  if (nativeComments && comments.length) sql.push('', ...comments)
  return { sql: sql.join('\n'), issue: '', comments: comments.length }
}

import type { Column, DBObject } from './api'
import { objectKey } from './dialect.ts'

// The browser retains previous pages for completion. Merge a bounded name
// lookup with those pages, keeping same-named objects in different schemas.
export function previewTables(local: DBObject[], remote: DBObject[], text: string) {
  const query = text.trim().toLowerCase()
  const byKey = new Map<string, DBObject>()
  for (const item of [...local, ...remote]) {
    if (/(TABLE|VIEW)$/i.test(item.type)) byKey.set(objectKey(item), item)
  }
  const groups: DBObject[][] = [[], [], [], []]
  for (const item of byKey.values()) {
    const name = item.name.toLowerCase()
    if (name === query) groups[0].push(item)
    else if (name.startsWith(query)) groups[1].push(item)
    else if (name.includes(query)) groups[2].push(item)
    else if (item.comment?.toLowerCase().includes(query)) groups[3].push(item)
  }
  return groups.flat()
}

// Older Agents can return the JDBC code alone or the vendor's alias.
export function columnType({ type, jdbcType }: Pick<Column, 'type' | 'jdbcType'>) {
  if (!type?.trim()) return ({ 1: 'CHAR', '-15': 'NCHAR', 12: 'VARCHAR', '-9': 'NVARCHAR' } as Record<number, string>)[jdbcType] || ''
  return type.replace(/^(BPCHAR|CHARACTER|NATIONAL CHAR(?:ACTER)?)( VARYING)?(?=\s*\(|$)/i,
    (_, base, varying) => (/^N/i.test(base) ? 'N' : '') + (varying ? 'VARCHAR' : 'CHAR'))
}

export function previewType(column: Column) {
  const { size, scale } = column
  const type = columnType(column)
  if (size > 0 && Number.isInteger(size)) {
    if (/^(DECIMAL(?:V[23])?|NUMERIC|NUMBER|DEC|FIXED)$/i.test(type) && scale != null &&
        Number.isInteger(scale) && scale >= 0 && scale <= size) return `${type}(${size},${scale})`
    if (/^(N?(VAR)?CHAR2?|VARBINARY|BINARY)$/i.test(type) && size < 2147483647) return `${type}(${size})`
  }
  return type
}

export function previewColumns(columns: Column[], text: string) {
  const query = text.trim().toLowerCase()
  return query ? columns.filter(c => [c.name, previewType(c), c.comment].some(v => v?.toLowerCase().includes(query))) : columns
}

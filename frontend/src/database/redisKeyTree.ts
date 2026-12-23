import type { DBObject } from './api'
import type { CatalogObject } from './metadata.ts'

// Prefixes are display rows only. The object on a leaf still owns its
// original full key, type and database, including any leading/trailing ':'.
export type ObjectRow = {
  id: string
  object?: DBObject
  label?: string
  prefix?: string
  depth?: number
  parent?: number
  open?: boolean
  count?: number
}

export function redisKeyRows(entries: CatalogObject[], toggled: ReadonlySet<string>, searching: boolean) {
  const rows: ObjectRow[] = []
  function append(keys: CatalogObject[], start: number, depth: number, parent?: number) {
    const groups = new Map<string, CatalogObject[]>()
    const leaves: CatalogObject[] = []
    // Split only visible prefixes. Keep an unusually deep suffix intact so
    // a long string of separators cannot build an unbounded tree on search.
    for (const entry of keys) {
      const key = entry.object.name
      const end = depth < 32 ? key.indexOf(':', start) : -1
      if (end < 0) {
        leaves.push(entry)
        continue
      }
      const prefix = key.slice(0, end + 1)
      const children = groups.get(prefix)
      if (children) children.push(entry)
      else groups.set(prefix, [entry])
    }
    for (const [prefix, children] of groups) {
      const id = JSON.stringify(['redis-prefix', children[0].object.catalog, prefix])
      const open = toggled.has(id) !== searching
      const index = rows.length
      rows.push({ id, prefix, depth, parent, open, count: children.length, label: prefix.slice(start, -1) || '（空）' })
      if (open) append(children, prefix.length, depth + 1, index)
    }
    for (const { id, object } of leaves)
      rows.push({ id, object, depth, parent, label: object.name.slice(start) || '（空）' })
  }
  append(entries, 0, 0)
  return rows
}

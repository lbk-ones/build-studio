import type { Profile } from './api'
import type { Namespace, Scope } from './metadata'

const key = (id: string) => 'build-studio.sql.scopes.' + id

export function clearScopeSelection(id: string) {
  if (!id) return
  try { localStorage.removeItem(key(id)) } catch { /* Storage is optional. */ }
}

// Only a catalog above a database gets a picker per catalog. A fixed JDBC
// catalog above schemas (H2, generic JDBC) still uses the connection picker.
export function browserLevels(levels: Namespace[]) {
  const database = levels.findIndex(level => level.kind === 'DATABASE' && level.field && level.selectable)
  const parent = levels.find((level, index) => level.kind === 'CATALOG' && index < database)
  const primaryIndex = parent ? database : levels.findIndex(level => level.selectable && level.field)
  return { parent, primaryIndex, catalogField: parent?.selectable ? parent.field : undefined }
}

export function scopeSelection(profile: Pick<Profile, 'id' | 'agentId'>, engine: string, levels: Namespace[], base: Scope) {
  const fields = levels.flatMap(level => level.selectable && level.field ? [level.field] : [])
  const { catalogField } = browserLevels(levels)
  const context = [profile.agentId, engine, ...levels.map(({ kind, field, name, selectable }) =>
    [kind, field, selectable ? true : (field ? base[field] : name)])]

  function read(): Scope[] {
    if (!profile.id || !fields.length) return []
    try {
      const saved = JSON.parse(localStorage.getItem(key(profile.id)) || 'null')
      if (!Array.isArray(saved?.paths) || JSON.stringify(saved.context) !== JSON.stringify(context)) return []
      const seen = new Set<string>()
      const result: Scope[] = []
      for (const path of saved.paths) {
        if (!Array.isArray(path) || path.length !== fields.length || !path[0] ||
          !path.every(name => typeof name === 'string') || (catalogField && !path[1])) continue
        // A catalog owns multiple databases. SQL Server instead has one
        // selected schema per database.
        const id = catalogField ? JSON.stringify(path) : path[0]
        if (seen.has(id)) continue
        const scope = { ...base }
        fields.forEach((field, i) => { scope[field] = path[i] })
        seen.add(id)
        result.push(scope)
      }
      return result
    } catch { return [] }
  }

  function restore() {
    const saved = read()
    if (!saved.length) return [base]
    if (catalogField && !saved.some(item => item[catalogField] === base[catalogField])) saved.unshift(base)
    return saved
  }

  function save(scopes: Scope[], parent?: Scope) {
    if (!profile.id || !fields.length) return
    // Neither automatic defaults nor temporary result-location branches in
    // another catalog should turn into saved choices.
    if (catalogField && parent) {
      const other = read().filter(item => item[catalogField] !== parent[catalogField])
      scopes = [...other, ...scopes]
    }
    if (!scopes.length) return clearScopeSelection(profile.id)
    const paths = scopes.map(scope => fields.map(field => scope[field]))
    try { localStorage.setItem(key(profile.id), JSON.stringify({ context, paths })) }
    catch { /* The current tree remains usable when storage is unavailable. */ }
  }

  return { restore, save }
}

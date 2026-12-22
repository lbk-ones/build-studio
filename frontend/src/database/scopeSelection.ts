import type { Profile } from './api'
import type { Namespace, Scope } from './metadata'

const key = (id: string) => 'build-studio.sql.scopes.' + id

export function clearScopeSelection(id: string) {
  if (!id) return
  try { localStorage.removeItem(key(id)) } catch { /* Storage is optional. */ }
}

// Persist only the selectable names. Fixed parents (e.g. a PostgreSQL
// database or a Doris catalog) must still match the live connection.
export function scopeSelection(profile: Pick<Profile, 'id' | 'agentId'>, engine: string, levels: Namespace[], base: Scope) {
  const fields = levels.flatMap(level => level.selectable && level.field ? [level.field] : [])
  const context = [profile.agentId, engine, ...levels.map(({ kind, field, name, selectable }) =>
    [kind, field, selectable ? true : (field ? base[field] : name)])]

  function restore(): Scope[] {
    if (!profile.id || !fields.length) return [base]
    try {
      const saved = JSON.parse(localStorage.getItem(key(profile.id)) || 'null')
      if (!Array.isArray(saved?.paths) || JSON.stringify(saved.context) !== JSON.stringify(context)) return [base]
      const seen = new Set<string>()
      const result: Scope[] = []
      for (const path of saved.paths) {
        if (!Array.isArray(path) || path.length !== fields.length || !path[0] || seen.has(path[0]) ||
          !path.every(name => typeof name === 'string')) continue
        const scope = { ...base }
        fields.forEach((field, i) => { scope[field] = path[i] })
        seen.add(path[0])
        result.push(scope)
      }
      return result.length ? result : [base]
    } catch { return [base] }
  }

  function save(scopes: Scope[]) {
    if (!profile.id || !fields.length) return
    if (!scopes.length) return clearScopeSelection(profile.id)
    const paths = scopes.map(scope => fields.map(field => scope[field]))
    try { localStorage.setItem(key(profile.id), JSON.stringify({ context, paths })) }
    catch { /* The current tree remains usable when storage is unavailable. */ }
  }

  return { restore, save }
}

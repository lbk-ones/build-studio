import { computed, shallowReactive } from 'vue'
import type { DBObject, Response } from './api'
import { objectKey } from './dialect.ts'

// A result's labels alone have no primary-key, default or generated-column
// guarantees. Allow JDBC case folding only when it is unambiguous.
export function completeColumns(description?: Response, data?: Response) {
  if (!description?.columns?.length || description.error || description.truncated || description.more) return false
  const names = description.columns.map(c => c.name)
  const exact = new Set(names)
  if (exact.size !== names.length || names.some(name => !name)) return false
  if (!data) return true
  const fields = data.columns.map(c => c.name)
  if (fields.length !== names.length || fields.some(name => !name) || new Set(fields).size !== fields.length) return false
  if (fields.every(name => exact.has(name))) return true
  const folded = new Set(names.map(name => name.toLowerCase()))
  const labels = new Set(fields.map(name => name.toLowerCase()))
  return folded.size === names.length && labels.size === fields.length && [...labels].every(name => folded.has(name))
}

// One cache per session. Keep in-flight reads separate so eviction cannot
// cancel an active reader or admit a response after an explicit refresh.
export function createDescriptionCache() {
  const entries = shallowReactive(new Map<string, { table: DBObject, response: Response, bytes: number }>())
  const pending = new Map<string, { table: DBObject, promise: Promise<Response> }>()
  const columns = computed(() => new Map(Array.from(entries, ([key, entry]) => [key, entry.response.columns])))
  let bytes = 0

  function drop(key: string) {
    bytes -= entries.get(key)!.bytes
    entries.delete(key)
  }

  function invalidate(matches: (table: DBObject) => boolean) {
    for (const [key, entry] of pending) if (matches(entry.table)) pending.delete(key)
    for (const [key, entry] of entries) if (matches(entry.table)) drop(key)
  }

  function get(table: DBObject) {
    return entries.get(objectKey(table))?.response
  }

  function load(table: DBObject, fetch: () => Promise<Response>) {
    const key = objectKey(table)
    const cached = entries.get(key)
    if (cached) return Promise.resolve(cached.response)
    const active = pending.get(key)
    if (active) return active.promise
    const promise = fetch().then(response => {
      if (pending.get(key)?.promise !== promise) throw new Error('对象结构已失效，请重新读取')
      if (completeColumns(response)) {
        // Include defaults, comments and index/foreign key lists in the budget.
        const size = JSON.stringify(response).length * 2
        while (entries.size && (entries.size >= 160 || bytes + size > 16 * 1024 * 1024))
          drop(entries.keys().next().value!)
        entries.set(key, { table, response, bytes: size })
        bytes += size
      }
      return response
    }).finally(() => {
      if (pending.get(key)?.promise === promise) pending.delete(key)
    })
    pending.set(key, { table, promise })
    return promise
  }
  return { columns, get, load, invalidate }
}

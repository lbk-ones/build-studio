import type { Request, Response } from './api'
import { namespacePath, scopeKey, virtualGroup, type CatalogObject, type Namespace, type Scope } from './metadata.ts'
import { objectFolders } from './objectFolders.ts'
import { browserLevels } from './scopeSelection.ts'

export function createFolders(engine: string, info: Response, owner?: Scope) {
  // An initial page of 100 tables would push the remaining catalogs out
  // of view. In a multi-catalog tree fetch relations only on demand.
  const multi = info.metadata?.namespaces?.some(level => level.kind === 'CATALOG' && level.selectable)
  return objectFolders(engine, info.metadata).filter(folder => owner ? !folder.global : folder.global).map(folder => ({
    ...folder, ...virtualGroup(owner ? scopeKey(owner) : 'server', folder.kind),
    owner, open: !multi && folder.kind === 'TABLE', loading: false, loaded: false, problem: '',
    entries: [] as CatalogObject[], offset: 0, end: 0, previous: [] as number[], more: false, exact: '', requestId: 0,
  }))
}
export type FolderState = ReturnType<typeof createFolders>[number]

// These shortcuts do not advertise a new object type to a JDBC worker.
export const dorisInspections = [
  { label: 'FE 节点', sql: 'SHOW FRONTENDS' },
  { label: 'BE 节点', sql: 'SHOW BACKENDS' },
  { label: '连接与会话', sql: 'SHOW FULL PROCESSLIST' },
  { label: '运行中查询', sql: 'SHOW PROC "/current_queries"' },
  { label: '库表统计', sql: 'SHOW PROC "/statistic"' },
] as const

export type Branch = {
  id: string
  kind: string
  name: string
  children: Branch[]
  folders: FolderState[]
  owner?: Scope
  serverTools?: boolean
  picker?: { parent: Scope, names: string[], field: keyof Scope }
  childPicker?: { field: keyof Scope, index: number }
}

export function scopePath(levels: Namespace[], owner: Scope) {
  return namespacePath(levels, owner).map((level, index) => ({
    ...level, index, id: JSON.stringify([index, level.kind, level.id]),
  })).filter(level => level.name || level.selectable)
}

// Namespace nodes are shared by all their selected descendants. Display
// groups do not participate in object identities or change request scopes.
export function objectTree(levels: Namespace[], scopes: Scope[], catalogs: string[], defaults: Scope,
  folders: FolderState[], serverTools = false) {
  const branch = (id: string, kind: string, name: string): Branch => ({ id, kind, name, children: [], folders: [] })
  const root = branch('root', '', '')
  const nodes = new Map<string, Branch>()
  function child(parent: Branch, id: string, kind: string, name: string) {
    let item = nodes.get(id)
    if (!item) {
      item = branch(id, kind, name)
      nodes.set(id, item)
      parent.children.push(item)
    }
    return item
  }
  const { parent: catalog, primaryIndex: primary, catalogField: field } = browserLevels(levels)
  const byOwner = new Map<string, FolderState[]>()
  for (const folder of folders) {
    const key = folder.owner ? scopeKey(folder.owner) : 'server'
    const items = byOwner.get(key)
    if (items) items.push(folder)
    else byOwner.set(key, [folder])
  }
  const databases = new Map<Branch, Scope[]>()
  function append(owner: Scope, picker?: Branch['picker']) {
    let current = root, database: Branch | undefined
    for (const level of scopePath(levels, owner)) {
      current = child(current, level.id, level.kind, level.name)
      if (level.index >= primary && primary !== -1) current.owner = owner
      if (level.index === primary && picker) current.picker = picker
      if (level.selectable && level.field && level.index > primary && primary !== -1)
        current.childPicker = { field: level.field, index: level.index }
      if (level.kind === 'DATABASE') {
        if (catalog && !level.name) return // The picker is the only control until a database is selected.
        database = current
      }
    }
    current.folders = (byOwner.get(scopeKey(owner)) ?? []).filter(folder => folder.relation)
    const parent = database ?? current
    const owners = databases.get(parent)
    if (owners) owners.push(owner)
    else databases.set(parent, [owner])
  }
  const database = levels[primary]?.field
  if (catalog && database) {
    const groups = new Map<string, Scope[]>()
    if (field) for (const name of [defaults[field], ...catalogs]) if (name) groups.set(name, [])
    for (const scope of scopes) {
      const name = field ? scope[field] : ''
      if (!name && !scope[database] && groups.size) continue
      if (!groups.has(name)) groups.set(name, [])
      if (scope[database]) groups.get(name)!.push(scope)
    }
    for (const [name, owners] of groups) {
      const parent = field ? { ...defaults, [field]: name, [database]: '' } : defaults
      const picker = { parent, field: database, names: owners.map(scope => scope[database]) }
      if (!owners.length) append(parent, picker)
      else owners.forEach((item, index) => append(item, index === 0 ? picker : undefined))
    }
  } else for (const owner of scopes) append(owner)

  for (const [parent, owners] of databases) {
    const databaseFolders = (byOwner.get(scopeKey(owners[0])) ?? []).filter(f => f.databaseScoped)
    const locals = owners.map(owner => ({
      owner, items: (byOwner.get(scopeKey(owner)) ?? []).filter(f => !f.relation && !f.databaseScoped),
    })).filter(row => row.items.length)
    if (!databaseFolders.length && !locals.length) continue
    const group = child(parent, virtualGroup(parent.id, 'database').id, 'GROUP', 'Database Objects')
    // Database-level objects (extensions, database roles) have no schema.
    // Multiple selected schemas share one directory and one page request.
    group.folders = databaseFolders
    for (const { owner, items } of locals) {
      // For multiple schemas retain the real owner of every routine/index.
      const local = owners.length === 1 ? group :
        child(group, virtualGroup(group.id, owner.schema).id, 'SCHEMA', owner.schema)
      local.owner = owner
      local.folders.push(...items)
    }
  }
  const serverFolders = byOwner.get('server')
  if (serverFolders?.length || serverTools) {
    const server = child(root, virtualGroup(root.id, 'server').id, 'GROUP', 'Server Objects')
    server.folders = serverFolders ?? []
    server.serverTools = serverTools
  }
  return { root, nodes }
}

export async function listCatalogs(request: (req: Request) => Promise<Response>, field: keyof Scope,
  current: () => boolean) {
  const names = new Set<string>()
  let offset = 0
  while (current()) {
    const result = await request({ action: field === 'schema' ? 'schemas' : 'catalogs', limit: 150, offset })
    const previous = names.size
    for (const item of result.objects) if (item.name) names.add(item.name)
    if (!result.more || names.size === previous) break
    offset += result.objects.length
  }
  return [...names]
}

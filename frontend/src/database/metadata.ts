import type { DBMetadata, DBObject, Response } from './api'
import { referencedTable } from './dialect.ts'
import { metadataTemplate } from './engineTemplate.ts'

export type Scope = Pick<DBObject, 'catalog' | 'schema'>
// Only JDBC-selectable levels need a physical binding. An adapter may
// contribute any number of fixed ancestors, e.g. a container or a service.
export type Namespace = { kind: string, field?: keyof Scope, selectable?: boolean, name?: string }
export type Path = readonly (readonly [kind: string, name: string, specificName?: string])[]
type Category = 'namespace' | 'object' | 'member' | 'server' | 'storage' | 'virtual'

export interface Identity {
  id: string
  category: Category
  ownerId?: string
}
export interface CatalogObject extends Identity {
  object: DBObject
  path: Path
}
export interface Member extends CatalogObject {
  columns?: string[]
  reference?: { target: CatalogObject, columns: string[] }
}

export function capabilities(engine: string, metadata?: DBMetadata | null, database = '') {
  const template = metadataTemplate(engine)
  // Missing metadata means legacy. A negotiated empty list really is empty.
  const levels = metadata ? metadata.namespaces ?? [] :
    template.namespaces.filter(level => !(level.kind === 'CATALOG' && level.selectable))
  const namespaces: Namespace[] = levels.map(({ field, name, kind, selectable }) =>
    field === 'catalog' || field === 'schema' ? { kind, field, selectable, ...(name && { name }) }
      : { kind, name: name || (field === 'database' ? database : '') })
  const kinds = metadata ? metadata.kinds ?? [] :
    template.kinds.filter(kind => !template.globals?.[kind] || kind === 'FUNCTION')
  const globals = metadata?.globals ?? template.globals
  const globalCategory = (kind: string) => {
    const value = globals?.[kind]
    if (value === 'server' || value === 'storage') return value
  }
  const databaseScoped = (kind: string) => globals?.[kind] === 'database'
  return { namespaces, kinds: [...new Set(kinds)], globalCategory, databaseScoped }
}

export function relationKind(table: Pick<DBObject, 'type'>, kinds?: readonly string[]) {
  const kind = table.type.toUpperCase()
  // MongoDB views are read with find, never with JDBC table operations.
  if (kind === 'MONGO VIEW') return
  if (kind === 'FOREIGN TABLE' && (!kinds || kinds.includes(kind))) return kind
  if (kind === 'MATERIALIZED VIEW') return kind
  if (kind === 'VIEW' || kind.endsWith(' VIEW')) return 'VIEW'
  if (kind === 'TABLE' || kind.endsWith(' TABLE') ||
      ['GLOBAL TEMPORARY', 'LOCAL TEMPORARY', 'SYSTEM VERSIONED'].includes(kind)) return 'TABLE'
}

export function contextFor(engine: string, connection: Scope): Scope {
  return { catalog: connection.catalog || (engine === 'sqlite' ? 'main' : ''), schema: connection.schema || '' }
}

export function changeLevel(levels: Namespace[], context: Scope, index: number, name: string) {
  const next = { ...context }
  for (let i = index; i < levels.length; i++) {
    const step = levels[i]
    if (step.selectable && step.field) next[step.field] = i === index ? name : ''
  }
  return next
}

function levelName(level: Namespace, context: Scope) {
  return (level.field && context[level.field]) || level.name || ''
}

export function namespacePath(levels: Namespace[], context: Scope) {
  const path: Path[number][] = []
  return levels.map(level => {
    const name = levelName(level, context)
    const ownerId = JSON.stringify(path)
    if (name) path.push([level.kind, name])
    return { ...level, name, ownerId, id: JSON.stringify(path), category: 'namespace' as const }
  })
}

function entity(parent: Path, object: DBObject, category: Category): CatalogObject {
  // A table-like owner may be a view (e.g. an INSTEAD OF trigger). JDBC
  // exposes the owner's name without a subtype. Both share a namespace.
  const kind = relationKind(object) ? 'RELATION' : object.type
  const part: Path[number] = object.specificName
    ? [kind, object.name, object.specificName] : [kind, object.name]
  const path = [...parent, part]
  return { object, path, category, id: JSON.stringify(path), ownerId: JSON.stringify(parent) }
}

// A schema-wide index listing and a table's index member have the same
// identity. A display folder never becomes a real object's owner.
export function catalogObject(levels: Namespace[], object: DBObject, global?: 'server' | 'storage'): CatalogObject {
  if (global) return entity([], object, global)
  const path: Path[number][] = []
  for (const level of levels) {
    const name = levelName(level, object)
    if (name) path.push([level.kind, name])
  }
  if (object.ownerTable) path.push(['RELATION', object.ownerTable])
  return entity(path, object, object.ownerTable ? 'member' : 'object')
}

export function virtualGroup(owner: string, kind: string): Identity {
  return { id: JSON.stringify(['group', owner, kind]), category: 'virtual' }
}

// References belong to individual constraints. Direct dependencies can also
// exist without a constraint (e.g. a view). Never expand the graph recursively.
export function describeObject(levels: Namespace[], table: CatalogObject,
  description: Pick<Response, 'columns' | 'indexes' | 'foreignKeys' | 'dependencies'>) {
  const source = table.object
  const member = (type: string, name: string, comment: string, specificName?: string): Member =>
    entity(table.path, { type, name, catalog: source.catalog, schema: source.schema,
      ownerTable: source.name, comment, specificName }, 'member')
  const columns = description.columns.map(column => ({
    ...member('COLUMN', column.name, column.comment), column,
  }))
  const indexes = description.indexes.map(index => ({
    ...member('INDEX', index.name, ''), columns: index.columns, unique: index.unique,
  }))
  const dependencies = new Map<string, CatalogObject>()
  for (const object of description.dependencies ?? []) {
    const target = catalogObject(levels, object)
    dependencies.set(target.id, target)
  }
  const foreignKeys = description.foreignKeys.map((key, i) => {
    const target = catalogObject(levels, referencedTable(source, key))
    dependencies.set(target.id, target)
    return { ...member('FOREIGN KEY', key.name, '', key.name ? undefined : String(i + 1)),
      columns: key.columns, reference: { target, columns: key.referencedColumns } }
  })
  return { columns, indexes, foreignKeys, dependencies: [...dependencies.values()] }
}

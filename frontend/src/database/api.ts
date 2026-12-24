import { Events } from '@wailsio/runtime'
import { api } from '../studio'
import type { SQLScript } from '../../bindings/build-studio/internal/studio/models'
import type { DBMetadata, DBNamespace, DBObject } from '../../bindings/build-studio/pkg/agentprotocol/models'

export type { DBMetadata, DBNamespace, DBObject }

export const localDatabaseID = 'local'
export type Script = SQLScript & { sql: string }
export type PoolSettings = {
  maxConnections?: number; idleMinutes?: number; acquireSeconds?: number; validationSeconds?: number
  cancelSeconds?: number; disableReconnect?: boolean
}
export type ConnectionInfo = {
  workerId: string; lane: string; label: string; operationId: string; sql: string; serverId: string
  busy: boolean; inTransaction: boolean; cursors: number; elapsedMs: number; lastActive: number
  createdAt: number; stopping: boolean
}

export type Profile = {
  pool?: PoolSettings
  id: string; agentId: string; name: string; engine: string; driverId: string
  host: string; port: number; database: string; user: string; ssl: boolean
  readOnly: boolean; hasPassword: boolean; color: string; group: string; trustedCertificate?: string
  options?: Partial<Record<string, string>> | null
}
export type Settings = { profile: Profile; password: string; sentinelPassword?: string; clearPassword: boolean }
export type Driver = {
  id: string; engine: string; name: string; version: string; class: string; urlPrefix: string
  kind: string; port: number; installed: boolean; size: number; detail: string
  requiredJava?: number; agentJava?: number; optionNames?: string[] | null
}
export type Cell = string | null
export type Request = {
  sticky?: boolean
  lane?: string; label?: string; operationId?: string; workerId?: string; lastActive?: number
  action: string; sql?: string; catalog?: string; schema?: string; table?: string; objectType?: string; ownerTable?: string; specificName?: string
  cursor?: string; search?: string; params?: Cell[]; batch?: Cell[][]; paramTypes?: string[]
  limit?: number; offset?: number; timeout?: number
}
export type Column = {
  name: string; type: string; default: string; comment: string; nullable: boolean
  primaryKey: boolean; autoIncrement: boolean; generated: boolean; size: number; jdbcType: number
  scale?: number | null
}
export type DBIndex = { name: string; unique: boolean; columns: string[] }
export type DBForeignKey = {
  name: string; catalog: string; schema: string; table: string; onUpdate: string; onDelete: string
  columns: string[]; referencedColumns: string[]
}
export type Response = {
  timing?: import('../../bindings/build-studio/pkg/agentprotocol/models').DBTiming | null
  metadata?: DBMetadata | null
  dependencies?: DBObject[] | null
  workerId?: string
  resetRequired?: boolean; invalidCursors?: string[] | null
  pooled?: boolean; lane?: string; lost?: boolean; transactionLost?: boolean
  connections?: ConnectionInfo[] | null; maxConnections?: number; lostLanes?: string[] | null
  compatibility: string
  sessionId: string; cursor: string; message: string; ddl: string; catalog: string; schema: string
  product: string; version: string; more: boolean; truncated: boolean; inTransaction: boolean
  nativeDdl: boolean; affected: number; elapsedMs: number; columns: Column[]; rows: Cell[][]
  objects: DBObject[]; indexes: DBIndex[]; foreignKeys: DBForeignKey[]; readOnly: boolean; sqlState: string; error: string; errorCode: number
}
export type DriverProgress = { agentId: string; driverId: string; done: number; total: number }

export class DatabaseError extends Error {
  constructor(public readonly result: Response) {
    super([result.sqlState, result.errorCode || '', result.error].filter(Boolean).join(' · '))
  }
}

function check(value: Awaited<ReturnType<typeof api.DatabaseRun>>): Response {
  const result: Response = {
    ...value, columns: value.columns ?? [], objects: value.objects ?? [],
    indexes: value.indexes?.map(index => ({ ...index, columns: index.columns ?? [] })) ?? [],
    foreignKeys: value.foreignKeys?.map(fk => ({ ...fk, columns: fk.columns ?? [], referencedColumns: fk.referencedColumns ?? [] })) ?? [],
    rows: value.rows?.map(row => row ?? []) ?? [],
  }
  if (result.error) throw new DatabaseError(result)
  return result
}

export const db = {
  profiles: async (): Promise<Profile[]> => (await api.DatabaseProfiles()) ?? [],
  save: (settings: Settings): Promise<Profile> => api.DatabaseSave(settings),
  remove: (id: string) => api.DatabaseRemove(id),
  test: (settings: Settings) => api.DatabaseTest(settings).then(check),
  open: (id: string) => api.DatabaseOpen(id).then(check),
  close: (id: string) => api.DatabaseClose(id),
  run: (id: string, request: Request, received?: () => void) =>
    api.DatabaseRun(id, request as Parameters<typeof api.DatabaseRun>[1]).then(value => {
      received?.()
      return check(value)
    }),
  cancel: (id: string) => api.DatabaseCancel(id),
  drivers: async (agentId: string): Promise<Driver[]> => (await api.DatabaseDrivers(agentId)) ?? [],
  install: (agentId: string, driverId: string) => api.DatabaseInstall(agentId, driverId),
  notes: (profileId: string) => api.DatabaseNotes(profileId),
  saveNotes: (profileId: string, notes: string) => api.DatabaseSaveNotes(profileId, notes),
  scripts: async (profileId: string) => (await api.DatabaseScripts(profileId)) ?? [],
  readScript: async (profileId: string, id: string): Promise<Script> => {
    const item = await api.DatabaseReadScript(profileId, id)
    return { ...item, sql: item.sql ?? '' }
  },
  markScriptOpened: (item: SQLScript) => api.DatabaseMarkScriptOpened(item.profileId, item.id, item.revision),
  storeScript: async (script: Script): Promise<Script> => {
    const saved = await api.DatabaseStoreScript(script)
    return { ...saved, sql: saved.sql ?? script.sql }
  },
  deleteScript: (item: SQLScript) => api.DatabaseDeleteScript(item.profileId, item.id, item.revision),
  onExpired: (callback: (sessionId: string) => void) =>
    Events.On('database:expired', ({ data }) => callback(String(data))),
  onProgress: (callback: (progress: DriverProgress) => void) =>
    Events.On('database:driver', ({ data }) => callback(data as DriverProgress)),
}

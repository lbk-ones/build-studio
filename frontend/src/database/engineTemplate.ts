import registry from '../../../internal/dbdrivers/templates.json' with { type: 'json' }
import type { DBNamespace, Driver, Profile } from './api'
import type { SqlLanguage } from 'sql-formatter'

export type Namespace = 'catalog' | 'schema' | 'both'
export type EditorLanguage = SqlLanguage | 'doris' | 'starrocks' | 'iris' | 'dm' | 'opengauss' | 'opengauss-b'
type Syntax = {
  dialect: EditorLanguage
  snippets: string
  parser?: string
  backslashEscapes?: boolean
  keywords?: string
  types?: string
  builtin?: string
}
type Engine = Syntax & {
  id: string; name: string; aliases?: string
  protocol: string; scope: string; folders: string; analytical?: boolean; omitUpdate?: boolean
  globals?: Record<string, 'server' | 'storage' | 'database'>
  database?: string; user?: string; label?: string; placeholder?: string
  compatibility?: Record<string, Syntax>
  drivers: { prefix: string; port: number; protocol?: string; requiredJava?: Record<string, number> }[]
}
type Protocol = { tls?: boolean; file?: boolean; requiredDatabase?: boolean }
type Dialect = { namespace: Namespace; quote: string; formatter?: SqlLanguage }
const engines = registry.engines as Engine[]
const presets = new Map<string, Engine>()
const dialects = registry.dialects as Record<string, Dialect>
const protocols = registry.protocols as Record<string, Protocol>
const folders: Record<string, string[]> = registry.folders
const scopes: Record<string, DBNamespace[]> = registry.scopes
for (const engine of engines) {
  presets.set(engine.id, engine)
  for (const [mode, overrides] of Object.entries(engine.compatibility ?? {}))
    presets.set(engine.id + '-' + mode.toLowerCase(), { ...engine, ...overrides })
}
presets.set('postgres', presets.get('postgresql')!)
export const engineNames: Record<string, string> = Object.fromEntries(engines.map(e => [e.id, e.name]))
export const analytical = new Set(engines.filter(e => e.analytical).map(e => e.id))

// The generic picker persists the original driver ID. Resolve it before any
// session-specific compatibility mode, including offline script editing.
export function profileEngine(profile: Pick<Profile, 'engine' | 'driverId'>) {
  return profile.engine === 'generic' ? profile.driverId?.split('@', 1)[0] || 'generic' : profile.engine
}

export function engineTemplate(engine: string) {
  return presets.get(engine.toLowerCase()) ?? presets.get('generic')!
}

export function sqlEngine(input: string | Pick<Profile, 'engine' | 'driverId'>, compatibility?: string) {
  const engine = typeof input === 'string' ? input : profileEngine(input)
  const mode = compatibility?.toLowerCase()
  return mode && presets.has(engine + '-' + mode) ? engine + '-' + mode : engine
}

export function dialect(engine: string) {
  const { dialect: language, parser } = engineTemplate(engine)
  const syntax = dialects[language]
  return { ...syntax, language, parser: parser ?? language,
    formatter: (syntax.formatter ?? language) as SqlLanguage }
}

export function metadataTemplate(engine: string) {
  const preset = engineTemplate(engine)
  if (preset.protocol === 'builtin') return { namespaces: [], kinds: [], globals: undefined }
  return { namespaces: scopes[preset.scope], kinds: ['TABLE', 'VIEW', ...folders[preset.folders]], globals: preset.globals }
}

export const nativeEngine = (id: string) => engineTemplate(id).protocol === 'builtin'

export function connectionTemplate(engine: string, driver?: Pick<Driver, 'urlPrefix'>) {
  const preset = engineTemplate(engine)
  const match = preset.drivers.find(item => item.prefix === driver?.urlPrefix) ?? preset.drivers[0]
  const protocol = match?.protocol ?? preset.protocol
  return { ...preset, ...protocols[protocol], protocol, port: match?.port ?? 0, requiredJava: match?.requiredJava }
}

import type { Driver, Profile } from './api'
import { connectionTemplate, engineNames, engineTemplate, profileEngine } from './engineTemplate.ts'
export { engineNames }

export function engineMatches(engine: string, text: string) {
  return [engine, engineNames[engine], engineTemplate(engine).aliases].join(' ').toLowerCase().includes(text.trim().toLowerCase())
}

export function connectionEngineName(profile: Profile) {
  const id = profileEngine(profile)
  if (profile.engine === 'generic' && id !== 'generic') return '通用 JDBC · ' + (engineNames[id] || id)
  return engineNames[id] || id
}

export function connectionMatches(profile: Profile, text: string) {
  return engineMatches(profile.engine, text) || (profile.engine === 'generic' &&
    (engineMatches(profileEngine(profile), text) || profile.driverId?.toLowerCase().includes(text.toLowerCase())))
}

export function connectionDefaults(engine: string, port?: number) {
  const template = connectionTemplate(engine)
  return { port: port ?? template.port, database: template.database ?? '', user: template.user ?? '' }
}

function major(value?: number) {
  return value && Number.isSafeInteger(value) && value > 0 ? value : undefined
}

export function requiredJava(driver: Driver) {
  // Older catalogs can omit Java requirements. Local builds have their own bytecode target.
  const version = driver.version ?? driver.id.split('@')[1]
  const minimum = driver.kind === 'custom' ? undefined : connectionTemplate(driver.engine, driver).requiredJava?.[version]
  return major(driver.requiredJava) ?? minimum ?? 17
}

export function driverOptions(catalog: Driver[], engine: string, selectedId = '') {
  // database.java can refer to a different runtime than the Java toolchain.
  const java = major(catalog.find(d => major(d.agentJava))?.agentJava)
  const generic = engine === 'generic'
  const drivers = generic ? catalog.filter(d => d.kind !== 'builtin').sort((a, b) => Number(b.engine === 'generic') - Number(a.engine === 'generic')) :
    catalog.filter(d => d.engine === engine)
  const selected = drivers.find(d => d.id === selectedId)
  const candidates = selected ? drivers.filter(d => d.engine === selected.engine && d.urlPrefix === selected.urlPrefix) : drivers
  const builtIn = candidates.filter(d => d.kind !== 'custom')
  const supported = (d: Driver) => d.kind === 'builtin' || java === undefined || requiredJava(d) <= java
  const preferred = generic && !selectedId ? candidates.find(d => d.engine === 'generic' && supported(d)) : undefined
  const recommended = preferred ?? builtIn.find(supported) ?? candidates.find(supported)
  // Keep the Agent's preference order. An explicit version remains selected
  // even when a refresh no longer lists it, until the user picks another one.
  const driver = selectedId ? selected : recommended ?? builtIn[0] ?? drivers[0]
  const incompatible = !!driver && !supported(driver)
  return { drivers, driver, java, incompatible, alternative: incompatible ? recommended : undefined }
}

export function certificatePem(raw: string) {
  // MySQL-generated ca.pem files sometimes end with a single NUL after
  // the final newline. Interior or repeated NULs must still be rejected.
  const pem = raw.trim().replace(/\0$/, '').trim()
  if (!/^-----BEGIN CERTIFICATE-----\s*[A-Za-z0-9+/][\sA-Za-z0-9+/=]*-----END CERTIFICATE-----$/.test(pem))
    throw new Error('请选择单张 PEM 格式的公开证书')
  return pem + '\n'
}

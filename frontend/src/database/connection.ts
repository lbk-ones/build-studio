import type { Driver } from './api'

export const engineNames: Record<string, string> = {
  mysql: 'MySQL', postgresql: 'PostgreSQL', mariadb: 'MariaDB', h2: 'H2', sqlite: 'SQLite', oracle: 'Oracle', db2: 'IBM Db2',
  sqlserver: 'SQL Server', doris: 'Apache Doris', starrocks: 'StarRocks', opengauss: 'openGauss',
  clickhouse: 'ClickHouse', dm: '达梦 DM', kingbase: '人大金仓', gbase: '南大通用 GBase 8s',
  shenzhou: '神舟通用 Oscar', vastbase: '海量 Vastbase', oceanbase: 'OceanBase', gaussdb: 'GaussDB', tidb: 'TiDB',
  hive: 'Apache Hive', iris: 'InterSystems IRIS',
}
const aliases: Record<string, string> = {
  postgresql: 'pg pgsql postgres pgjdbc', opengauss: 'openguass', shenzhou: '神通 shentong',
  sqlserver: 'sql server mssql', vastbase: '海量数据', kingbase: 'kingbasees',
  hive: 'hiveserver2 hs2', iris: 'intersystems irisdb',
}

export function engineMatches(engine: string, text: string) {
  return [engine, engineNames[engine], aliases[engine]].join(' ').toLowerCase().includes(text.trim().toLowerCase())
}

export function connectionDefaults(engine: string, port?: number) {
  const defaults: Record<string, [number, string, string]> = {
    h2: [0, ':memory:', 'sa'], sqlite: [0, ':memory:', ''],
    postgresql: [5432, 'postgres', ''], hive: [10000, 'default', 'hive'], iris: [1972, 'USER', ''],
  }
  const [fallback, database, user] = defaults[engine] ?? [0, '', '']
  return { port: port ?? fallback, database, user }
}

function major(value?: number) {
  return value && Number.isSafeInteger(value) && value > 0 ? value : undefined
}

export function requiredJava(driver: Driver) {
  // Older catalogs have no version fields. Keep the known Hive requirement
  // specific to this built-in artifact, not custom drivers for the same engine.
  return major(driver.requiredJava) ?? (driver.id === 'hive@4.2.1' && driver.kind !== 'custom' ? 21 : 17)
}

export function driverOptions(catalog: Driver[], engine: string, selectedId = '') {
  // database.java can refer to a different runtime than the Java toolchain.
  const java = major(catalog.find(d => major(d.agentJava))?.agentJava)
  const drivers = catalog.filter(d => d.engine === engine)
  const builtIn = drivers.filter(d => d.kind !== 'custom')
  const supported = (d: Driver) => java === undefined || requiredJava(d) <= java
  const recommended = builtIn.find(supported) ?? drivers.find(supported)
  // Keep the Agent's preference order. An explicit version remains selected
  // even when a refresh no longer lists it, until the user picks another one.
  const driver = selectedId ? drivers.find(d => d.id === selectedId) : recommended ?? builtIn[0] ?? drivers[0]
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

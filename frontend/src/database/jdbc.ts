import type { Driver, Profile } from './api'
import { connectionTemplate } from './engineTemplate.ts'

// Parse into the same endpoint fields as the regular form. Neither credentials
// nor a user-supplied URL are ever forwarded to the Agent.
type Fields = Pick<Profile, 'host' | 'port' | 'database' | 'ssl' | 'options'>
type Address = Fields & { driver: Driver }

const mysql = ['mysql', 'oceanbase', 'mariadb']
const credentials = '请将账号和密码填写在独立输入框中，勿放入 JDBC 地址'

function decode(value: string) {
  try { return decodeURIComponent(value) }
  catch { throw new Error('JDBC 地址的百分号编码无效') }
}

function tlsFlag(value: string) {
  switch (value.toLowerCase()) {
    case 'true': case 'yes': case '1': return true
    case 'false': case 'no': case '0': return false
    default: throw new Error('请输入 true 或 false 作为 TLS 开关')
  }
}

function tlsMode(value: string) {
  switch (value.toLowerCase()) {
    case 'disable': case 'disabled': return false
    case 'verify-full': case 'verify_identity': case 'strict': return true
    default: throw new Error('不支持此 TLS 模式。请使用禁用或完整验证模式，并按需导入受信任证书')
  }
}

function properties(address: Address, tail: string, initialTLS?: boolean) {
  const { driver } = address
  const { protocol } = connectionTemplate(driver.engine, driver)
  let tls = initialTLS
  const seen = new Set<string>()
  const isQuery = tail.startsWith('?')
  for (const pair of tail.slice(1).split(isQuery ? '&' : ';')) {
    if (!pair) continue
    const index = pair.indexOf('=')
    if (index < 1) throw new Error('JDBC 参数应使用 名称=值 的格式')
    const key = pair.slice(0, index).trim().toLowerCase()
    const raw = pair.slice(index + 1)
    const value = isQuery ? decode(raw.replaceAll('+', ' ')) : raw
    if (/^(user(name)?|uid|password|pwd|accesstoken|token|secret)$/.test(key)) throw new Error(credentials)
    if (!/^[a-z][a-z0-9_.]*$/.test(key)) throw new Error('JDBC 参数名称无效')
    if (seen.has(key)) throw new Error('请移除重复的 JDBC 参数 ' + key)
    seen.add(key)
    if ((protocol === 'sqlserver' && (key === 'database' || key === 'databasename')) ||
        (protocol === 'dm' && key === 'schema') || (protocol === 'flight' && key === 'database')) {
      if (address.database) throw new Error('请仅指定一个数据库')
      address.database = value
      continue
    }
    let flag: boolean | undefined
    if ((protocol === 'sqlserver' && key === 'encrypt') || (protocol === 'db2' && key === 'sslconnection') ||
        (protocol === 'flight' && key === 'useencryption') ||
        (mysql.includes(protocol) && key === 'usessl') ||
        (['postgresql','hive','clickhouse','mariadb','trino'].includes(protocol) && key === 'ssl')) {
      flag = tlsFlag(value)
    } else if ((protocol === 'postgresql' || mysql.includes(protocol) || protocol === 'clickhouse') && key === 'sslmode') {
      flag = tlsMode(value)
    } else if (['trustservercertificate', 'disablecertificateverification', 'disablesslhostnameverification',
        'allowloadlocalinfile', 'allowurlinlocalinfile', 'allowlocalinfile'].includes(key)) {
      if (value.toLowerCase() !== 'false') throw new Error('不允许使用此 JDBC 参数值，请保留证书验证和本地文件保护')
      continue
    } else if ((protocol === 'db2' && key === 'sslclienthostnamevalidation' && value.toLowerCase() === 'basic') ||
        (protocol === 'oracle' && key === 'ssl_server_dn_match' && value.toLowerCase() === 'true') ||
        (protocol === 'gbase' && key === 'delimident' && value.toUpperCase() === 'Y')) {
      continue
    } else {
      const name = driver.optionNames?.find(option => option.toLowerCase() === key)
      if (!name) throw new Error('当前驱动不支持参数 ' + key + (driver.optionNames?.length ? '，请查看「额外参数」中的可选项' : '，请移除此参数或检查驱动版本'))
      if (!value.trim() || /[\r\n\0]/.test(value)) throw new Error('请填写有效的 ' + name + ' 参数值')
      address.options ??= {}
      address.options[name] = value
      continue
    }
    if (tls != null && flag !== tls) throw new Error('JDBC 地址中的 TLS 设置互相冲突')
    tls = flag
  }
  address.ssl = tls ?? false
}

export function parseJdbc(input: string, drivers: Driver[], current?: Driver): Address {
  let url = input.trim()
  if (!url || url.length > 8192 || /[\r\n\0]/.test(url)) throw new Error('请输入一行完整的 JDBC 地址')
  let tls: boolean | undefined
  if (/^jdbc:(oracle:thin:@tcps|clickhouse:https):\/\//i.test(url)) {
    tls = true
    url = url.replace(/^jdbc:oracle:thin:@tcps:/i, 'jdbc:oracle:thin:@').replace(/^jdbc:clickhouse:https:/i, 'jdbc:clickhouse:')
  }
  const matches = drivers.filter(d => d.urlPrefix && url.toLowerCase().startsWith(d.urlPrefix.toLowerCase()))
  const driver = matches.find(d => d.id === current?.id) ?? matches.find(d => d.engine === current?.engine)
    ?? matches.find(d => d.kind !== 'custom' && (!d.agentJava || (d.requiredJava ?? 17) <= d.agentJava)) ?? matches[0]
  if (!driver) throw new Error('未识别此 JDBC 协议，请检查地址和可用驱动')
  const { protocol, file, requiredDatabase } = connectionTemplate(driver.engine, driver)
  const rest = url.slice(driver.urlPrefix.length)
  const address: Address = { driver, host: '', port: driver.port, database: '', ssl: false, options: undefined }
  if (file) {
    const split = rest.indexOf(protocol === 'h2' ? ';' : '?')
    const path = split < 0 ? rest : rest.slice(0, split)
    if (protocol === 'h2' && /^mem:[\p{L}\p{N}_.-]*$/iu.test(path)) address.database = ':memory:'
    else if (protocol === 'duckdb' && (!path || path === ':memory:')) address.database = ':memory:'
    else if (protocol === 'sqlite' && path === ':memory:') address.database = path
    else {
      address.database = protocol === 'h2' ? path.replace(/^file:/i, '') : path
      if (!address.database || /^[a-z]{2,}:/i.test(address.database) || /[;?#%&\0]/.test(address.database))
        throw new Error('文件库只支持内存库、普通文件名或本地绝对路径')
    }
    if (split >= 0) properties(address, rest.slice(split))
    return address
  }
  const parts = /^(\[[0-9a-f:.]+\]|[a-z0-9_.-]+)(?::(\d+))?([/?;].*)?$/i.exec(rest)
  if (!parts) throw new Error(rest.includes('@') ? credentials : '请填写单个主机和有效端口，IPv6 地址请加方括号')
  address.host = parts[1].replace(/^\[|\]$/g, '')
  if (parts[2]) address.port = Number(parts[2])
  if (address.port < 1 || address.port > 65535) throw new Error('请输入 1 至 65535 之间的端口')
  const path = (parts[3] || '').replace(/^\//, '')
  const split = path.search(protocol === 'db2' || protocol === 'gbase' ? /[:?;]/ : /[?;]/)
  const database = split < 0 ? path : path.slice(0, split)
  if (protocol === 'iris' && database.endsWith('/:::true')) tls = true
  const name = protocol === 'iris' ? database.replace(/\/:::true$/, '') : database
  address.database = protocol === 'iris' && /^%sys$/i.test(name) ? name : decode(name)
  properties(address, split < 0 ? '' : path.slice(split), tls)
  const segments = protocol === 'trino' ? address.database.split('/') : [address.database]
  if (address.database && (segments.length > 2 || segments.some(s => !/^[\p{L}\p{N}_$.-]+$/u.test(s) || /^\.\.?$/.test(s))) &&
      !(protocol === 'iris' && /^%sys$/i.test(address.database))) throw new Error('请检查 JDBC 地址中的数据库名')
  if (!address.database && requiredDatabase) throw new Error('此驱动要求填写数据库名或服务名')
  return address
}

// Display a portable, editable form of the endpoint, without credentials or
// policy-owned driver defaults. Reopening a profile uses these same fields.
export function formatJdbc(profile: Fields, driver?: Driver) {
  if (!driver?.urlPrefix) return ''
  const { urlPrefix } = driver
  const { protocol } = connectionTemplate(driver.engine, driver)
  const { ssl, port, database } = profile
  const host = profile.host.includes(':') && !profile.host.startsWith('[') ? '[' + profile.host + ']' : profile.host
  let url = urlPrefix + host + (port ? ':' + port : '')
  const params = new Map<string, string>()
  let separator = '?'
  if (protocol === 'h2') {
    url = urlPrefix + (database === ':memory:' ? 'mem:buildstudio' : 'file:' + database)
    separator = ';'
  } else if (protocol === 'duckdb') url = urlPrefix + (database === ':memory:' ? '' : database)
  else if (protocol === 'sqlite') url = urlPrefix + database
  else if (protocol === 'trino') {
    if (database) url += '/' + database
    params.set('SSL', String(ssl))
  }
  else if (protocol === 'sqlserver') {
    separator = ';'
    if (database) params.set('databaseName', database)
    params.set('encrypt', String(ssl))
  } else if (protocol === 'flight') {
    if (database) params.set('database', database)
    params.set('useEncryption', String(ssl))
  } else if (protocol === 'dm') {
    if (database) params.set('schema', database)
  } else {
    url += '/' + database
    if (protocol === 'oracle' && ssl) url = url.replace('@//', '@tcps://')
    if (protocol === 'clickhouse' && ssl) url = url.replace('clickhouse://', 'clickhouse:https://')
    if (protocol === 'iris' && ssl) url += '/:::true'
    if (protocol === 'db2' || protocol === 'gbase') {
      separator = ':'
      if (ssl) params.set('sslConnection', 'true')
      if (protocol === 'gbase') params.set('DELIMIDENT', 'Y')
    }
    if (protocol === 'hive') {
      separator = ';'
      params.set('ssl', String(ssl))
    }
    if (protocol === 'postgresql' || protocol === 'mariadb') params.set('sslmode', ssl ? 'verify-full' : 'disable')
    else if (protocol === 'oceanbase') params.set('useSSL', String(ssl))
    else if (mysql.includes(protocol)) params.set('sslMode', ssl ? 'VERIFY_IDENTITY' : 'DISABLED')
  }
  for (const [key, value] of Object.entries(profile.options ?? {})) params.set(key, value ?? '')
  if (!params.size) return url
  const entries = [...params].map(([key, value]) => key + '=' + (separator === '?' ? encodeURIComponent(value) : value))
  return url + separator + entries.join(separator === '?' ? '&' : ';') + (separator === ':' && protocol === 'db2' ? ';' : '')
}

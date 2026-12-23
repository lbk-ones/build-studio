import type { DBObject } from './api'
import { needsQuote } from './dialect.ts'
import type { Statement } from './sqlScript'

// Only offer commands that the native workers can execute. The same read
// vocabulary also drives the confirmation dialog for hand-written commands.
const redisReads = 'PING INFO DBSIZE GET MGET GETRANGE STRLEN EXISTS TYPE TTL PTTL SCAN HGET HGETALL HSCAN HMGET HLEN HKEYS HVALS LRANGE LINDEX LLEN SMEMBERS SISMEMBER SSCAN SCARD ZRANGE ZSCORE ZCARD ZSCAN XRANGE XLEN TIME'.split(' ')
const mongoReads = 'find listIndexes count distinct collStats dbStats hello ping buildInfo serverStatus'.split(' ')
export const redisCommands = redisReads.concat('SET MSET INCR INCRBY DECR DEL UNLINK EXPIRE PEXPIRE PERSIST HSET HDEL HINCRBY LPUSH RPUSH LPOP RPOP SADD SREM ZADD ZREM XADD XDEL RENAME'.split(' '))
export const mongoCommands = mongoReads.concat('aggregate insert update delete create drop createIndexes dropIndexes findAndModify'.split(' '))
export const influxWords = 'SELECT FROM WHERE AND OR GROUP BY ORDER ASC DESC LIMIT OFFSET SLIMIT SOFFSET SHOW EXPLAIN DATABASE DATABASES MEASUREMENT MEASUREMENTS FIELD TAG KEYS VALUES RETENTION POLICY POLICIES ON STATS DIAGNOSTICS COUNT SUM MEAN MIN MAX FIRST LAST TIME NOW FILL'.split(' ')

// InfluxQL delimits identifiers with double quotes but escapes embedded
// quotes with backslashes. Flux uses string literals instead.
export function influxIdentifier(name: string) {
  return needsQuote('influxdb', name) || influxWords.includes(name.toUpperCase()) ? JSON.stringify(name) : name
}

export function commandHint(engine: string, version = '') {
  switch (engine) {
    case 'redis': return 'Redis 命令，例如 GET "user:1" 或 @2 SCAN 0'
    case 'mongodb': return 'MongoDB 命令，例如 {"find":"books","filter":{},"limit":50}'
    case 'elasticsearch': return 'REST 请求，例如 GET /_cluster/health'
    case 'influxdb': return version.startsWith('2.') ? 'Flux，例如 from(bucket: "dev") |> range(start: -1h)' : 'InfluxQL，例如 SHOW MEASUREMENTS'
    default: return ''
  }
}

// Keep JSON bodies, Redis arguments and Flux pipelines intact. The native
// worker independently enforces read-only calls, even on writable profiles.
export function nativeStatement(engine: string, sql: string): Statement {
  const text = sql.trim()
  let verb = text.split(/\s+/, 1)[0].toUpperCase()
  let read = false
  switch (engine) {
    case 'redis': {
      const command = text.replace(/^@\d+\s+/, '')
      if (command.startsWith('[')) verb = String(JSON.parse(command)?.[0] ?? '').toUpperCase()
      else verb = command.split(/\s+/, 1)[0].toUpperCase()
      read = redisReads.includes(verb)
      break
    }
    case 'mongodb': {
      const obj = JSON.parse(text)
      verb = Object.keys(obj)[0]
      read = mongoReads.includes(verb) ||
        (verb === 'aggregate' && Array.isArray(obj.pipeline) && obj.pipeline.every((stage: object) => !('$out' in stage || '$merge' in stage)))
      break
    }
    case 'elasticsearch':
      read = verb === 'GET' || /^POST\s+\/(?:[^/\s]+\/)?_(?:search|count)(?:[?\s]|$)/i.test(text)
      break
    case 'influxdb':
      read = text === 'buckets()' || /^from\(/.test(text) || (/^(SELECT|SHOW|EXPLAIN)$/.test(verb) && !/\bINTO\b/i.test(text))
      break
  }
  return { sql: text, verb, write: !read, unsafeReplay: true, references: [], from: 0, to: sql.length, end: sql.length }
}

export function previewCommand(item: DBObject, version: string) {
  const { name, type, catalog, comment } = item
  switch (type) {
    case 'MONGO INFO': return JSON.stringify({ [name]: 1, $db: 'admin' })
    case 'COLLECTION': case 'MONGO VIEW':
      return JSON.stringify({ find: name, filter: {}, limit: 100, $db: catalog }, null, 2)
    case 'ES INDEX': case 'ALIAS': return 'GET /' + encodeURIComponent(name) + '/_search?size=50'
    case 'NODE': return 'GET /_cat/nodes?format=json'
    case 'REDIS INFO': return 'INFO ' + name
    case 'KEY': {
      const key = JSON.stringify(name)
      const commands: Record<string, string> = {
        string: 'GET ' + key, hash: 'HSCAN ' + key + ' 0 COUNT 100', list: 'LRANGE ' + key + ' 0 99',
        set: 'SSCAN ' + key + ' 0 COUNT 100', zset: 'ZRANGE ' + key + ' 0 99 WITHSCORES', stream: 'XRANGE ' + key + ' - + COUNT 100',
      }
      return '@' + catalog + ' ' + (Object.hasOwn(commands, comment) ? commands[comment] : 'TYPE ' + key)
    }
    case 'INFLUX INFO':
      if (version.startsWith('2.')) return name === 'buckets()' ? name : ''
      return name === 'SHOW DIAGNOSTICS' || name === 'SHOW STATS' ? name : ''
    case 'MEASUREMENT':
      if (version.startsWith('2.')) return 'from(bucket: ' + JSON.stringify(catalog) + ')\n  |> range(start: -24h)\n  |> filter(fn: (r) => r._measurement == ' + JSON.stringify(name) + ')\n  |> limit(n: 100)'
      return 'SELECT * FROM ' + (catalog ? influxIdentifier(catalog) + '..' : '') + influxIdentifier(name) + ' ORDER BY time DESC LIMIT 100'
    case 'RETENTION POLICY': return 'SHOW RETENTION POLICIES ON ' + influxIdentifier(catalog)
    default: return ''
  }
}

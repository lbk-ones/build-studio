import { hasNextSnippetField, snippetCompletion, type Completion, type CompletionContext, type CompletionSource } from '@codemirror/autocomplete'
import { StreamLanguage } from '@codemirror/language'
import type { EditorState } from '@codemirror/state'
import type { DBObject } from './api'
import { influxIdentifier, influxWords, mongoCommands, redisCommands } from './nativeCommands.ts'
import { nativeTemplates } from './nativeTemplates.ts'

type NativeContext = { version?: string; catalog?: string; objects?: DBObject[] }
const fluxSteps: Record<string, string> = {
  range: 'start: ${1:-1h}', filter: 'fn: (r) => r._measurement == "${1:weather}"',
  keep: 'columns: ["_time", "_value"]', drop: 'columns: ["${1:host}"]',
  sort: 'columns: ["_time"], desc: true', limit: 'n: ${1:100}', tail: 'n: ${1:10}',
  first: '', last: '', count: '', mean: '', sum: '', max: '', min: '', group: 'columns: ["${1:_field}"]',
  aggregateWindow: 'every: ${1:5m}, fn: ${2:mean}, createEmpty: false',
  pivot: 'rowKey: ["_time"], columnKey: ["_field"], valueColumn: "_value"', yield: 'name: "${1:result}"', distinct: '',
}
const redisArgs: Record<string, string> = {
  INFO: 'server clients memory persistence stats replication cpu keyspace',
  SCAN: 'MATCH COUNT TYPE', HSCAN: 'MATCH COUNT', SSCAN: 'MATCH COUNT', ZSCAN: 'MATCH COUNT',
  SET: 'EX PX NX XX', ZRANGE: 'WITHSCORES', XRANGE: 'COUNT',
}
const mongoFields = 'filter projection sort limit skip hint query key pipeline cursor batchSize documents updates deletes multi upsert $db $match $group $sort $limit $project $skip $unwind $lookup $sum $avg $max $min $eq $ne $gt $gte $lt $lte $in $nin $and $or $exists $regex $set $inc'.split(' ')
const elasticFields = 'query match_all match match_phrase multi_match term terms range exists bool must must_not should filter minimum_should_match from size sort order _source aggs field fields highlight track_total_hits gte gt lte lt'.split(' ')
const methods = ['GET', 'POST', 'PUT', 'DELETE']

// CodeMirror automatically selects the current argument while filling in a
// template. It is not a standalone command (e.g. just a collection name).
export function nativeCommandText(state: EditorState) {
  const selection = state.selection.main
  return selection.empty || hasNextSnippetField(state) ? state.doc.toString() : state.sliceDoc(selection.from, selection.to)
}

export function nativeLanguage(engine: string) {
  const words = engine === 'redis' ? [...redisCommands, ...Object.values(redisArgs).join(' ').split(' ')] :
    engine === 'elasticsearch' ? methods : engine === 'influxdb' ? [...influxWords, 'WRITE', 'BUCKETS', ...Object.keys(fluxSteps)] : []
  const keywords = new Set(words.map(word => word.toUpperCase()))
  return StreamLanguage.define({
    token(stream) {
      if (stream.eatSpace()) return null
      if (stream.match(/^"(?:[^"\\]|\\.)*"?/)) return stream.match(/^\s*:/, false) ? 'propertyName' : 'string'
      if (engine === 'elasticsearch' && stream.match(/^\/\S*/)) return 'string'
      if (stream.match(/^'(?:[^'\\]|\\.)*'?/)) return 'string'
      if (stream.match(/^-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/)) return 'number'
      if (stream.match(/^(true|false|null)\b/)) return 'atom'
      if (stream.match(/^[\w$]+/)) return keywords.has(stream.current().toUpperCase()) ? 'keyword' : null
      if (stream.match(/^[|>=!<+\-*/]+/)) return 'operator'
      stream.next()
      return 'punctuation'
    },
  })
}

function words(list: string[], type = 'keyword'): Completion[] {
  return list.map(label => ({ label, type }))
}

// Complete an entire quoted token, including any auto-inserted closing quote.
function quoted(ctx: CompletionContext, partial: string, options: Completion[]) {
  const suffix = ctx.state.sliceDoc(ctx.pos, ctx.pos + 1)
  const needle = partial.replace(/^"/, '').toLowerCase()
  return {
    from: ctx.pos - partial.length, to: ctx.pos + (suffix === '"' ? 1 : 0), filter: false as const,
    options: options.filter(item => item.label.toLowerCase().includes(needle)),
  }
}

// Only use loaded explorer pages. A search suggestion should never open a
// new worker or silently resolve names from a different selected database.
function names(data: NativeContext, types: string[], catalog = data.catalog): Completion[] {
  return (data.objects ?? []).filter(item => types.includes(item.type) && (!catalog || item.catalog === catalog))
    .map(item => ({ label: item.name, apply: JSON.stringify(item.name), detail: item.comment || item.type, type: 'variable' }))
}

// Walk the unfinished JSON body, ignoring braces in quoted strings. Only
// creation commands need nested option sets, not arbitrary document values.
function creationKeys(text: string, mongo: boolean, version = '') {
  const request = mongo ? /^\s*\{\s*"create"\s*:/.exec(text) :
    /^\s*PUT\s+\/[^_\s/?][^\s/?]*(\/_mapping)?(?:\?\S*)?\s+\{/i.exec(text)
  if (!request) return
  const path: string[] = []
  for (const [token, key] of text.matchAll(/(?:"((?:\\.|[^"\\])*)"\s*:\s*)?\{|"(?:\\.|[^"\\])*"|\}/g)) {
    if (token.endsWith('{')) path.push(key ?? '')
    else if (token === '}') path.pop()
  }
  const parent = path.at(-1)
  if (mongo) {
    if (path.length === 1) {
      const keys = ['capped', 'size', 'max', 'validator', 'validationLevel', 'validationAction', 'collation', 'storageEngine', 'indexOptionDefaults', '$db']
      if (!version || parseInt(version, 10) >= 5) keys.push('timeseries', 'expireAfterSeconds')
      return keys
    }
    if (parent === 'timeseries') return ['timeField', 'metaField', 'granularity']
    if (parent === 'collation') return ['locale', 'strength', 'caseLevel', 'numericOrdering']
    if (parent === 'validator') return ['$jsonSchema', '$and', '$or', '$expr']
    if (parent === '$jsonSchema') return ['bsonType', 'required', 'properties', 'additionalProperties']
    return []
  }
  if (path.length === 1 && !request[1]) return ['settings', 'mappings', 'aliases']
  if (path.at(-2) === 'properties' || path.at(-2) === 'fields')
    return ['type', 'fields', 'properties', 'analyzer', 'search_analyzer', 'index', 'store', 'doc_values', 'format', 'ignore_above']
  if (parent === 'settings' || (parent === 'index' && path.at(-2) === 'settings'))
    return ['number_of_shards', 'number_of_replicas', 'refresh_interval', 'analysis', 'max_result_window']
  if (path.length === 1 || parent === 'mappings') return ['properties', 'dynamic', 'dynamic_templates', '_source', '_meta']
  return []
}

function jsonCompletion(ctx: CompletionContext, text: string, data: NativeContext, mongo: boolean) {
  if (mongo) {
    const collection = /"(?:find|count|aggregate|distinct|collStats|listIndexes|insert|update|delete|findAndModify|createIndexes|dropIndexes|drop)"\s*:\s*("?[^\s",{}]*)$/.exec(text)
    if (collection) {
      const db = /"\$db"\s*:\s*"([^"]+)"/.exec(ctx.state.sliceDoc(0, 4096))?.[1]
      return quoted(ctx, collection[1], names(data, ['COLLECTION', 'MONGO VIEW'], db))
    }
  }
  const value = /"(type|validationLevel|validationAction|granularity|capped|index|store|doc_values)"\s*:\s*("?\w*)$/.exec(text)
  if (value && creationKeys(text, mongo, data.version)?.includes(value[1])) {
    if (['capped', 'index', 'store', 'doc_values'].includes(value[1]))
      return quoted(ctx, value[2], words(['true', 'false'], 'constant'))
    const values = value[1] === 'validationLevel' ? ['off', 'strict', 'moderate'] :
      value[1] === 'validationAction' ? ['warn', 'error'] :
      value[1] === 'granularity' ? ['seconds', 'minutes', 'hours'] :
      ['keyword', 'text', 'date', 'integer', 'long', 'float', 'double', 'boolean', 'ip', 'object', 'nested', 'geo_point']
    return quoted(ctx, value[2], values.map(label => ({ label, type: 'type', apply: JSON.stringify(label) })))
  }
  const key = /[{,]\s*("?[\w$]*)$/.exec(text)
  if (!key) return null
  const initial = mongo && /^\s*\{\s*"?[\w$]*$/.test(text)
  const fields = creationKeys(text, mongo, data.version) ?? (mongo ? initial ? mongoCommands : mongoFields : elasticFields)
  const hasColon = /^"?\s*:/.test(ctx.state.sliceDoc(ctx.pos, ctx.pos + 32))
  return quoted(ctx, key[1], fields.map(label => ({
    label, type: initial ? 'function' : 'property', apply: JSON.stringify(label) + (hasColon ? '' : ': '),
  })))
}

function elasticPaths(method: string, path: string, data: NativeContext) {
  const query = ['_search', '_count']
  const suffix = method === 'GET' ? [...query, '_mapping', '_settings', '_stats', '_doc/'] :
    method === 'POST' ? [...query, '_doc', '_update/'] : method === 'PUT' ? ['_doc/', '_create/', '_mapping'] : ['_doc/']
  const separator = path.lastIndexOf('/')
  if (separator > 0 && path.indexOf('/') === 0 && !path.startsWith('/_')) {
    return words(suffix.map(s => path.slice(0, separator + 1) + s))
  }
  const server = method === 'GET' ? ['_cluster/health', '_cat/indices?format=json', '_cat/nodes?format=json', '_cat/aliases?format=json', ...query] :
    method === 'POST' ? query : []
  return [
    ...words(server.map(s => '/' + s)),
    ...names(data, ['ES INDEX', 'ALIAS'], '').map(item => ({ ...item, label: '/' + item.label, apply: '/' + encodeURIComponent(item.label) + '/' })),
  ]
}

export function nativeCompletion(engine: string, current: () => NativeContext): CompletionSource {
  return ctx => {
    const data = current()
    const { version = '', catalog = '' } = data
    const text = ctx.state.sliceDoc(Math.max(0, ctx.pos - 4096), ctx.pos)
    const word = ctx.matchBefore(/[\w$]*$/)?.text ?? ''
    const from = ctx.pos - word.length
    const start = engine === 'redis' ? /^\s*(?:@\d+\s+)?\w*$/ : /^\s*\w*$/
    if (ctx.pos <= 4096 && start.test(text)) {
      const templates = ctx.pos === ctx.state.doc.length ? nativeTemplates(engine, version, catalog) : []
      const verbs = engine === 'redis' ? redisCommands : engine === 'elasticsearch' ? methods :
        engine === 'influxdb' && !version.startsWith('2.') ? ['SELECT', 'SHOW', 'EXPLAIN'] : []
      return { from, options: [
        ...templates.map(({ label, detail, text }) => snippetCompletion(text, { label, detail, type: 'text' })),
        ...words(verbs.filter(verb => !templates.some(t => t.label.toUpperCase() === verb))),
      ] }
    }
    if (engine === 'mongodb') return jsonCompletion(ctx, text, data, true)
    if (engine === 'elasticsearch') {
      const req = /^\s*(GET|POST|PUT|DELETE)[ \t]+(\S*)$/i.exec(text)
      if (req) return { from: ctx.pos - req[2].length, options: elasticPaths(req[1].toUpperCase(), req[2], data) }
      return jsonCompletion(ctx, text, data, false)
    }
    if (engine === 'redis') {
      const command = /^\s*(?:@(\d+)\s+)?(\w+)\s+(.*)$/i.exec(text)
      if (!command) return null
      const [, db, verb, args] = command
      const cmd = verb.toUpperCase()
      if (redisCommands.includes(cmd) && !['INFO', 'SCAN', 'PING', 'TIME', 'DBSIZE'].includes(cmd) && /^"?[^\s"]*$/.test(args))
        return quoted(ctx, args, names(data, ['KEY'], db))
      return Object.hasOwn(redisArgs, cmd) ? { from, options: words(redisArgs[cmd].split(' ')) } : null
    }
    if (engine === 'influxdb' && !/^\s*WRITE\s/i.test(text)) {
      const flux = version.startsWith('2.') || /^\s*from\(/.test(text)
      const measurement = (flux ? /\._measurement\s*==\s*("?[^\s"]*)$/ : /\bFROM\s+("?[^\s"]*)$/i).exec(text)
      if (measurement) {
        const db = flux ? /from\(\s*bucket:\s*"([^"]+)"/.exec(text)?.[1] : undefined
        const options = names(data, ['MEASUREMENT'], db)
        if (!flux && !measurement[1].startsWith('"')) {
          for (const option of options) option.apply = influxIdentifier(option.label)
        }
        return quoted(ctx, measurement[1], options)
      }
      if (!flux) return { from, options: words(influxWords) }
      if (/\|>\s*\w*$/.test(text)) return { from, options: Object.entries(fluxSteps).map(([label, args]) =>
        snippetCompletion(label + '(' + args + ')${0}', { label, type: 'function' })) }
      if (/r\.\w*$/.test(text)) return { from, options: words(['_measurement', '_field', '_value', '_time', '_start', '_stop'], 'property') }
    }
    return null
  }
}

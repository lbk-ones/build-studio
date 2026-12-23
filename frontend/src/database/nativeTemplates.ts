import type { SQLTemplate } from './sqlTemplates'

const redis: SQLTemplate[] = [
  { label: 'SCAN', detail: '按模式扫描键', text: 'SCAN 0 MATCH "${1:user:*}" COUNT ${2:100}' },
  { label: 'GET', detail: '读取字符串', text: 'GET "${1:user:1}"' },
  { label: 'MGET', detail: '批量读取', text: 'MGET "${1:user:1}" "${2:user:2}"' },
  { label: 'TTL', detail: '剩余有效期（秒）', text: 'TTL "${1:user:1}"' },
  { label: 'HSCAN', detail: '扫描哈希字段', text: 'HSCAN "${1:profile:1}" 0 COUNT ${2:100}' },
  { label: 'LRANGE', detail: '查看列表片段', text: 'LRANGE "${1:queue}" 0 ${2:99}' },
  { label: 'SSCAN', detail: '扫描集合成员', text: 'SSCAN "${1:users}" 0 COUNT ${2:100}' },
  { label: 'ZRANGE', detail: '有序集合与分数', text: 'ZRANGE "${1:rank}" 0 ${2:99} WITHSCORES' },
  { label: 'XRANGE', detail: '查看消息流', text: 'XRANGE "${1:events}" - + COUNT ${2:100}' },
  { label: 'INFO', detail: '服务器信息', text: 'INFO ${1:server}' },
  { label: 'SET', detail: '写入带过期时间的新键', text: 'SET "${1:user:1}" "${2:value}" EX ${3:600} NX' },
]

const mongo: SQLTemplate[] = [
  { label: 'find', detail: '查询文档', text: '{\n\t"find": "${1:books}",\n\t"filter": {},\n\t"limit": ${2:50}\n}' },
  { label: 'count', detail: '统计文档数', text: '{"count": "${1:books}", "query": {}}' },
  { label: 'distinct', detail: '获取去重字段值', text: '{"distinct": "${1:books}", "key": "${2:author}"}' },
  { label: 'aggregate', detail: '分组计数并排序', text: '{\n\t"aggregate": "${1:books}",\n\t"pipeline": [\n\t\t{"$group": {"_id": "$${2:author}", "total": {"$sum": 1}}},\n\t\t{"$sort": {"total": -1}},\n\t\t{"$limit": ${3:20}}\n\t],\n\t"cursor": {}\n}' },
  { label: 'listIndexes', detail: '列出集合索引', text: '{"listIndexes": "${1:books}"}' },
  { label: 'collStats', detail: '集合统计', text: '{"collStats": "${1:books}"}' },
  { label: 'dbStats', detail: '数据库统计', text: '{"dbStats": 1}' },
  { label: 'serverStatus', detail: '服务器状态', text: '{"serverStatus": 1, "$db": "admin"}' },
  { label: 'create', detail: '创建集合', text: '{\n\t"create": "${1:books}",\n\t"capped": false\n}' },
  { label: 'insert', detail: '新增一条文档', text: '{\n\t"insert": "${1:books}",\n\t"documents": [{"title": "${2:title}", "author": "${3:author}"}]\n}' },
]

const elastic: SQLTemplate[] = [
  { label: 'search', detail: '分页查询文档', text: 'POST /${1:books}/_search\n{\n\t"query": {"match_all": {}},\n\t"from": ${2:0},\n\t"size": ${3:50}\n}' },
  { label: 'match', detail: '全文搜索', text: 'POST /${1:books}/_search\n{\n\t"query": {"match": {"${2:title}": "${3:keyword}"}}\n}' },
  { label: 'aggs', detail: '按字段聚合', text: 'POST /${1:books}/_search\n{\n\t"size": 0,\n\t"aggs": {"top": {"terms": {"field": "${2:author.keyword}", "size": ${3:10}}}}\n}' },
  { label: 'count', detail: '统计文档数', text: 'GET /${1:books}/_count' },
  { label: 'doc', detail: '按 ID 获取文档', text: 'GET /${1:books}/_doc/${2:1}' },
  { label: 'mapping', detail: '查看字段映射', text: 'GET /${1:books}/_mapping' },
  { label: 'indices', detail: '列出索引', text: 'GET /_cat/indices?format=json' },
  { label: 'health', detail: '集群健康状态', text: 'GET /_cluster/health' },
  { label: 'createIndex', detail: '创建索引并设置字段映射', text: 'PUT /${1:books}\n{\n\t"settings": {\n\t\t"number_of_shards": ${2:1},\n\t\t"number_of_replicas": ${3:0}\n\t},\n\t"mappings": {\n\t\t"properties": {\n\t\t\t"${4:title}": {"type": "${5:text}"}\n\t\t}\n\t}\n}' },
  { label: 'create', detail: '按 ID 新增文档', text: 'PUT /${1:books}/_create/${2:1}\n{"title": "${3:title}"}' },
]

const influxQL: SQLTemplate[] = [
  { label: 'select', detail: '查询最近数据', text: 'SELECT * FROM "${1:weather}" WHERE time > now() - ${2:1h} ORDER BY time DESC LIMIT ${3:100}' },
  { label: 'mean', detail: '按时间窗口计算均值', text: 'SELECT MEAN("${1:degrees}") FROM "${2:weather}" WHERE time > now() - ${3:1h} GROUP BY time(${4:5m})' },
  { label: 'measurements', detail: '列出测量', text: 'SHOW MEASUREMENTS' },
  { label: 'fields', detail: '查看字段类型', text: 'SHOW FIELD KEYS FROM "${1:weather}"' },
  { label: 'tags', detail: '查看标签键', text: 'SHOW TAG KEYS FROM "${1:weather}"' },
  { label: 'retention', detail: '保留策略', text: 'SHOW RETENTION POLICIES' },
  { label: 'diagnostics', detail: '服务器诊断', text: 'SHOW DIAGNOSTICS' },
  { label: 'stats', detail: '服务器统计', text: 'SHOW STATS' },
]

function flux(catalog: string): SQLTemplate[] {
  // Keep bucket names separate from CodeMirror placeholder delimiters.
  const bucket = catalog && !/[{}]/.test(catalog) ? JSON.stringify(catalog).slice(1, -1) : 'dev'
  const base = 'from(bucket: "${1:' + bucket + '}")\n\t|> range(start: ${2:-1h})'
  const filtered = base + '\n\t|> filter(fn: (r) => r._measurement == "${3:weather}")'
  return [
    { label: 'from', detail: '查询最近数据', text: base + '\n\t|> limit(n: ${3:100})' },
    { label: 'filter', detail: '筛选测量', text: filtered + '\n\t|> limit(n: ${4:100})' },
    { label: 'last', detail: '获取各序列最新值', text: filtered + '\n\t|> last()' },
    { label: 'count', detail: '统计各序列数据量', text: filtered + '\n\t|> count()' },
    { label: 'aggregateWindow', detail: '按时间窗口聚合', text: filtered + '\n\t|> aggregateWindow(every: ${4:5m}, fn: ${5:mean}, createEmpty: false)' },
    { label: 'buckets', detail: '列出可访问的 Bucket', text: 'buckets()' },
  ]
}

function templates(engine: string, version: string, catalog: string): SQLTemplate[] {
  switch (engine) {
    case 'redis': return redis
    case 'mongodb': return mongo
    case 'elasticsearch': return elastic
    case 'influxdb': return [
      // The offline script library may not have a server version yet.
      ...(!version.startsWith('2.') ? influxQL : []),
      ...(!version.startsWith('1.') ? flux(catalog) : []),
      { label: 'write', detail: '写入行协议数据', text: 'WRITE ${1:weather},city=${2:shanghai} degrees=${3:25}' },
    ]
    default: return []
  }
}

export function nativeTemplates(engine: string, version: string, catalog: string) {
  // Keep even a one-argument command in snippet mode until the last Tab.
  return templates(engine, version, catalog).map(item =>
    item.text.includes('${') ? { ...item, text: item.text + '${0}' } : item)
}

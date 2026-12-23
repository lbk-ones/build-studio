export type NativeCreateTarget = {
  engine: 'elasticsearch' | 'mongodb'
  sessionId: string
  catalog: string
}

export type NativeCreate = NativeCreateTarget & {
  name: string
  options: string
  shards?: string
  replicas?: string
}

function objectOptions(text: string): Record<string, unknown> {
  if (!text.trim()) return {}
  let value
  try {
    value = JSON.parse(text, (_, item) => {
      if (typeof item === 'number' && (!Number.isFinite(item) || (Number.isInteger(item) && !Number.isSafeInteger(item)))) throw new Error()
      return item
    })
  } catch { throw new Error('请填写有效的 JSON，超大整数请在命令编辑器中填写') }
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('请填写 JSON 对象，例如 {}')
  return value
}

function count(value: string, minimum: number, label: string) {
  if (!/^\d+$/.test(value) || !Number.isSafeInteger(Number(value)) || Number(value) < minimum)
    throw new Error(label + '需要填写不小于 ' + minimum + ' 的整数')
  return Number(value)
}

// The preview and the confirmed write use the same builder. The target
// comes from the clicked folder, independent of the connection default.
export function nativeCreateCommand(op: NativeCreate) {
  const { engine, name, catalog } = op
  if (!name.trim()) throw new Error(engine === 'mongodb' ? '请输入集合名称' : '请输入索引名称')
  if (name.trim() !== name || /[\x00-\x1f\x7f]/.test(name)) throw new Error('名称不能包含控制字符或首尾空白')
  if (engine === 'elasticsearch') {
    if (name !== name.toLowerCase()) throw new Error('索引名称不能包含大写字母')
    if (/^[-_+.]/.test(name) || name.includes('..')) throw new Error('索引名称不能以 -、_、+、. 开头或包含连续的点')
    if (/[\\/*?"<>|,#:%\s]/.test(name)) throw new Error('索引名称包含空白或不支持的特殊字符')
    if (new TextEncoder().encode(name).length > 255) throw new Error('索引名称不能超过 255 个 UTF-8 字节')
    const settings: Record<string, number> = {}
    if (op.shards) settings.number_of_shards = count(op.shards, 1, '主分片数')
    if (op.replicas) settings.number_of_replicas = count(op.replicas, 0, '副本数')
    const mappings = objectOptions(op.options)
    if (Object.hasOwn(mappings, 'mappings')) throw new Error('只需填写 mappings 内部的对象，无需再套一层 mappings')
    const body = {
      ...(Object.keys(settings).length && { settings }),
      ...(Object.keys(mappings).length && { mappings }),
    }
    return 'PUT /' + encodeURIComponent(name) + '\n' + JSON.stringify(body, null, 2)
  }
  if (engine !== 'mongodb' || !catalog) throw new Error('请先选择目标数据库')
  if (name.startsWith('system.') || name.includes('$')) throw new Error('集合名称不能以 system. 开头或包含 $')
  const options = objectOptions(op.options)
  for (const key of Object.keys(options)) {
    // Do not let options change the operation, the destination, or the
    // acknowledgement policy, including via integer-like leading JSON keys.
    if (!['validator', 'validationLevel', 'validationAction', 'collation', 'capped', 'size', 'max',
      'timeseries', 'expireAfterSeconds', 'clusteredIndex', 'changeStreamPreAndPostImages',
      'storageEngine', 'indexOptionDefaults', 'encryptedFields'].includes(key))
      throw new Error('集合选项不支持字段 ' + key)
  }
  return JSON.stringify({ create: name, ...options, $db: catalog }, null, 2)
}

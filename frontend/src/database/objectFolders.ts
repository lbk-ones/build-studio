import type { DBMetadata, DBObject, Response } from './api'
import { qualified } from './dialect.ts'
import { capabilities, contextFor, describeObject, relationKind, virtualGroup, type CatalogObject, type Namespace, type Scope } from './metadata.ts'
import { previewType } from './structurePreview.ts'
export { relationKind as relationFolder } from './metadata.ts'

const labels = {
  COLLECTION: '集合', 'MONGO VIEW': '视图', 'MONGO INFO': '实例信息', KEY: '键', 'REDIS INFO': '运行信息', 'INFLUX INFO': '实例信息',
  'BUILTIN TYPE': '内置数据类型', DICTIONARY: '字典', DISK: '磁盘',
  'ES INDEX': '索引', ALIAS: '别名', NODE: '节点', MEASUREMENT: '测量', 'RETENTION POLICY': '保留策略',
  TABLE: '表', VIEW: '视图', 'MATERIALIZED VIEW': '物化视图', 'FOREIGN TABLE': '外部表',
  FUNCTION: '函数', PROCEDURE: '存储过程', TRIGGER: '触发器', SEQUENCE: '序列',
  INDEX: '索引', EVENT: '事件', PACKAGE: '程序包', SYNONYM: '同义词', TYPE: '类型',
  'PACKAGE BODY': '程序包体', 'DATABASE LINK': '数据库链接', USER: '用户', EXTENSION: '扩展', 'DATABASE ROLE': '数据库角色',
  ROLE: '角色', TABLESPACE: '表空间', 'SERVER ROLE': '服务器角色', 'CHARACTER SET': '字符集', COLLATION: '排序规则',
}
export function objectFolders(engine: string, metadata?: DBMetadata | null) {
  const { kinds, globalCategory, databaseScoped } = capabilities(engine, metadata)
  return kinds.filter(kind => Object.hasOwn(labels, kind)).map(kind => ({
    ...virtualGroup('catalog', kind), kind, label: labels[kind as keyof typeof labels],
    relation: !!relationKind({ type: kind }), global: globalCategory(kind), databaseScoped: databaseScoped(kind),
  }))
}

export function browserScope(engine: string, table: DBObject, connection: Scope, levels = capabilities(engine).namespaces) {
  const { catalog, schema } = contextFor(engine, connection)
  const target = { catalog, schema }
  let changed = false
  for (const { selectable, field } of levels) {
    if (!selectable || !field) continue
    const value = table[field] || (changed ? '' : target[field])
    changed ||= value !== target[field]
    target[field] = value
  }
  // A catalog-only connection never inherits a schema from a different database.
  if (target.catalog !== catalog && !levels.some(l => l.field === 'schema')) target.schema = ''
  return target
}

export function lookupScope(levels: Namespace[], path: string[], scope: Scope) {
  const result = { catalog: scope.catalog, schema: scope.schema }
  let position = path.length - 2
  for (const level of [...levels].reverse()) {
    if (!level.selectable || !level.field) continue
    result[level.field] = path[position--] || scope[level.field]
  }
  return result
}

type MemberRow = { id: string, name: string, detail: string, target?: DBObject }

export function memberGroups(engine: string, levels: Namespace[], entry: CatalogObject, response: Response) {
  const { columns, indexes, foreignKeys, dependencies } = describeObject(levels, entry, response)
  const group = (kind: string, label: string, rows: MemberRow[]) =>
    ({ ...virtualGroup(entry.id, kind), kind, label, rows })
  return [
    group('COLUMN', '列', columns.map(({ id, object, column }) => ({
      id, name: object.name,
      detail: [column.primaryKey && '主键', previewType(column), object.comment].filter(Boolean).join(' · '),
    }))),
    group('INDEX', '索引', indexes.map(({ id, object, columns, unique }) => ({
      id, name: object.name, detail: (unique ? '唯一 · ' : '') + columns.join(', '),
    }))),
    group('FOREIGN KEY', '外键', foreignKeys.map(({ id, object, columns, reference }) => ({
      id, name: object.name || columns.join(', '), target: reference.target.object,
      detail: (object.name ? columns.join(', ') : '') + ' → ' + qualified(engine, reference.target.object) +
        (reference.columns.some(Boolean) ? ' (' + reference.columns.join(', ') + ')' : ''),
    }))),
    group('DEPENDENCY', '直接依赖', dependencies.map(({ id, object }) => ({
      id, name: qualified(engine, object), detail: labels[object.type as keyof typeof labels] || object.type, target: object,
    }))),
  ].filter(g => g.rows.length)
}

import type { DBObject } from './api'
import { dialect } from './engineTemplate.ts'

const labels = {
  TABLE: '表', VIEW: '视图', 'MATERIALIZED VIEW': '物化视图', 'FOREIGN TABLE': '外部表',
  FUNCTION: '函数', PROCEDURE: '存储过程', TRIGGER: '触发器', SEQUENCE: '序列',
  INDEX: '索引', EVENT: '事件', PACKAGE: '程序包', SYNONYM: '同义词', TYPE: '类型',
}
type Kind = keyof typeof labels
export function objectFolders(engine: string) {
  const kinds: Kind[] = ['TABLE', 'VIEW', ...dialect(engine).folders as Kind[]]
  return kinds.map(kind => ({
    kind, label: labels[kind], relation: kind.endsWith('TABLE') || kind.endsWith('VIEW'),
  }))
}

// Use the same grouping as the metadata worker, including JDBC's BASE TABLE.
export function relationFolder(table: DBObject) {
  const kind = table.type.toUpperCase()
  if (kind === 'FOREIGN TABLE' || kind === 'MATERIALIZED VIEW') return kind
  if (kind.endsWith('VIEW')) return 'VIEW'
  if (kind.endsWith('TABLE')) return 'TABLE'
}

export function browserScope(engine: string, table: DBObject, connection: Pick<DBObject, 'catalog' | 'schema'>) {
  const { namespace } = dialect(engine)
  const catalog = (namespace !== 'schema' && table.catalog) || connection.catalog || (engine === 'sqlite' ? 'main' : '')
  const schema = (namespace !== 'catalog' && table.schema) || (catalog === connection.catalog ? connection.schema : '')
  return { catalog, schema }
}

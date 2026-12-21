const labels = {
  TABLE: '表', VIEW: '视图', 'MATERIALIZED VIEW': '物化视图', 'FOREIGN TABLE': '外部表',
  FUNCTION: '函数', PROCEDURE: '存储过程', TRIGGER: '触发器', SEQUENCE: '序列',
  INDEX: '索引', EVENT: '事件', PACKAGE: '程序包', SYNONYM: '同义词', TYPE: '类型',
}
type Kind = keyof typeof labels
const routines: Kind[] = ['FUNCTION', 'PROCEDURE', 'TRIGGER']
const pg: Kind[] = ['MATERIALIZED VIEW', ...routines, 'SEQUENCE']
const oracle: Kind[] = ['MATERIALIZED VIEW', ...routines, 'PACKAGE', 'SEQUENCE', 'SYNONYM', 'TYPE', 'INDEX']
const analytical: Kind[] = ['MATERIALIZED VIEW', 'FUNCTION']
const extras: Record<string, Kind[]> = {
  postgresql: ['FOREIGN TABLE', ...pg, 'INDEX'],
  opengauss: pg, gaussdb: pg, kingbase: pg, vastbase: pg,
  mysql: [...routines, 'EVENT'], mariadb: [...routines, 'EVENT', 'SEQUENCE'], oceanbase: routines, tidb: ['SEQUENCE'],
  sqlite: ['INDEX', 'TRIGGER'], h2: [...routines, 'SEQUENCE', 'INDEX'],
  oracle, dm: oracle, sqlserver: [...routines, 'SEQUENCE', 'SYNONYM'], db2: [...routines, 'SEQUENCE'],
  gbase: routines, shenzhou: routines, iris: routines,
  doris: analytical, starrocks: analytical, clickhouse: analytical, hive: analytical,
}

export function objectFolders(engine: string) {
  const kinds: Kind[] = ['TABLE', 'VIEW', ...(extras[engine.replace(/-b$/, '')] ?? [])]
  return kinds.map(kind => ({
    kind, label: labels[kind], relation: kind.endsWith('TABLE') || kind.endsWith('VIEW'),
  }))
}

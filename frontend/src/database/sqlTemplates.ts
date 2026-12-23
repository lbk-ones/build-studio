import { engineTemplate } from './engineTemplate.ts'
import { nativeTemplates } from './nativeTemplates.ts'

// The toolbar and completion popup use the same CodeMirror snippets. The
// first placeholder is selected after insertion. Tab advances to the next one.
export type SQLTemplate = { label: string; detail: string; text: string }
const common: SQLTemplate[] = [
  { label: 'sel', detail: '条件查询', text: 'SELECT ${columns}\nFROM ${table}\nWHERE ${condition}' },
  { label: 'cnt', detail: '统计行数', text: 'SELECT COUNT(*) FROM ${table_name};' },
  { label: 'ins', detail: '插入数据', text: 'INSERT INTO ${table_name} (${columns})\nVALUES (${values});' },
  { label: 'upd', detail: '按条件更新', text: 'UPDATE ${table_name}\nSET ${column} = ${value}\nWHERE ${condition};' },
  { label: 'cte', detail: 'WITH 公用表表达式', text:
    'WITH ${recent} AS (\n  SELECT * FROM ${table_name}\n  WHERE ${condition}\n)\nSELECT * FROM ${recent};' },
]
const replicas: SQLTemplate[] = [
  { label: 'repstatus', detail: '副本状态', text: 'ADMIN SHOW REPLICA STATUS FROM ${table_name};' },
  { label: 'repdist', detail: '副本分布', text: 'ADMIN SHOW REPLICA DISTRIBUTION FROM ${table_name};' },
]
const doris: SQLTemplate[] = [
  { label: 'showddl', detail: '查看建表语句', text: 'SHOW CREATE TABLE ${table_name};' },
  { label: 'showparts', detail: '查看分区', text: 'SHOW PARTITIONS FROM ${table_name};' },
  { label: 'showidx', detail: '查看索引', text: 'SHOW INDEX FROM ${table_name};' },
  ...replicas,
  { label: 'showmv', detail: '查询异步物化视图', text: "SELECT * FROM mv_infos('database' = '${database_name}');" },
  { label: 'showmvddl', detail: '异步物化视图定义', text: 'SHOW CREATE MATERIALIZED VIEW ${view_name};' },
  { label: 'showsync', detail: '同步物化视图定义', text: 'SHOW CREATE MATERIALIZED VIEW ${view_name} ON ${table_name};' },
  { label: 'planv', detail: '详细执行计划', text: 'EXPLAIN VERBOSE\nSELECT * FROM ${table_name} LIMIT 100;' },
  { label: 'setvar', detail: '查询级超时提示', text: 'SELECT /*+ SET_VAR(query_timeout = ${1:60}) */ *\nFROM ${table_name}\nLIMIT 100;' },
  { label: 'dupkey', detail: '明细模型与哈希分桶', text:
    'CREATE TABLE ${1:events} (\n  event_id BIGINT NOT NULL,\n  created_at DATETIME NOT NULL,\n  content STRING\n)\n' +
    'ENGINE = OLAP\nDUPLICATE KEY (event_id, created_at)\nDISTRIBUTED BY HASH (event_id) BUCKETS ${2:8}\n' +
    'PROPERTIES ("replication_num" = "${3:1}");' },
  { label: 'syncmv', detail: '同步物化视图', text:
    'CREATE MATERIALIZED VIEW ${city_totals} AS\nSELECT ${city} AS sync_city, SUM(${amount}) AS sync_total\n' +
    'FROM ${orders}\nGROUP BY ${city};' },
  { label: 'asyncmv', detail: '异步物化视图', text:
    'CREATE MATERIALIZED VIEW ${1:city_totals}\nBUILD DEFERRED REFRESH COMPLETE ON MANUAL\n' +
    'DISTRIBUTED BY HASH (${2:city}) BUCKETS ${3:8}\nPROPERTIES ("replication_num" = "${4:1}")\n' +
    'AS SELECT ${2:city}, SUM(${amount}) AS total\nFROM ${orders}\nGROUP BY ${2:city};' },
]
const pg: SQLTemplate[] = [
  { label: 'pgscope', detail: '数据库与搜索路径', text:
    "SELECT current_database(), current_schema(), current_setting('search_path');" },
  { label: 'pgcolumns', detail: '查询列定义', text:
    'SELECT column_name, data_type, column_default, is_nullable\nFROM information_schema.columns\n' +
    "WHERE table_schema = '${public}' AND table_name = '${table_name}'\nORDER BY ordinal_position;" },
  { label: 'pgindexes', detail: '查看索引定义', text:
    "SELECT indexname, indexdef\nFROM pg_catalog.pg_indexes\nWHERE schemaname = '${public}' AND tablename = '${table_name}';" },
  { label: 'pgplan', detail: 'JSON 执行计划', text:
    'EXPLAIN (VERBOSE, FORMAT JSON)\nSELECT * FROM ${table_name} WHERE ${condition};' },
  { label: 'pgjson', detail: 'JSONB 字段查询', text:
    "SELECT ${payload} ->> '${name}' AS field_value\nFROM ${table_name}\nWHERE ${payload} ? '${name}';" },
  { label: 'pgupsert', detail: '冲突更新并返回结果', text:
    'INSERT INTO ${table_name} (${id}, ${name})\nVALUES (1, \'${value}\')\n' +
    'ON CONFLICT (${id}) DO UPDATE SET ${name} = EXCLUDED.${name}\nRETURNING *;' },
]
const showDDL: SQLTemplate = { label: 'showddl', detail: '查看建表语句', text: 'SHOW CREATE TABLE ${table_name};' }
const showIndex: SQLTemplate = { label: 'showidx', detail: '查看索引', text: 'SHOW INDEX FROM ${table_name};' }
const mysql = [
  showDDL, showIndex,
  { label: 'showcols', detail: '完整字段信息', text: 'SHOW FULL COLUMNS FROM ${table_name};' },
  { label: 'explainq', detail: '查询执行计划', text: 'EXPLAIN SELECT * FROM ${table_name} WHERE ${condition};' },
]
const starrocks = [
  showDDL,
  ...replicas,
  { label: 'showparts', detail: '查看分区', text: 'SHOW PARTITIONS FROM ${table_name};' },
  { label: 'showmv', detail: '查看物化视图', text: 'SHOW MATERIALIZED VIEWS FROM ${database_name};' },
  { label: 'showmvddl', detail: '物化视图定义', text: 'SHOW CREATE MATERIALIZED VIEW ${view_name};' },
  { label: 'primarykey', detail: '主键表与哈希分桶', text:
    'CREATE TABLE ${1:events} (\n  event_id BIGINT NOT NULL,\n  payload STRING\n)\nENGINE = OLAP\n' +
    'PRIMARY KEY (event_id)\nDISTRIBUTED BY HASH (event_id) BUCKETS ${2:8}\nPROPERTIES ("replication_num" = "${3:1}");' },
  { label: 'costs', detail: '查询成本估算', text: 'EXPLAIN COSTS SELECT * FROM ${table_name} LIMIT 100;' },
]
const tidb = [
  ...mysql,
  { label: 'regions', detail: '查看表的 Region', text: 'SHOW TABLE ${table_name} REGIONS;' },
  { label: 'statsmeta', detail: '查看统计信息', text: "SHOW STATS_META WHERE db_name = '${database_name}';" },
  { label: 'checktbl', detail: '校验表与索引的一致性', text: 'ADMIN CHECK TABLE ${table_name};' },
  { label: 'ddljobs', detail: '查看最近的 DDL 作业', text: 'ADMIN SHOW DDL JOBS ${1:10};' },
  { label: 'tidbplan', detail: '简明执行计划', text: "EXPLAIN FORMAT = 'brief' SELECT * FROM ${table_name} WHERE ${condition};" },
  { label: 'clustered', detail: '聚簇主键表', text:
    'CREATE TABLE ${events} (\n  id BIGINT NOT NULL,\n  payload JSON,\n  PRIMARY KEY (id) /*T![clustered_index] CLUSTERED */\n);' },
]
const pgInfo = pg.filter(t => ['pgscope', 'pgcolumns', 'pgindexes'].includes(t.label))
const gauss = [
  ...pgInfo,
  { label: 'gaussddl', detail: '查询原生建表语句', text: "SELECT pg_get_tabledef('${public}.${table_name}');" },
  { label: 'gaussview', detail: '查询视图定义', text: "SELECT pg_get_viewdef('${public}.${view_name}');" },
  { label: 'gausscol', detail: '列存表', text:
    'CREATE TABLE ${public}.${events} (\n  id BIGINT,\n  message TEXT\n) WITH (ORIENTATION = COLUMN);' },
  { label: 'gaussplan', detail: '详细执行计划', text: 'EXPLAIN VERBOSE SELECT * FROM ${table_name} WHERE ${condition};' },
]
const dolphinFunctions = [
  { label: 'ifnullq', detail: '替换空值', text: "SELECT IFNULL(`${name}`, '') AS display_name FROM `${public}`.`${table_name}`;" },
  { label: 'groupconcat', detail: '按顺序拼接字符串', text:
    "SELECT GROUP_CONCAT(`${name}` ORDER BY `${name}` SEPARATOR ':') AS names\nFROM `${public}`.`${table_name}`;" },
  { label: 'dupupdate', detail: '键冲突时更新', text:
    "INSERT INTO `${public}`.`${table_name}` (`${id}`, `${v}`)\nVALUES (1, '${value}')\n" +
    'ON DUPLICATE KEY UPDATE `${v}` = VALUES(`${v}`);' },
]
const dolphin = [
  { label: 'showddl', detail: '查看建表语句', text: 'SHOW CREATE TABLE `${public}`.`${table_name}`;' },
  ...dolphinFunctions, ...pgInfo,
]
// GaussDB's B mode supports the Dolphin functions, but table definitions
// still come from pg_get_tabledef and column storage can be unavailable.
const gaussdb = [
  ...gauss.filter(t => t.label !== 'gausscol'),
  { label: 'gsrange', detail: '范围分区表', text:
    'CREATE TABLE ${public}.${events} (id BIGINT NOT NULL, message TEXT)\nPARTITION BY RANGE (id) (\n' +
    '  PARTITION p1 VALUES LESS THAN (1000),\n  PARTITION pmax VALUES LESS THAN (MAXVALUE)\n);' },
]
const hive = [
  showDDL,
  { label: 'hivedesc', detail: '查看表与存储信息', text: 'DESCRIBE FORMATTED ${table_name};' },
  { label: 'hiveparts', detail: '查看分区', text: 'SHOW PARTITIONS ${table_name};' },
  { label: 'hivedbs', detail: '查看所有数据库', text: 'SHOW DATABASES;' },
  { label: 'hiveplan', detail: '详细执行计划', text: 'EXPLAIN EXTENDED SELECT * FROM ${table_name} LIMIT 100;' },
  { label: 'hiveorc', detail: 'ORC 分区表', text:
    'CREATE TABLE ${events} (\n  event_id BIGINT,\n  payload STRING\n)\nPARTITIONED BY (${dt} STRING)\nSTORED AS ORC;' },
  { label: 'hivelateral', detail: '展开数组', text:
    'SELECT e.item\nFROM ${table_name}\nLATERAL VIEW explode(${items}) e AS item;' },
]
const iris = [
  { label: 'iristop', detail: '查询前 100 行及 RowID', text: 'SELECT TOP 100 %ID, * FROM ${SQLUser}.${table_name};' },
  { label: 'irisprefix', detail: '前缀匹配与字符串处理', text:
    "SELECT TOP 100 %ID, $PIECE(${name}, ' ', 1) AS first_part, $LENGTH(${name}) AS name_length\n" +
    "FROM ${SQLUser}.${table_name}\nWHERE ${name} %STARTSWITH '${prefix}';" },
  { label: 'irisupsert', detail: '按业务键插入或更新', text:
    "INSERT OR UPDATE ${SQLUser}.${table_name} (${business_key}, ${name})\nVALUES (1, '${value}');" },
  { label: 'iristables', detail: '按模式查看对象', text:
    "SELECT TABLE_SCHEMA, TABLE_NAME, TABLE_TYPE\nFROM INFORMATION_SCHEMA.TABLES\nWHERE TABLE_SCHEMA = '${SQLUser}';" },
  { label: 'iriscols', detail: '列与类型信息', text:
    "SELECT COLUMN_NAME, DATA_TYPE, IS_NULLABLE\nFROM INFORMATION_SCHEMA.COLUMNS\nWHERE TABLE_SCHEMA = '${SQLUser}' AND TABLE_NAME = '${table_name}'\nORDER BY ORDINAL_POSITION;" },
  { label: 'irisid', detail: '自增 RowID 表', text:
    'CREATE TABLE ${SQLUser}.${events} (\n  EventId BIGINT IDENTITY NOT NULL,\n  EventName VARCHAR(128)\n);' },
]
const oracle = [
  { label: 'oracols', detail: '查看表的列', text: "SELECT column_name, data_type, nullable\nFROM user_tab_columns\nWHERE table_name = UPPER('${table_name}')\nORDER BY column_id;" },
  { label: 'orarows', detail: '查询前 100 行', text: 'SELECT * FROM ${table_name} WHERE ROWNUM <= 100;' },
]
const dm = [
  { label: 'dmcols', detail: '按模式及表名精确查询列', text:
    "SELECT owner, table_name, column_name, data_type, nullable\nFROM all_tab_columns\n" +
    "WHERE owner = '${schema_name}' AND table_name = '${table_name}'\nORDER BY column_id;" },
  { label: 'dmtop', detail: '查询前 100 行', text: 'SELECT TOP 100 * FROM "${schema_name}"."${table_name}";' },
  { label: 'dmplan', detail: '查看执行计划', text: 'EXPLAIN SELECT * FROM "${schema_name}"."${table_name}" WHERE ${condition};' },
  { label: 'dmid', detail: '自增主键表', text:
    'CREATE TABLE "${schema_name}"."${events}" (\n  "id" BIGINT IDENTITY(1,1) NOT NULL,\n  "flag" BIT DEFAULT 1,\n' +
    '  "created_at" DATETIME DEFAULT CURRENT_TIMESTAMP,\n  PRIMARY KEY ("id")\n);' },
]
const native: Record<string, SQLTemplate[]> = {
  generic: [{ label: 'firstrows', detail: '查询前 100 行', text: 'SELECT * FROM ${table_name} FETCH FIRST 100 ROWS ONLY;' }],
  mysql, tidb, starrocks, doris, postgresql: pg,
  opengauss: gauss, 'opengauss-b': dolphin, gaussdb, 'gaussdb-b': [...gaussdb, ...dolphinFunctions],
  pgInfo, hive, iris, oracle, dm,
  duckdb: [
    { label: 'duckddl', detail: '查看 DuckDB 建表语句', text: "SELECT sql FROM duckdb_tables() WHERE database_name = current_database() AND schema_name = current_schema() AND table_name = '${table_name}';" },
    { label: 'duckrows', detail: '查询前 100 行', text: 'SELECT * FROM "${catalog}"."${schema_name}"."${table_name}" LIMIT 100;' },
  ],
  trino: [
    { label: 'catalogs', detail: '列出 Trino 目录', text: 'SHOW CATALOGS;' },
    { label: 'schemas', detail: '列出目录下的模式', text: 'SHOW SCHEMAS FROM "${catalog}";' },
    { label: 'trinorows', detail: '查询前 100 行', text: 'SELECT * FROM "${catalog}"."${schema_name}"."${table_name}" LIMIT 100;' },
  ],
  clickhouse: [showDDL,
    { label: 'chparts', detail: '活跃数据分片', text: "SELECT partition, sum(rows) AS row_count\nFROM system.parts\nWHERE active AND database = currentDatabase() AND table = '${table_name}'\nGROUP BY partition;" },
    { label: 'chmerge', detail: 'MergeTree 表', text: 'CREATE TABLE ${events} (\n  event_id UInt64,\n  payload String\n)\nENGINE = MergeTree()\nORDER BY event_id;' }],
  sqlite: [{ label: 'sqliteddl', detail: '查看建表语句', text: "SELECT sql FROM sqlite_schema WHERE name = '${table_name}';" }],
  h2: [{ label: 'h2cols', detail: '查看表的列', text: "SELECT * FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_NAME = UPPER('${table_name}');" }],
  db2: [{ label: 'dbcols', detail: '查看表的列', text: "SELECT colname, typename, length FROM syscat.columns WHERE tabname = UPPER('${table_name}') ORDER BY colno;" }],
  sqlserver: [{ label: 'toprows', detail: '查询前 100 行', text: 'SELECT TOP (100) * FROM ${dbo}.${table_name};' }],
  gbase: [{ label: 'firstrows', detail: '查询前 100 行', text: 'SELECT FIRST 100 * FROM ${table_name};' }],
  shenzhou: [{ label: 'allrows', detail: '按字段排序', text: 'SELECT * FROM ${table_name} ORDER BY ${id} DESC;' }],
}
export function templatesFor(engine: string, version = '', catalog = '') {
  const { snippets, omitUpdate, protocol } = engineTemplate(engine)
  if (protocol === 'builtin') return nativeTemplates(engine, version, catalog)
  const general = omitUpdate ? common.filter(t => t.label !== 'upd') : common
  return [...(native[snippets] ?? []), ...general]
}

# Agent JDBC 工作进程

每个会话由 Agent 启动一个独立 JVM，持有一个 JDBC 连接。桌面端通过已有 Agent 连接发请求，JDBC 工作进程只用匿名管道与 Agent 通信，不监听网络端口。JDBC 访问目标数据库的网络流量直接发自 Agent。

Agent 上需要 JDK 17 或更高版本。首次连接用 `javac --release 17` 编译随 Agent 嵌入的 Java 源文件，按源码摘要原子发布到私有缓存目录。编译时不加载驱动。执行时仅加载已在 Agent 侧校验的 JAR，并实例化用户选择版本的驱动类。连接 URL、口令、SQL 和参数均不放入进程命令行。用户指定的单个受信任证书仅在本次会话内使用，临时证书库随进程清理，驱动仍按 Agent 设置的 TLS 模式校验服务器身份。

## 大结果集

JDBC 驱动、Agent 传输和前端显示分别控制缓冲。查询在同一个 `ResultSet` 上单向读取，`fetch` 继续读取游标。翻页时不会重跑用户 SQL。工作进程会预读下一行判断是否还有数据，按字节分割页面时最多额外保留一行。页面到达末尾后自动释放语句和结果集。提前关闭页面时发送 `release`。

| 范围 | 上限或默认值 |
| --- | --- |
| JDBC 取数提示 | 每次 `min(页面行数, 128)` 行，默认使用前向结果集 |
| 查询页 | 默认 200 行，最多 1,000 行、100,000 个单元格 |
| 元数据列表 | 默认 500 个对象，最多 2,000 个，按名称过滤后计算偏移 |
| 页面传输 | 按 JSON 转义后大小预留约 2,550 KiB 数据预算，Agent 消息上限 2,800 KiB |
| 单元格 | 文本最多 64 KiB UTF-8 内容，二进制先转为 `0x` 加十六进制文本，超限附 `…[已截断]` 并置 `truncated` |
| 游标与批次 | 同一连接最多 8 个游标，每批最多 1,000 行、100,000 个参数，最多 4,096 列 |
| JVM 内存 | 每会话堆上限 256 MiB，直接缓冲区上限 256 MiB，两者独立计量 |

驱动可以忽略 `setFetchSize`，也可能在取到第一页之前把整个结果集放进内存。JVM 的元空间、线程栈和本地驱动库还会占用额外内存。部署时结合 Agent 的数据库并发会话数和其他任务预留容量。结果页超出字节预算会提前结束，以 `more` 和 `cursor` 为准。单行超出整页预算会明确报错。`truncated` 表示内容已经不完整，不能直接回写或作为无损导出。

- PostgreSQL 类驱动在自动提交模式下可能一次取回全部数据。大查询可在面板中先开始事务，再执行一次查询或导出，读完及时提交或回滚。保持单条 SQL 和前向读取，避免长时间保留事务。openGauss、GaussDB、海量数据、人大金仓驱动的具体行为取决于版本。[pgJDBC 游标限制](https://jdbc.postgresql.org/documentation/query/#getting-results-based-on-a-cursor)
- MySQL Connector/J 在 MySQL 连接上开启 `useCursorFetch=true` 并传入正取数大小。驱动会使用服务端预编译语句。Doris FE、StarRocks 及其他兼容协议使用各自的 JDBC 行为。[Connector/J 性能参数](https://dev.mysql.com/doc/connector-j/en/connector-j-connp-props-performance-extensions.html)
- 对超大表，优先只读必要字段并按稳定唯一键分批。以 MySQL 语法为例，`SELECT id, label FROM events WHERE id > 10000 ORDER BY id LIMIT 1000`。下一批使用上一批最后一个 id。需要一致性快照时结合目标数据库的事务隔离级别确认可见范围。导出大对象时请先按字节范围切片或使用数据库自身的备份工具。
- 每个会话串行访问一个连接。驱动可能在同一连接执行新语句时缓冲或关闭已有结果集。处理大结果时先读完或释放当前游标，再执行其他任务。开始、提交和回滚事务都会释放已有游标。

## 表结构与外键

`describe` 在列和索引之外返回 `foreignKeys`。每个外键的 `columns[i]` 精确对应 `referencedColumns[i]`，`catalog`、`schema`、`table` 描述被引用的对象。更新和删除规则分别放在 `onUpdate` 和 `onDelete`，未知值留空。

- JDBC 通过 [DatabaseMetaData.getImportedKeys](https://docs.oracle.com/en/java/javase/17/docs/api/java.sql/java/sql/DatabaseMetaData.html#getImportedKeys(java.lang.String,java.lang.String,java.lang.String)) 取得当前表引用的父表。按约束和目标对象分组，依照 `KEY_SEQ` 排序。驱动不支持或元数据不可访问时仍保留列和索引，并附加提示。
- SQLite 通过 [PRAGMA 表值函数](https://www.sqlite.org/pragma.html#pragma_foreign_key_list) 读取当前库或附加库的外键。按约束 ID 和列序号配对，库中省略引用列时按目标主键顺序补齐。父表不可访问时未解析的列名留空。SQLite 的该接口不返回约束名称，`name` 为空。
- 视图、ClickHouse 和 Doris Flight SQL 跳过不适用的外键元数据查询。空列表也可能表示当前驱动未提供关系信息，请结合原生 DDL 核对。
- openGauss 部分驱动把生成表达式当成默认值。工作进程借助 `information_schema.columns.is_generated` 核对。Doris 和 StarRocks 的 `SHOW FULL COLUMNS` 可能省略生成列和自增标记，工作进程从同一张表的原生建表语句补充。缺少查看定义的权限时，复制或导入前应核对可写列。
- SQLite 只有作为 rowid 别名的单列 `INTEGER PRIMARY KEY` 才会自动分配行号。`WITHOUT ROWID`、`INTEGER PRIMARY KEY DESC` 和 `INT PRIMARY KEY` 按普通主键处理。

## 事务、取消与兼容性

- 操作超时按秒计，默认 30 秒，最长 600 秒。Agent 使用调用方截止时间与请求超时中的较早者。取消先尝试 `Statement.cancel()`，超过约 1.5 秒仍无响应时结束整个工作进程。断线后请重新连接，并先核对已提交的写入结果再决定是否重试。
- 事务操作使用 `begin`、`commit` 和 `rollback`。支持事务的驱动在未显式开启事务时，单次批量请求会自行开始事务并提交或回滚。跨批次要求原子性时需要外层事务。部分数据库执行 DDL 会隐式提交，面板的事务状态表示 JDBC 自动提交设置。H2 在事务中查看表 DDL 会改用元数据重建，防止 `SCRIPT` 隐式提交。
- Doris、StarRocks 和 ClickHouse 的 JDBC 连接无法统一保证事务回滚，面板禁用事务控制。部分驱动批量写入后无法返回精确影响行数，请回读核对。
- Doris Flight SQL 要求 Agent 能访问 FE 和 BE 公告的 Flight 地址及端口。该协议不提供通用 JDBC 参数绑定。导入仅接受面板生成的带反引号的固定 `INSERT … VALUES` 模板，整批组装为一条语句，文本及二进制值转成十六进制后由服务端 `UNHEX` 还原。通用预编译操作可使用 Doris FE 驱动。[Doris Flight SQL](https://doris.apache.org/docs/3.x/db-connect/arrow-flight-sql-connect/) 和 [UNHEX](https://doris.apache.org/docs/4.x/sql-manual/sql-functions/scalar-functions/string-functions/unhex/)
- 只读模式结合驱动只读提示、SQLite `query_only` 和 SQL 词法检查来防止误操作。函数、存储过程和数据库插件的权限仍取决于数据库账号。生产环境请使用最小权限的专用只读账号，并仅允许受信任的用户访问本地数据库。Oracle 和 openGauss A 兼容模式可能将空字符串解释为 NULL。
- 只读查询和执行计划允许 `REPLACE(...)` 字符串函数、`FETCH NEXT 100 ROWS` 分页，仍会拒绝 `REPLACE INTO`、序列递增和包含写入的 CTE。MySQL 类只读会话还可执行 `SHOW CREATE TABLE` 等结构查询。
- 参数化写入和导入按列绑定，二进制采用 `0x` 前缀的十六进制文本。H2 的 JSON 按 UTF-8 字节绑定以保持 JSON 值的原始类型。openGauss A 兼容模式中按 TIMESTAMP 报告的 DATE 可接收纯日期，时间取午夜。SQLite 的日期和时间按原始文本传入。其他引擎的时间戳使用严格日期校验，避免无效日期被自动顺延。
- 原生 DDL 依赖数据库权限和版本。Doris、StarRocks 使用 `SHOW CREATE`，openGauss 使用 `pg_get_tabledef` 和 `pg_get_viewdef`。遇到不支持的引擎或权限不足会给出错误，或返回标注为重建的定义。`nativeDdl=false` 的重建 SQL 可能缺少约束、分区、排序和存储属性，执行前请核对。

## 验证

运行 `go test -count=1 ./internal/dbworker` 可测试帧边界、参数限制、JDK 编译和 SQL 分句。若本地 Maven 缓存存在对应版本，还会运行 H2、SQLite 内存数据库测试。也可用 `DBWORKER_H2_JAR` 和 `DBWORKER_SQLITE_JAR` 指定已验证驱动的绝对路径，多个文件按系统类路径分隔符连接。

`TestNativeDialect` 仅在显式设置 `DBWORKER_DIALECT_TEST` 时运行。该变量为临时测试连接 JSON 数组，每项包含 `driverID`、`host`、`port`、`database`、`user`、`password`。测试会下载已锁定的驱动，创建随机命名的临时表和视图，写入测试记录并清理。请只对可丢弃的测试实例运行，勿将凭据写入仓库。完整 Agent 传输、安装和文件往返测试见 `internal/studio/database_server_test.go`。

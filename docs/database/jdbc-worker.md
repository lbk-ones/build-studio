# 数据库工作台 JDBC 工作进程

每个 JDBC 物理连接使用独立 JVM。一个工作空间可按连接池配置复用多个物理连接。直连时由桌面端在本机启动 JVM，中转时由远端 Agent 启动。JDBC 工作进程只用匿名管道与启动它的进程通信，不监听网络端口。数据库连接从 JVM 所在主机发起。

执行响应末尾按顺序写入 Java 总耗时、驱动执行、读行和响应编码耗时，单位为微秒。Go 与 Java 工作进程源码随同一个程序发布，编译缓存依据源码摘要更新。桌面端与远程 Agent 之间的 JSON 消息使用可选的 `timing` 字段。参见[工作台查询耗时说明](workbench.md)。

本机已安装 JDK 且 Maven 缓存中有 H2 2.3.232 时，运行 `go test -run "^$" -bench "^BenchmarkQueryTiming$" -benchmem -benchtime=650x -count=3 ./internal/dbworker` 可复测 50 行、50 列及 300 列的内存库查询。也可设置 `DBWORKER_H2_JAR` 指向本地 H2 驱动。该基准覆盖 Go 与 JDBC 工作进程的往返，前端绘制和 Wails 调用需在工作台查看。

运行 JDBC 的主机需要 JDK 17 或更高版本。首次连接用 `javac --release 17` 编译随程序嵌入的 Java 源文件，按源码摘要原子发布到私有缓存目录。编译时不加载驱动。执行时仅加载已在本机校验的 JAR，并实例化用户选择版本的驱动类。连接 URL、口令、SQL 和参数均不放入进程命令行。用户指定的单个受信任证书仅在本次会话内使用，临时证书库随进程清理，驱动仍按连接设置的 TLS 模式校验服务器身份。

Linux 服务未设置语言环境或使用 `C`、`POSIX` 等非 UTF-8 环境时，工作进程和编译器使用 `LC_ALL=C.UTF-8` 处理文件名。主进程环境保持不变。精简系统需要提供可用的 UTF-8 locale。

## 大结果集

JDBC 驱动、Agent 传输和前端显示分别控制缓冲。编辑器查询在同一个 `ResultSet` 上单向读取，`fetch` 继续读取游标，翻页时不会重跑编辑器 SQL。工作进程会预读下一行判断是否还有数据，按字节分割页面时保留跨越边界的一行。Doris FE 另有下述有界预读。页面到达末尾后自动释放语句和结果集。提前关闭页面时发送 `release`。PostgreSQL 自动提交时的表浏览按页单独读取，详见下文。

| 范围 | 上限或默认值 |
| --- | --- |
| JDBC 取数提示 | PostgreSQL 每次 `min(页面行数, 16)` 行，Doris FE 查询使用流式读取，其他引擎为 `min(页面行数, 128)` 行，默认使用前向结果集 |
| 查询页 | 默认 200 行，最多 1,000 行、100,000 个单元格 |
| 元数据列表 | 默认 500 个对象，最多 2,000 个，按名称过滤后计算偏移 |
| 页面传输 | 按 JSON 转义后大小预留约 2,550 KiB 数据预算，Agent 消息上限 2,800 KiB |
| 单元格 | 文本最多 64 KiB UTF-8 内容，二进制先转为 `0x` 加十六进制文本，超限附 `…[已截断]` 并置 `truncated` |
| 游标与批次 | 同一连接最多 8 个游标，每批最多 1,000 行、100,000 个参数，最多 4,096 列 |
| JVM 内存 | 每会话堆上限 256 MiB，直接缓冲区上限 256 MiB，两者独立计量 |

驱动可以忽略 `setFetchSize`，也可能在取到第一页之前把整个结果集放进内存。JVM 的元空间、线程栈和本地驱动库还会占用额外内存。部署时结合 Agent 的数据库并发会话数和其他任务预留容量。结果页超出字节预算会提前结束，以 `more` 和 `cursor` 为准。单行超出整页预算会明确报错。`truncated` 表示内容已经不完整，不能直接回写或作为无损导出。

- PostgreSQL 类驱动在自动提交模式下可能一次取回全部数据。大查询可在面板中先开始事务，再执行单条 SQL，按顺序读取结果后及时提交或回滚。PostgreSQL 的全量导出会自动处理游标所需的事务。openGauss、GaussDB、海量数据、人大金仓驱动的具体行为取决于版本。[pgJDBC 游标限制](https://jdbc.postgresql.org/documentation/query/#getting-results-based-on-a-cursor)
- MySQL Connector/J 在 MySQL 连接上开启 `useCursorFetch=true` 并传入正取数大小。驱动会使用服务端预编译语句。[Connector/J 性能参数](https://dev.mysql.com/doc/connector-j/en/connector-j-connp-props-performance-extensions.html)
- Doris FE 使用 Connector/J 时，`SELECT`、`WITH`、`SHOW` 和表浏览启用前向流式读取。表浏览继续按原有 `LIMIT` 和实际返回行数翻页。编辑器首屏和预读合计最多 4,096 行、100,000 个单元格，受同一个页面字节预算约束，允许额外保留跨边界的一行。小结果读完后可以在同一连接交错执行查询。
- 还有数据未从 Doris FE 读完时，连接池会为该游标保留物理连接。自动模式可使用其他空闲连接。独立编辑器或固定会话需先读完或关闭大结果才能在同一连接执行新 SQL。提前关闭独占且可重建的只读连接时直接回收工作进程，避免驱动在关闭时继续拉取整张表。驱动内存耗尽、解码越界或取消导致读取中断时会隔离该连接，不自动重放 SQL。Doris Flight SQL 沿用原有处理方式。
- 对超大表，优先只读必要字段并按稳定唯一键分批。以 MySQL 语法为例，`SELECT id, label FROM events WHERE id > 10000 ORDER BY id LIMIT 1000`。下一批使用上一批最后一个 id。需要一致性快照时结合目标数据库的事务隔离级别确认可见范围。导出大对象时请先按字节范围切片或使用数据库自身的备份工具。
- 每个会话串行访问一个连接。驱动可能在同一连接执行新语句时缓冲或关闭已有结果集。处理大结果时先读完或释放当前游标，再执行其他任务。开始、提交和回滚事务都会释放已有游标。

## 元数据适配和对象身份

驱动清单 [templates.json](../../internal/dbdrivers/templates.json) 中的 `scope` 引用有序命名空间路径，`folders` 引用候选对象类型，`globals` 标明管理和存储对象。路径中的固定层参与对象身份，可切换的层映射到已有 JDBC 参数。SQL 方言的 `namespace` 和 `quote` 只控制标识符写法。例如 PostgreSQL 的路径包含数据库和模式，但 SQL 限定名只写模式和对象名。

连接建立时，Go 将本机清单中的候选类型和标识符规则发给工作进程。[MetadataAdapter](../../internal/dbworker/java/MetadataAdapter.java) 选择目录、模式、关系、成员和依赖查询，按服务端版本、驱动支持和可用权限收窄类型。列出对象时先校验类型和动作，再调用对应查询。新增数据库可先复用 JDBC 和标准信息模式查询，差异集中在适配器注册与对应提供者中。名称搜索、分页、取消、传输预算仍由 [Metadata](../../internal/dbworker/java/Metadata.java) 统一处理。

工作台按连接隔离对象。命名空间路径、所属关系对象、类型、名称和可选的重载标识共同确定身份。虚拟目录只负责展示。例如通过模式的索引目录和表成员看到的同一个索引共享身份。外键的目标对象保留自己的命名空间，直接依赖只列一层，以免循环展开。PostgreSQL 在读取视图或物化视图结构时按重写规则查询关系依赖，合并同一关系上的多列引用。

`metadata.definitions` 列出可请求创建语句的非表对象类型。请求 `ddl` 时传入原始类型、名称、命名空间及对象列表返回的 `ownerTable` 和 `specificName`。[ObjectDefinition](../../internal/dbworker/java/ObjectDefinition.java) 精确匹配触发器所属表和例程重载，遇到缺少权限、对象歧义或无可读源码时直接报错。MySQL 和 SQL Server 索引、PostgreSQL 枚举、复合类型、域和扩展、DuckDB 宏的重建结果均标明 `nativeDdl=false`。

Doris 和 StarRocks 的数据库名继续使用 JDBC 的 `catalog` 字段，独立 Catalog 名使用 `schema` 字段。工作进程通过 `SHOW CATALOGS` 列出目录，按 Catalog、数据库、表分别引用标识符，不执行隐式目录切换。当前内部 Catalog 才会补查函数、外键、备注和物化视图信息，避免将内部库的同名对象关联到外部表。服务器级对象不带数据库或模式，按需读取，不在连接时预取。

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

## openGauss、Doris、StarRocks 和 TiDB

- openGauss 的 [JDBC 查询模式](https://docs.opengauss.org/zh/docs/latest/developer_guide/common_jdbc_parameters.html)默认设为 `extendedForPrepared`。未绑定的普通语句避免驱动按 PostgreSQL 规则误拆反引号内的分号。准备语句仍使用驱动绑定。A、PG 和 B 三种模式在打开连接时区分，不改动服务器的 [Dolphin 参数](https://docs.opengauss.org/zh/docs/7.0.0/extension_reference/extension_reference/plugin/dolphin_guc_parameters.html)。B 模式用反引号引用模式和表名，外键通过系统目录按键列顺序还原。
- Doris FE 和 [Arrow Flight SQL](https://doris.apache.org/docs/4.x/connection-integration/arrow-flight-sql/) 都接收原生 SQL。异步物化视图使用 `SHOW CREATE MATERIALIZED VIEW`。检查旧对象列表中的表名时也会尝试该命令。StarRocks 对异步物化视图采用[专用定义语句](https://docs.starrocks.io/docs/sql-reference/sql-statements/materialized_view/SHOW_CREATE_MATERIALIZED_VIEW/)，避免使用普通视图语句丢失分布和刷新信息。
- Flight SQL JDBC 20.0.0 的独立 JAR 包含 Netty 4.2.20。[Netty 的 JDK 25 默认行为](https://netty.io/4.2/xref/io/netty/util/internal/PlatformDependent0.html#645)会使该版 Arrow 分配首个缓冲区失败，典型现象是 `USE` 报 `Failed to read message`。工作进程仅对 `org.apache.arrow.driver.jdbc.ArrowFlightJdbcDriver` 设置其内部重命名后的 `org.apache.arrow.driver.jdbc.shaded.io.netty.noUnsafe=false` 属性。其他驱动和宿主 JVM 不受影响。升级 Arrow 时需复测真实结果读取并检查是否仍需此兼容设置。
- TiDB 由 [SHOW TABLE NEXT_ROW_ID](https://docs.pingcap.com/tidb/stable/sql-statement-show-table-next-rowid/) 补充识别 `AUTO_RANDOM` 列。提取和回放 DDL 时保留 `/*T!…*/` 指令。只读查询会拒绝可执行注释，表结构回放须使用有建表权限的可写连接。

## 达梦与华为 GaussDB

- 达梦连接读取 `ID_CODE()` 补充 JDBC 的通用版本号，按当前模式精确查找对象。只读连接要求驱动确认 `isReadOnly()`。`EXPLAIN` 文本由 [DamengPlan](../../internal/dbworker/java/DamengPlan.java) 通过驱动公开的 `getExplain()` 提取和分页。`EXPLAIN [AS 名称] FOR` 写入计划表，限可写连接使用。DDL 前会先提交已有改动，详见[达梦的事务说明](https://eco.dameng.com/community/post/20260715203532HHMRKBZQG95W8JZ7ME)。
- DM8 默认模式和 Oracle 兼容模式的 DATE 分别按驱动报告的 DATE 或 TIMESTAMP 处理。对带时区的时间字段，统一列目录和结果集使用的 JDBC 类型。`scale` 保留数据库声明的小数精度，0 与缺失值分开传递。BLOB 和 CLOB 的乐观锁检查使用 `DBMS_LOB.COMPARE`。
- GaussDB 使用 `version()` 获取真实内核版本，按 `SHOW sql_compatibility` 选择模式。原生 `pg_get_tabledef` 和 `pg_get_viewdef` 提供服务端定义。GaussDB 与 openGauss 共用[时间和位串参数绑定](../../internal/dbworker/java/GaussDB.java)，分别处理 DATEA、时间偏移、位串的前导零和 Dolphin 对输入类型的要求。

## PostgreSQL

- 每个连接仅访问当前数据库。模式、表、普通视图和物化视图通过系统目录按名称搜索，在服务器端分页。`%` 和 `_` 按名称中的普通字符匹配。切换 `search_path` 后，未指定模式的请求会使用当前有效模式。
- PostgreSQL 10 及更高版本的表定义使用一条目录查询读取同一时刻的结构信息，并标记为 `nativeDdl=false`。类型、表达式、约束和索引由服务器[目录函数](https://www.postgresql.org/docs/17/functions-info.html)还原。脚本包含自增序列及归属、生成列、键和约束、分区声明、索引和注释。普通视图与物化视图的查询体直接取自 `pg_get_viewdef`，外围创建语句和注释由目录补全。
- 脚本面向单个对象，引用对象需要预先存在。跨环境执行时核对 `search_path`、继承关系、分区和表空间。序列当前值、权限、触发器、行级安全策略及表中数据需单独迁移。外部表需要远端服务器映射，面板不会将其重建成本地表。
- 数组、枚举、网络地址、区间和复合类型采用 PostgreSQL 文本表示，驱动将参数值单独发送，由服务端根据目标列推断类型。只读连接设置 [pgJDBC 的 readOnlyMode=always](https://jdbc.postgresql.org/documentation/use/)，自动提交和显式事务都由服务端执行只读限制。
- 默认 `maxResultBuffer=32M`。为降低窄行后突然出现宽行时的峰值，pgJDBC 正向游标的首次取数和自适应批次均限制为最多 16 行。极大的单行或批次仍可能超过驱动限制。**在编辑器执行大查询前请先开始事务，读完及时结束事务。** 自动提交时 pgJDBC 可能一次缓存整个结果，超过上限会断开连接并返回 `08S01`。Agent 收到错误明细后会回收工作进程。重连后先核对原操作执行结果，切勿自动重试写入。
- 双击表时，自动提交会话使用 [browse](../../internal/dbworker/java/PostgresBrowse.java)。每页运行一次带 `LIMIT` 的只读查询，检查有无下一行后立即回滚内部只读事务。Agent 在两次请求之间只保存续读所需的信息，和其他结果集共用 8 个游标名额。开启用户事务后恢复为普通 JDBC 游标。
- 浏览默认按主键索引的列序排列。对整数、十进制、文本、UUID 等可准确回传的主键，使用[行值比较](https://www.postgresql.org/docs/current/functions-comparisons.html#ROW-WISE-COMPARISON)和绑定参数，从最后一条已交付的记录继续。自定义筛选、排序或主键值不适合回传时，按主键补齐排序，以已交付行数为 [OFFSET](https://www.postgresql.org/docs/current/queries-limit.html)。翻页间的并发写入可能改变结果，偏移量大时也会增加扫描开销。工作进程检查表和主键标识，若主键发生变更则要求刷新。
- 无主键的表、视图、物化视图和具有传统继承子表的父表按实际返回行数计算偏移量。没有唯一排序时翻页可能重复或遗漏行。需要跨页一致的结果时使用显式事务中的单次查询。全量导出使用浏览前的原始查询和用户指定的筛选、排序。
- 其他引擎的对象浏览使用 [TableBrowse](../../internal/dbworker/java/TableBrowse.java) 按方言在数据库端分页，面板默认每页 50 行。每次多请求一行判断能否继续，按实际显示条数推进偏移量，保留手写 SQL 原有执行方式。
- 全量导出通过 `export` 重新执行单条只读 `SELECT`。如果没有用户事务，工作进程在该连接中开启临时只读事务，按游标流式读取，在最后一页、提前释放或失败时回滚并恢复自动提交。导出期间请勿在同一会话执行其他命令，以免释放导出游标。已有用户事务时复用原事务，不会代替用户提交或回滚。导出当前页使用页面已有数据。

## Oracle、SQL Server 与 Db2

| 数据库 | 结构与 DDL 来源 | 执行计划 |
| --- | --- | --- |
| Oracle | 表与视图使用 `DBMS_METADATA.GET_DDL`。查询数据字典补充列注释和自增策略，识别 `GENERATED ALWAYS` | 通过 `EXPLAIN PLAN` 和 `DBMS_XPLAN.DISPLAY` 读取，连接需要 `PLAN_TABLE` 写权限 |
| SQL Server | 视图使用 `sys.sql_modules`。表从 `sys` 目录重建，保留自增起点和步长、计算列、排序规则、筛选索引与包含列 | 在 [SHOWPLAN_XML](https://learn.microsoft.com/en-us/sql/t-sql/statements/set-showplan-xml-transact-sql) 模式编译，完成或报错后恢复。需要目标库的 `SHOWPLAN` 权限 |
| Db2 LUW | 视图使用 `SYSCAT.VIEWS`。表从 `SYSCAT` 重建，保留自增策略、生成表达式、列注释和普通索引 | 使用 [EXPLAIN](https://www.ibm.com/docs/en/db2/11.5.x?topic=statements-explain) 返回算子及 CPU、I/O 和总成本。需由管理员在会话用户模式或 `SYSTOOLS` 预先安装并授权计划表 |

- SQL Server 与 Db2 表脚本均标明 `nativeDdl=false`，包含主键、唯一约束、检查约束及可访问的外键。回放前确认被引用表已存在，核对文件组、表空间、分区、特殊索引、触发器及权限。脚本保留自增定义，不复制当前计数。
- Oracle 和 Db2 需要写入计划表，只读会话会拒绝该操作。工作进程在私有事务或当前事务的保存点内生成计划，读取后回滚本次写入，保留原事务。结果超过一页时标记截断。Db2 没有计划表时提示管理员配置，工作进程不会自行安装。
- SQL Server JDBC 使用远程过程调用发送预编译语句，开启 `SHOWPLAN_XML` 后可能只返回更新计数。带参数的计划改用局部变量声明，仅使用支持的固定类型，未传类型时使用 `NVARCHAR(4000)`。变量不赋值，估算不考虑参数内容，实际执行计划可能不同。常规查询、导入和编辑仍使用 JDBC 参数绑定。
- 可写连接支持 Oracle PL/SQL 块、T-SQL `BEGIN … END` 和 Db2 SQL PL `BEGIN ATOMIC … END`。客户端分隔符由编辑器处理。Oracle 自动提交模式兼容匿名块内的事务语句，单独的 `COMMIT` 会提示已自动提交。面板已开启事务时仍需通过面板提交或回滚。
- Oracle 在当前物理连接执行 `SET SERVEROUTPUT ON` 后，PL/SQL 输出随本条语句的消息返回。执行 `SET SERVEROUTPUT OFF` 关闭。服务端缓冲区最多 1,000,000 字节，每次最多显示 256 行、262,144 个 UTF-16 代码单元。Oracle 返回编译警告时，通过 `ALL_ERRORS` 定位当前对象的编译错误。

## 金仓 KingbaseES、南大通用 GBase 8s 与神通 Oscar

- 金仓按模式和对象名定位 `sys_class` 中的 OID，用 [sys_get_viewdef](https://help.kingbase.com.cn/v8/faq/faq-new/sql.html) 读取视图查询体。用户事务中先建立保存点，查询失败只回滚到该保存点。连接不支持保存点时需在事务结束后查看视图定义。
- 仅在当前模式、未开启用户事务且系统目录确认已安装扩展时调用 [DBMS_METADATA.GET_DDL](https://help.kingbase.com.cn/v9/development/sql-plsql/plsql-syspackage/plsql-DBMS_METADATA.html) 获取金仓表定义。工作进程不会安装扩展或切换模式。扩展不可用、名称不符、跨模式或事务内查看表时，改用 JDBC 重建并标明 `nativeDdl=false`。
- GBase 8s 使用 [systables](https://docs.gbasedbt.com/gbase8s/sqr/ids_sqr_072.html) 中的所有者、对象名和视图类型精确定位，按 [sysviews](https://docs.gbasedbt.com/gbase8s/sqr/ids_sqr_078.html) 的 `seqno` 拼接 `viewtext`。保留分段边界处的空格，遇到缺失、重复或空值片段会报错。表定义仍由 JDBC 重建。
- 神通先用空结果集检查 [V_SYS_VIEWS](https://www.cnblogs.com/wag1027/p/14807286.html) 的列名。仅在识别模式名、视图名和 `DEFINITION` 时按模式和视图名绑定查询。同名记录不唯一或缺少模式信息时不显示定义。
- 以上视图接口在服务端返回完整创建语句时保留原文，仅返回查询体时补上带所有者的 `CREATE VIEW`。当前未获得这三种数据库的真库测试环境。`TestJDBC/h2/catalog-ddl` 用 H2 在本地模拟目录和函数，验证查询绑定、同名对象隔离、分段拼接、扩展回退和事务保护。实际版本的目录权限、函数行为和驱动取值仍待真库验证。

## Apache Hive

- 连接 HiveServer2 二进制端口。Hive JDBC 4.2.1 需要 JDK 21+，4.1.0 支持 JDK 17+。加载主驱动前会检查 class 文件所需的 Java 版本。Hive 的数据库统一映射为面板的 `Catalog`。执行 `USE` 后会刷新当前库名。
- `DESCRIBE` 保留复杂类型和列注释，并去除分区列重复项。表和普通视图的定义都来自 Hive 的 `SHOW CREATE TABLE`，包含全部返回行。复制到其他环境时需要核对外部表位置、SerDe 和存储属性。
- HiveServer2 的 JDBC 连接不保证跨语句回滚。面板支持按批追加，禁用手动事务和依据未强制执行的键修改已有行。批处理限带反引号的单表 `INSERT INTO … VALUES (?, …)` 模板。文本和二进制编码为十六进制，十进制使用 Hive 的 `BD` 字面量。复杂类型非空值和自定义分区写入请使用 Hive 原生 SQL。
- 只读检查会拒绝外部脚本转换、反射、文件访问及 Hive 变量替换。请配合 HiveServer2 的账户权限和授权策略。Hive 的实际执行引擎和存储访问能力由服务端决定。

## 验证

运行 `go test -count=1 ./internal/dbworker` 可测试帧边界、参数限制、JDK 编译和 SQL 分句。若本地 Maven 缓存存在对应版本，还会运行 H2、SQLite 内存数据库测试。也可用 `DBWORKER_H2_JAR` 和 `DBWORKER_SQLITE_JAR` 指定已验证驱动的绝对路径，多个文件按系统类路径分隔符连接。

`TestNativeDialect` 仅在显式设置 `DBWORKER_DIALECT_TEST` 时运行。该变量为临时测试连接 JSON 数组，每项包含 `driverID`、`host`、`port`、`database`、`user`、`password`。测试会下载已锁定的驱动，创建随机命名的临时表和视图，写入测试记录并清理。请只对可丢弃的测试实例运行，勿将凭据写入仓库。完整 Agent 传输、安装和文件往返测试见 `internal/studio/database_server_test.go`。

`TestPostgres` 使用同样数组格式的 `DBWORKER_POSTGRES_TEST`。在 PostgreSQL 12 及更高版本的一次性测试库验证建表脚本重放、分区、跨模式复合外键、字段原值更新、只读和取消。流式分页测试使用独立序列观察服务端实际计算的行数，并逐行核对 50,000 条结果。超限测试在单独连接上降低驱动缓存，验证错误详情和会话释放。

Hive 的 `TestDatabaseHiveNative` 复用 `BUILD_STUDIO_DATABASE_TEST` 和认证 Agent 连接，测试独立数据库、ORC 表、分区、视图、复杂类型、聚合和多页结果。可用 [Apache 官方 HiveServer2 镜像](https://hive.apache.org/docs/latest/admin/setting-up-hive-with-docker/) 启动一次性环境。只在明确允许测试读写及建库的实例上运行。

`internal/studio/database_enterprise_test.go` 的原生语句测试也复用 `BUILD_STUDIO_DATABASE_TEST`。以下六组驱动与服务端组合在 Kiri 临时实例中分别运行了 `TestDatabaseServer` 和对应的专项测试。基线覆盖 Agent 安装驱动、连接、分页、外键、事务回滚及 CSV 与 JSON 导出、预览、按列映射导入和回读。

| 服务端 | 验证的 JDBC 版本 | 原生语句与专项测试 |
| --- | --- | --- |
| Oracle AI Database 26ai Free 23.26.4.0.0 | 23.26.4.0.0、21.24.0.0 | `TestDatabaseOracleNative` 覆盖 PL/SQL、函数、层级查询、`MERGE`、虚拟列、表和视图 DDL 及计划表清理 |
| SQL Server 2025 17.00.5075 | 13.6.3.jre11、12.10.2.jre11 | `TestDatabaseSQLServerNative` 覆盖过程、`MERGE`、`OUTPUT`、JSON、筛选索引、`ROWVERSION` 及 XML 计划 |
| Db2 Community 12.1.5.0 | 12.1.5.0、11.5.9.0 | `TestDatabaseDb2Native` 覆盖 SQL PL、函数、`FINAL TABLE`、`MERGE`、`WITH UR`、分析查询及算子成本 |

SQL Server 和 Db2 在事务内回放建表脚本，实测重建后首两行的自增值为 21 和 24，计算列默认结果为 2，删除父行触发 `ON DELETE SET NULL`。三个引擎均在自动提交和用户事务内验证执行计划及错误恢复，查看计划后从原有查询游标继续读取 200 行。Db2 使用保存点避免整笔回滚关闭其他游标，另验证无计划表时的配置提示。

# Agent 数据库验证记录

## 2026-12-24 Doris FE 大结果与分页

| 范围 | 本次状态 | 验证内容 |
|---|---|---|
| Doris FE，Connector/J 9.7.0、8.4.0 | 实库通过（只读） | 系统表按页浏览、生成序列按 50、50、21 行翻页并穿插另一查询，5,001 行逐行比对、提前释放后复用、宽行触发字节分割。8.4.0 初测出现过超时与断连，复测通过 |
| Doris FE 大结果及故障恢复 | 仅测试夹具通过 | 本机 MySQL 协议夹具与两版真实驱动在 256 MiB 堆内读取 10,000 行 × 32 KiB 后再次查询。9.7.0 模拟内存不足、取消、提前关闭和连接池更换工作进程。Java 夹具检查两种 S1000 消息和跨页边界 |
| Doris Flight SQL、其他数据库 | 本轮未做对应实库专项验证 | 本次结论限于 FE 协议和上述场景 |

本机浏览器使用模拟结果验证 8 组尺寸下页大小、上一页、下一页的可见性和前后翻页。真实数据库验证仅使用有界查询和元数据，未重放业务全表查询。

## 2026-12-24 查询分段计时与结果传输

| 范围 | 本次状态 | 验证内容 |
|---|---|---|
| H2 2.5.252 | 实库通过 | 本地文件、回环 WSS Agent、查询与游标计时、取消、事务、5 万行导入导出。另用独立的 Windows WebView2 隐藏窗口通过 Wails 执行和刷新 50 行 × 50 列的内存库查询，核对面板收到的阶段数据 |
| H2 2.3.232 | 实库通过 | 工作进程大页、超长字段、UTF-8 与 NULL 的缓冲区边界、分页和性能基准 |
| SQLite 3.53.4.0 | 实库通过 | 本地文件创建和只读重连、查询计时、工作进程回归 |
| Elasticsearch | 仅测试夹具通过 | 本地及回环 WSS Agent 访问 HTTP 测试服务，检查内置客户端未显示 JDBC 阶段 |
| 其他引擎 | 本轮未验证 | 不据此推断实库性能或扩展兼容范围 |

Windows amd64、JDK 21、H2 2.3.232，按[工作进程基准](jdbc-worker.md)对照 `efb0831` 和本轮改动。每种尺寸每轮预热 30 次，测量 650 次，取三轮平均单次耗时的中位数。50 行 × 50 列从 0.545 ms 降到 0.411 ms，50 行 × 300 列从 3.244 ms 降到 2.288 ms。仅统计本机 Go 到 JDBC 工作进程往返，不包含 Wails、网络或首帧。可见首帧和历史选择另用 Chromium 模拟响应检查，后台样本只显示可观测阶段。

## 2026-12-24 对象浏览器、Redis 与 Doris

本轮逐库状态和复测步骤见[元数据调用链与回归记录](metadata-regression.md)。下方历史版本的结果按原测试范围保留。

## 2026-12-23 新增引擎、对象定义和 Oracle 19c

六种引擎均通过工作台本机直连和临时 Agent 的 WSS 通道测试。Kiri 运行数据库服务，嵌入式 DuckDB 在 Kiri 的 Linux JDK 21 容器内打开真实文件。内置客户端由 Windows 上的工作台测试进程和 Agent 分别访问容器映射端口。

| 实例 | 驱动或协议 | 已验证 |
| --- | --- | --- |
| DuckDB | JDBC 1.5.6.0、1.4.5.0 | 内存库、中文文件名、只读文件、跨目录同名表、分页、执行计划、视图、索引、序列、宏、提交及回滚 |
| Trino 476 | JDBC 484、476 | `memory/default` 读写、跨目录访问 `system/jdbc`、分页、执行计划、表与视图定义 |
| MongoDB 7.0.50 | MongoDB 驱动 | 库、集合和实例信息目录，插入、创建视图、按 `$db` 查询集合和视图、翻页和清理 |
| Redis 7.4.12 | Redis 协议 | 逻辑库、SCAN、键类型、运行信息目录，哈希写入、按库查询、翻页和清理 |
| Elasticsearch 8.17.3 | HTTP | 索引、别名和节点目录，写入文档、刷新后搜索和清理 |
| InfluxDB 1.8.10、2.7.12 | HTTP | 1.x 库、保留策略和 InfluxQL，2.x 组织、Token、Bucket 和 Flux，两版均测试行协议写入和测量查询 |

四种内置客户端均验证了可写连接上的预览拒绝写入、只读连接允许读取并拒绝写入。实测 Agent 的 `allowedHosts` 只允许当前容器的主机与端口，另用单元测试验证拒绝未授权目标并释放会话名额。目录验证表示列表请求成功，允许结果为空。DuckDB 和 Trino 还验证了 CSV / JSON 导入导出。Trino 的读写能力与目录连接器相关。

本机 Oracle 19.3 按操作手册用独立对象名执行 25 条语句，两个函数、两个过程、两个触发器均成功读取创建语句并修改回放。年薪计算调整为 13 个月后结果为 130000，输出两行消息，触发器生成两条审计记录，检查编译错误为零。清理测试对象后，单独用错误函数验证编译位置提示。另测程序包和程序包体、更新计数、执行计划、MERGE 和只读限制。Oracle JDBC 23.26.4.0.0 测试本机与 Agent，21.24.0.0 测试 Agent。

PostgreSQL 17、MySQL 8.4、MariaDB 11.4 和 SQL Server 2025 验证了创建语句读取和回放，包括 PostgreSQL 重载函数、MySQL 系列的触发器和 SQL Server 存储过程及索引。其他兼容引擎未逐一回放本次新增的定义类型。

### 复测

请使用可写的隔离测试实例。修改下列连接参数以匹配容器端口。InfluxDB 需先创建数据库或 Bucket，2.x 连接的 `user` 和 `password` 分别填组织与 Token。2.x 用例结束时测量会保留在临时 Bucket 中，本轮测试后已按生成的名称清理。其余测试使用唯一名称并清理测试对象。

```powershell
$env:BUILD_STUDIO_DATABASE_TEST = '{"engine":"redis","host":"127.0.0.1","port":26379,"database":"0"}'
go test -count=1 -run '^TestNativeDatabase$' -v ./internal/studio
Remove-Item Env:BUILD_STUDIO_DATABASE_TEST
```

用同一环境变量切换实例，按引擎执行 [DuckDB 与 Trino 测试](drivers.md#duckdb-与-trino-实测)、[Oracle 和 SQL Server 测试](../../internal/studio/database_enterprise_test.go)及[例程定义测试](../../internal/studio/database_routine_test.go)。无外部实例时，执行 `go vet ./...`、`go test -count=1 ./...`，再到 `frontend` 执行 `npm test` 和 `npm run build`。实库测试缺少连接配置时会跳过。

Windows 上用隔离的 Wails 实例核对了主窗口置顶、数据库全屏取消置顶和退出全屏后的状态，图钉状态与 Win32 窗口标志一致。连接表单另用模拟 Agent 验证有 JDK、无 JDK 和旧节点未提供内置客户端三种情况。

## 2026-12-22 至 23 日对象树与多库回归

Windows、JDK 21、Kiri。通过临时 Agent 和工作台实际连接 18 种数据库引擎，覆盖 40 个驱动选项。Oracle 的两台服务器分别计数，openGauss 和 GaussDB 分别测试 A、B、PG 模式，共 50 组。每组均通过通用读写、原生方言和对象树测试。最后一次对象树回归在同一版工作进程上完成 328 次已声明类型的列表检查。目录可以为空，计数表示查询成功，不表示创建了每一种对象。

| 实例 | 驱动或组合 | 组数 |
| --- | --- | ---: |
| 本机 Oracle 19c 19.3、容器 Oracle Free 26ai | 各用 23.26.4.0.0、21.24.0.0 | 4 |
| MySQL 8.4、MariaDB 11.4、TiDB 8.5、OceanBase 4.4 | 分别 3、2、2、2 版 | 9 |
| PostgreSQL 17.12、SQL Server 2025、Db2 12.1 | 各 2 版 | 6 |
| Doris 4.1、StarRocks 4.2 | Doris 的两版 MySQL 协议和两版 Flight SQL，StarRocks 两版原生驱动 | 6 |
| ClickHouse 25.8、Hive 4.0、IRIS 2026.3、达梦 DM8 8.1.4.6 | 各 2 版 | 8 |
| openGauss 7.0.0-RC3、GaussDB 507.0.T1 | 各 2 版驱动 × 3 种兼容模式 | 12 |
| SQLite、H2 | 2 版和 3 版内存数据库 | 5 |

- [实库对象树测试](../../internal/studio/database_metadata_test.go) 读取协商后的命名空间和对象类型，逐个展开目录，核对全局对象范围、错用接口的错误码、表和视图同前缀筛选、分页和视图列。对适用引擎另查索引和触发器归属、函数标识和 PostgreSQL 视图依赖。沿用 `BUILD_STUDIO_DATABASE_TEST`，在可写的临时库执行 `go test -count=1 -run '^TestDatabaseMetadata$' -v ./internal/studio`。
- [组件测试](../../frontend/test/database-object-tree.test.mjs) 验证树形缩进对应的父子节点、折叠和缓存、多库独立刷新、按连接恢复选择、全局目录、依赖定位与旧响应失效。另在 Edge 通过示例数据检查窄侧栏和浏览器重启后的选择顺序、同名连接隔离、取消选择与恢复默认。前端 242 项通过，生产构建通过。
- `go test ./...`、`go vet ./...` 均通过。根模块使用 `ignore ./bin` 排除仓库的构建产物目录，避免 Go 将历史验证脚本的副本作为独立源码包编译。
- Doris 与 StarRocks 返回的当前目录分别是 `internal` 和 `default_catalog`。Oracle Free 返回 `FREEPDB1`，本机 19c 实例仅显示模式。Oracle Free 的原账号无创建函数权限，完整用例使用独立临时账号，结束后已删除。MySQL 通过容器内客户端完成首次认证。Db2 未安装 EXPLAIN 表，验证了相应提示与只读限制。
- IRIS 触发器的归属来自 `TABLE_SCHEMA` 和 `TABLE_NAME`。空命名空间下也保留可用的默认模式。DM8 的索引和触发器通过数据字典关联所属表。此版 DM8 在只读连接内调用 `GET_DDL` 返回 -6506，已验证只读重建提示、视图列清单及可写会话的原生定义。
- PostgreSQL 和 SQL Server 均验证本机及 Agent 连接池。通用 JDBC 在本机、Agent 和受限 Agent 验证。全部 47 个内置选项通过下载校验、类加载和 JDBC URL 测试。[金仓](https://www.kingbase.com.cn/download.html)、[GBase 8s](https://www.gbase.cn/download/gbase-8s-1)、[神通](https://shentongdata.com/index.php/download/list-27) 和 [Vastbase](https://docs.vastdata.com.cn/zh_CN/VastbaseG100/V2.2.14%20%28DMR%29/1/8e6e35101302438caf6008011852c41f) 缺少本次可用的授权实例或适配本机架构的服务端介质，未计入实库通过数。

## 历史验证

2026-12-20 · 分支 `codex/agent-database` · 基线 `v1.0.15` · 目标 `v1.0.16`

## 覆盖结论

- 22 个引擎、47 个内置 JDBC 选项在 Windows 和 Linux 的 JDK 21 环境均完成真实下载、长度和 SHA-256 校验、类加载及 JDBC URL 解析。网络驱动还检查了能否向测试指定的回环端口发起连接。Linux Temurin 17.0.21.1 通过了适用的 46 个选项。另用 Hive JDBC 4.2.1 验证了 JDK 17 下的版本拦截和替代版本提示。
- 其中 18 个引擎、40 个驱动选项通过了真实数据库的基础操作和原生 SQL 专项。其余 4 个引擎、7 个选项覆盖驱动和离线检查。完整版本和来源见[驱动清单](drivers.md)。
- [Agent 语句检查](../../internal/dbworker/testdata/SqlTextChecks.java)从实际驱动目录取得全部引擎，按产品核对 SQL 原文、引号与注释、分句边界和只读拒绝。新增引擎缺少用例时测试会失败。编辑器、驱动、语句检查和真库分别验证，不使用兼容库的结果替代目标数据库。
- 桌面测试使用独立数据目录、临时证书、测试 Agent 和自建样例。网络数据库使用 Kiri 管理的新临时容器，优先复用已有镜像。此次测试没有在用户原有实例或数据卷中建表。
- 系统测试覆盖 Windows amd64、Linux amd64。Windows 主机使用 Go 1.26.9、Node 24.18.0、Dragonwell 21.0.11。Linux 端到端基线使用 Kiri 中独立的 Temurin 21.0.13.1 低权限进程，限制 2 个 CPU、1,500 MiB 内存。后续全量竞态回归使用 5 个 CPU、7 GiB 内存。
- Linux 额外使用 `LC_ALL=C` 启动，验证 H2 和 SQLite 中文文件名的创建、原文件只读重开及写入拦截。JVM 的原生路径编码和文本编码不同，Agent 会为需要的子进程选择 UTF-8 语言环境。
- 另用工具链默认版本 Temurin 25.0.5.1 验证 Linux Agent。PostgreSQL 42.7.15、Doris FE 9.7.0、StarRocks 1.1.2、TiDB 9.7.0、openGauss 7.0.0-og 的 A、B、PG 模式和两版 Hive 均通过基础与原生专项。H2 和 SQLite 通过工作进程及文件库测试。

## 真库测试

加入列精度字段后，Windows 端重新核对 40 个驱动选项。openGauss 和 GaussDB 各有 2 个驱动，每个驱动分别连接 A、B、PG 数据库，其余选项各测一种部署，共 48 组。每组都运行通用和原生专项，共 96 项。另有 12 项 Gauss 类型专项和 2 项从前端生成 SQL 的 Hive 临时集成测试，合计 110 项通过。此统计只包含有对应服务端的测试。

[端到端夹具](../../internal/studio/database_server_test.go) 在临时目录中启动控制端和 HTTPS Agent，走真实的 WebSocket 认证、驱动下载、连接测试和 JDBC 会话。每次测试创建随机表，检验对象搜索、列、DDL、批量写入、3 页查询、CSV 和 JSON 导出、预览、反向映射和分批导入，最终回读 15 行后删除测试表。事务型引擎另外测试回滚。外键断言检查本地列、引用表、目标列和级联删除规则。新增断言按下表及专项记录注明。

| 引擎与受测服务 | 已连接的驱动版本 | DDL 和专项覆盖 |
| --- | --- | --- |
| MySQL 8.4.13 | 9.7.0、8.4.0、26.10.0 | 原生 DDL，绑定测试 CA 并验证数据库 TLS，外键、无符号大整数 |
| MariaDB 11.4.14 | 3.5.11、4.0.0 | 原生 DDL，外键、无符号大整数 |
| PostgreSQL 16.16 和 17.12 | 42.7.15、42.5.7 | 两版均通过 Agent 通用和原生专项，16.16 另测数据库 TLS，17.12 另测独立工作进程和分网桌面。表按系统目录重建，视图和物化视图提取服务端定义 |
| Apache HiveServer2 4.0.1 | 4.2.1、4.1.0 | 二进制协议，明文和 TLS，ORC 分区、复杂类型、表与视图原生 DDL，直接批写 |
| InterSystems IRIS Community 2026.3.0.212 | 3.11.1、3.11.0 | 明文和 TLS，命名空间、复合索引、表定义重建和原生视图回放 |
| H2 | 2.5.252、2.4.240、2.3.232 | 原生 DDL，文件库和内存库，事务中回退为重建定义 |
| SQLite | 3.55.0.0、3.53.4.0 | 原生 DDL，文件库和内存库，ROWID、复合外键和生成列 |
| Oracle AI Database 26ai Free 23.26.4.0.0 | 23.26.4.0.0、21.24.0.0 | 原生 DDL，外键，首选驱动执行建表向导输出 |
| IBM Db2 Community 12.1.5.0 | 12.1.5.0、11.5.9.0 | SYSCAT 重建表 DDL，校验重建后的起始值、步长、生成列及外键，原生视图 |
| SQL Server 2025 17.00.5075 | 13.6.3.jre11、12.10.2.jre11 | sys 目录重建表 DDL，校验 IDENTITY、NVARCHAR(MAX)、计算列及筛选索引，原生视图 |
| Apache Doris 4.1.3 | FE 9.7.0、8.4.0 和 Arrow Flight SQL 20.0.0、18.3.0 | 两种协议读取原生表及视图定义，支持分桶、键模型，验证生成列读取 |
| StarRocks 4.2.1 | 1.1.2、1.1.1 | 原生 `jdbc:starrocks`，原生表和视图定义、生成列和自增属性 |
| openGauss 7.0.0-RC3.B025 | 7.0.0-og、6.0.6-og | 原生 `org.opengauss.Driver`，分别实测 A、B、PG 三种兼容模式，原生表和视图定义、生成列和外键 |
| 华为 GaussDB 集中式开发者版，内核 507.0.T1，构建 c522022b | 506.0.0.b058、506.0.0.b058-jdk7 | 原生 `com.huawei.gaussdb.jdbc.Driver`，A、B、PG 三种模式，数据库 TLS、范围分区、原生表和视图定义 |
| 达梦 DM8，构建 03134284604-20260707-335949-20228 | 8.1.3.140、8.1.3.62 | 默认和 Oracle 兼容模式，原生表和视图定义、外键、匿名块、两种执行计划、日期和大对象读写 |
| ClickHouse 25.8.33.6 | 0.11.3、0.9.9 | HTTP JDBC，MergeTree 表原生 DDL，按批直接写入 |
| OceanBase CE 4.4.2.1 | 2.4.19、2.4.17 | MySQL 租户，原生 DDL、外键，用原生列定义补齐 JDBC 遗漏的 UNSIGNED |
| TiDB 8.5.3 | 9.7.0、8.4.0 | MySQL Connector/J 兼容协议，原生 DDL、外键、无符号大整数，测试实例使用单机存储 |

### 尚无真库的引擎

人大金仓 KingbaseES、南大通用 GBase 8s、神舟通用 Oscar、海量数据 Vastbase 缺少可用的厂商授权实例或可核实的测试介质。本轮无法确认这四个引擎的服务端认证、TLS、元数据、SQL、DDL、导入导出及不同版本兼容性。GBase 仅配置了 8s 产品线，OceanBase 尚未验证 Oracle 租户，GaussDB 与 openGauss 分别统计。详见[厂商镜像核验记录](drivers.md#厂商镜像核验范围)。

[厂商专项测试](../../internal/studio/database_vendor_test.go)已分别定义这四种引擎的语句、元数据和 DDL 检查。在缺少对应实例时明确跳过。另有 [H2 目录模拟测试](../../internal/dbworker/catalog_definition_test.go)检查金仓、GBase 8s 和神通的视图定义读取、模式隔离和异常处理。

## 专项验证

**原生 SQL 与兼容模式**

- [Gauss 类型与导入](../../internal/studio/database_gaussdb_types_test.go) 覆盖两个产品的 12 组组合。核对闰日、时间偏移、A 模式日期、BIT 前导零、VARBIT、布尔、JSON 和 JSONB。每组 4 行样本分别通过 CSV 和 JSON 回灌，共回读 12 行，并检查旧值冲突。文件预览后的位串长度及秒精度溢出会触发整批回滚。华为 GaussDB B 模式的 JDBC 查询结果可能漏报自增属性，编辑和导入按表结构核对。`GENERATED ALWAYS` 的标识列禁止手填，`BY DEFAULT` 的标识列保留手填能力。
- Hive 的两版驱动各执行了 23 条由前端生成的 SQL。覆盖 11 个模板、14 种列类型、ORC、PARQUET 和 TEXTFILE 分区表、加列与浏览。两版均能读回 `DECIMAL(18,2)` 的精度和小数位数。
- [达梦 DM8](../../internal/studio/database_vendor_test.go) 在账号与当前模式不同的条件下验证原生 `DBMS_METADATA`、`LEVEL`、`DECODE`、`NVL`、`MERGE` 和带分号的匿名块。普通 `EXPLAIN` 读取驱动返回的多行文本，结构化 `EXPLAIN [AS 名称] FOR` 在可写连接返回计划表记录。两种模式分别执行向导生成的 16 种列类型、建表、自增列、加列、两类索引、改列名和 4 个专用模板。另测小写带引号的表名、默认值插入、CLOB 和 BLOB 并发编辑。默认模式的 DATE 按日期回读，Oracle 兼容模式保留时分秒。
- 两版达梦驱动通过 `TIMESTAMP(9) WITH TIME ZONE`、`DATETIME(9)` 和 `TIME(6) WITH TIME ZONE` 参数化读写，保留 `+05:45` 偏移。导入 CSV 时，第 9 行超过时间列精度会定位行列并回滚之前的批次。另测显式事务下的 `INSERT → ALTER TABLE → ROLLBACK`，`DDL_AUTO_COMMIT=0` 时新增列回滚，`DDL_AUTO_COMMIT=1` 时新增列保留。两种配置均保留 DDL 前插入的记录。
- [华为 GaussDB](../../internal/studio/database_vendor_test.go) 两种驱动构建分别验证 A、B、PG 模式的 `MERGE`、分区表、原生表和视图定义。A 模式验证层次查询，B 模式验证反引号、`IFNULL`、`GROUP_CONCAT` 和 `ON DUPLICATE KEY UPDATE`，PG 模式验证数组和美元引号。实测开发者版不支持列存表，B 模式不接受 `SHOW CREATE TABLE` 和 `DATETIME`，向导及模板已改用可用语法。三种模式分别通过 29、32、29 项前端生成的 SQL 检查。
- [Doris](../../internal/studio/database_native_test.go) 的两版 FE 和两版 Flight SQL 均执行明细、聚合及唯一键模型，验证范围分区、追加分区、分桶、倒排索引、`SET_VAR`、CTE、`QUALIFY`、`LATERAL VIEW` 和 `EXPLAIN VERBOSE`。同步物化视图等待 ROLLUP 完成，异步视图按 `mv_infos` 识别类型，手动刷新后比对聚合值和服务端定义。只读会话允许查看作业和 DDL，拒绝执行变更。
- Flight SQL 20.0.0 在 JDK 25 上首次执行 `USE` 时曾因缓冲区分配失败中断。[调整独立 JDBC 进程的 Netty 参数](jdbc-worker.md#opengaussdorisstarrocks-和-tidb)后，Linux JDK 17、21、25 上的 18.3.0 和 20.0.0 全部通过 `TestDatabaseDorisNative` 和 `TestDatabaseServer`。驱动下载探针增加了对真实 Arrow 缓冲区的分配和释放检查。
- 在独立容器中复现 Doris 一体化镜像的地址问题。FE 和 BE 都公告 `127.0.0.1` 时，Agent 可以连接入口，但首次执行 `USE` 时驱动尝试连接 Agent 本机的 8070 端口。新版保留驱动原始错误并提示核对公告地址。改为独立 FE 和 BE，分别公告数据库专网的 8070 和 8071 端口后，两版 Flight 和两版 FE 驱动的通用、原生测试均通过。桌面通过 Flight 查看到了 `DUPLICATE KEY`、分桶和属性原文。
- [StarRocks 与 TiDB](../../internal/studio/database_compatible_test.go) 分别实测。StarRocks 验证主键更新、数组、`UNNEST`、分区和手动刷新物化视图，解决普通视图定义丢失物化视图刷新策略的问题。TiDB 校验 `AUTO_RANDOM`、`CLUSTERED`、优化器提示、Region、`ADMIN CHECK`、`ADMIN CHECKSUM` 和事务隔离，重放带 `/*T!…*/` 的定义后核对分配方式。
- [openGauss](../../internal/studio/database_compatible_test.go) 的六种驱动和模式组合都执行了列存压缩、按分区查询、`pg_get_tabledef`、`MERGE` 和冲突更新。A 模式增加 `NVL`、`DECODE`、`LISTAGG`、函数和匿名块。PG 模式增加 JSONB、数组、嵌套注释。B 模式增加反引号中的分号、`IFNULL`、`GROUP_CONCAT`、`SHOW CREATE TABLE`、`VALUES(v)`、自增列和多列外键。区分 `DATETIME` 和带时区的 `TIMESTAMP`。
- [PostgreSQL](../../internal/studio/database_postgres_test.go) 实测 `pg_stat_ssl`、只读事务、搜索路径、美元引号代码块、JSONB、UUID、数组、BYTEA、GIN、时区、超大数与 `UPDATE RETURNING`。[工作进程专项](../../internal/dbworker/postgres_test.go)另测目录重建和脚本回放、分区、物化视图、跨模式复合外键、取消和取数上限。首次读取 125 行时，两版驱动均只在服务端生成了 50,000 行中的 128 行。
- [PostgreSQL 表浏览](../../internal/dbworker/java/PostgresBrowse.java)在 16.16 的 TLS 连接和 17.12 的分网连接各测两版驱动。覆盖复合主键顺序、超过 2⁵³ 的整数、翻页期间在前页插入记录或删除原锚点、更换主键、继承表和无主键表的预览。带 JSONB 的 `?` 条件及排序同值时的翻页通过。按传输体积提前结束的页面返回 43 行，下一页从第 44 行开始。
- 另测前 16 行很短、之后每行突然增加到 384 KiB 的数据，复现了驱动自适应批次过大导致的断连。首次和后续 JDBC 取数批次上限降至 16 行，表浏览、显式事务和截断标记均通过。大字段仍受驱动和传输预算限制。
- [Hive](../../internal/studio/database_hive_test.go) 实测 `DESCRIBE FORMATTED`、`SHOW PARTITIONS`、`ADD COLUMNS`、`LATERAL VIEW explode`、数组与 map、执行计划、2,001 行游标及带二进制、高精度小数的写入。两版均拒绝未知 CA 和同一 CA 签发的错误主机名，包括回环连接。另在 Linux JDK 17 上使用 4.1.0、JDK 21 上使用 4.1.0 和 4.2.1，分别完成基础和专项回归。另有[独立 TLS 测试](../../internal/dbworker/hive_tls_test.go)。
- [IRIS](../../internal/studio/database_iris_test.go) 实测 `TOP`、`%ID`、`%STARTSWITH`、`$PIECE`、`$LENGTH`、`INSERT OR UPDATE` 和 XML 计划。重放表和视图，核对包含单引号的默认值和 `CURRENT_DATE`。两版均在 JDK 17 和 21 上验证了 TLS 成功连接、拒绝未知 CA 和错误主机名。旧驱动 3.10.5 未通过错误主机名检查，已排除。
- [企业数据库](../../internal/studio/database_enterprise_test.go) 覆盖 Oracle PL/SQL、层次查询、`DBMS_XPLAN`，Db2 SQL PL、`FINAL TABLE`、`WITH UR`，SQL Server T-SQL、`MERGE OUTPUT` 和 `SHOWPLAN_XML`。自动提交和显式事务均验证执行计划前后的旧游标。Db2 分别验证缺少计划表和已有计划表的情况。SQL Server 带参数计划按类型声明估算，不应用实际参数值。
- [其他方言](../../internal/studio/database_dialects_test.go) 覆盖 MySQL `JSON_TABLE`、生成列及存储过程，MariaDB 历史表、序列及 `INSERT RETURNING`，OceanBase SCN 和分区，ClickHouse `ReplacingMergeTree`、`FINAL PREWHERE` 与 UInt64 上界，SQLite 触发器和 UPSERT，H2 `MERGE KEY` 及 JSON。

只读会话还覆盖了 Doris 两种协议及 StarRocks 的 `ADMIN SHOW REPLICA STATUS` 和 `ADMIN SHOW REPLICA DISTRIBUTION`，TiDB 的 `ADMIN SHOW DDL`、`ADMIN SHOW DDL JOBS`，MySQL 的 `SHOW CREATE PROCEDURE`，MariaDB 和 TiDB 的 `SHOW CREATE SEQUENCE`。核对过未授权的变更语句仍被拒绝。

**数据和驱动差异**

- [原生方言测试](../../internal/dbworker/dialect_test.go) 覆盖 Doris、StarRocks、openGauss 的 8 个驱动选项，共 12 个驱动与模式组合，检查表和视图定义、执行计划、数据类型、超大整数和小数。各默认协议验证了 2,187 行的多页读取。Doris Flight SQL 导入采用受限 INSERT 模板，FE 驱动使用 JDBC 参数绑定。
- MySQL、MariaDB、TiDB、OceanBase 的 9 个驱动组合经 Agent 导入含 `9223372036854775810`、`12345678901234567890.1234567891`、中文、单引号、CRLF、微秒日期时间和二进制的 JSON 文件，回读逐项比对。带原值的更新只命中 1 行，再提交旧版本命中 0 行。
- [类型测试](../../internal/dbworker/typed_edit_test.go) 覆盖 H2 的 JSON 对象、SQLite 存储类型、openGauss 的 JSONB、BYTEA 和时区。SQLite 使用自身的类型亲和性，超高精度小数请按业务需要采用文本存储。
- [结构变更向导](../../frontend/test/database-alter.test.mjs) 检查类型、约束、引用规则、索引列顺序、版本判断以及只读和元数据不全时的拦截。H2 2.3.232 和 SQLite 附加库实测新增列、创建复合唯一索引和重命名字段。Doris 和 StarRocks 实测新增可空的 `memo` 列。
- PostgreSQL、MySQL、MariaDB 和 H2 实测修改字段长度、空值约束、字段及表注释、删除字段和重命名表。SQL Server 在 `tempdb` 事务中验证表与字段重命名、`NVARCHAR` 长度和 `MS_Description` 扩展属性，回滚后核对测试对象已移除。
- [视图模板](../../frontend/test/database-view-ddl.test.mjs) 检查各方言的标识符、占位字段和注释转义。在 PostgreSQL、MySQL、MariaDB、SQL Server、H2 和 SQLite 实际建视图并核对零行结果，另在 PostgreSQL 和 H2 回读原生注释。
- [表操作](../../frontend/test/database-table-actions.test.mjs) 与[工作区测试](../../frontend/test/database-workspace.test.mjs) 校验确认文本、只读限制、会话切换、未应用的筛选条件和游标释放。在 PostgreSQL、MySQL、MariaDB、SQL Server 和 SQLite 实测带数据和空表两种复制方式，只清空和删除副本并核对源表。SQLite 用 `DELETE FROM` 清空数据。
- [JDBC 集成测试](../../internal/dbworker/session_test.go) 在 H2 写入三条各 31 万汉字的列注释，确认超限时省略注释并保留主键、自增、非空约束和默认值。工作区测试覆盖刷新后重读列定义、字段不匹配及读取失败后重试。
- 驱动不支持外键读取时仍能查看表列与索引。SQL Server 和 Db2 生成参考定义，数据库特有属性请回到服务端核对。Doris、StarRocks、ClickHouse 和 Hive 不提供工作台通用事务回滚，界面禁用相应操作。

**故障和生命周期**

- [控制端集成测试](../../internal/studio/database_test.go) 检查旧版和未启用的 Agent、节点身份或连接目标变更后的密码失效、活动连接保护、消息尺寸、连接配额、会话并行和断线后旧事务失效。不会将 SQL 投递为持久化构建命令。
- 重复主键第 3 行失败、主动停止、预览之后第 10 行出现截断 JSON 或非法 UTF-8 均触发独立事务回滚。加入已有事务时不会自动提交。导出中止或字段截断保留原目标文件，临时文件被清理。
- 长查询设置 100 毫秒截止时间后立即回滚，连续验证 3 次。限制为 1 个会话、1 分钟空闲时，实测约 75 秒释放未提交事务，随后连续 3 次重连可用。检查周期为 15 秒。只读模式下打开缺失的 H2、SQLite 文件会报错，不会创建文件。
- [部署测试](../../internal/studio/agent_deploy_test.go) 通过测试 SFTP 服务接收配置并启动真实 Agent，核对 Shell 和数据库开关相互独立、目标列表与会话限制生效。

**桌面和交互**

- Windows 的 Wails 隔离测试窗口使用实际编译的前端、桌面服务、受信任的临时 HTTPS Agent 和 H2。核对连接测试、保存并连接、25,000 行查询、第二页从 201 开始、切到主机监控后返回同页、列导航、第二条连接、样例订单表及 DDL 和索引。
- Ubuntu 24.04 的 Wails 生产构建在 Xvfb、GTK 4.14.5、WebKitGTK 2.52.6 中运行。验证 H2 与 SQLite 同时连接、翻页、切换主机监控后保留第 2 页、搜索并定位第 12 列、复制列名后粘贴到新查询、补全带模式的表名、格式化、索引和原生 DDL。事务内将首行金额从 166.50 修改为 211.75，回滚并刷新后恢复为 166.50。
- 在 H2 结果第 2 页选择全量导出，从桌面文件选择器读取 CSV，将 12 列按名称映射至 SQLite 表并以每批 200 行导入。两端按主键排序导出的 1,250 行中文订单逐字节一致，各 165,151 字节。重启应用后回读 SQLite，行数和最大主键均为 1,250，数量合计 3,750。
- [冷启动重连](../../internal/studio/database_test.go)复现首次读取连接配置与 Agent 自动重连争用本地 SQLite 连接的问题。迁移提交后先加载应用表的元数据，避免在事务内等待 GoFrame 缓存锁。[升级回归](../../internal/studio/store_test.go)额外覆盖旧库中大写表名及含空格的外部备份表。Windows 和 Ubuntu 各连续通过 25 轮。
- 分网测试使用两个无外网路由的 Kiri 内部网络。桌面只接入控制网，数据库只接入数据库网，Agent 同时接入两网。桌面到 9 个数据库端口全部不可达，Agent 到相同端口均可达。桌面同时打开 PostgreSQL、openGauss B、TiDB、StarRocks、Hive、Doris FE、Doris Flight 和 IRIS 共 8 个会话。PostgreSQL 和 openGauss 的 `inet_client_addr()` 均返回 Agent 的数据库网地址。
- Ubuntu 桌面双击 PostgreSQL 的 36,000 行订单表，修复前自动提交查询在接收 32,000,662 字节后断开，报 `08S01`。修复后首屏显示 200 行，面板计时 26 ms。另一个连接插入 0 号订单并修改 201 号订单后，第二页从 201 开始，显示修改后的内容。翻页间用 `pg_stat_activity` 确认连接空闲且没有活动事务。筛选 500 行倒序显示 3 页，末页 100 行。35,901 行视图在预览提示后开启事务并刷新，可继续浏览第二页，回滚后事务释放。
- [连接栏测试](../../frontend/test/database-session-tabs.test.mjs)覆盖标签溢出、查找和键盘切换。另在上述 8 个会话中实测滚轮横向滚动、输入 `pg` 后回车切到被遮住的 PostgreSQL 标签、切回 TiDB 后保留事务标记和查询结果。关闭测试 Agent 后 8 个会话均标为已断开，SQL 草稿保留。重启 Agent 后重连 TiDB，原查询可再次执行。
- 桌面实测 JSONB、含分号的反引号列别名、`TIDB_IS_DDL_OWNER()`、`ARRAY_SUM`、Hive 数组与映射、IRIS 的 `%UPPER`、`$PIECE` 和 `$LENGTH`。Doris 两种协议的 `QUALIFY` 窗口查询均返回最高值 320。另在 Agent 容器中按 16 个驱动选项和 openGauss 三种模式执行 20 组通用及原生测试，共 40 项通过。IRIS 临时账号初次缺少 DDL 权限，补齐建表、改表、删表及创建和删除视图权限后两版均通过。
- Vue / CodeMirror 的交互测试使用模拟 Wails 通信，覆盖跨库补全、别名与 JOIN、片段跳位、选区执行、脚本、格式化、打开与另存、收藏、历史上下文、导入停止和切页状态。复杂嵌套子查询及 CTE 的局部列推断有局限。每次补全最多自动读取 4 张表的结构、发起 3 次远程表查找。
- [标识符清理](../../frontend/test/database-sql-cleanup.test.mjs)和[行注释清理](../../frontend/test/database-line-comments.test.mjs)覆盖方言引号、字符串、注释、指令、多选区和分屏撤销。Chrome 交互回归验证空编辑器快捷键、查找与切换标签、脚本库编辑、只读 DDL 及两个清理按钮，检查清理操作没有触发 SQL 执行。
- [网格测试](../../frontend/test/database-grid.test.mjs) 使用 4,096 列布局和 1,000,000 个逻辑行的窗口计算，检查滚动区、固定列、隐藏列、匹配、精度和复制。该测试验证渲染范围算法，不会在页面内实际载入一百万行。

## 吞吐样例

在同机回环 WSS 链路上用 H2 2.5.252 导出 50,000 行、4,188,911 字节的 CSV，以每批 200 行导入独立事务。提交后再次查询，检查行数、最小主键 1、最大主键 50,000 和文本总长度 3,600,000。下表记录各一次完整运行。计时排除驱动下载、JVM 启动和首次编译，包含本地文件读写与 Agent 转发。

| 测试环境 | 全量导出 | 事务导入 |
| --- | ---: | ---: |
| Windows amd64 | 428 ms | 845 ms |
| Linux amd64 容器，JDK 21 | 233 ms | 555 ms |
| Linux amd64 容器，JDK 25 | 298 ms | 676 ms |

另以 PostgreSQL 16.16 测试 36,000 行、37,284,910 字节的 CSV，超过 pgJDBC 自动提交普通查询配置的 32,000,000 字节结果预算。42.7.15 和 42.5.7 从自动提交连接导出分别用时 1,532 ms 和 1,338 ms，在显式只读事务中分别用时 1,421 ms 和 1,292 ms。导出、取消和 SQL 错误后验证原有游标、目标文件和连接事务状态。

结果反映该样例的本机链路，无法预测公网、生产库、大字段和高并发的吞吐。驱动缓冲、资源估算和适用边界见[大结果集](jdbc-worker.md#大结果集)。

## 构建与复测

Windows 全量 Go 测试和 `go vet` 通过。前端 111 项测试、`vue-tsc` 和 Vite 生产构建通过。Linux amd64 在 Kiri 的 Go 1.26.9、Temurin 21 容器中执行 `go test -mod=readonly -race -tags purego ./...`，并另外启用真实 Agent 的生命周期、文件库和空闲回收测试。Ubuntu 24.04 使用 Node.js 24、Wails 3.1.0 和 CGO 编译桌面生产包，另跑全量 Go 测试。Windows 和 Linux amd64 桌面包均逐字节核对嵌入的工作台资源、两份 Linux Agent 和版本文件。独立 Agent 在 Windows、Linux、macOS 各通过 amd64 和 arm64 构建，依赖检查未引入桌面或 Wails 包。在 Windows amd64 与 Linux amd64 执行了版本检查。

Linux 桌面交互测试使用无宿主挂载、无公网路由的临时容器和普通用户。容器内不能再创建 WebKit 需要的用户命名空间，仅对该隔离测试进程关闭 WebKit 内层沙箱。应用代码和发布设置未改变。该环境未覆盖普通 Linux 桌面的系统总线、休眠唤醒及默认 WebKit 沙箱启动，也未做 macOS 原生桌面交互测试。

在仓库根目录使用 PowerShell，先构建前端供 Go 嵌入。前端测试需要支持内置 SQLite 和 TypeScript 类型擦除的 Node.js，本次使用 Node.js 24。

```powershell
Push-Location frontend
try {
    npm ci
    npm test
    npm run build
} finally {
    Pop-Location
}
go vet ./...
go test -count=1 ./...
```

以下测试需 JDK 17+ 和驱动下载网络或已校验的驱动缓存。它们会在临时目录启动测试 Agent，验证 H2、SQLite 及空闲回收。空闲回收测试按实际时间等待约 75 秒。

```powershell
$env:BUILD_STUDIO_DATABASE_E2E = '1'
$env:BUILD_STUDIO_DATABASE_IDLE = '1'
try {
    go test -v -count=1 -timeout 8m -run '^TestDatabase' ./internal/studio
} finally {
    Remove-Item Env:BUILD_STUDIO_DATABASE_E2E
    Remove-Item Env:BUILD_STUDIO_DATABASE_IDLE
}
```

重复测试时可将 `BUILD_STUDIO_DATABASE_TEST_CACHE` 指向包含所需 `<sha256>.jar` 文件的目录。测试只复制符合该命名规则的普通文件，忽略本地驱动清单和其他文件。Agent 会校验长度和摘要，缺少依赖时仍需下载。本轮 Hive 的一次额外下载出现仓库限流，随后以锁定的 JAR 复测。

完整驱动探针使用 `BUILD_STUDIO_TEST_JDBC`，确认有权使用 IRIS 驱动后另开启 `BUILD_STUDIO_TEST_IRIS_JDBC`。网络数据库的端到端测试使用 `BUILD_STUDIO_DATABASE_TEST`，配置样例见[驱动验证方法](drivers.md#验证方法)。设置单个实例和对应驱动 ID 后运行 `go test -count=1 -timeout 8m -v -run '^TestDatabase(Server|.*Native|OpenGaussTypes|GaussDBTypes)$' ./internal/studio`。核对基础用例和目标引擎的专项均为 `PASS`，其他引擎会跳过。`Probe` 只执行探测语句，不能据此判断全套测试通过。

另可用 [DBWORKER_DIALECT_TEST 和 DBWORKER_POSTGRES_TEST](jdbc-worker.md#验证) 测试独立工作进程。[厂商专项夹具](../../internal/studio/database_vendor_test.go)随实例配置选择运行。真实实例测试会创建表、视图或模式并写入数据，只能指定有授权的可丢弃测试库。不要把连接凭据保存在仓库里。

# Agent 数据库验证记录

2026-12-20 · 分支 `codex/agent-database` · 基线 `v1.0.15`

## 覆盖结论

- 19 个引擎、41 个内置 JDBC 选项完成真实下载、长度和 SHA-256 校验、独立 JVM 类加载及 JDBC URL 解析。网络驱动还检查了能否向测试指定的回环端口发起连接。
- 其中 13 个引擎、30 个驱动选项连接了对应的真实数据库。其余 6 个引擎、11 个选项只有驱动级验证。完整版本和来源见[驱动清单](internal/dbdrivers/README.md)。
- 桌面测试使用独立数据目录、临时证书、测试 Agent 和自建样例。网络数据库使用 Kiri 管理的新临时容器，优先复用已有镜像。此次测试没有在用户原有实例或数据卷中建表。
- 系统测试覆盖 Windows amd64、Linux amd64。Windows 主机使用 Go 1.26.9、Node 24.18.0、Dragonwell 21.0.11。Linux 端到端基线使用 Kiri 中独立的 Temurin 21.0.13.1 低权限进程，限制 2 个 CPU、1,500 MiB 内存。

## 真库测试

[端到端夹具](internal/studio/database_server_test.go) 在临时目录中启动控制端和 HTTPS Agent，走真实的 WebSocket 认证、驱动下载、连接测试和 JDBC 会话。每次测试创建随机表，检验对象搜索、列、DDL、批量写入、3 页查询、CSV 和 JSON 导出、预览、反向映射和分批导入，最终回读 15 行后删除测试表。事务型引擎另外测试回滚。外键断言检查本地列、引用表、目标列和级联删除规则。新增断言按下表及专项记录注明。

| 引擎与受测服务 | 已连接的驱动版本 | DDL 和专项覆盖 |
| --- | --- | --- |
| MySQL 8.4.13 | 9.7.0、8.4.0、26.10.0 | 原生 DDL，绑定测试 CA 并验证数据库 TLS，外键、无符号大整数 |
| MariaDB 11.4.14 | 3.5.11、4.0.0 | 原生 DDL，外键、无符号大整数 |
| H2 | 2.5.252、2.4.240、2.3.232 | 原生 DDL，文件库和内存库，事务中回退为重建定义 |
| SQLite | 3.55.0.0、3.53.4.0 | 原生 DDL，文件库和内存库，ROWID、复合外键和生成列 |
| Oracle AI Database 26ai Free 23.26.4.0.0 | 23.26.4.0.0、21.24.0.0 | 原生 DDL，外键，首选驱动执行建表向导输出 |
| IBM Db2 Community 12.1.5.0 | 12.1.5.0、11.5.9.0 | 元数据重建 DDL，外键，首选驱动执行建表向导输出 |
| SQL Server 2025 17.00.5075 | 13.6.3.jre11、12.10.2.jre11 | 元数据重建 DDL，外键，首选驱动执行建表向导输出 |
| Apache Doris 4.1.3 | FE 9.7.0、8.4.0 和 Arrow Flight SQL 20.0.0、18.3.0 | 两种协议读取原生表及视图定义，支持分桶、键模型，验证生成列读取 |
| StarRocks 4.2.1 | 1.1.2、1.1.1 | 原生 `jdbc:starrocks`，原生表和视图定义、生成列和自增属性 |
| openGauss 7.0.0-RC3.B025 | 7.0.0-og、6.0.6-og | 原生 `org.opengauss.Driver`，原生表和视图定义，生成列、外键和精度 |
| ClickHouse 25.8.33.6 | 0.11.3、0.9.9 | HTTP JDBC，MergeTree 表原生 DDL，按批直接写入 |
| OceanBase CE 4.4.2.1 | 2.4.19、2.4.17 | MySQL 租户，原生 DDL、外键，用原生列定义补齐 JDBC 遗漏的 UNSIGNED |
| TiDB 8.5.3 | 9.7.0、8.4.0 | MySQL Connector/J 兼容协议，原生 DDL、外键、无符号大整数，测试实例使用单机存储 |

### 尚无真库的引擎

达梦 DM、人大金仓 KingbaseES、南大通用 GBase 8s、神舟通用 Oscar、海量 Vastbase 和华为 GaussDB 缺少可用的厂商授权实例或可核实的测试介质。本轮无法确认这些引擎的服务端认证、TLS、元数据、SQL、DDL、导入导出及不同版本兼容性。GBase 仅配置了 8s 产品线，OceanBase 尚未验证 Oracle 租户，GaussDB 与 openGauss 分别统计。详见[厂商镜像核验记录](internal/dbdrivers/README.md#厂商镜像核验范围)。

## 专项验证

**数据和驱动差异**

- [原生方言测试](internal/dbworker/dialect_test.go) 覆盖 Doris、StarRocks、openGauss 共 8 个驱动组合，检查表和视图定义、执行计划、数据类型、超大整数和小数。各默认协议验证了 2,187 行的多页读取。Doris Flight SQL 导入采用受限 INSERT 模板，FE 驱动使用 JDBC 参数绑定。
- MySQL、MariaDB、TiDB、OceanBase 的 9 个驱动组合经 Agent 导入含 `9223372036854775810`、`12345678901234567890.1234567891`、中文、单引号、CRLF、微秒日期时间和二进制的 JSON 文件，回读逐项比对。带原值的更新只命中 1 行，再提交旧版本命中 0 行。
- [类型测试](internal/dbworker/typed_edit_test.go) 覆盖 H2 的 JSON 对象、SQLite 存储类型、openGauss 的 JSONB、BYTEA 和时区。SQLite 使用自身的类型亲和性，超高精度小数请按业务需要采用文本存储。
- [结构变更向导](frontend/test/database-alter.test.mjs) 检查类型、约束、引用规则、索引列顺序、版本判断以及只读和元数据不全时的拦截。H2 2.3.232 和 SQLite 附加库实测新增列、创建复合唯一索引和重命名字段。Doris 和 StarRocks 实测新增可空的 `memo` 列。
- 驱动不支持外键读取时仍能查看表列与索引。SQL Server 和 Db2 生成参考定义，数据库特有属性请回到服务端核对。Doris、StarRocks 和 ClickHouse 未测试通用事务回滚，界面禁用相应操作。

**故障和生命周期**

- [控制端集成测试](internal/studio/database_test.go) 检查旧版和未启用的 Agent、节点身份或连接目标变更后的密码失效、活动连接保护、消息尺寸、连接配额、会话并行和断线后旧事务失效。不会将 SQL 投递为持久化构建命令。
- 重复主键第 3 行失败、主动停止、预览之后第 10 行出现截断 JSON 或非法 UTF-8 均触发独立事务回滚。加入已有事务时不会自动提交。导出中止或字段截断保留原目标文件，临时文件被清理。
- 长查询设置 100 毫秒截止时间后立即回滚，连续验证 3 次。限制为 1 个会话、1 分钟空闲时，实测约 75 秒释放未提交事务，随后连续 3 次重连可用。检查周期为 15 秒。只读模式下打开缺失的 H2、SQLite 文件会报错，不会创建文件。
- [部署测试](internal/studio/agent_deploy_test.go) 通过测试 SFTP 服务接收配置并启动真实 Agent，核对 Shell 和数据库开关相互独立、目标列表与会话限制生效。

**桌面和交互**

- Windows 的 Wails 隔离测试窗口使用实际编译的前端、桌面服务、受信任的临时 HTTPS Agent 和 H2。核对连接测试、保存并连接、25,000 行查询、第二页从 201 开始、切到主机监控后返回同页、列导航、第二条连接、样例订单表及 DDL 和索引。
- Vue / CodeMirror 的交互测试使用模拟 Wails 通信，覆盖跨库补全、别名与 JOIN、片段跳位、选区执行、脚本、格式化、打开与另存、收藏、历史上下文、导入停止和切页状态。复杂嵌套子查询及 CTE 的局部列推断有局限。每次补全最多自动读取 4 张表的结构、发起 3 次远程表查找。
- [网格测试](frontend/test/database-grid.test.mjs) 使用 4,096 列布局和 1,000,000 个逻辑行的窗口计算，检查滚动区、固定列、隐藏列、匹配、精度和复制。该测试验证渲染范围算法，不会在页面内实际载入一百万行。

## 吞吐样例

在同机回环 WSS 链路上用 H2 2.5.252 导出 50,000 行、4,188,911 字节的 CSV，以每批 200 行导入独立事务。提交后再次查询，检查行数、最小主键 1、最大主键 50,000 和文本总长度 3,600,000。下表记录各一次完整运行。计时排除驱动下载、JVM 启动和首次编译，包含本地文件读写与 Agent 转发。

| 测试环境 | 全量导出 | 事务导入 |
| --- | ---: | ---: |
| Windows amd64 | 428 ms | 845 ms |
| Linux amd64 容器 | 233 ms | 555 ms |

结果反映该样例的本机链路，无法预测公网、生产库、大字段和高并发的吞吐。驱动缓冲、资源估算和适用边界见[大结果集](internal/dbworker/README.md#大结果集)。

## 构建与复测

Windows 全量 Go 测试和 `go vet` 通过。前端 70 项测试、`vue-tsc` 和 Vite 生产构建通过。Linux amd64 开发环境另执行过带竞争检测的 Go 测试。Windows amd64 桌面构建已逐字节核对嵌入的前端工作台资源、两份 Linux Agent 和版本文件。独立 Agent 在 Windows、Linux、macOS 各通过 amd64 和 arm64 构建，依赖检查未引入桌面或 Wails 包。在 Windows amd64 与 Linux amd64 执行了版本检查。本轮未做 Linux 或 macOS 原生桌面交互测试。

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

以下测试需 JDK 17+ 和驱动下载网络。它们会在临时目录启动测试 Agent，验证 H2、SQLite 及空闲回收。空闲回收测试按实际时间等待约 75 秒。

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

完整驱动探针使用 `BUILD_STUDIO_TEST_JDBC`，网络数据库的端到端测试使用 `BUILD_STUDIO_DATABASE_TEST`，配置样例见[驱动验证方法](internal/dbdrivers/README.md#验证方法)。原生方言测试使用 [DBWORKER_DIALECT_TEST](internal/dbworker/README.md#验证)。后两项会创建表并写入数据，只能指定可丢弃的测试实例。不要把连接凭据保存在仓库里。

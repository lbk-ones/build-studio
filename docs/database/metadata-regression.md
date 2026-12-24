# 对象浏览器回归记录

## 改造前基线

2026-12-24，Windows，提交 `8a86067`，工作区干净。Go 1.26.0，JDK 21，Node 22.22.3。以下记录取自改动前的代码和测试。

1. 连接表单经 `api.ts` 调用 `DatabaseSave / DatabaseTest / DatabaseOpen`。Studio 将连接信息组装成 `agentwire.DatabaseEndpoint`，本机和远程 Agent 共用 `DatabaseExecutor.dial`，目标策略在建连前检查。
2. JDBC 工作进程通过 `MetadataAdapter` 协商可选命名空间、对象种类、全局范围和定义能力。原生协议由 `dbnative.Open` 返回同一份 `DBResponse.Metadata`。原 Redis 仅创建单地址客户端。
3. `SessionPanel → ObjectBrowser → capabilities / scopeSelection → createFolders / objectTree` 构造连接、命名空间和虚拟分组。Doris 和 StarRocks 用 schema 传父 Catalog、catalog 传数据库。树以 Scope 实例引用关联目录，用 JSON 路径记录展开项。补全和结构缓存另用 `objectKey`。
4. 展开、精确定位、补全和成员请求经 `workspace.metadata → db.run → Studio.DatabaseRun → Agent 连接池`。JDBC 走 `Metadata.execute` 的 catalogs、schemas、tables、objects、describe、ddl，原生协议走 `Session.Call`。返回对象进入 `catalogObject / describeObject`，详情用 `objectRequest`，SQL 用 `qualified / tableSQL`。连接树与 SQL 默认库可不同。
5. 现有风险包括刷新版本变化即清空所有页、0A000 直接移除目录、按连接对象引用重建整树、发现 Catalog 后按列表删除已选分支。异步目录、定位、补全和选择器各有独立令牌，需要分别回归。

| 改造前命令 | 结果 |
| --- | --- |
| frontend 中 npm test | 304 项通过，0 项跳过 |
| frontend 中 vue-tsc --noEmit | 通过 |
| go test -count=1 ./... | 首次因镜像的 compress v1.20.3 压缩包无效中断。切换进程级代理重取相同版本后，dbdrivers、dbnative、dbworker 通过，agentruntime 的 TestCheckoutUsesApprovedCommit 因 Git Schannel 校验证书主机名失败 |

历史实测见 [验证记录](verification.md)。缺少环境变量时实库用例会跳过，历史结果和跳过项不计入本轮实测。

## 本轮验证范围

改造后前端测试 343 项通过，0 项跳过。生产构建、`go vet ./...` 以及按下方环境设置运行的 `go test -count=1 ./...` 通过。未配置外部服务的 Go 用例仍按各自条件跳过，实库结果来自另行指定连接参数的测试。

共 29 个注册项，包含通用 JDBC。7 个引擎实库通过，19 个仅测试夹具通过，3 个未验证。状态仅适用于下表列出的操作，没有推断其他版本或驱动的兼容性。

| 数据库或连接类型 | 本轮状态 | 实际覆盖 |
| --- | --- | --- |
| Redis 7.4.12 | 实库通过 | 本机与临时 Agent，单机、独立认证的 Sentinel、三主节点 Cluster。见下文 |
| PostgreSQL 16.16 | 实库通过 | JDBC 42.7.15，两个模式 |
| MySQL 8.4.13 | 实库通过 | JDBC 9.7.0，两个数据库。先在隔离容器内用 MySQL 客户端完成首次认证 |
| MariaDB 11.4.14 | 实库通过 | JDBC 3.5.11，两个数据库 |
| H2 2.5.252 | 实库通过 | 内存库，两个模式 |
| SQLite 3.55.0 | 实库通过 | JDBC 3.55.0.0，两个 ATTACH 内存库 |
| DuckDB 1.5.6 | 实库通过 | JDBC 1.5.6.0，内存库，两个模式 |
| Doris | 仅测试夹具通过 | 模板、Vue 目录与操作、JDBC 双 Catalog 和五条只读 SHOW。未连 Doris 服务器 |
| StarRocks | 仅测试夹具通过 | 模板、Vue 目录、JDBC 双 Catalog |
| Trino | 仅测试夹具通过 | 模板、跨 Catalog 两段式名称定位 |
| SQL Server | 仅测试夹具通过 | 模板、多库模式切换、跨 Catalog 两段式名称定位 |
| 通用 JDBC | 仅测试夹具通过 | 前端模板 |
| Oracle | 仅测试夹具通过 | 前端模板 |
| Db2 | 仅测试夹具通过 | 前端模板 |
| openGauss | 仅测试夹具通过 | 前端模板 |
| GaussDB | 仅测试夹具通过 | 前端模板 |
| ClickHouse | 仅测试夹具通过 | 前端模板 |
| Hive | 仅测试夹具通过 | 前端模板 |
| IRIS | 仅测试夹具通过 | 前端模板 |
| 达梦 | 仅测试夹具通过 | 前端模板 |
| 金仓 KingbaseES | 仅测试夹具通过 | 前端模板 |
| GBase | 仅测试夹具通过 | 前端模板 |
| 神通 | 仅测试夹具通过 | 前端模板 |
| Vastbase | 仅测试夹具通过 | 前端模板 |
| OceanBase | 仅测试夹具通过 | 前端模板 |
| TiDB | 仅测试夹具通过 | 前端模板 |
| MongoDB | 未验证 | 未执行本轮专项实库或跨命名空间回归 |
| Elasticsearch | 未验证 | 未执行本轮专项实库或跨命名空间回归 |
| InfluxDB | 未验证 | 未执行本轮专项实库或跨命名空间回归 |

**SQL 实库。** 通过临时 Agent 执行 `TestDatabaseMetadata` 和 `TestDatabaseNamespaceIdentity`。前者覆盖协商后的对象目录、筛选、分页和视图列。后者在两个命名空间分别创建同名表，名称包含中文、下划线、百分号、空格、点和当前方言的定界符。验证列表返回的 catalog、schema、原始名称，以及不同的列名和分页查询结果。测试结束清理临时对象。

**Redis 实库。** 三种模式均通过保存、测试、重开、读写、只读限制、分页、键目录和监控快照。单机和 Sentinel 用库 0、1 的同名带空格键验证隔离。Cluster 实测 3 个主节点的 INFO、20 个跨分片键分 4 页读取、拒绝库 1。测试环境使用本地隔离容器，未演练主从故障切换、在线迁槽或 Redis TLS。

**夹具。** [模板测试](../../frontend/test/database-object-browser.test.mjs)对每个 JDBC 注册项检查同名对象、特殊字符、复制的命名空间、修改分组标签和开关管理入口前后的标识与 SELECT。[组件测试](../../frontend/test/database-object-tree.test.mjs)覆盖连接切换、同会话切换 Catalog、补全与目录乱序返回、刷新出错和短暂空页。只有同一范围、无过滤且原有内容的表或视图首页返回空时才复查一次，第二次仍为空则正常清空。Redis 面板用 [Vue 测试](../../frontend/test/database-redis-monitor.test.mjs)验证采样、聚合、暂停、报错和卸载。前端测试使用 Vue 渲染器，未做桌面窗口端到端操作。

**视图消失复现。** 展开表和视图后选中视图，再给同一会话赋一份内容相同的连接信息。修复前会重建目录并额外加载一次表，视图折叠。修复后无额外加载，原有行和选中项保持可见。重连时使用新会话 ID 重新读取保存的选择，目录能力变化时也会重建目录。

**刷新与布局。** 组件测试分别从目录按钮和右键菜单刷新折叠的表、视图，检查目录保持折叠，展开时复用新数据。另用无头 Chrome 加载应用前端，以模拟的桌面接口和查询结果检查 1920×1080、1366×768、920×620 窗口的结果区比例、首行可见性、分隔条复位和底部版本标识。普通窗口与全屏均验证，结果区最小高度为 108 像素。

**结果手动刷新。** 在上述三种窗口尺寸下运行模拟查询，将编辑器中的 SELECT 改成 DELETE 后点击「立即刷新」。接口仍收到原 SELECT，结果行原位更新，编辑内容未变，也没有创建定时任务。组件与工作区测试另覆盖连续点击、已启用定时任务的手动刷新、非首页刷新、失败保留原页、关闭时取消和切换 Catalog 丢弃旧结果。

## 复测

在仓库根目录的临时 PowerShell 会话执行以下命令。当前 Windows 上 Git 的 Schannel 后端无法校验本地 Git 测试夹具的证书名，复测仅在测试进程使用 OpenSSL，保留证书校验。未修改系统和用户 Git 配置。

```powershell
$env:GIT_CONFIG_PARAMETERS = "'http.sslBackend=openssl'"
go test -count=1 ./...
go vet ./...
npm --prefix frontend test
npm --prefix frontend run build
```

实库测试只使用可写、可清理的专用实例。网络 SQL 数据库需要建库或建模式权限。Redis 的 `allowedHosts` 填写首地址以外的所有发现目标，测试会自动加入表单中的首地址。以下命令中的节点地址需匹配测试拓扑。

```powershell
$env:BUILD_STUDIO_DATABASE_TEST = '{"engine":"h2","database":":memory:","user":"sa"}'
go test -v -count=1 -run '^TestDatabase(Metadata|NamespaceIdentity)$' ./internal/studio

$env:BUILD_STUDIO_DATABASE_TEST = '{"engine":"redis","host":"127.0.0.1","port":26393,"database":"0","options":{"redisMode":"cluster","redisNodes":"127.0.0.1:26394"},"allowedHosts":["127.0.0.1:26394","127.0.0.1:26395"]}'
go test -v -count=1 -run '^TestNativeDatabase$' ./internal/studio
Remove-Item Env:BUILD_STUDIO_DATABASE_TEST
```

Sentinel 用例把 options 改为 `{"redisMode":"sentinel","redisMaster":"mymaster","sentinelAuth":"true"}`，将首地址改为哨兵地址，在连接参数顶层提供 `sentinelPassword`，白名单中加入数据节点。不要把真实密码写入版本库。

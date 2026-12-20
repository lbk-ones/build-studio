# Agent JDBC 驱动

驱动和数据库连接都在 Agent 主机上运行。控制端选择驱动 ID，例如 `starrocks@1.1.2`。Agent 使用本地目录确定类名、协议、依赖与下载地址。驱动安装和数据库查询分别使用 Agent 的网络环境。每个连接使用独立的 Java 工作进程，允许不同版本的驱动同时运行。运行环境需要 JDK 17 或更高版本。

## 驱动清单

版本顺序与面板一致。第一个版本为默认值。链接指向 Maven Central 的对应项目，可核查发布方、构件和 POM。端口为连接表单预设值，部署时以目标实例为准。

| 数据库 | 驱动来源 | 版本 | 端口与连接说明 |
| --- | --- | --- | --- |
| MySQL | [MySQL Connector/J](https://central.sonatype.com/artifact/com.mysql/mysql-connector-j) | 9.7.0、8.4.0、26.10.0 | 3306 |
| MariaDB | [MariaDB Connector/J](https://central.sonatype.com/artifact/org.mariadb.jdbc/mariadb-java-client) | 3.5.11、4.0.0 | 3306 |
| H2 | [H2 JDBC](https://central.sonatype.com/artifact/com.h2database/h2) | 2.5.252、2.4.240、2.3.232 | Agent 本地文件或 `:memory:` |
| SQLite | [Xerial SQLite JDBC](https://central.sonatype.com/artifact/org.xerial/sqlite-jdbc) | 3.55.0.0、3.53.4.0 | 社区驱动，含平台原生库 |
| Oracle | [Oracle JDBC Thin](https://central.sonatype.com/artifact/com.oracle.database.jdbc/ojdbc11) | 23.26.4.0.0、21.24.0.0 | 1521，填写服务名 |
| Db2 | [IBM JCC](https://central.sonatype.com/artifact/com.ibm.db2/jcc) | 12.1.5.0、11.5.9.0 | 50000，Db2 LUW |
| SQL Server | [Microsoft JDBC](https://central.sonatype.com/artifact/com.microsoft.sqlserver/mssql-jdbc) | 13.6.3.jre11、12.10.2.jre11 | 1433，填写实例的 TCP 端口 |
| Doris | [MySQL Connector/J](https://central.sonatype.com/artifact/com.mysql/mysql-connector-j) | 9.7.0、8.4.0 | 9030，官方推荐的 FE MySQL 兼容协议 |
| Doris | [Apache Arrow Flight SQL JDBC](https://central.sonatype.com/artifact/org.apache.arrow/flight-sql-jdbc-driver) | 20.0.0、18.3.0 | FE Flight 端口示例为 8070 |
| StarRocks | [StarRocks Connector/J](https://central.sonatype.com/artifact/com.starrocks/starrocks-connector-j) | 1.1.2、1.1.1 | 9030，原生 `jdbc:starrocks` |
| openGauss | [openGauss JDBC](https://central.sonatype.com/artifact/org.opengauss/opengauss-jdbc) | 7.0.0-og、6.0.6-og | 5432，原生 `org.opengauss.Driver` |
| ClickHouse | [ClickHouse JDBC](https://central.sonatype.com/artifact/com.clickhouse/clickhouse-jdbc) | 0.11.3、0.9.9 | 8123，HTTPS 常用 8443 |
| 达梦 | [DmJdbcDriver18](https://central.sonatype.com/artifact/com.dameng/DmJdbcDriver18) | 8.1.3.140、8.1.3.62 | 5236，数据库字段指定默认模式 |
| 人大金仓 | [KingbaseES JDBC](https://central.sonatype.com/artifact/cn.com.kingbase/kingbase8) | 9.0.1、8.6.1 | 54321 |
| 南大通用 | [GBase 8s JDBC](https://central.sonatype.com/artifact/com.gbasedbt/jdbc) | 3.6.5.218、3.6.5.21 | 9088，[SQLI 协议](https://docs.gbase.host/latest/01_Quick-Start/05_Development/051_JDBC.html)，仅覆盖 8s 产品线 |
| 神舟通用 | [Oscar JDBC](https://central.sonatype.com/artifact/com.shentongdata/oscarJDBC8) | 4.1.152 | 2003，公开仓库仅此版本 |
| 海量数据 | [Vastbase JDBC](https://central.sonatype.com/artifact/cn.com.vastdata/vastbase-jdbc) | 2.16.1v、2.15v | 5432，原生 `cn.com.vastbase.Driver` |
| OceanBase | [OceanBase Connector/J](https://central.sonatype.com/artifact/com.oceanbase/oceanbase-client) | 2.4.19、2.4.17 | 2881，默认 MySQL 租户，ODP 通常为 2883 |
| GaussDB | [华为云 GaussDB JDBC](https://central.sonatype.com/artifact/com.huaweicloud.gaussdb/gaussdbjdbc) | 506.0.0.b058、506.0.0.b058-jdk7 | 8000，同一驱动版本的两种 Java 构建 |
| TiDB | [MySQL Connector/J](https://central.sonatype.com/artifact/com.mysql/mysql-connector-j) | 9.7.0、8.4.0 | 4000，[PingCAP 推荐的兼容驱动](https://docs.pingcap.com/developer/dev-guide-sample-application-java-jdbc/) |

### 连接差异

- [Doris FE](https://doris.apache.org/docs/dev/connection-integration/data-integration/dbeaver/) 的 JDBC 方案使用 MySQL Connector/J。[Flight SQL](https://doris.apache.org/zh-CN/docs/dev/connection-integration/arrow-flight-sql/) 选项则由 Apache Arrow 提供驱动，直接使用 Doris 实现的 Flight SQL 协议。需要分别启用 FE 与 BE 的 `arrow_flight_sql_port`。Agent 必须能访问两者向客户端公告的地址和端口，包括容器映射后的地址。连接后由工作进程选择数据库。
- [StarRocks](https://docs.starrocks.io/docs/integrations/JDBC_driver/) 的数据库字段支持 `catalog.database`。仅填库名时自动补全 `default_catalog`。openGauss 选用 `-og` 构建来保留原生驱动类和协议。
- [GBase 8s 元数据](https://www.gbase.cn/community/post/143)中的 catalog 对应数据库，schema 对应表属主。SQLI 连接固定设置 [`DELIMIDENT=Y`](https://cdn.gbase.cn/products/27/KMJnSlrJXzIhjom3Dfc7l-GBase%208s%20V8.8%20JDBC%20Driver%20%E7%A8%8B%E5%BA%8F%E5%91%98%E6%8C%87%E5%8D%97.pdf#page=35)，使双引号表示标识符。SQL 字符串请使用单引号。依赖显式服务器别名或特定字符集参数的特殊部署尚未验证。
- [达梦](https://eco.dameng.com/document/dm/zh-cn/faq/faq-java-new.html)的数据库字段通过 `schema` 选择当前模式，注意模式名大小写，省略时使用实例指定的默认模式。[神通](https://www.o2oa.net/cms/issue/349.html)的该字段填写数据库名，例如 `OSRDB`，模式由 JDBC 元数据提供。[GaussDB](https://support.huaweicloud.com/intl/zh-cn/centralized-devg-v8-gaussdb/gaussdb-40-0359.html)按当前连接的搜索路径解析模式。
- H2 和 SQLite 仅接受经 Agent 授权并解析的本地绝对路径，或为本次连接创建的 `:memory:`。H2 自动去掉 `.mv.db` 后缀。浏览器和控制端的文件路径不会直接传给 JDBC。
- `ssl=true` 用于 Agent 到数据库之间的连接。MySQL 系使用主机身份校验，SQL Server 和 OceanBase 关闭无条件信任，[openGauss](https://docs.opengauss.org/en/docs/latest/developer_guide/connecting_to_a_database_using_ssl_jdbc.html) 等使用 `verify-full`，Oracle 使用 TCPS，Db2 启用 [BASIC 主机名校验](https://www.ibm.com/docs/en/db2/11.5.x?topic=validation-configuring-db2-clients)。应在 Agent 主机按驱动要求安装受信任的 CA 并选用证书中的主机名。达梦、GBase 8s、神通未在本目录实现可验证的 TLS 参数，勾选时明确报错。文件库没有网络 TLS 选项。

## 安装、校验与离线扩展

- [catalog.go](catalog.go) 列出驱动类和版本，依赖列表明确锁定 MySQL 与 StarRocks 的 Protobuf、ClickHouse 的 `all` 构建及 SLF4J。每个 JAR 的实际字节数与 SHA-256 在 [artifacts.json](artifacts.json) 中固定，随 Agent 编译。构建清单时从 Maven Central 经 HTTPS 获取构件、比对仓库提供的校验文件并计算 SHA-256。Agent 不解析远程 POM，不执行安装脚本。
- Agent 先请求 [Maven Central](https://repo.maven.apache.org/maven2/)，失败时尝试[阿里云 Central 镜像](https://maven.aliyun.com/repository/central/)。两者采用相同的大小和 SHA-256 校验，不跟随重定向。支持 Agent 进程的 `HTTPS_PROXY` 和 `NO_PROXY`。单个 JAR 上限 128 MiB，每个来源单次请求最长 3 分钟，调用方取消可提前中止。
- 缓存目录为 `<Agent 数据目录>/database/drivers/`，按 `<sha256>.jar` 命名，同一文件在引擎和版本之间复用。在同一 Agent 中并发安装相同依赖会合并下载。校验成功后才替换缓存，连接前重新读取所有依赖并校验。离线部署可提前将锁定版本及其依赖按哈希名放入该目录。
- 若厂商仅私下提供某版本，由 **Agent 管理员** 核验来源、许可和哈希，在驱动目录内放置 JAR 与 `local.json`，再重启 Agent。此目录属于可执行代码的信任边界，需限制写入权限。配置仅允许继承内置协议，禁止任意下载地址、自定义 JDBC 参数、绝对路径和子目录。

例如，现有某个基于 SQLI 的 GBase 8s 补丁驱动。先用 `Get-FileHash -Algorithm SHA256 -LiteralPath vendor.jar` 或 `sha256sum vendor.jar` 计算并与厂商公布值比对，再将示例中占位内容替换为实际值。

```json
[
  {
    "extends": "gbase@3.6.5.218",
    "version": "3.6.5.218-local",
    "displayName": "GBase 8s · 本地补丁版",
    "port": 9088,
    "class": "com.gbasedbt.jdbc.Driver",
    "jars": [
      {"file": "vendor.jar", "sha256": "<替换为实际的 64 位十六进制 SHA-256>"}
    ]
  }
]
```

`displayName`、`port` 和 `class` 均可省略。可用不同的 `version` 并行配置多个兼容产品，继承协议和 SQL 方言不变。显示名至多 80 个字符。网络驱动可指定 1 到 65535 的默认端口，文件驱动不得指定端口。依赖 JAR 也须逐项列出，顺序即 classpath 顺序。版本不能覆盖既有 ID。每个驱动最多 16 个 JAR，每份清单最多 64 个驱动。管理员配置有误时应修正 Agent 启动日志指出的配置项。

## 增加内置驱动

1. 在 Maven Central 核实发布组织、版本、协议、Java 版本和依赖，获取主 JAR 及运行时需要的依赖。把 `group:artifact:version[:classifier]`、字节数和 SHA-256 加入 `artifacts.json`。
2. 在 `catalog.go` 的引擎定义中添加版本或协议。新引擎还需补全 `url.go` 的 URL 构造、TLS 行为和字段校验，以及 Agent 工作进程中的方言、元数据和 DDL、界面的对应能力。
3. 运行下方离线校验和联网探针。使用专属临时实例通过 Agent 测试后再标记为真库验证通过。

## 验证方法

在项目根目录用 PowerShell 运行。常规单元测试不依赖外网、Java 或容器。联网探针使用临时目录，完整下载约 210 MiB，启动独立 JVM 进行类加载、URL 解析、回环地址连接以及文件库查询。

```powershell
go test -count=1 ./internal/dbdrivers
go vet ./internal/dbdrivers
$env:BUILD_STUDIO_TEST_JDBC = '1'
try {
    go test -count=1 -parallel 4 -timeout 15m -run '^TestJDBCDownloads$' -v ./internal/dbdrivers
} finally {
    Remove-Item Env:BUILD_STUDIO_TEST_JDBC
}
```

### 经 Agent 的真库测试

[测试夹具](../studio/database_server_test.go) 会启动专用 Agent 和控制端，通过实际的认证转发链路下载并加载驱动。**请只指向可写的专用测试实例。** 默认测试会创建随机表，进行模式、索引、DDL、批处理、分页、事务及导入导出操作，并在结束时删除临时表。仅测试连接时可加 `probe` 字段，例如 Oracle 用 `SELECT 1 FROM DUAL`。账号权限、表名大小写和目标数据库的特性会影响结果。

以下示例假设 Oracle Free 容器已经从 Kiri 的现有镜像启动，1521 端口映射至 `127.0.0.1` 的动态端口。测试时不需要挂载主机目录。口令通过当前进程传递，不要把包含口令的 JSON 写入仓库或日志。

```powershell
$port = [int]((kiri port bsdb-drivers-oracle 1521/tcp).Split(':')[-1])
$credential = Get-Credential -UserName SYSTEM -Message '请输入临时实例账号'
$env:BUILD_STUDIO_DATABASE_TEST = @{
    engine = 'oracle'
    driverId = 'oracle@23.26.4.0.0'
    host = '127.0.0.1'
    port = $port
    database = 'FREEPDB1'
    user = $credential.UserName
    password = $credential.GetNetworkCredential().Password
} | ConvertTo-Json -Compress
try {
    go test -count=1 -timeout 5m -run '^TestDatabaseServer$' -v ./internal/studio
} finally {
    Remove-Item Env:BUILD_STUDIO_DATABASE_TEST
    Remove-Variable credential
}
```

### 本模块的验证记录

- Windows 上完成离线测试和 `go vet`，Linux amd64 在 WSL Ubuntu 下通过同一套离线测试。
- Java 21 完成 19 种引擎、41 个驱动选项的真实下载与校验。每个选项都在独立 JVM 中加载并解析生成的 URL。网络驱动还验证了能否向指定回环端口发起连接。此检查只覆盖连接发起阶段，不能代替服务端认证、TLS 握手和 SQL 兼容性验证。
- H2 三版和 SQLite 两版均在内存库与带中文和空格的临时文件路径上执行 `SELECT 42`。
- 以下 6 组驱动和实例均通过 `TestDatabaseServer`，覆盖主键和索引、外键列及目标、`ON DELETE CASCADE` 元数据、5 条批量插入、3 页查询、回滚、CSV 和 JSON 流式导出及预览、倒序列映射后各分三批导入、15 行回读。另用每个引擎的首选驱动，经 Agent 验证建表向导生成的四字段 DDL，含自增主键、定点数、带单引号的字符串和当前时间默认值。

| Kiri 测试实例 | 服务端版本 | 通过的驱动版本 | DDL 来源 |
| --- | --- | --- | --- |
| `container-registry.oracle.com/database/free:latest` | Oracle AI Database 26ai Free 23.26.4.0.0 | ojdbc11 23.26.4.0.0、21.24.0.0 | 原生 DDL |
| `mcr.microsoft.com/mssql/server:2025-latest` | SQL Server 2025 17.00.5075 | mssql-jdbc 13.6.3.jre11、12.10.2.jre11 | 元数据重建 |
| `icr.io/db2_community/db2:12.1.5.0` | IBM Db2 Community 12.1.5.0 | JCC 12.1.5.0、11.5.9.0 | 元数据重建 |

在 Kiri 上复测上述镜像时，使用新的临时容器并把容器端口分别映射至 `127.0.0.1` 的随机端口。Oracle 选择 `FREEPDB1`、SQL Server 选择 `tempdb`，Db2 初始化数据库 `BSQA`，等待各镜像的初始化完成日志再测试。SQL Server 和 Db2 仅在该机器已有相同版本的已授权配置时沿用对应许可设置。用 `kiri stop` 和 `kiri rm --volumes` 清理测试容器及其匿名数据卷。

Db2 默认权限下 `db2start` 报 `SQL1042C`，单独增加共享内存无法修复。本次使用 [Docker 的独立 IPC 命名空间](https://docs.docker.com/reference/cli/docker/container/run/)和[Db2 消息队列所需的 IPC_OWNER](https://bexhoma.readthedocs.io/en/stable/DBMS.html)，启动参数为 `--ipc=private --cap-add=IPC_OWNER --memory 4g --shm-size 1g --cpus 2`。未使用主机 IPC、主机目录挂载或特权模式。首次 `DB2START` 成功后仍需等待建库和重启结束，以 `Setup has completed` 为准。

### 厂商镜像核验范围

以下引擎均完成驱动安装、类加载和回环连接验证。本轮截至 2026-12-20 未取得可使用的厂商授权测试实例，因此没有把它们计入真库覆盖。已有许可的实例可使用上面的 `TestDatabaseServer` 复测。

| 引擎 | 核验情况 |
| --- | --- |
| 达梦 | [达梦官方开发版获取方式](https://eco.dameng.com/document/dm/zh-cn/start/dm-version-acquisition.html)及[社区的单机 Docker 安装说明](https://eco.dameng.com/community/post/2023122721394455SIL0WSKI69GKA0NT)提供离线途径。旧版 20241022 镜像仍可访问，但社区反馈其试用期已止于 2026-10-01，未确认更新的有效授权。 |
| 人大金仓 | [官网提供 Docker tar 及试用授权申请](https://www.kingbase.com.cn/download.html)，[部署指南](https://docs.kingbase.com.cn/cn/KES-V9R3C15/quick_start/install/docker-install/)使用离线导入。本机没有该安装介质。 |
| 南大通用 | [厂商下载页](https://www.gbase.cn/download/gbase-8s-1)有 GBase 8s 发行包。[社区示例](https://www.gbase.cn/community/post/190)使用个人维护的镜像，本轮未运行。 |
| 神舟通用 | [厂商资料](https://shentongdata.com/index.php/download/list-27)与 [Docker Hub 同名镜像](https://hub.docker.com/r/shentongdata/shentongdb/tags)未能互相核实发布主体或测试授权，未执行该镜像。 |
| 海量数据 | [Vastbase G100 镜像安装说明](https://docs.vastdata.com.cn/zh_CN/VastbaseG100/V2.2.14%20%28DMR%29/1/8e6e35101302438caf6008011852c41f)要求联系工程师获取镜像包，并准备许可文件。 |
| 华为 GaussDB | [GaussDB 混合云开发者版](https://www.huaweicloud.com/intl/zh-cn/product/gaussdb/download.html)为独立下载包，下载即表示接受专门服务声明。本轮未代为接受条款。openGauss 的测试结果不计入 GaussDB。 |

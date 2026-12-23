# 数据库工作台 JDBC 驱动

本地直连时，桌面端负责下载驱动和连接数据库。Agent 中转时，这两步由选定的 Agent 完成。控制端选择驱动 ID，例如 `starrocks@1.1.2`。运行 JDBC 的主机根据自己的驱动目录确定类名、协议、依赖与下载地址。每个连接使用独立的 Java 工作进程，允许不同版本的驱动同时运行。运行环境需要 JDK 17 或更高版本。

## 驱动清单

版本顺序与面板一致。新建连接优先选择当前 JDK 支持的第一个内置版本。Agent 读取所选 JDK 的 `release` 文件，无法确定主版本时保留目录默认值。链接指向 Maven Central 的对应项目，可核查发布方、构件和 POM。端口为连接表单预设值，部署时以目标实例为准。

| 数据库 | 驱动来源 | 版本 | 端口与连接说明 |
| --- | --- | --- | --- |
| MySQL | [MySQL Connector/J](https://central.sonatype.com/artifact/com.mysql/mysql-connector-j) | 9.7.0、8.4.0、26.10.0 | 3306 |
| MariaDB | [MariaDB Connector/J](https://central.sonatype.com/artifact/org.mariadb.jdbc/mariadb-java-client) | 3.5.11、4.0.0 | 3306 |
| PostgreSQL | [pgJDBC](https://central.sonatype.com/artifact/org.postgresql/postgresql) | 42.7.15、42.5.7 | 5432，原生 `org.postgresql.Driver` |
| DuckDB | [DuckDB JDBC](https://central.sonatype.com/artifact/org.duckdb/duckdb_jdbc) | 1.5.6.0、1.4.5.0 | 本地文件或 `:memory:` |
| Trino | [Trino JDBC](https://central.sonatype.com/artifact/io.trino/trino-jdbc) | 484、476 | 8080，填写 Coordinator 地址 |
| H2 | [H2 JDBC](https://central.sonatype.com/artifact/com.h2database/h2) | 2.5.252、2.4.240、2.3.232 | 本地文件或 `:memory:` |
| SQLite | [Xerial SQLite JDBC](https://central.sonatype.com/artifact/org.xerial/sqlite-jdbc) | 3.55.0.0、3.53.4.0 | 社区驱动，含平台原生库 |
| Oracle | [Oracle JDBC Thin](https://central.sonatype.com/artifact/com.oracle.database.jdbc/ojdbc11) | 23.26.4.0.0、21.24.0.0 | 1521，填写服务名 |
| Db2 | [IBM JCC](https://central.sonatype.com/artifact/com.ibm.db2/jcc) | 12.1.5.0、11.5.9.0 | 50000，Db2 LUW |
| SQL Server | [Microsoft JDBC](https://central.sonatype.com/artifact/com.microsoft.sqlserver/mssql-jdbc) | 13.6.3.jre11、12.10.2.jre11 | 1433，填写实例的 TCP 端口 |
| Doris | [MySQL Connector/J](https://central.sonatype.com/artifact/com.mysql/mysql-connector-j) | 9.7.0、8.4.0 | 9030，官方推荐的 FE MySQL 兼容协议 |
| Doris | [Apache Arrow Flight SQL JDBC](https://central.sonatype.com/artifact/org.apache.arrow/flight-sql-jdbc-driver) | 20.0.0、18.3.0 | FE Flight 端口示例为 8070 |
| StarRocks | [StarRocks Connector/J](https://central.sonatype.com/artifact/com.starrocks/starrocks-connector-j) | 1.1.2、1.1.1 | 9030，原生 `jdbc:starrocks` |
| openGauss | [openGauss JDBC](https://central.sonatype.com/artifact/org.opengauss/opengauss-jdbc) | 7.0.0-og、6.0.6-og | 5432，原生 `org.opengauss.Driver` |
| ClickHouse | [ClickHouse JDBC](https://central.sonatype.com/artifact/com.clickhouse/clickhouse-jdbc) | 0.11.3、0.9.9 | 8123，HTTPS 常用 8443 |
| Apache Hive | [Hive JDBC](https://central.sonatype.com/artifact/org.apache.hive/hive-jdbc) | 4.2.1、4.1.0 | 10000，HiveServer2 二进制协议，默认库 `default` |
| InterSystems IRIS | [InterSystems JDBC](https://central.sonatype.com/artifact/com.intersystems/intersystems-jdbc) | 3.11.1、3.11.0 | 1972，SuperServer，默认命名空间 `USER` |
| 达梦 | [DmJdbcDriver18](https://central.sonatype.com/artifact/com.dameng/DmJdbcDriver18) | 8.1.3.140、8.1.3.62 | 5236，数据库字段指定默认模式 |
| 人大金仓 | [KingbaseES JDBC](https://central.sonatype.com/artifact/cn.com.kingbase/kingbase8) | 9.0.1、8.6.1 | 54321 |
| 南大通用 | [GBase 8s JDBC](https://central.sonatype.com/artifact/com.gbasedbt/jdbc) | 3.6.5.218、3.6.5.21 | 9088，[SQLI 协议](https://docs.gbase.host/latest/01_Quick-Start/05_Development/051_JDBC.html)，仅覆盖 8s 产品线 |
| 神舟通用 | [Oscar JDBC](https://central.sonatype.com/artifact/com.shentongdata/oscarJDBC8) | 4.1.152 | 2003，公开仓库仅此版本 |
| 海量数据 | [Vastbase JDBC](https://central.sonatype.com/artifact/cn.com.vastdata/vastbase-jdbc) | 2.16.1v、2.15v | 5432，原生 `cn.com.vastbase.Driver` |
| OceanBase | [OceanBase Connector/J](https://central.sonatype.com/artifact/com.oceanbase/oceanbase-client) | 2.4.19、2.4.17 | 2881，默认 MySQL 租户，ODP 通常为 2883 |
| GaussDB | [华为云 GaussDB JDBC](https://central.sonatype.com/artifact/com.huaweicloud.gaussdb/gaussdbjdbc) | 506.0.0.b058、506.0.0.b058-jdk7 | 8000，同一驱动版本的两种 Java 构建 |
| TiDB | [MySQL Connector/J](https://central.sonatype.com/artifact/com.mysql/mysql-connector-j) | 9.7.0、8.4.0 | 4000，[PingCAP 推荐的兼容驱动](https://docs.pingcap.com/developer/dev-guide-sample-application-java-jdbc/) |

### 连接差异

- [PostgreSQL](https://jdbc.postgresql.org/documentation/use/) 使用 `jdbc:postgresql://主机:端口/数据库名`。数据库名为空时，pgJDBC 默认连接与用户名同名的数据库。模式在连接后选择。启用 [TLS](https://jdbc.postgresql.org/documentation/ssl/) 时固定为 `sslmode=verify-full`，同时验证证书链和主机名。可在连接配置中提供受信任的 PEM 证书，工作进程将其用作该连接的 `sslrootcert`。未启用 TLS 时显式使用 `sslmode=disable`。
- [Doris FE](https://doris.apache.org/docs/dev/connection-integration/data-integration/dbeaver/) 的 JDBC 方案使用 MySQL Connector/J。[Flight SQL](https://doris.apache.org/zh-CN/docs/dev/connection-integration/arrow-flight-sql/) 选项则由 Apache Arrow 提供驱动，直接使用 Doris 实现的 Flight SQL 协议。需要分别启用 FE 与 BE 的 `arrow_flight_sql_port`。运行 JDBC 的主机必须能访问两者向客户端公告的地址和端口，包括容器映射后的地址。连接后由工作进程选择数据库。
- [StarRocks](https://docs.starrocks.io/docs/integrations/JDBC_driver/) 的数据库字段支持 `catalog.database`。仅填库名时自动补全 `default_catalog`。openGauss 选用 `-og` 构建来保留原生驱动类和协议。
- [HiveServer2](https://hive.apache.org/docs/latest/user/hiveserver2-clients/) 使用 `org.apache.hive.jdbc.HiveDriver` 和 `jdbc:hive2://主机:端口/库名`。[Apache 发行版](https://hive.apache.org/general/downloads/) 的 [4.2.1](https://repo.maven.apache.org/maven2/org/apache/hive/hive-jdbc/4.2.1/) 要求 JDK 21+，[4.1.0](https://repo.maven.apache.org/maven2/org/apache/hive/hive-jdbc/4.1.0/) 支持 JDK 17+。两版均用 `standalone` 构件。支持标准二进制连接和账号密码，启用 TLS 时设置 `ssl=true`，证书必须匹配连接使用的主机名或 IP。库名只接受字母、数字、下划线。暂不支持 HTTP、Kerberos、ZooKeeper 服务发现和自定义会话参数。
- [IRIS 连接地址](https://docs.intersystems.com/irislatest/csp/docbook/DocBook.UI.Page.cls?KEY=BJAVA_connecting) 为 `jdbc:IRIS://主机:端口/命名空间`，类名 `com.intersystems.jdbc.IRISDriver`。命名空间可填 `USER` 或有权限访问的 `%SYS`，在连接后按 schema 访问表。启用 TLS 时附加 `/:::true`。每个工作进程独立生成 [IRIS TLS 配置](https://docs.intersystems.com/irislatest/csp/docbook/DocBook.UI.Page.cls?KEY=ROARS_tls_javacli)，显式开启 `serverHostNameVerification`，使用该连接的信任证书。自定义 IRIS 驱动也按实际加载的类和版本检查，TLS 仅支持已验证的官方 3.11.x 驱动。
- [GBase 8s 元数据](https://www.gbase.cn/community/post/143)中的 catalog 对应数据库，schema 对应表属主。SQLI 连接固定设置 [`DELIMIDENT=Y`](https://cdn.gbase.cn/products/27/KMJnSlrJXzIhjom3Dfc7l-GBase%208s%20V8.8%20JDBC%20Driver%20%E7%A8%8B%E5%BA%8F%E5%91%98%E6%8C%87%E5%8D%97.pdf#page=35)，使双引号表示标识符。SQL 字符串请使用单引号。依赖显式服务器别名或特定字符集参数的特殊部署尚未验证。
- [达梦](https://eco.dameng.com/document/dm/zh-cn/faq/faq-java-new.html)的数据库字段通过 `schema` 选择当前模式，注意模式名大小写，省略时使用实例指定的默认模式。[神通](https://www.o2oa.net/cms/issue/349.html)的该字段填写数据库名，例如 `OSRDB`，模式由 JDBC 元数据提供。[GaussDB](https://support.huaweicloud.com/intl/zh-cn/centralized-devg-v8-gaussdb/gaussdb-40-0359.html)按当前连接的搜索路径解析模式。
- H2、SQLite 和 [DuckDB](https://duckdb.org/docs/stable/clients/java) 支持本地文件和 `:memory:`。直连时可以选择本机文件或填写独立文件名。Agent 中转时须开启 `database.fileAccess`，文件名仅在控制端的专属目录中解析，不接受控制端指定的绝对路径。H2 自动去掉 `.mv.db` 后缀。DuckDB 的内存库与 `ATTACH` 目录随会话关闭而释放。文件库可用只读模式打开。
- [Trino](https://trino.io/docs/current/client/jdbc.html) 的数据库字段可填 `catalog`、`catalog/schema` 或留空。启用密码认证时需开启 TLS。建立会话会执行 `SELECT version()` 检查服务连通性。表和视图按目录及模式浏览，建表、修改数据和查看定义还取决于目标连接器。
- `ssl=true` 用于 JDBC 到数据库之间的连接。MySQL 系使用主机身份校验，SQL Server 和 OceanBase 关闭无条件信任，[openGauss](https://docs.opengauss.org/en/docs/latest/developer_guide/connecting_to_a_database_using_ssl_jdbc.html) 等使用 `verify-full`，Oracle 使用 TCPS，Db2 启用 [BASIC 主机名校验](https://www.ibm.com/docs/en/db2/11.5.x?topic=validation-configuring-db2-clients)。应在运行 JDBC 的主机按驱动要求安装受信任的 CA 并选用证书中的主机名。达梦、GBase 8s、神通未在本目录实现可验证的 TLS 参数，勾选时明确报错。文件库没有网络 TLS 选项。

## 安装、校验与离线扩展

- [templates.json](../../internal/dbdrivers/templates.json) 中的 `engines[].drivers` 列出驱动类、协议前缀和版本。[catalog.go](../../internal/dbdrivers/catalog.go) 解析构件和依赖，包括 MySQL 与 StarRocks 的 Protobuf、ClickHouse 的 `all` 构建及 SLF4J。每个 JAR 的实际字节数与 SHA-256 在 [artifacts.json](../../internal/dbdrivers/artifacts.json) 中固定，随桌面端和 Agent 编译。构建清单时从 Maven Central 经 HTTPS 获取构件、比对仓库提供的校验文件并计算 SHA-256。Agent 不解析远程 POM，不执行安装脚本。
- PostgreSQL 首选 [42.7.15](https://github.com/pgjdbc/pgjdbc/releases/tag/REL42.7.15)，备用 [42.5.7](https://github.com/pgjdbc/pgjdbc/releases/tag/REL42.5.7) 同步了相同安全修复。两版 Maven Central JAR 均与 [pgJDBC 官网分发包](https://jdbc.postgresql.org/download/) 的 SHA-256 一致。按 [42.7.15 POM](https://repo.maven.apache.org/maven2/org/postgresql/postgresql/42.7.15/postgresql-42.7.15.pom) 和 [42.5.7 POM](https://repo.maven.apache.org/maven2/org/postgresql/postgresql/42.5.7/postgresql-42.5.7.pom)，分别锁定 `checker-qual` 3.55.1 和 3.5.0。内置方案使用数据库账号认证，未包含 Windows 集成认证可选依赖 `waffle-jna`。
- Hive 遵循 [Apache License 2.0](https://www.apache.org/licenses/LICENSE-2.0)。IRIS 的[官方下载说明](https://github.com/intersystems-community/iris-driver-distribution/blob/main/java.md)指向 Maven Central。两版 IRIS 驱动的 [3.11.1 POM](https://repo.maven.apache.org/maven2/com/intersystems/intersystems-jdbc/3.11.1/intersystems-jdbc-3.11.1.pom) 与 [3.11.0 POM](https://repo.maven.apache.org/maven2/com/intersystems/intersystems-jdbc/3.11.0/intersystems-jdbc-3.11.0.pom) 均无额外运行依赖。下载或使用前请确认有权接受 [InterSystems 外部仓库条款](https://www.intersystems.com/IERTU/)，运行社区版服务器另受[社区版许可](https://www.intersystems.com/IRIS_Community_EULSA)约束。安装包只含驱动目录和校验信息，JAR 由运行 JDBC 的主机按需下载。
- 运行 JDBC 的主机先请求 [Maven Central](https://repo.maven.apache.org/maven2/)，失败时尝试[阿里云 Central 镜像](https://maven.aliyun.com/repository/central/)。两者采用相同的大小和 SHA-256 校验，不跟随重定向。支持 Agent 进程的 `HTTPS_PROXY` 和 `NO_PROXY`。单个 JAR 上限 128 MiB，每个来源单次请求最长 3 分钟，调用方取消可提前中止。
- 建连超时 10 秒，发送请求后等待响应头最多 25 秒。两个仓库均未成功时，Agent 等待 500 毫秒，仅对首个出现网络超时、传输中断、HTTP 408 或 5xx 的仓库再试一次。每个 JAR 最多尝试 3 次。返回 `Retry-After`、HTTP 429、404 或校验失败的来源不会被重复请求。本地缓存写入失败会直接停止。等待期间可立即取消，下载进度不会因重试倒退。
- 缓存目录为运行 JDBC 的主机上的 `<数据目录>/database/drivers/`，按 `<sha256>.jar` 命名，同一文件在引擎和版本之间复用。在同一 Agent 中并发安装相同依赖会合并下载。校验成功后才替换缓存，连接前重新读取所有依赖并校验。离线部署可提前将锁定版本及其依赖按哈希名放入该目录。

## 注册本地 JAR

直连时在桌面端数据目录下的 `database/drivers/` 配置。通过 Agent 连接时，由管理员在对应 Agent 数据目录下的 `database/drivers/` 配置。核验厂商来源、许可和哈希后，将 JAR 和 `local.json` 放在同一驱动目录，重启对应的桌面端或 Agent。已有清单请向原 JSON 数组追加条目。JAR 会在本机运行，需限制目录写入权限。清单不接受下载地址、任意 JDBC 参数、绝对路径和子目录。

### 继承已有驱动

例如，现有某个基于 SQLI 的 GBase 8s 补丁驱动。先用 `Get-FileHash -Algorithm SHA256 -LiteralPath vendor.jar` 或 `sha256sum vendor.jar` 计算并与厂商公布值比对，再将示例中占位内容替换为实际值。

```json
[
  {
    "extends": "gbase@3.6.5.218",
    "version": "3.6.5.218-local",
    "displayName": "GBase 8s · 本地补丁版",
    "requiredJava": 17,
    "port": 9088,
    "class": "com.gbasedbt.jdbc.Driver",
    "jars": [
      {"file": "vendor.jar", "sha256": "<替换为实际的 64 位十六进制 SHA-256>"}
    ]
  }
]
```

继承内置驱动时，`displayName`、`port`、`class` 和 `requiredJava` 均可省略。协议和 SQL 方言沿用原驱动，不可指定 `urlPrefix`。文件驱动不得指定端口。

### 注册通用 JDBC 网络驱动

如果厂商提供的驱动采用独立的单主机协议，可用 `"extends": "generic"` 注册。下例使用虚构的 Demo 驱动，请按厂商文档替换协议、类名、端口、版本和 JAR 信息。

```json
[
  {
    "extends": "generic",
    "version": "demo.1",
    "displayName": "Demo JDBC",
    "class": "example.demo.Driver",
    "urlPrefix": "jdbc:demo://",
    "port": 5432,
    "jars": [
      {"file": "demo.jar", "sha256": "<替换为实际的 64 位十六进制 SHA-256>"}
    ]
  }
]
```

`generic` 是标准 SQL 模板，本身不含 JAR，不能直接用作驱动。每项必须提供 `class`、`urlPrefix`、`port`、`version` 和 `jars`。上例注册后的驱动 ID 为 `generic@demo.1`。在“标准通用 JDBC”下选择该驱动，可填写 `jdbc:demo://db.example:5432/books`，账号和密码单独填写。通过 Agent 连接时，主机和端口仍受该 Agent 的访问策略限制。

`urlPrefix` 仅填 `jdbc:协议名://`，不得包含主机、路径、参数或控制字符。协议名以英文字母开头，最多 64 个字符，可包含英文字母、数字、点、加号和短横线。文件库和内置协议保留给专用驱动。通用网络驱动仅构建 `jdbc:协议名://主机:端口/数据库名`，不支持 TLS 开关和额外参数。在“标准通用 JDBC”下选择已有内置驱动时，仍应用该驱动原有的地址、TLS、参数和文件访问规则。

### 清单限制

每份清单最多 64 个驱动，每个驱动最多 16 个 JAR。所有依赖 JAR 也须逐项列出，顺序即 classpath 顺序。版本不能覆盖既有 ID。显示名至多 80 个字符。网络驱动的默认端口范围为 1 到 65535。`requiredJava` 是本地驱动所需的最低 JDK 主版本，默认 17，请根据实际 JAR 填写。管理员配置有误时应修正启动日志指出的配置项。

## 增加内置驱动

[templates.json](../../internal/dbdrivers/templates.json) 是 Go 和前端共同使用的构建期配置。新增兼容产品可以参考其中的 TiDB 配置。它复用 MySQL 连接协议和补全解析器，单独配置端口、模板、关键字、字段类型和内置函数。配置更新后需要重新构建桌面端和 Agent。只更换 JDBC 驱动包时，可直接使用前面的本机清单。

| 模板字段 | 用途 |
| --- | --- |
| `id`、`name`、`aliases` | 引擎 ID、名称和搜索词。已发布的 ID 用于保存的连接，请保持稳定 |
| `protocol`、`drivers` | 按协议复用连接校验、TLS、文件策略和参数列表。单个驱动可覆盖协议，如 Doris 的 Flight SQL |
| `database`、`user`、`label`、`placeholder` | 连接表单默认值及数据库输入提示 |
| `dialect`、`parser` | 语句切分、引号、命名空间及格式化。补全和高亮默认跟随方言，也可单独指定解析器 |
| `keywords`、`types`、`builtin`、`backslashEscapes` | 扩展解析器的关键字、类型、内置函数和转义行为。各组词用空格分隔 |
| `snippets`、`folders` | 复用 SQL 片段和对象浏览器的目录分组 |
| `compatibility` | 覆盖某种会话兼容模式的方言、解析器及片段，参见 openGauss 的 B 模式 |
| `worker`、`analytical` | 可复用兼容数据库的 Java 执行逻辑。分析型数据库可关闭无法保证回滚的操作 |

标准 SQL 引擎可使用 `"dialect": "sql"`、`"snippets": "generic"`、`"folders": "generic"` 和 `"worker": "generic"`。若复用其他引擎的执行逻辑，请验证模板的命名空间、引号、分页、只读和事务能力与执行端一致。

1. 在 Maven Central 核实发布组织、版本、协议、Java 版本和依赖，获取主 JAR 及运行时需要的依赖。把 `group:artifact:version[:classifier]`、字节数和 SHA-256 加入 `artifacts.json`。
2. 在 [templates.json](../../internal/dbdrivers/templates.json) 的 `engines[].drivers` 中添加版本或驱动。按需更新 [catalog.go](../../internal/dbdrivers/catalog.go) 的依赖列表。兼容现有引擎时可复用其 `protocol` 和 `dialect`，也可用 `worker` 指定现有引擎的 JDBC 工作进程语法适配。全新协议或方言还需补全 `url.go` 的 URL 构造、TLS 行为和字段校验、工作进程的元数据和 DDL 支持，以及界面的对应能力。
3. 运行下方离线校验和联网探针。使用专属临时实例通过 Agent 测试后再标记为真库验证通过。

## 验证方法

在项目根目录用 PowerShell 运行。常规单元测试不依赖外网、Java 或容器。联网探针使用临时目录，完整下载约 491 MiB，使用 JDK 21+ 启动独立 JVM 进行类加载、URL 解析、回环地址连接以及文件库查询。只检查 PostgreSQL 和 Doris 时可将 `-run` 的表达式替换为 `'^TestJDBCDownloads$/^(postgresql|doris)@'`。

默认跳过 IRIS 下载。确认上述驱动许可后，可额外设置 `$env:BUILD_STUDIO_TEST_IRIS_JDBC = '1'` 再执行联网测试，结束后清除该环境变量。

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

[测试夹具](../../internal/studio/database_server_test.go) 会启动专用 Agent 和控制端，通过实际的认证转发链路下载并加载驱动。**请只指向可写的专用测试实例。** 默认测试会创建随机表，进行模式、索引、DDL、批处理、分页、事务及导入导出操作，并在结束时删除临时表。仅测试连接时可加 `probe` 字段，例如 Oracle 用 `SELECT 1 FROM DUAL`。账号权限、表名大小写和目标数据库的特性会影响结果。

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
- Java 21 完成 22 种引擎、47 个驱动选项的真实下载与校验。每个选项都在独立 JVM 中加载并解析生成的 URL。网络驱动还验证了能否向指定回环端口发起连接。此检查只覆盖连接发起阶段，不能代替服务端认证、TLS 握手和 SQL 兼容性验证。
- 两版 pgJDBC 均通过[协议探针](../../internal/dbdrivers/integration_test.go)。明文连接发出的 [`StartupMessage`](https://www.postgresql.org/docs/current/protocol-message-formats.html) 包含预期用户名和数据库名，覆盖普通库名、中文库名和留空后默认使用用户名。启用 TLS 时先发送 `SSLRequest`，服务端拒绝后以 SQLSTATE `08004` 断开，没有降级为明文连接。
- H2 三版、SQLite 两版和 DuckDB 两版均在内存库与带中文和空格的临时文件路径上执行 `SELECT 42`。
- 以下 6 组驱动和实例均通过 `TestDatabaseServer`，覆盖主键和索引、外键列及目标、`ON DELETE CASCADE` 元数据、5 条批量插入、3 页查询、回滚、CSV 和 JSON 流式导出及预览、倒序列映射后各分三批导入、15 行回读。另用每个引擎的首选驱动，经 Agent 验证建表向导生成的四字段 DDL，含自增主键、定点数、带单引号的字符串和当前时间默认值。

| Kiri 测试实例 | 服务端版本 | 通过的驱动版本 | DDL 来源 |
| --- | --- | --- | --- |
| `container-registry.oracle.com/database/free:latest` | Oracle AI Database 26ai Free 23.26.4.0.0 | ojdbc11 23.26.4.0.0、21.24.0.0 | 原生 DDL |
| `mcr.microsoft.com/mssql/server:2025-latest` | SQL Server 2025 17.00.5075 | mssql-jdbc 13.6.3.jre11、12.10.2.jre11 | 元数据重建 |
| `icr.io/db2_community/db2:12.1.5.0` | IBM Db2 Community 12.1.5.0 | JCC 12.1.5.0、11.5.9.0 | 元数据重建 |

在 Kiri 上复测上述镜像时，使用新的临时容器并把容器端口分别映射至 `127.0.0.1` 的随机端口。Oracle 选择 `FREEPDB1`、SQL Server 选择 `tempdb`，Db2 初始化数据库 `BSQA`，等待各镜像的初始化完成日志再测试。SQL Server 和 Db2 仅在该机器已有相同版本的已授权配置时沿用对应许可设置。用 `kiri stop` 和 `kiri rm --volumes` 清理测试容器及其匿名数据卷。

Db2 默认权限下 `db2start` 报 `SQL1042C`，单独增加共享内存无法修复。本次使用 [Docker 的独立 IPC 命名空间](https://docs.docker.com/reference/cli/docker/container/run/)和[Db2 消息队列所需的 IPC_OWNER](https://bexhoma.readthedocs.io/en/stable/DBMS.html)，启动参数为 `--ipc=private --cap-add=IPC_OWNER --memory 4g --shm-size 1g --cpus 2`。未使用主机 IPC、主机目录挂载或特权模式。首次 `DB2START` 成功后仍需等待建库和重启结束，以 `Setup has completed` 为准。

### DuckDB 与 Trino 实测

Kiri 的 Linux 环境使用 JDK 21，实测 DuckDB 两版与 Trino 两版 JDBC 驱动（协调器 476）。四组均通过目录、元数据和通用读写测试，另验证了 DuckDB 中文路径文件的只读连接。

[目录测试](../../internal/studio/database_catalog_jdbc_test.go)分别通过本机直连和 Agent 验证两级目录、跨目录读取、表和视图定义、分页及执行计划。DuckDB 还验证了同名表的列隔离、索引、序列和宏定义。宏根据参数及函数体重建，修改前应核对参数和重载。Trino 使用支持写入的 `memory/default` 和只读的 `system/jdbc`。复测示例使用 PowerShell，Trino 端口按实际映射调整。

```powershell
$env:BUILD_STUDIO_DATABASE_TEST = '{"engine":"duckdb","database":":memory:"}'
go test -count=1 -run '^TestDatabase(CatalogJDBC|Server|Metadata)$' ./internal/studio
$env:BUILD_STUDIO_DATABASE_TEST = '{"engine":"trino","host":"127.0.0.1","port":8080,"user":"trino","database":"memory/default"}'
go test -count=1 -run '^TestDatabase(CatalogJDBC|Server|Metadata)$' ./internal/studio
Remove-Item Env:BUILD_STUDIO_DATABASE_TEST
```

### HiveServer2 实测

使用 Kiri 运行 `apache/hive:4.0.1`，仅将容器 10000 端口映射至本机回环地址。以临时 CA 为 `localhost` 签发证书，配置服务端 `hive.server2.use.SSL=true`、`hive.server2.keystore.path` 和 `hive.server2.keystore.password`。JDK 21 上，Hive JDBC 4.2.1 和 4.1.0 均通过以下验证。

- [原生语句测试](../../internal/studio/database_hive_test.go)覆盖数据库、分区列、视图、`SHOW CREATE TABLE`、`DESCRIBE FORMATTED`、`SHOW PARTITIONS`、`ALTER TABLE ADD COLUMNS`、`EXPLAIN`、数组与映射、定点数和二进制批写、2001 行分页及只读限制。[通用测试](../../internal/studio/database_server_test.go)覆盖 CSV 和 JSON 流式导出、预览、倒序列映射导入和 15 行回读。Hive 不提供可回滚的 JDBC 事务。
- Apache Hive [4.2.1](https://github.com/apache/hive/blob/rel/release-4.2.1/common/src/java/org/apache/hadoop/hive/common/auth/HiveAuthUtils.java#L128-L141) 和 [4.1.0](https://github.com/apache/hive/blob/rel/release-4.1.0/common/src/java/org/apache/hadoop/hive/common/auth/HiveAuthUtils.java#L128-L141) 的 `HiveAuthUtils` 会关闭回环地址的端点识别。[工作进程](../../internal/dbworker/java/HiveTLS.java) 在当前连接专属的 JVM 内强制启用 [JSSE 主机名校验](https://docs.oracle.com/en/java/javase/21/docs/api/java.base/javax/net/ssl/X509ExtendedTrustManager.html)。实测使用受信 CA 及 `localhost` 连接成功，改用证书未声明的 `127.0.0.1` 或移除受信 CA 后均被拒绝。无需 Hive 实例即可运行 `go test -count=1 -run '^TestHiveTLSLoopback$' ./internal/dbworker` 复查校验和会话隔离。

复测时在 `BUILD_STUDIO_DATABASE_TEST` 中填写 `engine=hive`、`driverId=hive@4.2.1` 或 `hive@4.1.0`、`database=default`、`host=localhost`、映射端口及专用账号，启用 `ssl=true` 并将 CA 的 PEM 文本填入 `trustedCertificate`。账号需有建库和读写权限。执行 `go test -count=1 -timeout 5m -run '^(TestDatabaseServer|TestDatabaseHiveNative)$' -v ./internal/studio`。

### IRIS 实测

使用 Kiri 运行[厂商社区版容器](https://hub.docker.com/r/intersystems/iris-community) `intersystems/iris-community:latest-cd`，本次解析为 IRIS 2026.3.0.212、xDBC 69。仅将容器 1972 端口发布至本机回环地址，使用 `USER` 命名空间和临时测试账号。两个驱动均通过明文和 TLS 两组测试。

- [通用测试](../../internal/studio/database_server_test.go)覆盖主外键、级联、批量插入、回滚、分页、CSV 和 JSON 导出、预览、映射导入及回读。
- 另在 Kiri 数据库专网中使用独立 Agent 连接 1972 端口。IRIS 2026.3.0.212 的临时账号具备 `%SQL` 和 `%DB_USER` 两个角色时能执行查询，无法运行建表用例。在测试命名空间单独授予 `%CREATE_TABLE`、`%ALTER_TABLE`、`%DROP_TABLE`、`%CREATE_VIEW` 和 `%DROP_VIEW` 后，两版驱动均通过通用及原生测试。这些权限用于测试夹具创建和清理对象，普通查询账号不需要照此配置。
- [原生语句测试](../../internal/studio/database_iris_test.go)覆盖 `INSERT OR UPDATE`、`TOP`、`%ID`、`%STARTSWITH`、`$PIECE`、`$LENGTH`、`$NAMESPACE`、`EXPLAIN`、读写隔离和复合索引。表定义基于 JDBC 元数据重建并标注来源，已实测回放带单引号字符串、定点数和日期默认值。任意 ObjectScript 默认表达式不会直接拼入 SQL。视图定义来自 [INFORMATION_SCHEMA.VIEWS](https://docs.intersystems.com/irislatest/csp/documatic/%25CSP.Documatic.cls?CLASSNAME=INFORMATION.SCHEMA.VIEWS)，已验证带列别名的视图可回放。服务器的 [ExportDDL](https://docs.intersystems.com/irislatest/csp/documatic/%25CSP.Documatic.cls?CLASSNAME=%25SYSTEM.SQL.Schema) 会写服务器文件，面板不调用它。
- TLS 测试为 [SuperServer](https://community.intersystems.com/post/programmatic-configuration-ssl-connections-superserver) 配置临时 CA 签发的证书。3.11.1 和 3.11.0 均能连接主机名匹配且 CA 受信任的服务器，均拒绝无关 CA 和受信 CA 签发的其他主机证书。本次 3.10.5 对主机名不匹配的证书未拒绝，因此未列入目录。

复测时按上面的测试夹具设置 `BUILD_STUDIO_DATABASE_TEST`，选择 `engine=iris`、`driverId=iris@3.11.1` 或 `iris@3.11.0`，填写专用账号、可写命名空间、主机名和映射端口。启用 TLS 时填写 `ssl=true` 和 `trustedCertificate` 的 PEM 文本。执行 `go test -count=1 -timeout 5m -run '^(TestDatabaseServer|TestDatabaseIRISNative)$' -v ./internal/studio`。

### 达梦 DM8 与华为 GaussDB 实测

两种引擎均在 Kiri 独立测试容器中安装，数据库端口只映射到回环地址。使用厂商介质前应确认适用版本与许可。测试包、内核及测试账号不会随桌面端或 Agent 分发。

- 达梦使用 [DM8 20260710 安装包](https://eco.dameng.com/document/dm/zh-cn/start/dm-version-acquisition.html)和[离线安装步骤](https://eco.dameng.com/document/dm/zh-cn/ops/installation-install)。在 UTF-8 实例设置 `COMPATIBLE_MODE=0` 或 `2`，以普通账号连接其所属的非同名模式。两种驱动均通过连接、查询、执行计划、原生表及视图定义、批量导入和事务测试。使用 `engine=dm`、`driverId=dm@8.1.3.140` 或 `dm@8.1.3.62`，`database` 填实际模式名。可用 `go test -count=1 -timeout 6m -run '^TestDatabase(Server|DMNative)$' -v ./internal/studio` 复测。
- 华为使用 [GaussDB 混合云开发者版](https://www.huaweicloud.com/intl/zh-cn/product/gaussdb/download.html)集中式内核 507.0.T1，使用范围见[开发者版服务声明](https://www.huaweicloud.com/intl/zh-cn/declaration/gaussdb-developer.html)。创建 A、B、PG 三种兼容模式的测试数据库。`engine=gaussdb`，`driverId` 选择 `gaussdb@506.0.0.b058` 或 `gaussdb@506.0.0.b058-jdk7`，`database` 填对应数据库名。测试连接设置 `ssl=true` 和专用 CA 的 PEM 文本，受信证书主机名匹配时成功，使用无关 CA 或主机名不匹配时连接失败。可用 `go test -count=1 -timeout 6m -run '^TestDatabase(Server|GaussDBNative|GaussDBTypes)$' -v ./internal/studio` 复测。

### 厂商镜像核验范围

以下引擎均完成驱动安装、类加载和回环连接验证。本轮截至 2026-12-20 未取得可使用的厂商授权测试实例，因此没有把它们计入真库覆盖。已有许可的实例可使用上面的 `TestDatabaseServer` 复测。

| 引擎 | 核验情况 |
| --- | --- |
| 人大金仓 | [官网提供 Docker tar 及试用授权申请](https://www.kingbase.com.cn/download.html)，[部署指南](https://docs.kingbase.com.cn/cn/KES-V9R3C15/quick_start/install/docker-install/)使用离线导入。本机没有该安装介质。 |
| 南大通用 | [厂商下载页](https://www.gbase.cn/download/gbase-8s-1)有 GBase 8s 发行包。[社区示例](https://www.gbase.cn/community/post/190)使用个人维护的镜像，本轮未运行。 |
| 神舟通用 | [厂商资料](https://shentongdata.com/index.php/download/list-27)与 [Docker Hub 同名镜像](https://hub.docker.com/r/shentongdata/shentongdb/tags)未能互相核实发布主体或测试授权，未执行该镜像。 |
| 海量数据 | [Vastbase G100 镜像安装说明](https://docs.vastdata.com.cn/zh_CN/VastbaseG100/V2.2.14%20%28DMR%29/1/8e6e35101302438caf6008011852c41f)要求联系工程师获取镜像包，并准备许可文件。 |

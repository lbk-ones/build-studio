# 数据库工作台

从「工作空间 → 本地数据库」直连本机可访问的数据库，或从「远程运维 → Agent 数据库」经 Agent 访问远端数据库。两处各自保留连接列表和会话，共用对象浏览、SQL 编辑、脚本库、事务和数据导入导出功能。

[需求说明](agent-database-prd.md) · [实施计划](agent-database-plan.md) · [实测矩阵](agent-database-verification.md) · [驱动清单与离线安装](internal/dbdrivers/README.md) · [JDBC 运行限制](internal/dbworker/README.md)

## 从本机直连

1. 在「工具链」中配置包含 `java` 和 `javac` 的 JDK 17 或更高版本。未指定默认版本时会查找 `JAVA_HOME` 和 `PATH`。Hive JDBC 4.2.1 需要 JDK 21+。
2. 进入「工作空间 → 本地数据库」，点击「新建连接」，选择数据库和 JDBC 版本，点击「下载到本机」。驱动在本机缓存。
3. 填写从当前电脑访问的主机、端口、数据库名和登录信息。需要加密网络连接时，按驱动支持情况勾选「数据库 TLS」并配置信任证书。SQLite 和 H2 支持选择本机文件、填写绝对路径或使用 `:memory:`。只填写文件名时，文件位于应用数据目录的 `database/files/local` 下。测试可写连接可能创建新文件，只读连接要求文件已存在。
4. 点击「测试连接」，成功后「保存并连接」。也可以只保存配置，在未连接时管理脚本。直连由本机的 JDBC 进程执行，无需运行 Agent 或开放监听端口。最多同时使用 6 个会话，空闲 30 分钟后断开。

## 使用脚本库

- 在查询标签中点击「保存脚本」或按 Ctrl + S。首次输入名称，之后保存会更新该脚本。即使选中部分 SQL，保存的内容仍是整个标签。只想收藏选区时，点击星标。
- 在连接列表的「脚本库」中可按脚本名或库名搜索、新建、查看、修改名称和内容、另存副本或删除。无需连接数据库或等待 Agent 上线。
- 在查询页的「脚本库」选择脚本并点击「在查询中打开」。工作台会新建查询标签，保留原有标签，不自动执行。修改同一脚本的多个副本时，过期的版本无法覆盖较新版本，可以另存副本。
- 每个连接的脚本名称独立。每份脚本最多 8 MiB，正文使用桌面端凭证保护机制加密保存。名称、库名和修改时间用于列表展示，请勿在名称中填写敏感数据。删除连接会一起删除脚本，重要脚本可先用 Ctrl + Shift + S 另存为本地文件。

## 通过 Agent 连接

也可在「远程 Agent」的节点详情中点击「数据库」。桌面端通过现有的加密 Agent 通道发出请求。由选中的 Agent 下载驱动、登录数据库、执行 SQL 和持有事务。使用这种方式时，桌面端不需要安装 JDBC 驱动、Java 或访问数据库的网络权限。

1. 使用带数据库功能的桌面端与 Agent。新建 HTTPS 节点时勾选「开启数据库中转」，按需设置强制只读、文件库、目标列表、连接上限和空闲时间。已有节点先升级 Agent，按下方示例修改服务端 `agent.json` 并[重启进程](agent-usage.md#修改配置与重启-agent)。仅在桌面编辑节点不会改变服务端配置。
2. 在「远程 Agent → 分发工具链」安装 JDK 17 或更高版本，推荐 JDK 21。也可以在 Agent 的运行环境中提供包含 `java` 和 `javac` 的 JDK。首次连接会在 Agent 的私有目录编译随程序提供的 JDBC 工作进程。
3. 在工作台点击「新建连接」。选择数据库类型、中转 Agent 和 JDBC 版本，点击下载。安装进度按 Agent 回报的字节数显示，同一版本不需要为每个连接重复安装。如果 Agent 无法访问外网，由管理员按[离线扩展说明](internal/dbdrivers/README.md#安装校验与离线扩展)预置已校验的驱动。
4. 填写从 **Agent 主机** 访问数据库的地址。例如 Agent 和数据库在同一主机时，`127.0.0.1` 指向 Agent 自己。若 Agent 运行在容器中，这个地址指向 Agent 容器。数据库只需对 Agent 可达。
5. 选择数据库自身的 TLS 和认证方式，按需设置只读、连接名、分组和颜色。点击「测试连接」核对产品、版本和只读状态，再选择「保存并连接」。离线时可先保存配置。要变更已有连接的目标或删除它，请先断开对应的会话。

### 已有节点的配置示例

将下面的 `database` 对象合并到现有 `agent.json` 的顶层。保留已有节点身份、密码、监听地址、证书和其他字段。示例只允许访问两台测试服务，使用时替换为实际域名与端口。

```json
{
  "database": {
    "enabled": true,
    "readOnly": true,
    "fileAccess": false,
    "allowedHosts": ["db.example.internal:3306", "gauss.example.internal:5432"],
    "maxSessions": 6,
    "idleMinutes": 30
  }
}
```

| 字段 | 默认值 | 行为 |
| --- | --- | --- |
| `enabled` | `false` | 开启时必须配置 Agent 的 `tlsCertFile` 和 `tlsKeyFile` |
| `readOnly` | `false` | 强制所有数据库会话使用只读模式。连接设置也可单独开启只读 |
| `fileAccess` | `false` | 单独允许 H2 和 SQLite，包含内存库。仅对完全可信的控制端开启 |
| `allowedHosts` | 空列表 | 为空时允许 Agent 可达的目标。有值时按填写的主机和端口精确匹配，不接受通配符。IPv6 示例为 `[::1]:8123` |
| `maxSessions` | 6 | 该 Agent 上所有控制端合计的会话上限，范围 1 到 32，测试连接也临时占用一个名额 |
| `idleMinutes` | 30 | 空闲回收时间，范围 1 到 1,440 分钟。执行中的操作不会因空闲被释放 |
| `java` | 自动选择 | 可指定已信任 JDK 中 `java` 可执行文件的绝对路径。自动选择时优先使用已分发的适用 JDK，其次使用 Agent 进程 PATH 中的 Java |

数据库功能与 Agent Shell 的开关相互独立。启用后该 Agent 的已授权控制端都可以使用该能力。按信任范围隔离节点和运行账户。`allowedHosts` 限制初始连接目标，无法替代出站防火墙、DNS 控制或数据库授权。分布式驱动还可能连接服务端返回的其他节点。

### TLS 与凭证

- 桌面到 Agent 使用经过服务端证书验证的 WSS。Agent 到数据库的加密需要在连接中另外开启「数据库 TLS」。按服务器证书填写主机名或 IP，使用 Agent 的受信任 CA，或选择单张 PEM 格式的公开 CA 或服务器证书。不要选择私钥。达梦、GBase 8s、神通的内置配置暂不提供数据库 TLS 选项。
- 登录密码和主动收藏的 SQL 使用 Build Studio 本地凭证保护机制加密保存，密码不会回填至界面。连接改为其他 Agent、账号、目标库、驱动、TLS 或证书时，需要重新输入或主动清除已保存的密码。移除 Agent 会清除该节点绑定的数据库密码。
- 只读模式会限制界面操作、检查 SQL，并在驱动支持时请求只读连接。存储函数、数据库插件和服务器端 SQL 都可能具备额外能力。生产库请同时使用仅具备必要权限的专用账号。请勿在 SQL 中写入密码或把敏感值复制到未受保护的文件、剪贴板。
- Agent 不将数据库操作放入构建任务队列和重试日志。数据库服务端、驱动和操作系统可能有各自的审计与诊断配置。

### 连接和方言速查

工作台提供 22 种引擎、47 个驱动选项。选择实际部署的产品，编辑器、对象查找、参数类型和 DDL 都会使用该产品的规则。下表中的端口可根据部署修改。

| 产品 | 连接信息 | 使用要点 |
| --- | --- | --- |
| PostgreSQL | pgJDBC，5432。表单预填 `postgres` | 每个连接对应一个数据库。模式选择器控制浏览范围，`SHOW search_path` 查看手写 SQL 的搜索路径。支持 JSONB、UUID、数组、BYTEA、时区类型和 `RETURNING`。表定义按系统目录重建，视图使用服务端的查询定义 |
| Apache Hive | HiveServer2 二进制端口 10000，默认库 `default` | 输入账号密码，可开启 TLS。浏览分区和复杂类型时用 `DESCRIBE FORMATTED`、`SHOW PARTITIONS` 和 `SHOW CREATE TABLE`。Hive 目录按数据库展示。当前未接入 HTTP、Kerberos 或 ZooKeeper 服务发现 |
| InterSystems IRIS | SuperServer 端口 1972，默认命名空间 `USER` | 连接后选择 SQL 模式，例如 `SQLUser`。可用 `SELECT $NAMESPACE` 核对命名空间。表定义按元数据重建，视图读取原生定义。下载或使用驱动前请确认 [InterSystems 驱动条款](https://www.intersystems.com/IERTU/) |
| Apache Doris | FE MySQL 协议 9030，或 Apache Arrow Flight SQL JDBC 对接 FE Flight 端口 | 两种连接都可写原生 Doris SQL。Flight 还须能访问 BE 公告地址，部署前核对 [Flight SQL 的适用范围](https://doris.apache.org/docs/4.x/connection-integration/arrow-flight-sql/)。异步物化视图可从对象树查看，查询同步物化视图定义时需指定基表 |
| StarRocks | 原生 `jdbc:starrocks`，9030，支持 `catalog.database` | 通过 `SHOW MATERIALIZED VIEWS` 和 `SHOW CREATE MATERIALIZED VIEW` 核对刷新策略及分布属性 |
| openGauss | 原生 `org.opengauss.Driver`，5432 | 使用 `SHOW sql_compatibility` 确认兼容模式。表结构用 `pg_get_tabledef` 提取，保留列存、压缩和分区定义 |
| 华为 GaussDB | 原生 `com.huawei.gaussdb.jdbc.Driver`，8000 | 连接后核对 A、B、PG 兼容模式和内核版本。可使用范围分区、`pg_get_tabledef` 和 `pg_get_viewdef`。实测集中式开发者版 B 模式支持反引号和 `ON DUPLICATE KEY UPDATE`，时间戳请用 `TIMESTAMP` |
| 达梦 DM8 | 原生 `dm.jdbc.driver.DmDriver`，5236 | 数据库栏可填写默认模式，留空沿用账号设置。使用「按模式及表名精确查询列」时保留原始大小写。自增列请使用 INT、INTEGER 或 BIGINT。编辑和导入时让数据库生成标识值 |
| TiDB | MySQL Connector/J，4000 | 原生 DDL 保留 `/*T!…*/` 里的聚簇索引、自增分配等属性。`AUTO_RANDOM` 列由服务端生成。只读连接可执行 `ADMIN CHECK TABLE`、`ADMIN CHECK INDEX`、`ADMIN CHECKSUM TABLE` 和 [ADMIN SHOW DDL JOBS](https://docs.pingcap.com/tidb/stable/sql-statement-admin-show-ddl/) |

查看副本时，可在 Doris 和 StarRocks 的查询模板选择「副本状态」或「副本分布」，分别执行 `ADMIN SHOW REPLICA STATUS FROM 表名` 和 `ADMIN SHOW REPLICA DISTRIBUTION FROM 表名`。这些查询仍需对应的数据库权限。参见 [Doris 副本分布](https://doris.apache.org/docs/4.x/sql-manual/sql-statements/table-and-view/data-and-status-management/SHOW-REPLICA-DISTRIBUTION/)和 [StarRocks 副本状态](https://docs.starrocks.io/docs/sql-reference/sql-statements/cluster-management/tablet_replica/ADMIN_SHOW_REPLICA_STATUS/)。

新建连接时，面板按 Agent 实际使用的 JDK 推荐驱动。Hive JDBC 4.2.1 要求 JDK 21+，JDK 17 至 20 的节点优先选择 Hive JDBC 4.1.0。已保存或手动选择的驱动会保留。遇到版本不匹配时可切换到推荐版本，也可先下载、保存，待节点升级后再连接。未检测到版本时请核对 Agent 的 `database.java` 和驱动要求。

同一个 openGauss 服务器可以有多种兼容模式的数据库。连接后核对状态栏中的模式。A 和 PG 模式用双引号引用标识符，冲突更新模板引用 `EXCLUDED.v`。B 模式用反引号引用标识符，冲突更新模板使用 `VALUES(v)`。本次实测的 B 模式把双引号内容解释成字符串，`DATETIME` 和 `TIMESTAMP` 的时区语义也不同。切换数据库后应重新连接，执行已有脚本前按新库的模式核对引号、时间值和函数。

更多产品、版本及数据库 TLS 参数见[连接差异](internal/dbdrivers/README.md#连接差异)。[验证记录](agent-database-verification.md)分别列出驱动级检查和真实服务端的执行结果。

## 不依赖外部数据库的试用

在专用测试 Agent 开启 `database.fileAccess`，取消强制只读。新建 H2 连接，文件名填 `:memory:`，用户名填 `sa`。下载首选驱动后「保存并连接」，在查询页粘贴下面的脚本并按 Ctrl + Shift + Enter。测试连接和正式连接各有独立的内存库。

```sql
CREATE TABLE orders (
  id BIGINT PRIMARY KEY,
  customer VARCHAR(80) NOT NULL,
  amount DECIMAL(18, 2),
  memo VARCHAR(100)
);
INSERT INTO orders
SELECT x, '客户 ' || x, x * 0.01, NULL
FROM SYSTEM_RANGE(1, 2500);
SELECT id, customer, amount, memo FROM orders ORDER BY id;
```

- 默认每页 200 行，翻到第二页应从 201 开始。按 Ctrl + G 搜索 `amount` 并定位。点击列头选择整列，点击底部的 Σ 查看合计、最小值、最大值和 NULL 数。
- 刷新左侧对象，双击 `ORDERS` 打开表数据，进入「表结构 → DDL」查看定义。尝试开始事务，修改一行，核对后回滚并刷新。用「导出」保存当前页，再选同结构的空表进行导入，避免主键冲突。
- `:memory:` 在断开时清空。若需保留数据，H2 使用文件名如 `orders`，SQLite 使用 `orders.db`。文件位于 `<Agent 数据目录>/database/files/<控制端 ID>/`。只接受独立文件名，H2 自动处理 `.mv.db` 后缀。可写连接测试可能创建新文件，只读连接只能打开已有文件。H2 和 SQLite 的 SQL 可能访问进程有权读取的其他本地资源，文件名限制不能替代系统级隔离。

## 查询与数据操作

**连接和工作区**

- 可同时打开多个连接并在顶部切换，切到其他应用页面再返回会保留工作区。每个连接持有独立的 JDBC 进程。一个连接中的多个标签共享当前数据库、事务和执行队列。需要同时执行耗时查询时，使用独立连接。
- 顶部连接栏放不下全部连接时，可用滚轮横向滚动，或点击右侧的列表按钮，按连接名、主机、数据库名、引擎或 Agent 查找。列表会标出正在执行、事务中和已断开的连接。聚焦连接标签后用左右方向键、Home 或 End 移动，回车或空格选中。按下方向键打开列表，在搜索框用上下方向键选取，按回车切换，按 Esc 关闭列表。
- 左侧目录、模式选择器控制对象浏览范围。切换浏览范围不会改变手写 SQL 的默认库。底栏显示会话实际的库和模式。跨库时建议使用带限定名的表名，或直接从对象浏览器生成查询。
- 表和视图支持搜索、分页、刷新。双击浏览数据，点击结构按钮查看列、索引、外键、目标表和 DDL。原生定义来自数据库，标有「重建」的语句仅供参考，可能缺少约束、分区、引擎属性或存储选项。
- 建表向导可设置字段、类型、长度、精度、主键和默认值。部分引擎另有自增、分桶、排序键和按月分区等选项。转至编辑器后先检查完整 SQL，再决定是否运行。

**修改已有表**

打开「表结构 → 结构变更」，选择操作并检查 SQL 预览。向导只把语句转入编辑器，确认目标库和依赖对象后再执行。执行完成后刷新结构。只读连接、视图、系统对象或列信息不完整时无法使用向导。

| 操作 | 向导的适用范围 |
| --- | --- |
| 新增字段 | 除 GBase 8s、神舟通用和 Vastbase 以外的 19 个引擎。Hive 生成 `ADD COLUMNS`。Doris、StarRocks 仅向支持的键模型追加值列，变更可能异步完成 |
| 普通或唯一索引 | 上述引擎中的 15 个关系数据库，支持按顺序选择多列。分析型引擎的专用索引需手写 SQL |
| 重命名字段 | MySQL 8.0+、MariaDB 10.5.3+、SQLite 3.25+、PostgreSQL、H2、Oracle、Db2、openGauss、GaussDB 和达梦。请先检查依赖的视图、存储过程和应用代码 |

向导按方言生成语句。不同版本、兼容模式和数据库权限可能影响执行结果，已验证的服务端版本见[实测矩阵](agent-database-verification.md)。

**编辑器**

达梦的执行计划按钮和普通 `EXPLAIN SELECT …` 展示文本计划。需要结构化结果时，可在可写连接运行 `EXPLAIN FOR SELECT …` 或 `EXPLAIN AS 计划名 FOR SELECT …`，它们会写入计划表。达梦驱动的计划语句不支持 JDBC 参数占位符。

**达梦执行 DDL 前会提交之前的写入。** 执行建表、改表等操作前请先检查未提交的事务。即使 `DDL_AUTO_COMMIT=0`，回滚也无法撤销之前的写入。该参数影响 DDL 自身能否回滚。详见[达梦事务管理说明](https://eco.dameng.com/community/post/20260715203532HHMRKBZQG95W8JZ7ME)。

输入表名、限定名或别名加点号可以请求补全，也可按 Ctrl + Space 调出建议。编辑器按数据库方言高亮和格式化。执行计划依赖数据库权限和驱动支持。执行脚本时按顺序发送单条语句，失败后停止，已有的提交不会自动撤销。一次执行最多保留最近 32 个结果。手动运行历史保存在当前工作区内存中，最多 100 项，并限制 SQL 总长度。需要长期保存时可使用脚本库、收藏或另存为文件。

点击「模板」或在补全列表选择片段，用 Tab 依次填写参数。模板只插入 SQL。执行前检查库名、模式、分区、副本数和过滤条件。编辑器识别 PostgreSQL 美元引号、MySQL 的 `DELIMITER`、SQL Server 独占一行的 `GO`、Db2 的 `--#SET TERMINATOR`，以及 Oracle、达梦和 Gauss 过程体结尾独占一行的 `/`。事务使用工具栏管理。只读检查会拒绝可执行的条件注释、写入语句和部分有副作用的函数。

| 快捷键 | 作用 |
| --- | --- |
| Ctrl + Alt + T | 新建查询 |
| Ctrl + 空格 或 Alt + / | 主动触发补全，输入法占用第一个快捷键时使用第二个 |
| Ctrl + PageUp / PageDown | 切换标签 |
| Ctrl + Enter | 运行选择内容或光标处语句 |
| Ctrl + Shift + Enter | 按顺序运行整个脚本 |
| Ctrl + Shift + F | 格式化 SQL |
| Ctrl + F | 编辑器查找替换，或在获得焦点的网格中搜索当前页 |
| Ctrl + S | 将完整脚本保存到当前连接的脚本库 |
| Ctrl + O / Ctrl + Shift + S | 打开或另存本地 UTF-8 脚本，最多 8 MiB。打开文件不会执行语句 |
| Ctrl + G | 在网格中搜索列名、类型或注释，回车定位 |
| Ctrl + A / Ctrl + C / Ctrl + Shift + C | 网格全选当前页可见列、复制选区、含表头复制 |
| Enter / F2 | 网格查看原始值、编辑可写表中的行 |

**数据网格**

点击表头选择整列，点击行号选择整行，拖动或按住 Shift 扩展矩形选区。点击表头的复制图标获取单个列名。右键可复制选中或全部列名、CSV、JSON，或生成所选列的 SELECT。列面板可搜索、隐藏和固定列，点击名称会滚动到对应位置。双击表头边缘自适应列宽。查看 JSON 时保留大整数、小数文本和重名键，剪贴板复制原始值。

表数据页可填写 WHERE 条件和 ORDER BY 排序。右键可把同一列最多 100 种不同的选中值填入筛选框，或填入当前列的排序方式。检查后点击「应用」。这些条件由数据库计算。Ctrl + F 的搜索范围仅为当前页。底栏 Σ 按当前页选区统计，数字文本也参与十进制求和。

从表数据页新增、复制、修改或删除行。编辑区分默认值、空串和 NULL，二进制使用 `0x` 开头的十六进制文本。修改与删除要求完整主键及未截断的原始行，提交时同时匹配原字段值以检测其他人所做的修改。受影响行数为零或类型无法比较时，刷新数据重新核对。任意查询结果和视图不直接提供写入入口。

**事务和停止**

默认自动提交。用「开始事务」关闭自动提交，所有标签共享该事务。提交、回滚和开始新事务会关闭已有游标。部分数据库的 DDL 会隐式提交，状态栏仅表示 JDBC 的自动提交设置。Doris、StarRocks、ClickHouse 和 Hive 不提供通用事务控制。工作台对这四个引擎禁用网格单行更新与删除，批量导入直接写入。

执行期间可点击停止。长时间无响应的驱动会被关闭。切页不会代替提交或回滚。网络中断、超时或进程异常终止后，先核对服务器端实际结果，再决定是否重新连接或重试。程序不会将 SQL 加入断线重放队列。

## 导入和导出

1. 在表数据页点击「导入」，选择 CSV 或 JSON、本机文件和批量行数。界面先预览 8 行，支持按字段名、顺序或手工映射。检查未匹配、必填、重复、生成列和类型提示。预览后源文件发生变化须重新选择。
2. 确认目标表和事务模式再开始。默认每批 200 行，最多 500 行，另有 2 MiB 参数大小和 100,000 个绑定参数上限。事务型连接默认独立事务，取消或错误会尝试回滚。已有事务时只加入当前事务，用户自行提交或回滚。分析库按批直接写入，出现错误后可能已写入部分数据，须检查后再重试。
3. 点击「导出」选择当前页、选区、完整查询或整表。当前页和选区使用已有结果。整表或完整查询需要确认再次执行界面列出的 SELECT，使用新游标逐页写盘。只对可识别为单条可重放 SELECT 的查询启用全量导出。导出途中取消、报错或遇到截断值，原有目标文件保持不变。
4. 默认 CSV 启用「防止表格公式执行」。该选项为可能被表格软件解释成公式的字段添加单引号，包括负数。数据库间精确交换可选择 JSON，或在确认用途和来源后关闭公式保护。不要直接用表格软件打开不可信的、未保护的 CSV。

CSV 使用 UTF-8，导出包含 BOM，可选逗号、分号或制表符。`\N` 表示 SQL NULL，`\\N` 表示字面值 `\N`。前导反斜杠会转义，空串与 NULL 分离。JSON 为扁平对象数组，首行确定列名，导入接受字符串、数值、布尔值和 null。导出时保留 null，其余值使用字符串以保护数字精度。重复列名应先在 SQL 中使用别名。

## 性能与故障定位

- 查询设置默认每页 200 行、超时 60 秒，单页上限 1,000 行。遇到较宽的行，字节预算可能使实际行数更少。完整值显示上限为每单元格 64 KiB。需要检查更大的字段时，使用数据库的分段读取函数查询。页面截断时禁止直接回写或完整导出。
- 网格仅渲染可视范围内的行和列。前向游标按需取数，上页从本地缓存读取。缓存到达预算后会释放较早的结果页，翻回已释放的数据需手动重跑。查询列表缓存按会话约 32 MiB 估算，不代表进程总内存。
- **PostgreSQL 表浏览**　自动提交时双击表，工作台逐页读取。默认按主键排列，翻到新页时可见其他连接已提交的变化。筛选和排序也会逐页重新计算，并发增删可能使记录位置改变。视图或缺少可靠主键的表只能预览第一页。要继续翻页或保持同一查询的结果，点「开始事务」后刷新表数据，读完及时提交或回滚。
- **PostgreSQL 查询和导出**　全量导出保留原查询、筛选和排序，自动使用临时只读事务逐批取数。如已开启事务，导出读取该事务可见的数据，结束后由用户自行提交或回滚。编辑器中的手写 SQL 保持原样，自动提交时可能一次加载完整结果。超过驱动缓存上限 `32M` 时连接可能断开。大查询建议先开启事务，超大字段可按需切片读取。
- openGauss 等驱动也可能忽略取数提示。JVM 的堆、直接缓冲、元空间和本地库分别占用内存。按主机容量调整最大会话数。
- **驱动不可用**　确认当前选择的 Agent 在线并开启了数据库能力，检查 Agent 的 DNS、代理、Maven 出站网络和本地缓存。仅桌面联网无法完成下载。
- **MySQL 首次认证失败**　遇到 `Public Key Retrieval is not allowed` 时，使用可信的数据库 TLS 和与证书匹配的主机名。不同驱动的 TLS 能力见[连接差异](internal/dbdrivers/README.md#连接差异)。
- **Doris Flight SQL 无法取数**　即使已连上 FE 入口，`USE` 和取数还可能使用集群公告的其他地址。用具备权限的账号查看 `SHOW FRONTENDS` 和 `SHOW BACKENDS`，核对两端的主机名、`arrow_flight_sql_port` 及 Agent 出站权限。跨主机或跨容器时，公告中的 `127.0.0.1` 和 `localhost` 会指向 Agent 自己。也可选择 FE 的 MySQL 协议驱动。
- **其他兼容协议**　StarRocks 连接可填写 `catalog.database`。openGauss 使用 `org.opengauss.Driver` 的 `-og` 构建。
- **表或 DDL 不可见**　核对目录、模式、对象大小写和登录账号的元数据权限。H2 事务内为避免隐式提交会显示重建 DDL。对于特殊版本或厂商定制驱动，可按[本地扩展说明](internal/dbdrivers/README.md#安装校验与离线扩展)配置。

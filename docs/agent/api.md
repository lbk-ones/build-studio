# **BuildStudio Agent 接口与 WebSocket 协议设计**

建议将 Agent 通信协议定义为独立的 `buildstudio-agent-protocol`，由本地 BuildStudio 和远程 Agent 共同使用。

整体采用：

- **WebSocket**：命令下发、心跳、状态、日志、进度、结果回传。
- **HTTPS** 用于工具链、源码、插件、制品等大文件传输。
- **JSON**：统一消息格式。
- **Go Interface**：定义 Agent、Worker、任务执行器等内部接口。

第一版不需要引入 gRPC、MQ 或 Redis。

## **一、通信架构**

[查看通信架构图](通信架构.png)

```text
BuildStudio 桌面端 ── HTTPS / WSS（TLS 1.3 双向认证）──▶ 远程 Agent
```

### **1.1 WebSocket 连接**

桌面端对 Agent 的 `GET /agent/v1/ws` 发起 WebSocket 升级。服务端要求 TLS 1.3 和受信任的客户端证书。握手和 HTTPS 文件请求还须通过 HTTP Basic 认证，用户名为节点 ID，密码为连接口令。

同一连接承载双向控制消息。Agent 发送 `agent.hello`，桌面端校验节点 ID 与协议版本后发送 `agent.welcome`。掉线后由桌面端重连，Agent 通过 `agent.resume` 恢复事件同步。一个 Agent 可为不同节点 ID 同时维持会话。同一身份的新连接只替换该身份的旧连接。任务、日志确认、命令和文件根据认证的节点 ID 归属控制端。

### **1.2 多控制端配置与目录**

Agent 可通过 `controllers` 映射配置多个身份，键为节点 ID，值为连接口令。顶层 `agentId` 和 `password` 也可定义一个身份。两处配置合并后，节点 ID 和口令都必须唯一。控制端添加节点时，填写分配给自己的节点 ID 和口令。

每个身份使用工作目录下的节点 ID 子目录。任务和命令日志位于数据目录的 `controllers/<节点 ID>/journal`，接收中的文件位于 `controllers/<节点 ID>/incoming`。从单身份版本升级且存在历史日志或传输时，首次启动须保留原有顶层凭据。Agent 将旧目录归属记录到 `legacy-controller.json`，该身份继续使用原有目录。

## **二、统一消息格式**

所有 WebSocket 消息使用统一 Envelope。

```
{
  "protocol": "buildstudio.agent.v1",
  "messageId": "msg-001",
  "correlationId": "cmd-001",
  "type": "task.assign",
  "timestamp": "2026-11-30T10:00:00Z",
  "payload": {}
}
```

字段定义：

| 字段            | 类型     | 说明        |
| ------------- | ------ | --------- |
| protocol      | string | 协议标识及版本   |
| messageId     | string | 消息唯一 ID   |
| correlationId | string | 请求响应关联 ID |
| type          | string | 消息类型      |
| timestamp     | string | UTC 时间    |
| payload       | object | 消息数据      |

约定：

1. 所有消息必须包含上述字段。
2. `messageId` 全局唯一。
3. 请求与响应使用相同的 `correlationId`。
4. Agent 校验请求的节点 ID 和 Basic 口令，桌面端校验 Agent 握手返回的节点 ID。
5. 未识别的消息类型返回标准错误，不允许直接执行未知命令。
6. 协议升级通过版本协商实现，不能直接修改已有字段语义。

## **三、WebSocket 消息类型设计**

消息类型分为以下 9 类。

### **3.1 Agent 连接管理**

| 消息类型                  | 方向            | 说明          |
| --------------------- | ------------- | ----------- |
| `agent.hello`         | Agent → Local | 连接握手、能力上报   |
| `agent.welcome`       | Local → Agent | 握手成功、下发配置   |
| `agent.heartbeat`     | Agent → Local | 心跳及资源上报     |
| `agent.ping`          | Local → Agent | 主动探测        |
| `agent.pong`          | Agent → Local | 探测响应        |
| `agent.resume`        | Agent → Local | 断线重连、状态恢复   |
| `agent.resume.result` | Local → Agent | 恢复结果及事件同步位置 |
| `agent.config.update` | Local → Agent | 更新 Agent 配置 |
| `agent.goodbye`       | Agent → Local | 主动断开        |
| `agent.error`         | 双向            | 通信错误        |

### **3.2 能力管理**

| 消息类型                        | 方向            | 说明         |
| --------------------------- | ------------- | ---------- |
| `agent.capabilities.report` | Agent → Local | 上报系统能力     |
| `agent.capabilities.update` | Agent → Local | 能力变化通知     |
| `agent.resources.report`    | Agent → Local | CPU、内存、磁盘  |
| `agent.status.report`       | Agent → Local | Agent 运行状态 |

能力信息包含：

- 操作系统及架构。
- CPU 核心数、内存、磁盘空间。
- 已安装工具链及版本。
- 支持的 Executor。
- 已安装插件及版本。
- 最大并发数。
- 自定义标签。

### **3.3 任务管理**

| 消息类型                | 方向            | 说明     |
| ------------------- | ------------- | ------ |
| `task.assign`       | Local → Agent | 下发执行任务 |
| `task.accepted`     | Agent → Local | 接受任务   |
| `task.rejected`     | Agent → Local | 拒绝任务   |
| `task.state`        | Agent → Local | 状态变化   |
| `task.progress`     | Agent → Local | 执行进度   |
| `task.log.batch`    | Agent → Local | 批量日志   |
| `task.cancel`       | Local → Agent | 取消任务   |
| `task.query`        | Local → Agent | 查询任务   |
| `task.query.result` | Agent → Local | 查询结果   |
| `task.result`       | Agent → Local | 最终执行结果 |

### **3.4 工具链管理**

| 消息类型                | 方向            | 说明    |
| ------------------- | ------------- | ----- |
| `toolchain.inspect` | Local → Agent | 检测工具链 |
| `toolchain.report`  | Agent → Local | 工具链状态 |
| `toolchain.install` | Local → Agent | 安装工具链 |
| `toolchain.remove`  | Local → Agent | 卸载工具链 |
| `toolchain.update`  | Local → Agent | 更新工具链 |
| `toolchain.result`  | Agent → Local | 操作结果  |

### **3.5 插件管理**

| 消息类型             | 方向            | 说明   |
| ---------------- | ------------- | ---- |
| `plugin.install` | Local → Agent | 安装插件 |
| `plugin.remove`  | Local → Agent | 卸载插件 |
| `plugin.update`  | Local → Agent | 更新插件 |
| `plugin.report`  | Agent → Local | 插件状态 |
| `plugin.result`  | Agent → Local | 操作结果 |

### **3.6 文件传输管理**

| 消息类型                | 方向            | 说明     |
| ------------------- | ------------- | ------ |
| `transfer.prepare`  | Local → Agent | 准备文件传输 |
| `transfer.ready`    | Agent → Local | 传输准备完成 |
| `transfer.progress` | 双向            | 传输进度   |
| `transfer.complete` | 双向            | 传输完成   |
| `transfer.failed`   | 双向            | 传输失败   |
| `transfer.cancel`   | 双向            | 取消传输   |

实际文件内容通过 HTTPS 传输，不通过这些 JSON 消息传输。

### **3.7 Agent 升级管理**

| 消息类型                     | 方向            | 说明       |
| ------------------------ | ------------- | -------- |
| `agent.upgrade`          | Local → Agent | 下发升级任务   |
| `agent.upgrade.progress` | Agent → Local | 升级进度     |
| `agent.upgrade.result`   | Agent → Local | 升级结果     |
| `agent.shutdown`         | Local → Agent | 关闭 Agent |
| `agent.drain`            | Local → Agent | 停止接收新任务  |

### **3.8 通用命令响应**

| 消息类型             | 方向            | 说明      |
| ---------------- | ------------- | ------- |
| `command.ack`    | Agent → Local | 命令接收确认  |
| `command.result` | Agent → Local | 命令执行结果  |
| `event.ack`      | Local → Agent | 事件持久化确认 |

其中 `command.ack` 表示命令已经被接收，不代表任务已经执行成功。桌面端可以在 `agent.welcome` 中设置 `retryWhenBusy`，Agent 并发已满时以 `busy` 确认任务暂未接收，桌面端稍后重试原命令。

### **3.9 Agent Shell**

Agent Shell 复用已认证的 WSS 连接。未上报 `shell` 或 `enabled` 为 `false` 时禁用该入口。启用后，`allowlistEnabled` 为 `true` 时仅接受 `commands` 中的别名，空名单拒绝全部命令，同时禁用原生终端和文件操作。新版 Agent 的配置省略白名单开关时默认关闭白名单。

#### 原生终端与文件

启用 Shell 且未开启白名单时，新版 Agent 自动在 WSS 能力消息中上报 `shell.native=true`。该字段仅供控制端识别终端能力，配置文件只需设置 `shell.enabled=true`。Agent 独立校验 TLS 和本地策略。旧节点缺少该能力时，须升级 Agent 才能打开交互会话，不会回退到 SSH。

| 消息类型 | 方向 | 载荷 |
| --- | --- | --- |
| `terminal.call` | Local → Agent | 随机的 `sessionId`、`action` 和相关参数。每次请求使用独立的 `correlationId` |
| `terminal.reply` | Agent → Local | 原请求的 `correlationId`、`sessionId` 和可选的 `error`、`file` |
| `terminal.output` | Agent → Local | `correlationId` 等于 `sessionId`，`data` 为 Base64 编码的 PTY 输出 |
| `terminal.exit` | Agent → Local | 会话终止和可选错误，关联方式同输出 |

`open` 接受 `cols`、`rows`、`filesOnly` 和可选的 `hostFiles`。新控制端设置 `hostFiles: true`，若应答包含 `file.home`，则以该主机绝对路径作为初始目录。Windows 以 `/C:/dir` 表示盘符路径，`/` 用于列出磁盘。任一端未协商主机路径时仍以会话目录为虚拟根。

交互终端另支持 `input`（Base64 字节）与 `resize`。批量发送向所选会话分别提交 `input`，按会话处理应答。每个终端有 16 帧的独立输出窗口，每帧最多 32 KiB。控制端读取后通过 `ack` 返还 `credits`。`close` 和 `ack` 单向发送。会话及请求限于当前连接，不写入 Journal。

`file` 操作使用同一 WebSocket，在 `file` 字段中传递目录分页、创建、移动、删除、传输开始与传输分块请求。上传与下载使用独立的传输 ID 和顺序偏移，分块最大 256 KiB，结束时确认或取消。字段见 [文件协议](../../pkg/agentprotocol/files.go) 和 [终端协议](../../pkg/agentprotocol/terminal.go)。

#### 白名单命令

| 消息类型 | 方向 | 载荷 |
| --- | --- | --- |
| `shell.run` | Local → Agent | `{"name":"disk"}`，用新的 32 位十六进制 `correlationId` 标识本次命令 |
| `shell.cancel` | Local → Agent | `{}`，沿用原命令的 `correlationId` |
| `shell.update` | Agent → Local | `state`、可选的 `data`、`exitCode` 和 `error` |

Agent 按别名精确匹配本机配置。标准输出与标准错误合并，按序发送若干条 `RUNNING` 消息，再发送一条终态消息。控制端也读取终态中的 `data`。命令只属于当前会话，不进入任务 Journal 或命令重发队列，不参与断线对账。限制和部署示例见 [Agent Shell](usage.md#agent-shell)。

### **3.10 Agent 数据库**

数据库能力通过 `capabilities.database` 协商，字段为 `enabled`、`readOnly`、`fileAccess`、`maxSessions`、`idleMinutes`。未上报该字段时提示升级。只有开启该能力且经 TLS 认证的在线连接可以使用。使用[数据库消息定义](../../pkg/agentprotocol/database.go)和[传输结构](../../internal/agentwire/database.go)，与构建队列、文件传输令牌、Shell 通道相互独立。

| 消息 | 方向 | 关联及用途 |
| --- | --- | --- |
| `database.call` | 控制端 → Agent | `correlationId` 唯一标记本次请求。`operation` 取 `drivers`、`install`、`test`、`open`、`run` 或 `close` |
| `database.progress` | Agent → 控制端 | 以原请求 ID 汇报驱动下载进度，包含节点、驱动 ID、已下载与总字节数 |
| `database.reply` | Agent → 控制端 | 以原请求 ID 返回驱动列表或操作结果。错误信息可含 SQLState、驱动错误码与事务状态 |
| `database.cancel` | 控制端 → Agent | 以正在执行的请求 ID 取消该次操作，迟到的取消不能影响后续语句 |
| `database.expired` | Agent → 控制端 | 以会话 ID 通知空闲回收或工作进程退出 |

`open` 和 `test` 传递结构化的登录字段和驱动 ID。Agent 校验本地目标策略和驱动清单。JDBC 连接还会校验 JAR 摘要并构造 JDBC 地址。内置客户端使用 `引擎名@builtin`，无需 JDK、驱动下载或 JDBC 地址，禁止在通用 JDBC 模式下使用。`test` 完成后即关闭。`open` 成功后必须使用原 WebSocket 和对应的 `sessionId` 操作，断开后不可重用。桌面连接配置 ID 与该临时 ID 分离。数据库请求和结果均不进入持久化命令、日志、断线重试和事件补发流程。

`drivers` 为 JDBC 驱动返回的 `requiredJava` 是该驱动所需的最低 JDK 主版本。内置客户端返回 `installed=true`，引擎和能力以实际执行连接的节点为准。可选字段 `agentJava` 来自 Agent 用于 JDBC 的 JDK 安装目录，未识别时省略。面板据此推荐可用版本，响应不含本机文件路径。

列元数据中的可选字段 `scale` 表示精确数值的小数位数或时间类型的秒小数位数。字段值为 0 时保留整数或整秒精度。驱动没有提供该信息时省略此字段，客户端应保留未知状态。

`open` 和 `test` 可返回 `metadata`。其中 `namespaces` 按从外到内排列，`kind` 表示目录、库、模式或容器等逻辑层级。仅 `selectable=true` 的层可通过 `catalogs` 或 `schemas` 切换浏览范围。旧 Agent 省略 `metadata` 时，客户端使用内置清单。已返回的空数组表示没有对应能力。

`field` 为 `catalog` 或 `schema` 时绑定请求和对象中的同名字段，缺省时可使用固定的 `name`。`database` 表示连接配置中的库名，`context` 表示适配器从当前会话获取的上层名称。上层名称改变时，操作响应会携带更新后的 `metadata`，客户端需同步更新，即使数据库名没有变化。限定 SQL 名称仍由方言独立决定。

Doris 和 StarRocks 沿用 JDBC 的 `catalog` 传递数据库名，使用 `schema` 传递上层独立 Catalog 名。当 `namespaces` 声明可选的 `CATALOG` 层绑定 `schema` 时，用 `schemas` 列出可见 Catalog，用 `catalogs` 并传入 `schema` 列出该 Catalog 下的数据库。读取表、字段和 DDL 时同时传入两个字段，按 Catalog、数据库、对象的顺序分别引用标识符。浏览其他 Catalog 不切换 SQL 会话。旧 Agent 仅提供固定的 `context` 时，仍在当前 Catalog 内选择数据库。

`metadata.kinds` 列出连接支持的对象类型。`metadata.globals` 标出服务器级管理对象（`server`）、物理存储对象（`storage`）和数据库级对象（`database`）。数据库级对象按库读取一次，不继承下层模式。表和视图用 `tables`，其他对象用 `objects` 并指定 `objectType`。列表按 `search`、`offset`、`limit` 查询，`more=true` 时按本页实际返回的对象数推进偏移量。明确不支持的类型返回 SQLState `0A000`。

对象可带 `ownerTable` 和 `specificName`，分别标识同一范围内的所属关系对象和驱动提供的重载标识。不能从备注推断归属。`metadata.definitions` 列出可读取创建语句的非表对象类型。对这类对象请求 `ddl` 时用 `table` 传递原名，并原样带回 `objectType`、命名空间、`ownerTable` 和 `specificName`，避免同名触发器或重载函数串用定义。旧节点缺少能力声明时隐藏对应入口。`describe.foreignKeys` 保存有序的本地列与目标列对应关系，`describe.dependencies` 可另列直接依赖的对象。目前 PostgreSQL 视图和物化视图支持后者。字段缺失不代表已验证不存在依赖。

openGauss 和 GaussDB 在连接时读取 `SHOW sql_compatibility`，可选响应字段 `compatibility` 记录服务端报告的模式。桌面端根据当前会话的值选择 SQL 分句、标识符和模板规则。字段缺失时不推断 B 模式。重新连接时以新会话为准，配置中的引擎和驱动 ID 保持不变。

`run` 每次只执行一个动作。`catalogs`、`schemas`、`tables`、`objects`、`describe`、`ddl` 获取元数据，`query`、`batch`、`explain` 执行单条语句或指定的绑定批次，`fetch` 和 `release` 读取或释放前向游标，`begin`、`commit`、`rollback` 管理同一 JDBC 连接上的事务。参数和行数据使用字符串或 JSON 的 `null`。查询结果仅在 `more=true` 且持有有效游标时可继续取数。`truncated=true` 标明数据不完整，`nativeDdl=false` 表明 DDL 为重建结果。

`mongodb`、`redis`、`elasticsearch` 和 `influxdb` 共用连接与结果协议。`query` 的 `sql` 字段携带一条原生命令，按会话只读策略和该协议的命令范围校验。对象预览使用 `nativeRead`，即使会话可写也只允许读操作。结果上限为 1,000 行，单会话最多保留四个分页快照。`fetch` 消耗旧游标并按需返回新游标，翻页不会重放命令。内置协议不提供 JDBC 事务、批处理、建表设计或表结构请求。

表数据页的多行删除使用 `deleteRows` 动作。请求携带 `catalog`、`schema`、`table` 和单条参数化 `DELETE`，`paramTypes` 声明参数类型，`batch` 按选区顺序提供每条记录的主键和原始值匹配参数。每组参数须影响恰好一行，成功响应的 `affected` 为删除总行数。自动提交时在一次事务中执行，已有事务时使用保存点，出现冲突回滚本次操作。只读连接、无法提供所需事务能力的驱动和旧版 Agent 会拒绝批量删除。

`export` 在 Agent 端按只读规则检查单条 `SELECT`。控制端只保留当前数据页，并通过 `fetch` 取完所有行或通过 `release` 提前结束。正在自动提交的 PostgreSQL 连接会为这次全量导出开启临时只读事务，读取结束时回滚并恢复自动提交。用户已开启的事务保持原状。`inTransaction` 描述用户控制的事务。

每次调用的请求负载不得超过 2,800 KiB。分页、超时与 JDBC 缓冲差异见[工作进程说明](../database/jdbc-worker.md)。桌面端直接读写用户选定的文件，通过已有通道传输数据页或绑定参数。出现断线、取消或未确认的提交结果时，先核对数据库状态，禁止自动补发写操作。

## **四、核心消息 Payload 设计**

下面给出第一版需要实现的主要消息结构。

### **4.1 连接认证**

在 Agent 的 `agent.json` 填写 `listen`、`tlsCertFile` 和 `tlsKeyFile`。合并顶层 `agentId` 和 `controllers` 的所有 ID，在 `controllerCertificates` 中按 ID 分别登记 PEM 客户端叶证书。顶层口令可由 `BUILD_STUDIO_AGENT_PASSWORD` 提供。

SSH 原地更新会为当前控制端补登缺少的证书。迁移期间，`pendingControllerIds` 可列出已配置口令但尚未登记证书的 ID。待登记身份不进入 TLS 信任池，不能通过仅口令认证接入。至少有一个已绑定的身份才能启动，证书与待登记列表不能包含同一个 ID。

Agent 会在新 TLS 握手时检查配置文件的变化。桌面端通过 SSH 原子替换 `agent.json` 后，Agent 校验 ID、证书和待登记列表，仅刷新客户端证书信任配置。已建立的会话、运行中的口令和服务端密钥保持不变。无效配置不会替换当前有效的信任配置。SSH 在线登记支持已有待登记身份和已过期身份的原密钥续期，新增身份、更换密钥或撤销请修改配置并重启。Agent 监听端口不提供免认证的证书登记接口。

桌面端验证服务器证书、主机名和有效期，绑定证书时还校验叶证书是否完全一致。Agent 使用登记的客户端证书作为信任锚，验证客户端证书并按 Common Name 精确匹配对应的证书。缺失或未登记的证书在 TLS 握手时被拒绝。每次 WSS 升级或 HTTPS 传输前，Agent 再核对 Basic 用户名与证书中的 ID 和相应口令，失败返回 HTTP 401。

#### 自签名证书续期

BuildStudio 格式的自签名服务端证书和客户端证书分别续期一年和三年。默认续期窗口为到期前 30 天，检查间隔 6 小时。只允许原密钥、原身份和原证书用途，校验自签名、SAN 和有效期。服务端证书绑定不匹配时，首轮失败握手中取得的证书仅用于识别候选。符合续期条件后必须以候选证书为精确绑定，重新通过标准 TLS 验证才可使用。旧的过期绑定仅用于识别续期，不能作为过期对端的登录凭据。

| 请求 | 行为 |
| --- | --- |
| `GET /agent/v1/certificate` | 以当前 mTLS 身份和口令验证连接，成功返回 204 |
| `POST /agent/v1/certificate` | 以当前有效的 mTLS 身份和口令提交单张 PEM 客户端续期证书，最大 16 KiB。身份由 TLS 证书确定，服务端仅允许更新本机绑定，写入配置并热加载成功后返回 204 |

请求体过大返回 400，续期条件不符返回 403，配置锁冲突、绑定变化或写入失败返回 409。桌面端事先暂存新公钥证书。提交结果不确定时会用新证书重新建立连接并验证，成功后再完成本地切换。续期不传输私钥。

### **4.2 Agent 握手**

`agent.hello`

```
{
  "agentId": "agent-001",
  "agentVersion": "1.0.0",
  "protocolVersions": [1],
  "platform": {
    "os": "linux",
    "arch": "amd64",
    "hostname": "builder-01"
  },
  "activeTasks": [],
  "lastEventSequences": {}
}
```

`agent.welcome`

```
{
  "sessionId": "session-001",
  "protocolVersion": 1,
  "heartbeatInterval": 15,
  "serverTime": "2026-11-30T10:00:00Z"
}
```

### **4.3 心跳**

`agent.heartbeat`

```
{
  "resources": {
    "cpuCount": 8,
    "cpuUsage": 35.5,
    "memoryTotal": 17179869184,
    "memoryAvailable": 8589934592,
    "diskAvailable": 107374182400,
    "diskTotal": 214748364800
  },
  "host": {
    "uptimeSeconds": 86400,
    "processes": 126,
    "network": { "in": 2048, "out": 512 },
    "diskIO": { "in": 4096, "out": 1024 }
  },
  "runningTasks": 1,
  "maxConcurrency": 2
}
```

心跳间隔为 15 秒，连续 45 秒未收到心跳判定离线。`resources.diskTotal` 和 `diskAvailable` 对应工作区所在卷，单位为字节。可选的 [host 字段](../../pkg/agentprotocol/monitor.go) 上报运行时间、进程数、各卷和网卡计数，以及 Linux 的 1、5、15 分钟平均负载。`network` 的 `in/out` 表示接收与发送，`diskIO` 表示读取与写入，均为每秒字节数。计数不可用时省略相应字段。

WebSocket 原生 Ping/Pong 也要启用，应用层心跳则用于上报资源和任务状态。

### **4.4 任务下发**

`task.assign`

```
{
  "commandId": "cmd-001",
  "taskId": "task-001",
  "executionId": "execution-001",
  "attempt": 1,
  "specVersion": 1,
  "specHash": "sha256:xxxx",
  "requirements": {
    "os": "linux",
    "arch": "amd64"
  },
  "workspace": {
    "mode": "source_bundle",
    "path": "workspaces/task-001"
  },
  "toolchains": [
    {
      "name": "jdk",
      "version": "17"
    },
    {
      "name": "maven",
      "version": "3.9.9"
    }
  ],
  "steps": [
    {
      "stepId": "step-001",
      "type": "process",
      "executable": "mvn",
      "arguments": [
        "clean",
        "package"
      ],
      "workingDirectory": ".",
      "timeoutSeconds": 600
    }
  ],
  "artifacts": {
    "include": [
      "target/*.jar"
    ]
  },
  "timeoutSeconds": 3600
}
```

注意：

- `TaskSpec` 是已经解析完成的执行快照。
- 命令优先使用 executable + arguments，避免拼接 Shell 字符串。
- 敏感信息只传凭据引用或短期授权，不传明文密码。
- Agent 必须验证 `specHash`。
- `taskId + attempt` 作为任务幂等标识。

### **4.5 命令确认**

`command.ack`

```
{
  "commandId": "cmd-001",
  "status": "accepted",
  "message": ""
}
```

状态：

- `accepted`：已持久化并接受。
- `rejected`：拒绝执行。
- `duplicate`：重复命令，返回已有执行状态。

任务被拒绝时，可以返回具体原因，例如资源不足、工具链缺失、Agent 正在升级。

### **4.6 任务状态**

`task.state`

```
{
  "taskId": "task-001",
  "attempt": 1,
  "eventSeq": 1,
  "state": "RUNNING",
  "stepId": "step-001",
  "timestamp": "2026-11-30T10:00:00Z"
}
```

任务状态统一使用：

```
QUEUED
PREPARING
RUNNING
CANCELLING
SUCCEEDED
FAILED
CANCELLED
TIMED_OUT
INTERRUPTED
```

### **4.7 日志回传**

`task.log.batch`

```
{
  "taskId": "task-001",
  "attempt": 1,
  "records": [
    {
      "eventSeq": 10,
      "stepId": "step-001",
      "stream": "stdout",
      "timestamp": "2026-11-30T10:00:01Z",
      "data": "Building project..."
    },
    {
      "eventSeq": 11,
      "stepId": "step-001",
      "stream": "stderr",
      "timestamp": "2026-11-30T10:00:02Z",
      "data": "Warning: ..."
    }
  ]
}
```

建议日志批量发送，例如每 100ms 或累计 64KB 发送一次，以先达到的条件为准。

### **4.8 任务完成**

`task.result`

```
{
  "taskId": "task-001",
  "attempt": 1,
  "eventSeq": 100,
  "state": "SUCCEEDED",
  "exitCode": 0,
  "durationMs": 120000,
  "artifacts": [
    {
      "name": "app.jar",
      "size": 104857600,
      "sha256": "xxxxxxxx",
      "transferId": "transfer-001"
    }
  ],
  "error": null
}
```

最终状态必须由本地 BuildStudio 校验并持久化，Agent 不能直接修改本地 Execution 数据。

### **4.9 工具链安装**

`toolchain.install`

```
{
  "commandId": "cmd-002",
  "toolchainId": "jdk-17",
  "name": "jdk",
  "version": "17.0.12",
  "platform": "linux-amd64",
  "package": {
    "transferId": "transfer-002",
    "sha256": "xxxxxxxx"
  },
  "installType": "archive",
  "verifyCommand": "java",
  "verifyArguments": [
    "-version"
  ]
}
```

响应使用：

`toolchain.result`

```
{
  "commandId": "cmd-002",
  "toolchainId": "jdk-17",
  "status": "SUCCEEDED",
  "installedPath": "/opt/buildstudio-agent/toolchains/jdk/17.0.12",
  "version": "17.0.12",
  "error": null
}
```

常用版本安装使用 `toolchain.install`，包含 `name`、`version`、`platform` 和 `preset: true`。支持此命令的 Agent 在能力报告中声明 `toolPresets`，按本机预设决定安装来源、格式及校验方式，再用现有工具链状态和结果消息回报。

### **4.10 文件传输**

桌面端在分块上传并完成整文件校验后发送 `transfer.prepare`，再发送关联的 `task.assign` 或工具安装命令。传输描述包含 `transferId`、`direction`、`fileName`、`size`、`sha256`、`chunkSize`、`expiresAt` 和 `token`。方向沿用 Agent 视角，`download` 对应桌面端推送的源码或工具包，`upload` 对应桌面端拉取的制品。

Agent 将制品放入任务私有暂存区，在 `task.result` 中报告名称、大小、SHA-256、相对路径、步骤 ID、传输 ID 和传输令牌。桌面端拉取、校验并归档制品，然后确认终态事件。Agent 收到终态确认后清理暂存制品。

## **五、HTTP 文件传输接口**

Agent 提供下列 HTTP 接口。文件请求使用 Basic 认证，除创建传输外还带上 `X-BuildStudio-Transfer-Token`。

| 方法 | 地址 | 作用 |
| --- | --- | --- |
| POST | `/agent/v1/transfers` | 登记源码或工具包传输描述，重复请求可续传 |
| GET | `/agent/v1/transfers/{id}` | 查询已收到的分块及完成状态 |
| PUT | `/agent/v1/transfers/{id}/chunks/{index}` | 上传分块，附带 `X-Chunk-SHA256` |
| POST | `/agent/v1/transfers/{id}/complete` | 校验完整文件并提交 |
| GET | `/agent/v1/transfers/artifacts/{taskId}.{attempt}/{id}/content` | 下载制品分块 |

分块大小为 4 MiB，单文件上限为 16 GiB。桌面端下载时使用 `Range` 和 `X-Chunk-Offset`，Agent 返回分块 SHA-256，下载完成后再校验文件 SHA-256。传输路径由任务、执行尝试和服务端缓存标识定位。

## **六、Go 内部接口设计**

建议把协议 DTO 和业务接口分开。

### **6.1 Worker 接口**

本地和远程 Worker 统一实现：

```
type Worker interface {
    ID() string

    Type() WorkerType

    Snapshot(ctx context.Context) (WorkerSnapshot, error)

    Submit(ctx context.Context, task TaskSpec) error

    Cancel(ctx context.Context, ref TaskRef) error

    Query(ctx context.Context, ref TaskRef) (TaskStatus, error)
}

type WorkerType string

const (
    WorkerLocal  WorkerType = "local"
    WorkerRemote WorkerType = "remote"
)
```

### **6.2 Agent 连接管理接口**

本地 BuildStudio 使用：

```
type AgentConnections interface {
    Start(ctx context.Context) error

    Stop(ctx context.Context) error

    Send(ctx context.Context, agentID string, msg Envelope) error

    IsOnline(agentID string) bool
}
```

### **6.3 Agent Session 接口**

```
type AgentSession interface {
    AgentID() string

    SessionID() string

    Send(ctx context.Context, msg Envelope) error

    Close() error
}
```

SessionManager 负责维护 Agent 与连接会话的映射关系。

### **6.4 Agent Runtime 接口**

远程 Agent 内部：

```
type AgentRuntime interface {
    Start(ctx context.Context) error

    Stop(ctx context.Context) error
}
```

### **6.5 Task Manager 接口**

```
type TaskManager interface {
    Submit(ctx context.Context, task TaskSpec) error

    Cancel(ctx context.Context, ref TaskRef) error

    Query(ctx context.Context, ref TaskRef) (TaskStatus, error)

    Recover(ctx context.Context) error
}
```

负责任务接收、幂等检查、持久化、调度、取消和恢复。

### **6.6 Task Executor 接口**

```
type TaskExecutor interface {
    Execute(
        ctx context.Context,
        task TaskSpec,
        reporter TaskReporter,
    ) (TaskResult, error)
}
```

```
type TaskReporter interface {
    State(state TaskState) error

    Progress(progress TaskProgress) error

    Log(record LogRecord) error
}
```

### **6.7 工具链接口**

```
type ToolchainManager interface {
    Inspect(ctx context.Context) ([]ToolchainInfo, error)

    Install(ctx context.Context, spec ToolchainSpec) error

    Remove(ctx context.Context, id string) error
}
```

### **6.8 能力检测接口**

```
type CapabilityProvider interface {
    Snapshot(ctx context.Context) (AgentCapabilities, error)
}
```

第一阶段不需要把所有内部模块都抽象成接口。只在本地和远程需要统一实现、或者确实存在多种实现时定义接口。

## **七、可靠性与消息处理规则**

这部分建议作为协议强制规范。

### **7.1 命令生命周期**

```
PENDING
   |
   v
SENT
   |
   v
ACKNOWLEDGED
   |
   v
EXECUTING
   |
   v
SUCCEEDED / FAILED
```

`command.ack` 只确认接收，不代表执行成功。

为了避免重复设计，第一版不必同时实现 `task.accepted`，统一使用 `command.ack` 确认任务接收，再通过 `task.state` 上报执行状态。

### **7.2 消息幂等**

- 命令使用 `commandId` 唯一标识。
- 任务使用 `taskId + attempt` 唯一标识。
- 重复收到任务不能重复启动进程。
- 每个任务的事件使用递增 `eventSeq`。
- 本地持久化事件后发送 `event.ack`。
- Agent 只删除已确认的本地事件。

`event.ack` 示例：

```
{
  "taskId": "task-001",
  "attempt": 1,
  "throughSequence": 100
}
```

### **7.3 断线恢复**

Agent 重连发送：

`agent.resume`

```
{
  "activeTasks": [
    {
      "taskId": "task-001",
      "attempt": 1,
      "state": "RUNNING",
      "lastEventSeq": 100
    }
  ]
}
```

本地返回每个任务已持久化的最大事件序号，Agent 补传尚未确认的事件。

## **八、Agent 状态定义**

Agent 状态：

```
PENDING_APPROVAL
ONLINE
OFFLINE
DISABLED
UPDATING
REVOKED
```

任务状态：

```
QUEUED
PREPARING
RUNNING
CANCELLING
SUCCEEDED
FAILED
CANCELLED
TIMED_OUT
INTERRUPTED
```

注意：Agent OFFLINE 不代表任务已经失败，必须通过重新连接后的任务状态对账确认。

## **九、代码目录建议**

```
buildstudio/
├── cmd/
│   ├── buildstudio/
│   └── buildstudio-agent/
│
├── pkg/
│   └── agentprotocol/
│       ├── envelope.go
│       ├── message.go
│       ├── command.go
│       ├── task.go
│       ├── event.go
│       ├── transfer.go
│       └── capability.go
│
├── internal/
│   ├── agent/
│   │   ├── connections/
│   │   ├── session/
│   │   ├── dispatcher/
│   │   └── registry/
│   │
│   ├── workers/
│   │   ├── local/
│   │   └── remote/
│   │
│   ├── runtime/
│   │   ├── connection/
│   │   ├── task/
│   │   ├── executor/
│   │   ├── workspace/
│   │   ├── toolchain/
│   │   ├── transfer/
│   │   └── reporter/
│   │
│   └── infrastructure/
│       ├── websocket/
│       ├── transfer/
│       ├── journal/
│       └── security/
```

## **十、第一版实际开发范围**

不要一次实现全部消息类型，建议先完成以下协议闭环。

P0 必须实现

| 模块   | 消息类型                                                                          |
| ---- | ----------------------------------------------------------------------------- |
| 直连握手 | `agent.hello`、`agent.welcome` |
| 心跳   | `agent.heartbeat`、`agent.ping`、`agent.pong`                                   |
| 能力   | `agent.capabilities.report`                                                   |
| 任务   | `task.assign`、`task.cancel`、`task.query`                                      |
| 确认   | `command.ack`、`command.result`                                                |
| 执行   | `task.state`、`task.progress`、`task.log.batch`、`task.result`                   |
| 恢复   | `agent.resume`、`agent.resume.result`、`event.ack`                              |
| 工具链  | `toolchain.inspect`、`toolchain.install`、`toolchain.report`、`toolchain.result` |
| 文件   | `transfer.prepare`、`transfer.progress`、`transfer.complete`、`transfer.failed`  |

其他插件管理、Agent 升级、配置更新等作为后续扩展。

**最终建议：先固定 Envelope、消息类型、TaskSpec、事件序号和幂等规则，再接入桌面端连接管理和 Agent Runtime。** 这五项是整个协议的基础，后续扩展功能时尽量不要改变其语义。

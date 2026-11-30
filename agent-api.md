# **BuildStudio Agent 接口与 WebSocket 协议设计**

建议将 Agent 通信协议定义为独立的 `buildstudio-agent-protocol`，由本地 BuildStudio 和远程 Agent 共同使用。

整体采用：

- **WebSocket**：命令下发、心跳、状态、日志、进度、结果回传。
- **HTTP/HTTPS**：工具链、源码、插件、制品等大文件传输。
- **JSON**：统一消息格式。
- **Go Interface**：定义 Agent、Worker、任务执行器等内部接口。

第一版不需要引入 gRPC、MQ 或 Redis。

## **一、通信架构**

![通信架构.png](%E9%80%9A%E4%BF%A1%E6%9E%B6%E6%9E%84.png)

### **1.1 WebSocket 连接**

Agent 主动连接本地 Gateway：

```
GET /agent/v1/ws
Upgrade: websocket
Connection: Upgrade
```

例如：

```
wss://192.168.1.100:18765/agent/v1/ws
```

连接要求：

- TLS 加密。
- 后续连接使用 mTLS。
- 首次连接使用一次性配对码完成注册。
- 支持自动重连、心跳、协议版本协商。
- 一个 Agent 同时只允许一个有效控制会话，重连时替换旧会话。

WebSocket 只负责控制消息，不建议直接传输大型文件。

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
4. Agent 身份以认证证书为准，不信任客户端自行填写的 Agent ID。
5. 未识别的消息类型返回标准错误，不允许直接执行未知命令。
6. 协议升级通过版本协商实现，不能直接修改已有字段语义。

## **三、WebSocket 消息类型设计**

建议将消息类型分为以下 8 类。

### **3.1 Agent 注册与连接管理**

| 消息类型                  | 方向            | 说明          |
| --------------------- | ------------- | ----------- |
| `agent.register`      | Agent → Local | 首次注册        |
| `agent.registered`    | Local → Agent | 注册成功        |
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

实际文件内容通过 HTTP(S) 传输，不通过这些 JSON 消息传输。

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

其中 `command.ack` 表示命令已经被接收，不代表任务已经执行成功。

## **四、核心消息 Payload 设计**

下面给出第一版需要实现的主要消息结构。

### **4.1 Agent 注册**

Agent 首次连接发送：

`agent.register`

```
{
  "pairCode": "ONE_TIME_CODE",
  "agentName": "linux-builder-01",
  "agentVersion": "1.0.0",
  "publicKey": "BASE64_PUBLIC_KEY",
  "platform": {
    "os": "linux",
    "arch": "amd64"
  }
}
```

本地响应：

`agent.registered`

```
{
  "agentId": "agent-001",
  "certificate": "CLIENT_CERTIFICATE",
  "expiresAt": "2027-11-30T00:00:00Z"
}
```

注册完成后，Agent 保存证书，后续使用 mTLS 认证。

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
    "cpuUsage": 35.5,
    "memoryTotal": 17179869184,
    "memoryAvailable": 8589934592,
    "diskAvailable": 107374182400
  },
  "runningTasks": 1,
  "maxConcurrency": 2
}
```

心跳建议 15 秒一次，连续 45 秒未收到心跳判定离线。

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

### **4.10 文件传输**

`transfer.prepare`

```
{
  "transferId": "transfer-001",
  "direction": "upload",
  "fileName": "app.jar",
  "size": 104857600,
  "sha256": "xxxxxxxx",
  "chunkSize": 8388608,
  "expiresAt": "2026-11-30T11:00:00Z",
  "uploadUrl": "https://192.168.1.100:18765/agent/v1/transfers/transfer-001/content"
}
```

方向定义：

- `upload`：Agent 上传到 BuildStudio。
- `download`：Agent 从 BuildStudio 下载。

大文件使用 HTTP(S) 分块传输，WebSocket 只负责传输任务通知和状态。

## **五、HTTP 文件传输接口**

建议本地 Gateway 同时提供 HTTPS 文件服务。

| 方法     | 地址                                        | 作用      |
| ------ | ----------------------------------------- | ------- |
| GET    | `/agent/v1/transfers/{id}`                | 查询传输状态  |
| GET    | `/agent/v1/transfers/{id}/content`        | 下载文件    |
| PUT    | `/agent/v1/transfers/{id}/chunks/{index}` | 上传文件分块  |
| POST   | `/agent/v1/transfers/{id}/complete`       | 完成上传并校验 |
| DELETE | `/agent/v1/transfers/{id}`                | 取消传输    |

要求：

- 使用短期传输 Token。
- Token 绑定 Agent、任务、文件及传输方向。
- 支持分块校验和断点续传。
- 文件传输完成后校验 SHA-256。
- 使用临时文件，校验成功后原子归档。
- 不允许通过传输接口访问任意本地文件路径。

工具链和源码下发时，由 Agent 主动下载；构建制品回传时，由 Agent 主动上传。这样不需要本地主动连接远程机器。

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

### **6.2 Agent Gateway 接口**

本地 BuildStudio 使用：

```
type AgentGateway interface {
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
│   │   ├── gateway/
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
| 注册连接 | `agent.register`、`agent.registered`、`agent.hello`、`agent.welcome`             |
| 心跳   | `agent.heartbeat`、`agent.ping`、`agent.pong`                                   |
| 能力   | `agent.capabilities.report`                                                   |
| 任务   | `task.assign`、`task.cancel`、`task.query`                                      |
| 确认   | `command.ack`、`command.result`                                                |
| 执行   | `task.state`、`task.progress`、`task.log.batch`、`task.result`                   |
| 恢复   | `agent.resume`、`agent.resume.result`、`event.ack`                              |
| 工具链  | `toolchain.inspect`、`toolchain.install`、`toolchain.report`、`toolchain.result` |
| 文件   | `transfer.prepare`、`transfer.progress`、`transfer.complete`、`transfer.failed`  |

其他插件管理、Agent 升级、配置更新等作为后续扩展。

**最终建议：先固定 Envelope、消息类型、TaskSpec、事件序号和幂等规则，再开始实现 Gateway 和 Agent Runtime。** 这五项是整个协议的基础，后续扩展功能时尽量不要改变其语义。
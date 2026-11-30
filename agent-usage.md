# BuildStudio 远程 Agent 部署与使用

BuildStudio 桌面端负责预览、调度和保存执行记录。桌面端主动连接独立 Agent，并从 Agent 拉取制品。Agent 连接断开时，已接收的任务继续执行。

## 构建与配置

在仓库根目录构建 Agent。Windows 的输出文件可命名为 `bin/buildstudio-agent.exe`。

```sh
go build -o bin/buildstudio-agent ./cmd/buildstudio-agent
```

1. 在桌面端「远程 Agent」添加节点，填写地址（例如 `http://192.168.1.10:18765`）、名称、标签和并发数，点击「生成口令」并保存。保存后复制配置字段。
2. 在远程机器创建 `agent.json`，填入节点 ID 和口令，再把 `listen` 设为 Agent 主机上桌面端可达的内网地址。同机联调可使用 `127.0.0.1:18765`。默认数据目录位于运行用户配置目录的 `BuildStudioAgent` 下，也可用 `--home` 指定绝对路径。
3. 启动 `buildstudio-agent --home <绝对路径>`，回到桌面端点击「测试连接」。HTTP 和 WebSocket 共用监听端口与 Basic 凭据。把明文 HTTP 连接部署在受信内网或 VPN 中。

```json
{
  "listen": "192.168.1.10:18765",
  "agentId": "0123456789abcdef0123456789abcdef",
  "password": "从桌面端保存后的弹窗复制",
  "maxConcurrency": 2
}
```

`BUILD_STUDIO_AGENT_PASSWORD` 可覆盖配置文件中的口令。使用环境变量时可省略 `password` 字段。编辑现有节点时，口令留空沿用已保存值。重新生成后，在 Agent 更新口令并重启服务。

从旧版升级时，等在途任务完成后更新两端。在原节点填写直连地址和口令，Agent 继续使用原数据目录与节点 ID。这样可保留标签配置、任务历史、已归档制品和托管工具。

`workDir` 可设置任务工作区根目录的绝对路径。`authorizedDirectories` 是别名到绝对目录的映射，例如 `{"source":"D:/checkout"}`。`systemTools` 可补充需要通过节点 `PATH` 探测的工具名称。`redactEnv` 可列出用于日志脱敏的节点环境变量名称。控制端和 Agent 两侧并发限制同时生效。

Agent 以启动它的账户权限执行构建。长期运行时为该账户单独配置数据目录、工具和工作区权限。工作区按任务分目录，源码和文件传输路径受工作区限制。命令与脚本本身拥有运行账户的系统权限。控制端已保存的业务凭据仍由本机组件读取，远程任务支持无需控制端凭据的构建。

### 常驻运行

- Windows Service 使用服务名 `BuildStudioAgent`，程序参数为 `--service --home <绝对路径>`。在服务管理器中将登录账户设置为拥有 Agent 数据和工作区权限的专用普通账户。将连接口令配置给该运行账户。
- Linux 使用 systemd 单元。`ExecStart` 填写 Agent 绝对路径和 `--home`，`User` 填写专用普通账户，`Restart=on-failure` 处理异常退出。可按部署需求设置 `MemoryMax` 和 `CPUQuota`。
- macOS 使用专用普通用户的 launchd LaunchAgent。`ProgramArguments` 依次填写可执行文件路径、`--home` 和数据目录，设置 `RunAtLoad`。需要自动拉起时启用 `KeepAlive`。

## 分发工具与开始构建

1. 在所选节点的「工具链」点击「检测」，查看节点 `PATH` 中的系统工具和已安装的托管版本。
2. 要分发托管版本，选择控制端工具目录中的工具定义，填写版本、ZIP 或 TAR.GZ、可信 SHA-256 以及包内可执行文件相对路径。安装包可来自控制端文件或 Agent 可访问的 HTTPS 地址。可填写验证参数，例如 `--version`。同一工具可保留多个版本。运行中的任务会保护其引用的托管版本。
3. 在项目或流水线中点击运行，选择本机、指定 Agent、按节点标签匹配或自动选择 Agent。控制端根据平台、工具版本、标签、所需能力和可用容量选择节点。预览确认后，整次执行绑定到所选节点。
4. 选择源码模式。本地源码包包含项目工作目录的普通文件和子目录，跳过 `.git`。Git 模式以预览的 Commit 为准，从无内嵌凭据的 HTTPS 仓库拉取。授权目录通过节点配置的别名选取，复制到独立任务目录。独立流水线默认使用空工作区。
5. 加入「制品归档」步骤，指定构建产物规则。到执行中心查看实时日志、状态和取消操作。在制品管理中查看已归档文件及其 SHA-256。

远程预览支持本地命令、Shell、Python、JavaScript、Groovy、Taskfile 和制品归档。发布、凭证组件、关联工作流、制品删除继续通过本机入口执行。托管工具按任务设置 `PATH`，固定版本的解释器和工具直接使用安装目录。

## 恢复与首版协议约定

- 节点重新连接后用 `agent.resume` 对账。Agent 根据控制端确认的事件序号补传 Journal。控制端重启后会继续接收远程任务状态。Agent 进程异常退出后，重启将原执行标为 `INTERRUPTED`，保留历史日志和幂等记录。
- 控制信令沿用 `agent-api.md` 的 Envelope。桌面端上传源码和工具包，Agent 发送制品清单，桌面端拉取并归档。传输双方使用分块和文件 SHA-256 校验，支持断点续传。
- 已接收任务的取消命令持久化，Agent 重连后继续接收。执行中心显示远程终态，以控制端校验、归档和持久化的结果为准。
- 首版范围和待办见 [改造进度](agent-progress.md)。

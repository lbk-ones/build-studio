# BuildStudio 远程 Agent 部署与使用

BuildStudio 桌面应用负责预览、调度和保存执行记录。独立 Agent 连接控制端，使用节点上的工具执行任务，并回传日志与制品。关闭网关或暂时掉线时，已接收的远程任务继续运行。

## 构建与开启网关

在仓库根目录构建 Agent。Windows 的输出文件可命名为 `bin/buildstudio-agent.exe`。

```sh
go build -o bin/buildstudio-agent ./cmd/buildstudio-agent
```

启动桌面应用前配置网关监听地址和 Agent 实际访问的主机名。下面的例子可用于同机联调。

```powershell
$env:BUILD_STUDIO_AGENT_LISTEN = '127.0.0.1:18765'
$env:BUILD_STUDIO_AGENT_HOST = '127.0.0.1'
.\bin\buildstudio.exe
```

跨机器部署时，监听地址使用控制端的可达地址或 `0.0.0.0:18765`，`BUILD_STUDIO_AGENT_HOST` 填写实际连接使用的 DNS 名称或 IP，Agent 所在网络需要能访问该端口。网关 CA 由控制端生成，公开证书位于桌面数据目录的 `agent-gateway/ca.crt`。

## 配对和运行

1. 在「远程 Agent」添加节点，设置名称、标签和并发数，生成一次性配对码。
2. 在 Agent 数据目录保存 CA 公共证书为 `ca.crt`，创建 `agent.json`。默认数据目录位于当前用户配置目录的 `BuildStudioAgent` 下。也可用 `--home` 指定绝对路径。
3. 为 Agent 运行账户设置 `BUILD_STUDIO_AGENT_PAIR_CODE`，执行 `buildstudio-agent --home <绝对路径> --pair`。成功后清除环境变量，再执行 `buildstudio-agent --home <绝对路径>`。后续连接复用保存的客户端证书和私钥。
4. 回到控制端，确认节点在线，点击「测试连接」。

```json
{
  "gateway": "wss://127.0.0.1:18765/agent/v1/ws",
  "name": "ci-builder",
  "maxConcurrency": 2
}
```

`workDir` 可设置任务工作区根目录的绝对路径。`authorizedDirectories` 是别名到绝对目录的映射，例如 `{"source":"D:/checkout"}`。`systemTools` 可补充需要通过节点 `PATH` 探测的工具名称。`redactEnv` 可列出用于日志脱敏的节点环境变量名称。控制端和 Agent 两侧并发限制同时生效。

Agent 以启动它的账户权限执行构建。长期运行时为该账户单独配置数据目录、工具和工作区权限。工作区按任务分目录，源码和文件传输路径受工作区限制。命令与脚本本身拥有运行账户的系统权限。控制端已保存的业务凭据仍由本机组件读取，远程任务支持无需控制端凭据的构建。

### 常驻运行

- Windows Service 使用服务名 `BuildStudioAgent`，程序参数为 `--service --home <绝对路径>`。在服务管理器中将登录账户设置为拥有 Agent 数据和工作区权限的专用普通账户。先用同一账户完成配对。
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
- 控制信令沿用 `agent-api.md` 的 Envelope。下载使用 `transfer.prepare`，上传制品通过 `POST /agent/v1/transfers` 登记任务制品清单并获取短期传输凭据。之后使用协议中的状态、分块上传和完成接口。下载分块使用 HTTP Range 和 `X-Chunk-Offset`，传输双方验证分块及文件 SHA-256。
- 已接收任务的取消命令持久化，Agent 重连后继续接收。执行中心显示远程终态，以控制端校验、归档和持久化的结果为准。
- 首版范围和待办见 [改造进度](agent-progress.md)。

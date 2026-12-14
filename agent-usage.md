# BuildStudio 远程 Agent 部署与使用

BuildStudio 桌面端负责预览、调度和保存执行记录。桌面端主动连接独立 Agent，并从 Agent 拉取制品。Agent 连接断开时，已接收的任务继续执行。

## 构建与配置

可从与控制端同版本的 GitHub Release 下载 `buildstudio-agent-` 开头的对应平台包。选择 Agent 所在机器的系统和 CPU 架构。也可在仓库根目录用 Go 独立构建 Agent。

```sh
go build -o bin/buildstudio-agent.exe ./cmd/buildstudio-agent
```

如需设置版本或交叉构建，使用 `task build:agent GOOS=linux ARCH=arm64 VERSION=0.1.0`。Windows 可执行文件使用 `.exe` 扩展名。

1. 配置新 Agent 时，在桌面端「远程 Agent」点击「创建节点」，复制包含固定 `agentId` 和随机 `password` 的 JSON 模板。生成模板只准备配置。已有 Agent 直接使用原配置。
2. 在远程机器保存模板为 `agent.json`。`listen` 默认是 `0.0.0.0:18765`，监听所有 IPv4 网卡。只供本机访问时可改为 `127.0.0.1:18765`。默认数据目录位于运行用户配置目录的 `BuildStudioAgent` 下，也可用 `--home` 指定绝对路径。
3. 启动 `buildstudio-agent --home <绝对路径>`。回到桌面端点击「添加节点」，填写 Agent 地址（例如 `http://192.168.1.10:18765`）、原节点 ID 和口令，保存后点击「测试连接」。HTTP 和 WebSocket 共用监听端口与 Basic 凭据。把明文 HTTP 连接部署在受信内网或 VPN 中。

```json
{
  "listen": "0.0.0.0:18765",
  "tlsCertFile": "",
  "tlsKeyFile": "",
  "shell": { "enabled": false, "allowlistEnabled": false, "allowlist": {} },
  "agentId": "0123456789abcdef0123456789abcdef",
  "password": "从创建节点的 JSON 模板复制",
  "controllers": {},
  "workDir": "",
  "maxConcurrency": 10,
  "authorizedDirectories": {},
  "redactEnv": [],
  "systemTools": []
}
```

`BUILD_STUDIO_AGENT_PASSWORD` 可覆盖配置文件中的口令。使用环境变量时可省略 `password` 字段。编辑现有节点时，口令留空沿用已保存值。更换口令时，在两端填写同一个新口令，沿用原节点 ID，并重启 Agent。

从旧版升级时，等在途任务完成后更新两端。在原节点填写直连地址和口令，Agent 继续使用原数据目录与节点 ID。这样可保留标签配置、任务历史、已归档制品和托管工具。

`workDir` 可设置任务工作区根目录的绝对路径。`authorizedDirectories` 是别名到绝对目录的映射，例如 `{"source":"D:/checkout"}`。`systemTools` 可补充需要通过节点 `PATH` 探测的工具名称。`redactEnv` 可列出用于日志脱敏的节点环境变量名称。控制端和 Agent 两侧并发限制同时生效。

Agent 以启动它的账户权限执行构建。长期运行时为该账户单独配置数据目录、工具和工作区权限。工作区按任务分目录，源码和文件传输路径受工作区限制。命令与脚本本身拥有运行账户的系统权限。控制端已保存的业务凭据仍由本机组件读取，远程任务支持无需控制端凭据的构建。

### 为节点生成证书

若服务器已有覆盖访问域名或 IP 且受桌面系统信任的 HTTPS 证书，直接使用该证书即可。需要自签名证书时，按以下步骤配置。

1. 打开「远程运维 → 远程 Agent → 生成证书」，也可以先点击节点卡片再生成，此时会预填节点地址。填写桌面端实际访问的域名、IP 或完整地址，点击「生成并保存」并选择本机目录。不要填写监听地址 `0.0.0.0`。
2. 在新建的独立子目录中找到 `server.crt` 和 `server.key`，通过安全通道将两者传到 Agent 主机。限制私钥文件的访问权限，只让运行 Agent 的账户和必要的管理员读取。将服务器上的两个绝对路径分别填入 `agent.json` 的 `tlsCertFile` 和 `tlsKeyFile`，然后在空闲时重启 Agent。
3. 在生成结果中点击「用于此节点」或「用于添加节点」，核对 HTTPS 地址和端口后保存，也可以在节点编辑表单中点击「选择证书」导入 `server.crt`。其他控制端只需分发公开证书，核对指纹并分别绑定。保存后可从节点详情中测试连接。

生成的证书针对单个主机，有效期一年。绑定只影响当前节点，连接会校验主机名、有效期和证书本身。更新证书时请同步更换各控制端的绑定。改用系统信任的证书时，在编辑节点中选择「恢复系统信任」并保存。

### Agent Shell

「远程运维 → Agent Shell」根据服务器上 `agent.json` 的两个独立开关显示交互终端或白名单命令。总开关和白名单开关都默认关闭。

| `shell.enabled` | `shell.allowlistEnabled` | 点击节点卡片后 |
| --- | --- | --- |
| `false` | 任意 | 不开放 Agent Shell |
| `true` | `false` 或省略 | 选择该主机的 SSH 凭证登录。按 SSH 账户权限交互执行命令，无需配置白名单 |
| `true` | `true` | 只能执行 `shell.allowlist` 中的命令，空名单拒绝全部命令 |

**升级提示** 旧版 Agent 没有上报白名单开关时，桌面端会按白名单模式处理。升级 Agent 前，如需保留已有白名单行为，请在原 `shell` 对象中加上 `"allowlistEnabled": true`。新版 Agent 不会根据名单内容自动开启白名单。

#### SSH 交互模式

请在服务器开启 SSH 服务，并在「凭证管理」中为节点添加 SSH / SFTP 凭证。主机名或 IP 要和控制端登记的 Agent 地址相同，端口填写实际 SSH 端口。例如 Agent 地址为 `https://builder.example.com:18765`，SSH 地址可以是 `builder.example.com:22`。此模式由桌面端直接连接 SSH 服务，Agent 口令不能替代 SSH 凭证，SSH 登录信息也不会传给 Agent。

将以下配置合并到原文件，修改证书路径并重启 Agent。控制端使用 HTTPS 地址登记节点。进入「Agent Shell」后点击对应的节点和凭证卡片即可连接。返回列表会保留会话。Agent 断开或切换到白名单模式时，本入口的 SSH 会话会断开。独立「SSH 终端」中的会话不受这两个开关控制。

```json
{
  "tlsCertFile": "/etc/buildstudio/tls/server.crt",
  "tlsKeyFile": "/etc/buildstudio/tls/server.key",
  "shell": { "enabled": true, "allowlistEnabled": false }
}
```

#### 白名单模式

1. 在服务器上更新 Agent，把下面的字段合并到原有的 `agent.json`。保留原有身份、工作目录和其他配置。证书和私钥使用 PEM 格式，可按上面的步骤生成并绑定证书。
2. 按服务器上的实际路径填写白名单。键是命令别名，值的第一项是程序绝对路径，其余项是各自独立的固定参数。Windows 可用 `"hostname": ["C:/Windows/System32/hostname.exe"]`。不要将口令写入别名或参数。
3. 在空闲时重启 Agent。启用 TLS 后原端口只接受 HTTPS 和 WSS。所有控制端都要将节点地址改为 HTTPS，如 `https://builder.example.com:18765`。如果旧口令曾经通过明文网络传输，建议同时轮换口令。
4. 在「Agent Shell」中点击可用节点的卡片，或从「远程 Agent」的节点详情直接进入。选择命令或输入别名，按 Enter 执行。Tab 补全唯一匹配项，上下方向键可查找本次页面内的历史命令。返回列表不会中止运行中的命令，重新打开该节点可继续查看输出。

```json
{
  "tlsCertFile": "/etc/buildstudio/tls/server.crt",
  "tlsKeyFile": "/etc/buildstudio/tls/server.key",
  "shell": {
    "enabled": true,
    "allowlistEnabled": true,
    "allowlist": {
      "uptime": ["/usr/bin/uptime"],
      "disk": ["/bin/df", "-h"]
    }
  }
}
```

Agent 启用 Shell 时必须配置 TLS 证书对。连接使用 TLS 1.3 会话密钥对请求和实时输出进行对称加密。空白名单拒绝所有命令，最多配置 256 个别名。别名区分大小写，以英文字母或数字开头，可包含字母、数字、点、下划线、短横线，最长 80 个字符。桌面端只发送别名，节点按完整名称查表，不接受追加参数。多个控制端共用同一白名单。

每次运行都使用独立临时目录，占用一个节点并发名额。命令按 Agent 账户权限运行，白名单只约束这个入口，不改变已有构建任务的权限。请用低权限专用账户，只配置可信且不需要交互的程序。Agent 会对口令及 `redactEnv` 中的值脱敏。命令最长运行 2 分钟，合并输出超过 4 MiB 会停止。界面保留最近一段文本，可复制本次完整接收的输出。停止命令、断开控制连接或退出程序会结束对应进程树，重连不重发。服务日志会记录控制端 ID、命令别名、执行 ID 和状态，不记录命令输出。

### 一个 Agent 配置多个控制端

节点 ID 按控制端登记的 Agent 节点分配，在「远程运维 → 远程 Agent」可查看。编辑节点或重连会沿用原 ID。移除后可用原 ID 重新添加，继续关联原执行历史。

在每个控制端的「远程 Agent」点击「创建节点」，分别生成节点 ID 和连接口令。把各组 ID 和口令登记在 Agent 的 `controllers` 对象里。启动 Agent 后，在各控制端通过「添加节点」登记同一个 Agent 地址与各自的 ID 和口令。下例适用于新建 Agent，节点 ID 和口令使用各控制端实际生成的值。

```json
{
  "listen": "192.168.1.10:18765",
  "maxConcurrency": 2,
  "controllers": {
    "0123456789abcdef0123456789abcdef": "第一台控制端生成的口令",
    "fedcba9876543210fedcba9876543210": "第二台控制端生成的口令"
  }
}
```

已有 Agent 首次升级时保留原来的顶层 `agentId` 和 `password`，把其他控制端添加到 `controllers`。这样旧任务、命令与可用制品会归属原控制端。顶层口令仍可由 `BUILD_STUDIO_AGENT_PASSWORD` 提供。修改配置后在空闲时重启 Agent。

每个节点 ID 维持一条独立控制会话。同一身份重连会接管自己的旧会话，其他控制端继续在线。任务、日志、取消、恢复和文件传输归各自的控制端。各控制端共享 `maxConcurrency` 和托管工具链，桌面端为节点设置的并发数仍然生效。使用新版桌面端时，共享容量已满的任务留在队列中等待。

不同控制端的构建脚本仍以同一个 Agent 系统账户运行，适用于互相信任的控制端。

在桌面端「设置」可查看并复制本机的数据路径，也可展开 Agent 目录明细。Agent 默认把工作区放在 `workspaces/<节点 ID>/`，任务日志、命令记录和接收文件放在 `controllers/<节点 ID>/`，各控制端共用 `toolchains/`。旧版数据继续由原控制端使用 `journal/` 和 `transfers/incoming/`。

### 常驻运行

- Windows Service 使用服务名 `BuildStudioAgent`，程序参数为 `--service --home <绝对路径>`。在服务管理器中将登录账户设置为拥有 Agent 数据和工作区权限的专用普通账户。将连接口令配置给该运行账户。
- Linux 使用 systemd 单元。`ExecStart` 填写 Agent 绝对路径和 `--home`，`User` 填写专用普通账户，`Restart=on-failure` 处理异常退出。可按部署需求设置 `MemoryMax` 和 `CPUQuota`。
- macOS 使用专用普通用户的 launchd LaunchAgent。`ProgramArguments` 依次填写可执行文件路径、`--home` 和数据目录，设置 `RunAtLoad`。需要自动拉起时启用 `KeepAlive`。

## 分发工具与开始构建

1. 在所选节点的「工具链」点击「检测」，查看节点 `PATH` 中的系统工具和已安装的托管版本。
2. 在「安装工具链 → 常用版本」选择工具。可以指定版本，也可以一键安装全部缺失的常用版本。Agent 按本机系统和架构选包、下载、校验并安装。在节点「操作记录」查看当前阶段。手动上传会显示已传字节和百分比，Agent 下载在服务器提供文件大小时也会显示百分比，校验和解包显示阶段名称。此方式需要新版 Agent 可访问预设发布源。Flutter 需要 Git，Wails 需要 Go。自定义版本可切换到「手动分发」，使用文件或 HTTPS 地址以及 SHA-256。同一工具可保留多个版本，运行中的任务会保护其引用的托管版本。
3. 在项目或流水线中点击运行，选择本机、指定 Agent、按节点标签匹配或自动选择 Agent。控制端根据平台、工具版本、标签、所需能力和可用容量选择节点。预览确认后，整次执行绑定到所选节点。
4. 选择源码模式。本地源码包包含项目工作目录的普通文件和子目录，跳过 `.git`。Git 模式以预览的 Commit 为准，从无内嵌凭据的 HTTPS 仓库拉取。授权目录通过节点配置的别名选取，复制到独立任务目录。独立流水线默认使用空工作区。
5. 加入「制品归档」步骤，指定构建产物规则。到执行中心查看实时日志、状态和取消操作。在制品管理中查看已归档文件及其 SHA-256。

远程预览支持本地命令、Shell、Python、JavaScript、Groovy、Taskfile 和制品归档。发布、凭证组件、关联工作流、制品删除继续通过本机入口执行。托管工具按任务设置 `PATH`，固定版本的解释器和工具直接使用安装目录。

### 默认执行节点与单次覆盖

在「流水线 → 编辑流水线 → 默认执行节点」选择本机、指定 Agent、按标签匹配或自动选择，并保存流水线版本。默认节点可提前配置，实际运行时由预览检查在线状态、工具版本和源码。

运行弹窗默认选中「使用流水线配置」。在弹窗中改选节点或本机后，点击「重新预览」，确认后执行。这次选择会写入执行快照，历史重跑默认沿用该快照。关联工作流继续在本机使用来源构建的制品。

## 恢复与首版协议约定

- 节点重新连接后用 `agent.resume` 对账。Agent 根据控制端确认的事件序号补传 Journal。控制端重启后会继续接收远程任务状态。Agent 进程异常退出后，重启将原执行标为 `INTERRUPTED`，保留历史日志和幂等记录。
- 控制信令沿用 `agent-api.md` 的 Envelope。桌面端上传源码和工具包，Agent 发送制品清单，桌面端拉取并归档。传输双方使用分块和文件 SHA-256 校验，支持断点续传。
- 已接收任务的取消命令持久化，Agent 重连后继续接收。执行中心显示远程终态，以控制端校验、归档和持久化的结果为准。
- 首版范围和待办见 [改造进度](agent-progress.md)。

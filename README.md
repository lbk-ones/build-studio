# Build Studio

Build Studio 是基于 Wails 3 的本地桌面构建工作台。当前版本提供从项目导入到流水线执行、日志查询和本地制品归档的流程。

## 开发与构建

安装 Go 1.26、Node.js 22.12+ 和 Wails CLI v3.1.0。Windows 需要 WebView2，Linux 需要 GTK 和 WebKitGTK。各系统依赖可通过 `wails3 doctor` 检查。

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
wails3 task dev
wails3 build VERSION=0.1.0
```

Windows 构建产物位于 `bin/buildstudio.exe`。在各自的系统上构建运行，可验证 macOS 原生窗口按钮和 Windows/Linux 自绘窗口按钮。

`wails3 dev` 和 `wails3 task dev` 都会使用仓库下的 `.buildstudio-dev` 保存开发数据库和日志。开发版有独立的单实例标识，可以和发布版同时运行。直接从 GoLand 启动时，可以在运行配置里把 `BUILD_STUDIO_HOME` 设为同一个绝对路径，并设定 `BUILD_STUDIO_DEV=1`。

### 发布与更新

GitHub Actions 构建 Windows x64、Linux x64 和 macOS Universal。推送 `vX.Y.Z` 标签后，三端构建全部成功才会创建 GitHub Release，并附上三个便携包和 `SHA256SUMS`。手动运行工作流时可以填写版本号，从 Actions 下载构建产物。

发布版启动后会检查 GitHub Releases，发现新版时弹出提示。点击「确定」后下载对应平台的更新包，SHA-256 校验通过后自动重启安装。点击「取消」可以继续使用当前版本，也可在「设置 → 应用版本」手动检查或查看更新。若仍有构建或工具安装在运行，可在任务完成后重试安装。开发模式关闭更新功能。

安装目录需要当前用户可写。新版沿用现有工作区数据。macOS 发布包使用 ad-hoc 签名。

Windows 发布版可在「设置 → 开机自启」为当前用户启用登录自启。自启后可以双击系统托盘图标打开主窗口。移动便携版程序后，关闭并重新打开此设置即可更新自启路径。

Windows 版由独立的 PowerShell 脚本等待应用退出，再替换当前正在运行的 `.exe` 并从原路径启动，已有快捷方式可以继续使用。若替换失败或 Windows 无法创建新版进程，脚本会尝试恢复并重新打开旧版。新版进程一旦启动，数据库可能已迁移，脚本会保留已安装的新版，并在启动失败时显示错误。其他目录里的旧版副本应手动更新。

## 构建项目

1. 从工作台添加一个本地目录或 Git HTTPS/SSH 仓库。HTTPS 克隆可选「凭证管理」中的 Git 凭证，SSH 克隆使用本机认证和 `known_hosts`。
2. 在项目中选择「构建」，确认工具路径、参数和步骤。Go 模板默认构建当前目录的入口，可以通过 `entry=./cmd/app` 指定入口。
3. 到执行中心查看状态与日志。包含归档步骤的构建可以在制品管理中查看文件并复制 SHA-256。

项目、流水线版本、执行快照和制品索引通过 GoFrame ORM 写入 SQLite。升级时沿用原有数据文件。设置页显示当前路径，也可以用 `BUILD_STUDIO_HOME` 指定独立数据目录。制品管理支持单项或全部删除归档文件，项目源码和历史执行记录会保留。

应用自身的日志保存在数据目录下的 `logs/app.log`，包括数据库打开失败、更新器初始化失败和桌面框架日志。可以从「设置 → 本地数据 → 打开目录」找到它。

## 工具链版本

在「工具链 → 管理版本」中，可以为 Go、Node.js、Python、JDK、Groovy、Maven、Gradle、Task、Wails 3 和 Wails v2 批量安装当前平台的常用版本，也可以登记本机已有的工具版本。每个自动安装的版本都有独立目录。首次配置时会选用一个可用版本作为默认值，之后可以随时切换或恢复自动检测。

「一键检测所有版本」会检查当前使用的工具以及已登记且路径可用的版本。检测结果显示在工具列表和版本管理中。PowerShell 自动检测优先使用 `pwsh`，也支持配置 Windows PowerShell。

Flutter 可在 Windows x64、Linux x64 和 macOS 的「管理版本」中安装常用稳定版。安装需要 Git，会校验官方发布提交并由 Flutter 初始化该版本的 Dart SDK。Android、iOS 等目标平台的构建环境仍需按需配置。

编辑流水线的「本地命令」步骤时，可从「工具链」选择 Task、Wails 等工具，在「工具版本」中为该步骤锁定已安装或登记的版本。也可以选择「自定义命令」并填写命令名称、绝对路径或变量。步骤锁定的版本优先于项目工具配置；选择「跟随项目或全局默认」时，将沿用项目设置或自动解析。构建预览会显示实际解析到的工具版本和可执行文件路径。

在「项目配置 → 项目工具版本」中可为不同项目锁定版本。启动流水线时，Build Studio 会把所选版本的目录加入本次构建进程和子进程的 `PATH`。安装 Wails 需要可用的 Go 工具链。

「工具链 → 新增工具」可以登记本机的绝对可执行路径和版本检测参数。新增工具可用于流水线步骤和版本锁定。

## 脚本步骤

在流水线的「组件」下拉框中可输入名称筛选 JavaScript、Python、Shell、Groovy 脚本或 Taskfile。可直接填写脚本内容，也可填写相对于项目工作目录的文件路径。步骤可以锁定工具链版本。Windows 会尝试检测 Git Bash，也可在工具链中指定 Bash 路径。Groovy 通过 `groovy xxx.groovy` 运行，需要兼容的 JDK。

预览时会展开内联正文中的 `${params.name}`、`${vars.name}`、`${global.uuid}` 等引用。引用值按原文插入，写在字符串或 YAML 值里时按对应语言规则处理引号和转义。选择项目文件时，可以在文件路径和参数中引用变量。每行填写一个参数。脚本输出写入构建日志。

Taskfile 组件接收 Taskfile YAML，在项目工作目录运行。参数里可以填写任务名，留空时运行 `default`。

## 制品归档

在同一个「制品归档」步骤里，每行填写一个相对于项目工作目录的文件、目录或 Glob，可引用流水线参数。以下示例同时收集构建目录、启动脚本和配置文件。

```text
dist
deploy.sh
config/*.{yaml,yml}
```

目录会递归归档。所有命中的文件合并到该步骤的 `files` 目录，保留原相对路径，同一路径只收录一次。没有命中的规则会写入执行日志，所有规则都没有找到可归档文件时步骤失败。

## 部署与凭证

- 「流水线 → 内置模板」可复制「文件部署」或「镜像部署」，也可在编辑器底栏把同一套步骤插入现有流水线。两套模板先用 Bash 将 `deploymentSourceDir` 的内容打包为 `${params.compressionFileName}.tar`。`compressionFileName` 默认是 `.buildstudio/deploy/${global.uuid}`。
- 文件部署通过 SFTP 将部署包上传到 `remoteDir`，默认是 `/root/.buildStudio/${runtime.artifactId}`。SSH 进入同一目录解包，成功后执行 `deployCommand`，默认运行 `bash ./deploy.sh`。
- 镜像部署需要填写 `image`，构建并推送镜像后将部署包上传到 `/root/build-stuido`，解包成功后默认运行 `docker compose up -d --pull always`。两套模板都保留包的相对路径，上传和 SSH 步骤需要选择目标主机的凭证。
- `deploymentSourceDir` 默认引用 `${runtime.artifactDir}`。普通运行使用本次执行的制品根目录，关联工作流使用来源构建的制品根目录。直接运行模板时可将 `deploymentSourceDir` 设为已有的输出目录，例如 `dist`。如果只需某个归档步骤的文件，可指向制品根目录下对应的文件目录，例如 `${runtime.artifactDir}/002/files/dist`。
- 上传支持 FTP、显式 FTPS 和 SFTP。SSH 支持密码或私钥，并通过所填的 SHA256 主机指纹或本机 `known_hosts` 验证服务器。邮件支持 TLS 或 STARTTLS 的 SMTP 服务器。Docker 组件需要本机 Docker CLI 能连接守护进程。
- 「凭证管理」可保存 SSH、Git HTTPS、Harbor / 镜像仓库、FTP、SMTP 和通用密文。Windows 使用当前用户的 DPAPI 保护密文，其他平台使用数据目录内的本地 AES 密钥。流水线和预览保存凭证引用，Git HTTPS 导入和支持凭证的组件会在执行时加载它。

### 预置部署脚本

「参数和变量 → 变量」提供以下 Linux/systemd 部署脚本。默认变量的名称以 `_` 结尾，脚本与高亮类型可编辑。旧版部署引用仍可解析。脚本在部署包解压后准备运行环境，将应用目录下的 `current` 符号链接切换到新发布目录，再重启指定服务。服务启动失败时会恢复原链接并尝试重启旧版本。

| 变量引用 | 默认入口 | 服务启动命令示例（工作目录为 `current`） |
| --- | --- | --- |
| `${vars.deploy.java_}` | `app.jar` | `/usr/bin/java -jar app.jar` |
| `${vars.deploy.go_}` | `app` | `/srv/my-app/current/app` |
| `${vars.deploy.python_}` | `app.py` | `/srv/my-app/current/.venv/bin/python app.py` |
| `${vars.deploy.nodejs_}` | `server.js` | `/usr/bin/node server.js` |

以 Java 为例，目标服务器需预先配置 `my-app.service`，将 `WorkingDirectory` 设为 `/srv/my-app/current`，并授予 SSH 用户写入应用目录及重启该服务的权限。使用「文件部署」模板时，让部署包内的默认入口位于解包目录中，并填写以下参数。

```text
remoteDir=/srv/my-app/releases/${global.uuid}
deployCommand=DEPLOY_ROOT='/srv/my-app'; DEPLOY_SERVICE='my-app.service'; ${vars.deploy.java_}
```

入口名称或路径可通过在引用前加上 `DEPLOY_ENTRY='实际入口';` 指定。Go 制品需要保留执行权限。Python 脚本为每次发布创建虚拟环境，存在 `requirements.txt` 时安装依赖。Node.js 脚本在存在 `package-lock.json` 时安装生产依赖。

# BuildStudio 远程 Agent 改造进度

需求见 [agent-prd.md](agent-prd.md)，通信语义及首版边界见 [agent-api.md](agent-api.md)。直连改造见 [Agent 直连改造](agent-direct-plan.md)。

## 首版 P0

- [x] 阅读需求和协议，确认现有流水线预览、执行调度、SQLite 迁移、日志及制品归档入口。
- [x] 固定共享 Envelope、TaskSpec、命令确认、事件序号和幂等规则。
- [x] 建立 SQLite 迁移、节点管理、认证会话、版本协商、心跳与连接测试。
- [x] 构建独立 Agent，支持进程树取消、超时、能力与资源上报、Journal 持久化和自动重连。
- [x] 接入项目和独立流水线，支持本机、指定节点、标签和自动选择，执行绑定一个 Worker。
- [x] 接入隔离工作区、源码包、指定 Git Commit 与授权目录。
- [x] 实现工具链检测、校验安装、多版本分发及任务环境注入。
- [x] 支持远程工具链卸载、并行安装新版本和使用中版本保护。
- [x] 实现 HTTP 分块传输、重试与续传，复用现有制品和日志展示。
- [x] 实现 SQLite 命令重投、事件确认、断线补传和双方重启对账。
- [x] 增加 Agent 管理、资源与工具链界面，关联执行和制品，前端生产构建通过。
- [x] 编写 [部署与使用文档](agent-usage.md)，覆盖 Windows Service、systemd 和 launchd。

## 验证

- [x] 验证连接认证、连接探测、标签和指定节点调度、工具链分发与固定版本运行。
- [x] 验证本地源码打包、授权目录复制、HTTPS 仓库指定 Git Commit、日志脱敏和大于单个传输分块的制品回传。
- [x] 验证分块断点续传及校验失败重试、WebSocket 重连、控制端重启、重复命令、任务取消、步骤超时和 Agent 进程强制终止后的对账。
- [x] 完成 Windows/amd64、Linux/amd64、macOS/arm64 的 Agent 构建。端到端测试在 Windows 执行。

## 后续协议项

- [ ] 接入独立插件的能力声明、版本管理与远程分发。
- [ ] 接入可信签名升级、排空、远程配置更新和关闭。
- [ ] 为需要凭据的远程源码与发布组件接入任务级授权。

Docker Worker、Kubernetes Worker、跨节点 DAG 和 Stage 级调度是后续扩展点。

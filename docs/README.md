# Build Studio 文档索引

[返回项目首页](../README.md) · [开发与构建](../README.md#开发与构建) · [发布与更新](../README.md#发布与更新)

## 使用与维护

| 任务 | 文档 |
| --- | --- |
| 部署和管理 Agent | [部署与使用](agent/usage.md) · [更新 Linux Agent](agent/usage.md#更新已有-linux-agent) · [证书自动续期](agent/usage.md#证书自动续期) |
| 连接数据库和执行查询 | [数据库工作台](database/workbench.md) · [内置客户端](database/workbench.md#使用内置客户端) · [通过 Agent 连接](database/workbench.md#通过-agent-连接) |
| 安装和扩展数据库驱动 | [驱动清单](database/drivers.md) · [离线安装](database/drivers.md#安装校验与离线扩展) · [注册本地 JAR](database/drivers.md#注册本地-jar) |
| 排查数据库问题 | [性能与故障定位](database/workbench.md#性能与故障定位) · [实测版本和复测方法](database/verification.md) |

## 架构与开发

- [Agent 接口与 WebSocket 协议](agent/api.md) · [通信架构图](agent/通信架构.png)
- [JDBC 工作进程](database/jdbc-worker.md) · [元数据适配和对象身份](database/jdbc-worker.md#元数据适配和对象身份) · [增加内置驱动](database/drivers.md#增加内置驱动)

## 产品需求和实施记录

以下资料记录各阶段的设计与范围。当前操作步骤和版本支持情况请查阅上方的使用手册和实测记录。

| 主题 | 文档 |
| --- | --- |
| Build Studio | [产品需求 v1.0（Word）](product/BuildStudio_PRD_v1.0.docx) |
| 远程 Agent | [改造需求](agent/prd.md) · [实施进度](agent/progress.md) |
| Agent 连接与部署 | [直连改造](agent/direct-plan.md) · [多控制端](agent/multi-controller-plan.md) · [节点创建与添加](agent/node-setup-plan.md) |
| 流水线 | [执行节点与 Agent 工具链](agent/pipeline-toolchain-plan.md) |
| 数据库工作台 | [产品需求](database/prd.md) · [实施计划](database/plan.md) |

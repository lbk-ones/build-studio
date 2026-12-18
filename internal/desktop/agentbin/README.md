桌面构建会在这里生成同版本的 Linux amd64、arm64 Agent 和 buildstudio-agent-linux-version.txt，供 SSH 部署和节点版本比较使用。
直接运行 Go 桌面程序前，可在仓库根目录执行 `wails3 task common:bundle:linux-agents`。
独立 Agent 不依赖这个目录。

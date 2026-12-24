此文件用于在首次构建前保留 `go:embed agentbin/*.*` 所需的目录。构建时只嵌入带扩展名的文件，避免重复打包旧版无扩展名的 Agent。参见 [Agent 构建与配置](../../../docs/agent/usage.md#构建与配置)。

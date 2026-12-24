package studio

import (
	"io/fs"
	"strings"

	"golang.org/x/mod/semver"
)

// 使用与两份可执行文件一起生成的版本号。直接构建的桌面端可能未内置 Agent。
func bundledAgentVersion(programs fs.FS) string {
	data, err := fs.ReadFile(programs, "agentbin/buildstudio-agent-linux-version.txt")
	if err != nil {
		return ""
	}
	for _, arch := range []string{"amd64", "arm64"} {
		info, err := fs.Stat(programs, "agentbin/buildstudio-agent-linux-"+arch+".zst")
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return ""
		}
	}
	return strings.TrimSpace(string(data))
}

// DescribeAgentVersions 只修饰返回桌面端的节点列表，不将当前安装包的信息持久化。
func DescribeAgentVersions(nodes []AgentNode, programs fs.FS) {
	bundled := bundledAgentVersion(programs)
	for i := range nodes {
		nodes[i].BundledVersion = bundled
		nodes[i].VersionStatus = agentVersionStatus(nodes[i], bundled)
	}
}

func agentVersionStatus(node AgentNode, bundled string) string {
	if bundled == "" {
		return "unbundled"
	}
	platform := node.Capabilities.Platform
	if platform.OS != "" && platform.OS != "linux" || platform.Arch != "" && platform.Arch != "amd64" && platform.Arch != "arm64" {
		return "unsupported"
	}
	if platform.OS == "" || platform.Arch == "" {
		return "unknown"
	}
	normalize := func(v string) string { return "v" + strings.TrimPrefix(strings.TrimSpace(v), "v") }
	current, target := normalize(node.Version), normalize(bundled)
	if !semver.IsValid(current) || !semver.IsValid(target) {
		return "unknown"
	}
	switch semver.Compare(current, target) {
	case -1:
		return "available"
	case 1:
		return "ahead"
	default:
		return "current"
	}
}

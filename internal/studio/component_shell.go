package studio

import "strings"

const shellScriptComponent = "shell-script"

// componentShell 负责 Bash 的启动参数和内联脚本换行处理。
type componentShell struct {
	componentScript
}

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          shellScriptComponent,
			Name:        "Shell 脚本",
			Category:    "脚本",
			Version:     "1.0.0",
			Description: "使用 Bash 运行内联代码或项目内的脚本文件。可指定解释器版本，脚本通过 $1、$2 或 $@ 读取参数。Windows 可使用 Git Bash。",
		},
		handler:         componentShell{},
		order:           40,
		reportsExitCode: true,
	})
}

func (componentShell) toolName(Step) string { return "bash" }

// plan 生成 Bash 标准输入模式的参数，并将内联脚本中的 CRLF 转换为 Bash 使用的 LF。
func (c componentShell) plan(p componentPlan, step Step, result *PlannedStep) error {
	err := planScript(p, step, result, c.toolName(step), nil, []string{"-s", "--"})
	if result.Settings["source"] == "inline" {
		result.Settings["script"] = strings.ReplaceAll(result.Settings["script"], "\r\n", "\n")
	}
	return err
}

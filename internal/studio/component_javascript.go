package studio

const jsScriptComponent = "js-script"

// componentJavascript 负责 Node.js 脚本的解释器选择和启动参数。
type componentJavascript struct {
	componentScript
}

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          jsScriptComponent,
			Name:        "JavaScript 脚本",
			Category:    "脚本",
			Version:     "1.0.0",
			Description: "使用 Node.js 运行内联 JavaScript 或项目内的脚本文件。可指定解释器版本，脚本通过 process.argv 读取参数。",
		},
		handler:         componentJavascript{},
		order:           20,
		reportsExitCode: true,
	})
}

func (componentJavascript) toolName(Step) string { return "node" }

// plan 为内联脚本使用 Node.js 的标准输入入口，文件脚本使用共同的相对路径解析。
func (c componentJavascript) plan(p componentPlan, step Step, result *PlannedStep) error {
	return planScript(p, step, result, c.toolName(step), nil, []string{"-"})
}

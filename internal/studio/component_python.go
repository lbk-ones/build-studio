package studio

const pythonScriptComponent = "python-script"

// componentPython 负责 Python 解释器的无缓冲参数和日志编码。
type componentPython struct {
	componentScript
}

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          pythonScriptComponent,
			Name:        "Python 脚本",
			Category:    "脚本",
			Version:     "1.0.0",
			Description: "使用 Python 运行内联代码或项目内的脚本文件。可指定解释器版本，脚本通过 sys.argv 读取参数，输出以无缓冲模式写入日志。",
		},
		handler:         componentPython{},
		order:           30,
		reportsExitCode: true,
	})
}

func (componentPython) toolName(Step) string { return "python" }

// plan 对内联和文件模式均开启无缓冲输出，并确保日志使用 UTF-8 编码。
func (c componentPython) plan(p componentPlan, step Step, result *PlannedStep) error {
	if err := planScript(p, step, result, c.toolName(step), []string{"-u"}, []string{"-"}); err != nil {
		return err
	}
	if result.Env == nil {
		result.Env = make(map[string]string)
	}
	result.Env["PYTHONIOENCODING"] = "utf-8"
	return nil
}

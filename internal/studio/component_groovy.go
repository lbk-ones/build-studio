package studio

import "context"

const groovyScriptComponent = "groovy-script"

type componentGroovy struct{ componentScript }

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          groovyScriptComponent,
			Name:        "Groovy 脚本",
			Category:    "脚本",
			Version:     "1.0.0",
			Description: "通过 Groovy 运行内联代码或项目里的 .groovy 文件。需要可用的 JDK，脚本通过 args 读取参数。",
		},
		handler:         componentGroovy{},
		order:           35,
		reportsExitCode: true,
	})
}

func (componentGroovy) toolName(Step) string { return "groovy" }

func (c componentGroovy) plan(p componentPlan, step Step, result *PlannedStep) error {
	return planScript(p, step, result, c.toolName(step), nil, []string{"<内联脚本>.groovy"})
}

func (c componentGroovy) execute(ctx context.Context, input stepExecution) error {
	if input.step.Settings["source"] == "inline" {
		return runInlineScriptFile(ctx, input, "buildstudio-*.groovy", 0)
	}
	return c.componentScript.execute(ctx, input)
}

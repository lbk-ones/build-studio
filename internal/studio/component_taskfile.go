package studio

import "context"

const taskfileComponent = "taskfile"

type componentTaskfile struct{ componentScript }

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          taskfileComponent,
			Name:        "Taskfile",
			Category:    "脚本",
			Version:     "1.0.0",
			Description: "在项目工作目录运行内联 Taskfile YAML 或项目内的 Taskfile。可在参数中指定任务名称，留空运行 default。",
		},
		handler:         componentTaskfile{},
		order:           45,
		reportsExitCode: true,
	})
}

func (componentTaskfile) toolName(Step) string { return "task" }

func (c componentTaskfile) plan(p componentPlan, step Step, result *PlannedStep) error {
	return planScript(p, step, result, c.toolName(step), []string{"--dir", p.dir, "--taskfile"}, []string{"<内联脚本>.yml"})
}

func (c componentTaskfile) execute(ctx context.Context, input stepExecution) error {
	if input.step.Settings["source"] == "inline" {
		return runInlineScriptFile(ctx, input, "buildstudio-taskfile-*.yml", 3)
	}
	return c.componentScript.execute(ctx, input)
}

package studio

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"build-studio/internal/process"
)

// processComponent 是流水线保存和预览时使用的本地命令组件 ID。
const processComponent = "process"

// component_process 实现本地命令步骤，支持直接指定可执行文件，也支持按工具链配置解析路径与版本。
type component_process struct{}

// init 注册本地命令组件，并声明由调度器记录可取得的进程退出码。
func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          processComponent,
			Name:        "本地命令",
			Category:    "执行",
			Version:     "1.0.0",
			Description: "在项目工作目录直接运行自定义可执行程序或工具链中的工具。参数每行填写一项，标准输出和错误输出写入构建日志。",
		},
		handler:         component_process{},
		order:           10,
		reportsExitCode: true,
	})
}

// toolName 返回原始命令配置，供预览核对固定版本与项目工具设置。
func (component_process) toolName(step Step) string { return step.Command }

// normalize 清理与本地命令无关的组件设置和凭证，并校验命令是否已填写。
// 指定固定版本时，同时检查工具是否已登记以及版本标识的格式。
func (component_process) normalize(s *Studio, step *Step) error {
	step.Settings, step.CredentialID = nil, ""
	if strings.TrimSpace(step.Command) == "" {
		return fmt.Errorf("步骤 %s 缺少可执行程序", step.Name)
	}
	if step.ToolVersion != "" {
		if _, err := s.findTool(step.Command); err != nil || !versionLabel.MatchString(step.ToolVersion) {
			return fmt.Errorf("步骤 %s 的工具或版本无效", step.Name)
		}
	}
	return nil
}

// plan 展开命令中的变量，再解析可执行文件、参数和环境，生成工作目录内可直接运行的计划。
func (component_process) plan(p componentPlan, step Step, result *PlannedStep) error {
	name, err := p.resolve(step.Command)
	if err != nil {
		return err
	}
	if err := p.planCommand(step, name, result); err != nil {
		return err
	}
	// 保留 npm 内置模板的兼容行为。项目没有锁文件时改用 npm install。
	if !p.remote && p.pipeline.Builtin && p.pipeline.ID == "npm" && len(result.Args) == 1 && result.Args[0] == "ci" {
		if _, err := os.Stat(filepath.Join(p.dir, "package-lock.json")); os.IsNotExist(err) {
			if _, err := os.Stat(filepath.Join(p.dir, "npm-shrinkwrap.json")); os.IsNotExist(err) {
				result.Args = []string{"install"}
			}
		}
	}
	return nil
}

// execute 在项目工作目录按计划运行本地命令，将进程执行结果交给调度器。
func (component_process) execute(ctx context.Context, input stepExecution) error {
	return runPlannedCommand(ctx, input)
}

// planCommand 供本地命令与脚本共用。固定版本仅覆盖本步骤的工具路径，
// 组件已写入的参数保留在用户参数之前。
func (p componentPlan) planCommand(step Step, name string, result *PlannedStep) error {
	result.Path, result.Tool = name, p.toolLabels[name]
	if p.remote {
		result.ToolVersion = step.ToolVersion
		if result.ToolVersion == "" {
			result.ToolVersion = p.remoteToolVersions[name]
		}
		for _, arg := range step.Args {
			value, err := p.resolve(arg)
			if err != nil {
				return err
			}
			result.Args = append(result.Args, value)
		}
		return nil
	}
	var pinnedPath string
	if step.ToolVersion != "" {
		item, err := availableToolVersion(p.versions[name], name, step.ToolVersion)
		if err != nil {
			return err
		}
		// 固定版本的路径覆盖仅在本步生效。复制映射后再写入，避免修改后续步骤共享的项目工具配置。
		pinnedPath = item.Path
		p.projectTools = maps.Clone(p.projectTools)
		if p.projectTools == nil {
			p.projectTools = make(map[string]string)
		}
		p.projectTools[name] = pinnedPath
	}
	// 通过工具链解析规则定位可执行文件，并用实际路径匹配版本号，供预览展示。
	path, err := resolveTool(name, p.dir, p.projectTools, p.globalTools)
	if err != nil {
		return err
	}
	result.Path = path
	result.ToolVersion = toolVersionAtPath(p.versions[name], path)
	for _, arg := range step.Args {
		value, err := p.resolve(arg)
		if err != nil {
			return err
		}
		result.Args = append(result.Args, value)
	}
	result.Env, err = toolEnvironment(name, pinnedPath, p.projectTools, p.globalTools, p.versions)
	return err
}

// runPlannedCommand 按确认计划启动本地进程，逐项传入参数并应用计划环境变量。
// 标准输出和标准错误写入同一任务日志，进程的取消和清理由 process.Run 处理。
func runPlannedCommand(ctx context.Context, input stepExecution) error {
	step := input.step
	return process.Run(ctx, step.Path, input.plan.Dir, step.Args, environmentPairs(step.Env), input.output, input.output)
}

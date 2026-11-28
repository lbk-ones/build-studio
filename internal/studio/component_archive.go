package studio

import (
	"context"
	"fmt"
	"strings"
)

// archiveComponent 是流水线中用于标识制品归档步骤的组件 ID。
const archiveComponent = "archive"

// component_archive 校验归档规则，并将工作目录内命中的文件交给制品库保存。
type component_archive struct{}

// init 注册制品归档组件，让编辑器可以选择该组件并读取规则说明。
func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          archiveComponent,
			Name:        "制品归档",
			Category:    "制品",
			Version:     "1.0.0",
			Description: "每行填写一个相对于项目工作目录的文件、目录或 Glob 规则。归档保存到本地制品库，并记录 SHA-256 校验值。",
		},
		handler: component_archive{},
		order:   50,
	})
}

// normalize 清理归档步骤不使用的配置，并检查规则是否已填写。
// 包含变量的规则会在预览时展开后进行路径和语法校验。
func (component_archive) normalize(_ *Studio, step *Step) error {
	step.Settings, step.CredentialID, step.ToolVersion = nil, "", ""
	if strings.TrimSpace(step.Pattern) == "" {
		return fmt.Errorf("步骤 %s 缺少归档规则", step.Name)
	}
	return nil
}

// plan 展开规则中的变量，将多行规则统一为每行一条的格式，并逐条校验相对路径与 Glob 语法。
func (component_archive) plan(p componentPlan, step Step, result *PlannedStep) error {
	pattern, err := p.resolve(step.Pattern)
	if err != nil {
		return err
	}
	patterns := archivePatterns(pattern)
	result.Pattern = strings.Join(patterns, "\n")
	if len(patterns) == 0 {
		return fmt.Errorf("缺少归档规则")
	}
	for _, rule := range patterns {
		if err := validatePattern(rule); err != nil {
			return fmt.Errorf("归档规则 %q · %w", rule, err)
		}
	}
	return nil
}

// execute 依据已确认的规则收集制品，将当前执行记录和步骤索引传给归档流程，用于确定归档路径和记录归属。
func (component_archive) execute(ctx context.Context, input stepExecution) error {
	return input.studio.archive(ctx, input.plan, input.run, input.index, input.step, input.output)
}

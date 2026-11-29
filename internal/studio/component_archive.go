package studio

import (
	"context"
	"fmt"
	"strings"
)

// archiveComponent 是流水线中用于标识制品归档步骤的组件 ID。
const archiveComponent = "archive"

// component_archive 通过匹配规则归档文件或删除已登记制品。
type component_archive struct{}

// init 注册制品归档组件，让编辑器可以选择该组件并读取规则说明。
func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          archiveComponent,
			Name:        "制品归档",
			Category:    "制品",
			Version:     "1.1.0",
			Description: "按路径或 Glob 归档文件，或删除指定执行中匹配的制品及其记录。默认归档并记录 SHA-256。",
		},
		handler: component_archive{},
		order:   50,
	})
}

// normalize 清理归档步骤不使用的配置，并检查规则是否已填写。
// 包含变量的规则会在预览时展开后进行路径和语法校验。
func (component_archive) normalize(_ *Studio, step *Step) error {
	step.CredentialID, step.ToolVersion = "", ""
	switch step.Settings["operation"] {
	case "delete":
		step.Settings = map[string]string{"operation": "delete", "executionId": strings.TrimSpace(step.Settings["executionId"])}
	case "", "archive":
		step.Settings = nil
	default:
		return fmt.Errorf("请选择制品操作")
	}
	if strings.TrimSpace(step.Pattern) == "" {
		return fmt.Errorf("步骤 %s 缺少制品匹配规则", step.Name)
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
		return fmt.Errorf("缺少制品匹配规则")
	}
	for _, rule := range patterns {
		if err := validatePattern(rule); err != nil {
			return fmt.Errorf("制品规则 %q · %w", rule, err)
		}
	}
	switch step.Settings["operation"] {
	case "", "archive":
		return nil
	case "delete":
		runtimeID := p.values["runtime.artifactId"]
		executionID := runtimeID
		if target := strings.TrimSpace(step.Settings["executionId"]); target != "" {
			executionID, err = p.resolve(target)
			if err != nil {
				return fmt.Errorf("目标执行 ID · %w", err)
			}
			executionID = strings.TrimSpace(executionID)
		}
		if !validID(executionID) {
			return fmt.Errorf("请输入有效的目标执行 ID")
		}
		if executionID != runtimeID {
			target, err := p.studio.Execution(executionID)
			if err != nil {
				return fmt.Errorf("读取目标执行 · %w", err)
			}
			if target.ProjectID != p.projectID {
				return fmt.Errorf("目标执行不属于当前项目")
			}
		}
		result.Settings = map[string]string{"operation": "delete", "executionId": executionID}
		result.Detail = "删除制品及记录 · 执行 " + executionID + "\n匹配归档前的相对路径\n" + result.Pattern
	default:
		return fmt.Errorf("请选择制品操作")
	}
	return nil
}

// execute 依据已确认的规则收集制品，将当前执行记录和步骤索引传给归档流程，用于确定归档路径和记录归属。
func (component_archive) execute(ctx context.Context, input stepExecution) error {
	if input.step.Settings["operation"] == "delete" {
		patterns := archivePatterns(input.step.Pattern)
		executionID := input.step.Settings["executionId"]
		if len(patterns) == 0 || !validID(executionID) {
			return fmt.Errorf("删除制品需要目标执行 ID 和匹配规则")
		}
		count, err := input.studio.deleteArtifacts(ctx, artifactDeletion{
			projectID: input.run.ProjectID, executionID: executionID, patterns: patterns,
		})
		if err != nil {
			return err
		}
		input.output.Note("已删除 %d 个制品及其记录 · 执行 %s", count, executionID)
		return input.output.Err()
	}
	return input.studio.archive(ctx, input.plan, input.run, input.index, input.step, input.output)
}

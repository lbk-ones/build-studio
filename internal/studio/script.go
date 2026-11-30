package studio

import (
	"build-studio/internal/process"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// componentScript 供各脚本组件共用，统一校验脚本来源并运行已解析的解释器。
type componentScript struct{}

// The script languages have their own ${...} syntax. Expand only Build Studio references.
var scriptReference = regexp.MustCompile(`\$\{(?:params|vars|global|current|project|git|runtime)\.[A-Za-z0-9_.-]+\}`)

// normalize 校验脚本来源和解释器版本格式，清理脚本组件用不到的字段。
func (componentScript) normalize(_ *Studio, step *Step) error {
	settings, err := scriptSettings(step.Settings)
	if err != nil {
		return fmt.Errorf("步骤 %s · %w", step.Name, err)
	}
	if step.ToolVersion != "" && !versionLabel.MatchString(step.ToolVersion) {
		return fmt.Errorf("步骤 %s 的解释器版本无效", step.Name)
	}
	step.Settings, step.Command, step.Pattern, step.CredentialID = settings, "", "", ""
	return nil
}

// scriptSettings 校验并整理脚本来源，返回内联正文或脚本文件路径。未指定来源时使用内联模式。
func scriptSettings(settings map[string]string) (map[string]string, error) {
	switch settings["source"] {
	case "", "inline":
		script := settings["script"]
		if strings.TrimSpace(script) == "" || strings.ContainsRune(script, 0) {
			return nil, fmt.Errorf("请填写有效的脚本内容")
		}
		return map[string]string{"source": "inline", "script": script}, nil
	case "file":
		file := strings.TrimSpace(settings["file"])
		if file == "" || strings.ContainsRune(file, 0) {
			return nil, fmt.Errorf("请填写有效的脚本文件路径")
		}
		return map[string]string{"source": "file", "file": file}, nil
	default:
		return nil, fmt.Errorf("请选择脚本来源")
	}
}

// planScript 按各组件提供的解释器参数准备脚本入口，并复用工具路径、版本和环境变量解析。
func planScript(p componentPlan, step Step, result *PlannedStep, interpreter string, interpreterArgs, inlineArgs []string) error {
	settings, err := scriptSettings(step.Settings)
	if err != nil {
		return err
	}
	result.Settings = settings
	result.Args = append(result.Args, interpreterArgs...)
	if settings["source"] == "inline" {
		script, err := expandReferences(settings["script"], p.values, make(map[string]bool), scriptReference)
		if err != nil {
			return err
		}
		if strings.ContainsRune(script, 0) {
			return fmt.Errorf("展开后的脚本包含无效字符")
		}
		settings["script"] = script
		result.Args = append(result.Args, inlineArgs...)
		if p.remote {
			settings["remoteScriptMode"] = "stdin"
			switch step.Component {
			case taskfileComponent:
				settings["remoteScriptMode"] = "taskfile"
			case groovyScriptComponent:
				settings["remoteScriptMode"] = "groovy"
			}
		}
	} else {
		file, err := p.resolve(settings["file"])
		if err != nil {
			return err
		}
		if !filepath.IsLocal(file) || strings.ContainsRune(file, 0) || filepath.Clean(file) == "." {
			return fmt.Errorf("脚本文件必须使用工作目录内的相对路径")
		}
		settings["file"] = filepath.Clean(file)
		if p.remote {
			result.Args = append(result.Args, "__BUILDSTUDIO_SCRIPT_FILE__")
			settings["remoteScriptMode"] = "file"
		} else {
			result.Args = append(result.Args, filepath.Join(p.dir, settings["file"]))
		}
	}
	return p.planCommand(step, interpreter, result)
}

// runInlineScriptFile materializes the approved script for tools that require a filename.
func runInlineScriptFile(ctx context.Context, input stepExecution, pattern string, argIndex int) error {
	file, err := os.CreateTemp("", pattern)
	if err != nil {
		return fmt.Errorf("创建临时脚本: %w", err)
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(input.step.Settings["script"])
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("写入临时脚本: %w", err)
	}
	input.step.Args = slices.Clone(input.step.Args)
	input.step.Args[argIndex] = file.Name()
	return runPlannedCommand(ctx, input)
}

// execute 使用计划中解析好的解释器执行脚本。内联脚本从标准输入读取。
// 文件脚本在启动前重新检查，需要是工作目录内的普通文件。标准输出和标准错误一起写入任务日志。
func (componentScript) execute(ctx context.Context, input stepExecution) error {
	dir, step, output := input.plan.Dir, input.step, input.output
	if step.Settings["source"] == "inline" {
		source := strings.NewReader(step.Settings["script"])
		return process.RunWithInput(ctx, step.Path, dir, step.Args, environmentPairs(step.Env), source, output, output)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	file := step.Settings["file"]
	info, err := root.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("脚本文件不存在或不是工作目录内的普通文件：%s", file)
	}
	return runPlannedCommand(ctx, input)
}

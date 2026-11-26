package studio

import (
	"build-studio/internal/process"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	jsScriptComponent     = "js-script"
	pythonScriptComponent = "python-script"
	shellScriptComponent  = "shell-script"
)

func scriptTool(component string) string {
	switch component {
	case jsScriptComponent:
		return "node"
	case pythonScriptComponent:
		return "python"
	case shellScriptComponent:
		return "bash"
	default:
		return ""
	}
}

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

func planScript(result *PlannedStep, dir string, step Step, resolve func(string) (string, error)) error {
	settings, err := scriptSettings(step.Settings)
	if err != nil {
		return err
	}
	result.Settings = settings
	if step.Component == pythonScriptComponent {
		result.Args = append(result.Args, "-u")
	}
	if settings["source"] == "inline" {
		if step.Component == shellScriptComponent {
			settings["script"] = strings.ReplaceAll(settings["script"], "\r\n", "\n")
			result.Args = append(result.Args, "-s", "--")
		} else {
			result.Args = append(result.Args, "-")
		}
		return nil
	}
	file, err := resolve(settings["file"])
	if err != nil {
		return err
	}
	if !filepath.IsLocal(file) || strings.ContainsRune(file, 0) || filepath.Clean(file) == "." {
		return fmt.Errorf("脚本文件必须使用工作目录内的相对路径")
	}
	settings["file"] = filepath.Clean(file)
	result.Args = append(result.Args, filepath.Join(dir, settings["file"]))
	return nil
}

func executeScript(ctx context.Context, dir string, step PlannedStep, output *logWriter) error {
	if step.Settings["source"] == "inline" {
		input := strings.NewReader(step.Settings["script"])
		return process.RunWithInput(ctx, step.Path, dir, step.Args, environmentPairs(step.Env), input, output, output)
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
	return process.Run(ctx, step.Path, dir, step.Args, environmentPairs(step.Env), output, output)
}

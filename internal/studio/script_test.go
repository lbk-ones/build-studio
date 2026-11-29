package studio

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestScriptPlanPreservesSourceAndExpandsArguments(t *testing.T) {
	plan := componentPlan{
		dir:          t.TempDir(),
		projectTools: map[string]string{"node": testToolScript(t, "node", "exit 0", "exit /b 0")},
		values: map[string]string{
			"params.label": "build result",
			"vars.message": "${params.label} ${global.uuid} ${HOME}",
			"global.uuid":  "build-id",
		},
	}
	step := Step{
		Component: jsScriptComponent,
		Args:      []string{"${params.label}"},
		Settings: map[string]string{
			"source": "inline", "script": "console.log(`${vars.message} ${process.argv[2]}`)",
		},
	}
	planned, err := plan.planStep(Stage{}, step)
	if err != nil || !slices.Equal(planned.Args, []string{"-", "build result"}) ||
		planned.Settings["script"] != "console.log(`build result build-id ${HOME} ${process.argv[2]}`)" {
		t.Fatalf("script source or arguments changed: %+v, %v", planned, err)
	}
	step.Settings = map[string]string{"source": "file", "file": "${params.script}"}
	plan.values = map[string]string{"params.script": "../outside.js"}
	if _, err := plan.planStep(Stage{}, step); err == nil {
		t.Fatal("preview accepted a script file outside the working directory")
	}
}

func TestInlineFileComponentsUseApprovedScriptAndCleanUp(t *testing.T) {
	for _, test := range []struct {
		component, tool, unix, windows, extension string
	}{
		{groovyScriptComponent, "groovy", "echo \"$1\"\ncat \"$1\"", "echo %~1\r\ntype \"%~1\"", ".groovy"},
		{taskfileComponent, "task", "echo \"$4\"\ncat \"$4\"", "echo %~4\r\ntype \"%~4\"", ".yml"},
	} {
		t.Run(test.component, func(t *testing.T) {
			planning := componentPlan{
				dir:          t.TempDir(),
				projectTools: map[string]string{test.tool: testToolScript(t, test.tool, test.unix, test.windows)},
				values:       map[string]string{"vars.value": "approved"},
			}
			step := Step{Component: test.component, Settings: map[string]string{"script": "${vars.value} ${HOME}"}}
			planned, err := planning.planStep(Stage{}, step)
			if err != nil {
				t.Fatal(err)
			}
			if test.component == taskfileComponent && !slices.Equal(planned.Args[:3], []string{"--dir", planning.dir, "--taskfile"}) {
				t.Fatalf("unexpected Taskfile work directory: %v", planned.Args)
			}
			logPath := filepath.Join(t.TempDir(), "output.log")
			file, err := os.Create(logPath)
			if err != nil {
				t.Fatal(err)
			}
			output := &logWriter{file: file}
			err = stepComponents[test.component].handler.execute(t.Context(), stepExecution{
				plan: Plan{Dir: planning.dir}, step: planned, output: output,
			})
			output.Close()
			if err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(logPath)
			generatedPath, body, _ := strings.Cut(strings.TrimSpace(string(content)), "\n")
			generatedPath = strings.TrimSpace(generatedPath)
			if err != nil || body != "approved ${HOME}" || filepath.Ext(generatedPath) != test.extension {
				t.Fatalf("unexpected file-backed script output: %q, %v", content, err)
			}
			if _, err := os.Stat(generatedPath); !os.IsNotExist(err) {
				t.Fatalf("temporary script was not removed: %v", err)
			}
			step.Settings["script"] = "${params.missing}"
			if _, err := planning.planStep(Stage{}, step); err == nil || !strings.Contains(err.Error(), "${params.missing}") {
				t.Fatalf("expected a missing reference error, got %v", err)
			}
		})
	}
}

// TestScriptInterpreterOptions 验证拆分后的组件分别提供各自的解释器参数和输出设置。
func TestScriptInterpreterOptions(t *testing.T) {
	const script = "first\r\nsecond\r\n"
	cases := []struct {
		component, tool, body, encoding string
		stdinArgs, fileArgs             []string
	}{
		{
			component: jsScriptComponent,
			tool:      "node",
			body:      script,
			stdinArgs: []string{"-"},
		},
		{
			component: pythonScriptComponent,
			tool:      "python",
			body:      script,
			encoding:  "utf-8",
			stdinArgs: []string{"-u", "-"},
			fileArgs:  []string{"-u"},
		},
		{
			component: shellScriptComponent,
			tool:      "bash",
			body:      "first\nsecond\n",
			stdinArgs: []string{"-s", "--"},
		},
	}
	for _, test := range cases {
		t.Run(test.component, func(t *testing.T) {
			interpreter := testToolScript(t, test.tool, "exit 0", "exit /b 0")
			planning := componentPlan{
				dir:          t.TempDir(),
				projectTools: map[string]string{test.tool: interpreter},
			}
			step := Step{
				Component: test.component,
				Settings:  map[string]string{"source": "inline", "script": script},
				Args:      []string{"custom arg"},
			}
			inline, err := planning.planStep(Stage{}, step)
			if err != nil {
				t.Fatal(err)
			}
			if inline.Path != interpreter || !slices.Equal(inline.Args, append(test.stdinArgs, "custom arg")) ||
				inline.Settings["script"] != test.body || inline.Env["PYTHONIOENCODING"] != test.encoding {
				t.Fatalf("unexpected inline script plan: %+v", inline)
			}

			step.Settings = map[string]string{"source": "file", "file": "script.txt"}
			file, err := planning.planStep(Stage{}, step)
			if err != nil {
				t.Fatal(err)
			}
			if file.Path != interpreter || !slices.Equal(file.Args, append(test.fileArgs, filepath.Join(planning.dir, "script.txt"), "custom arg")) ||
				file.Env["PYTHONIOENCODING"] != test.encoding {
				t.Fatalf("unexpected file script plan: %+v", file)
			}
		})
	}
}

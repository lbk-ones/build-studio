package studio

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestScriptPlanPreservesSourceAndExpandsArguments(t *testing.T) {
	plan := componentPlan{
		dir:          t.TempDir(),
		projectTools: map[string]string{"node": testToolScript(t, "node", "exit 0", "exit /b 0")},
		values:       map[string]string{"params.label": "build result"},
	}
	step := Step{
		Component: jsScriptComponent,
		Args:      []string{"${params.label}"},
		Settings: map[string]string{
			"source": "inline", "script": "console.log(`hello ${process.argv[2]}`)",
		},
	}
	planned, err := plan.planStep(Stage{}, step)
	if err != nil || !slices.Equal(planned.Args, []string{"-", "build result"}) || planned.Settings["script"] != step.Settings["script"] {
		t.Fatalf("script source or arguments changed: %+v, %v", planned, err)
	}
	step.Settings = map[string]string{"source": "file", "file": "${params.script}"}
	plan.values = map[string]string{"params.script": "../outside.js"}
	if _, err := plan.planStep(Stage{}, step); err == nil {
		t.Fatal("preview accepted a script file outside the working directory")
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

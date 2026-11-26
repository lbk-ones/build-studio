package studio

import (
	"slices"
	"testing"
)

func TestScriptPlanPreservesSourceAndExpandsArguments(t *testing.T) {
	var s Studio
	plan := Plan{Dir: t.TempDir()}
	overrides := map[string]string{"node": testToolScript(t, "node", "exit 0", "exit /b 0")}
	step := Step{Component: jsScriptComponent, Args: []string{"${params.label}"}, Settings: map[string]string{
		"source": "inline", "script": "console.log(`hello ${process.argv[2]}`)",
	}}
	planned, err := s.planStep(plan, Stage{}, step, map[string]string{"params.label": "build result"}, overrides, nil, nil, nil)
	if err != nil || !slices.Equal(planned.Args, []string{"-", "build result"}) || planned.Settings["script"] != step.Settings["script"] {
		t.Fatalf("script source or arguments changed: %+v, %v", planned, err)
	}
	step.Settings = map[string]string{"source": "file", "file": "${params.script}"}
	if _, err := s.planStep(plan, Stage{}, step, map[string]string{"params.script": "../outside.js"}, overrides, nil, nil, nil); err == nil {
		t.Fatal("preview accepted a script file outside the working directory")
	}
}

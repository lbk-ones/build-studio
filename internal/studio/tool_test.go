package studio

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckKubernetesToolsUsesClientVersionCommands(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tool := range []struct{ name, args string }{
		{"kubectl", "version --client"},
		{"helm", "version --short"},
		{"kustomize", "version"},
		{"kind", "version"},
	} {
		path := testToolScript(t, tool.name, `printf '%s\n' "$*"`, `echo %~1 %~2`)
		if err := s.SetTool(tool.name, path); err != nil {
			t.Fatal(err)
		}
		checked, err := s.CheckTool(t.Context(), tool.name)
		if err != nil || checked.Version != tool.args {
			t.Errorf("check %s = %q, %v, want %q", tool.name, checked.Version, err, tool.args)
		}
	}
}

func TestProjectToolVersionsReachChildProcesses(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	first := testToolScript(t, "task", "echo first-task-version", "echo first-task-version")
	second := testToolScript(t, "task", "echo second-task-version", "echo second-task-version")
	launcher := testToolScript(t, "wails3", "exec task", "call task.cmd")
	if err := s.SetTool("task", second); err != nil {
		t.Fatal(err)
	}
	if err := s.AddToolVersion("task", "1.0.0", first); err != nil {
		t.Fatal(err)
	}
	if err := s.AddToolVersion("task", "2.0.0", second); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTool("wails3", launcher); err != nil {
		t.Fatal(err)
	}
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "Version test",
		Stages: []Stage{{
			Name: "Build",
			Steps: []Step{
				commandStep("Direct", "task"),
				commandStep("Child", "wails3"),
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	testCases := []struct {
		version string
		path    string
		output  string
	}{
		{
			"1.0.0",
			first,
			"first-task-version",
		},
		{
			"",
			second,
			"second-task-version",
		},
	}
	runs := make([]Execution, 0, len(testCases))
	for _, tc := range testCases {
		project, err := s.Import(t.Context(), ImportRequest{
			Source: "local",
			Value:  t.TempDir(),
			Name:   "Version test",
		})
		if err != nil {
			t.Fatal(err)
		}
		project.PipelineID = pipeline.ID
		project.ToolVersions = map[string]string{"task": tc.version}
		if _, err := s.SaveProject(project); err != nil {
			t.Fatal(err)
		}
		request := RunRequest{
			ProjectID: project.ID,
		}
		plan, err := s.Preview(t.Context(), request)
		if err != nil || len(plan.Problems) > 0 {
			t.Fatalf("preview: %v, %v", plan.Problems, err)
		}
		if plan.Steps[0].Path != tc.path {
			t.Fatalf("resolved %s, want %s", plan.Steps[0].Path, tc.path)
		}
		request.Approval = plan.Approval
		run, err := s.Start(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, run)
	}
	if err := s.SetToolVersion("task", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	for i, run := range runs {
		waitForSuccess(t, s, run.ID)
		log, err := s.ReadLog(run.ID, 0)
		if err != nil || strings.Count(log.Text, testCases[i].output) != 2 {
			t.Fatalf("expected the same version in both steps: %q, %v", log.Text, err)
		}
	}
}

func TestPipelineStepsPinToolVersions(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	first := testToolScript(t, "task", "echo pinned-task\nif [ \"$1\" = parent ]; then exec task child; fi",
		"echo pinned-task\r\nif \"%~1\"==\"parent\" call task.cmd child")
	second := testToolScript(t, "task", "echo inherited-task", "echo inherited-task")
	if err := s.AddToolVersion("task", "1.0.0", first); err != nil {
		t.Fatal(err)
	}
	if err := s.AddToolVersion("task", "2.0.0", second); err != nil {
		t.Fatal(err)
	}
	step := commandStep("Pinned", "task", "parent")
	step.ToolVersion = "1.0.0"
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "Pinned steps",
		Stages: []Stage{{
			Name: "Build",
			Steps: []Step{
				step, commandStep("Inherited", "task"),
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  t.TempDir(),
		Name:   "Task project",
	})
	if err != nil {
		t.Fatal(err)
	}
	project.PipelineID = pipeline.ID
	project.ToolVersions = map[string]string{"task": "2.0.0"}
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	request := RunRequest{
		ProjectID: project.ID,
	}
	preview, err := s.Preview(t.Context(), request)
	if err != nil || len(preview.Problems) > 0 {
		t.Fatalf("preview: %v, %v", preview.Problems, err)
	}
	for i, want := range []struct{ path, version string }{{
		first,
		"1.0.0",
	}, {
		second,
		"2.0.0",
	}} {
		planned := preview.Steps[i]
		if planned.Path != want.path || planned.ToolVersion != want.version || planned.Tool != "Task" {
			t.Fatalf("step %d: %+v", i, planned)
		}
	}
	request.Approval = preview.Approval
	run, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	log, err := s.ReadLog(run.ID, 0)
	if err != nil || strings.Count(log.Text, "pinned-task") != 2 || strings.Count(log.Text, "inherited-task") != 1 {
		t.Fatalf("unexpected build log: %q, %v", log.Text, err)
	}

	pipeline.Stages[0].Steps[0].ToolVersion = "9.9.9"
	pipeline, err = s.SavePipeline(pipeline)
	if err != nil {
		t.Fatal(err)
	}
	preview, err = s.Preview(t.Context(), request)
	if err != nil || len(preview.Problems) != 1 || !strings.Contains(preview.Problems[0], "task 9.9.9 不可用") {
		t.Fatalf("missing pin must be reported: %v, %v", preview.Problems, err)
	}
	request.Approval = preview.Approval
	if _, err := s.Start(t.Context(), request); err == nil {
		t.Fatal("starting with an unavailable tool version succeeded")
	}
	historical, err := s.Preview(t.Context(), RunRequest{
		RerunID: run.ID,
	})
	if err != nil || len(historical.Problems) > 0 || historical.Steps[0].Path != first {
		t.Fatalf("rerun did not keep the original pin: %v, %v", historical.Steps, err)
	}

	pipeline.Stages[0].Steps = []Step{step}
	if _, err := s.SavePipeline(pipeline); err != nil {
		t.Fatal(err)
	}
	project.ToolVersions["task"] = "9.9.9"
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	preview, err = s.Preview(t.Context(), request)
	if err != nil || len(preview.Problems) > 0 || preview.Steps[0].Path != first {
		t.Fatalf("step pin did not override the unavailable project version: %v, %v", preview.Problems, err)
	}
}

func testToolScript(t *testing.T, name, unix, windows string) string {
	t.Helper()
	script := "#!/bin/sh\n" + unix + "\n"
	if runtime.GOOS == "windows" {
		name += ".cmd"
		script = "@echo off\r\n" + windows + "\r\n"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWindowsPythonSkipsInstallShortcut(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires Windows command lookup")
	}
	local := t.TempDir()
	aliases := filepath.Join(local, "Microsoft", "WindowsApps")
	if err := os.MkdirAll(aliases, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("PATH", aliases)
	if err := os.WriteFile(filepath.Join(aliases, "python.cmd"), []byte("@exit /b 9009\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if path, err := resolveTool("python", "", nil, nil); err == nil {
		t.Fatalf("accepted install-only alias: %s", path)
	}
	real := testToolScript(t, "python3", "exit 0", "exit /b 0")
	t.Setenv("PATH", aliases+string(os.PathListSeparator)+filepath.Dir(real))
	if path, err := resolveTool("python", "", nil, nil); err != nil || path != real {
		t.Fatalf("Python resolved to %s, want %s: %v", path, real, err)
	}
}

func TestCustomToolRegistration(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	path := testToolScript(t, "custom-tool", "echo Custom 1.0", "echo Custom 1.0")
	if err := s.AddTool(ToolDefinition{
		Name:  "custom-tool",
		Label: "Custom Tool",
		Path:  path,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddToolVersion("custom-tool", "1.0", path); err != nil {
		t.Fatal(err)
	}
	tool, err := s.CheckTool(t.Context(), "custom-tool")
	if err != nil || tool.Version != "Custom 1.0" || tool.DefaultVersion != "1.0" {
		t.Fatalf("custom tool: %+v, %v", tool, err)
	}
}

func TestCheckAllToolsReportsRegisteredVersionsAndFailures(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	first := testToolScript(t, "groovy", "echo current-groovy", "echo current-groovy")
	second := testToolScript(t, "groovy", "echo alternate-groovy", "echo alternate-groovy")
	broken := testToolScript(t, "groovy", "exit 2", "exit /b 2")
	pwsh := testToolScript(t, "pwsh", "echo 7.6.0", "echo 7.6.0")
	t.Setenv("PATH", filepath.Dir(pwsh))
	for name, path := range map[string]string{"one": first, "two": second, "broken": broken} {
		if err := s.AddToolVersion("groovy", name, path); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetToolVersion("groovy", "one"); err != nil {
		t.Fatal(err)
	}
	tools, err := s.CheckAllTools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	found := make(map[string]Tool)
	for _, tool := range tools {
		found[tool.Name] = tool
	}
	groovy := found["groovy"]
	if groovy.Version != "current-groovy" || groovy.CheckError != "" || len(groovy.Versions) != 3 {
		t.Fatalf("unexpected Groovy results: %+v", groovy)
	}
	detected := make(map[string]ToolVersion)
	for _, version := range groovy.Versions {
		detected[version.Version] = version
	}
	if detected["one"].DetectedVersion != "current-groovy" || detected["two"].DetectedVersion != "alternate-groovy" ||
		detected["broken"].CheckError == "" {
		t.Fatalf("unexpected registered versions: %+v", detected)
	}
	if powershell := found["powershell"]; powershell.Path != pwsh || powershell.Version != "7.6.0" {
		t.Fatalf("unexpected PowerShell result: %+v", powershell)
	}
}

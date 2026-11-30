package studio

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPipelineWorkspaceInheritanceAndPost(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	create := testToolScript(t, "mkdir-step", "mkdir nested", "mkdir nested")
	fail := testToolScript(t, "fail-step", "exit 7", "exit /b 7")
	mark := testToolScript(t, "write-step", "printf done > finished.txt", "echo done> finished.txt")
	reset := commandStep("Reset", mark, "${runtime.workspacePath}")
	reset.WorkDir, reset.Always = ".", true
	failing := commandStep("Fail", fail, "${runtime.workspacePath}")
	post := commandStep("Cleanup", mark)
	failing.WorkDir, failing.Post = "nested", &post
	skipped := commandStep("Skipped", mark)
	skipped.Post = &post
	p, err := s.SavePipeline(Pipeline{Name: "Workspace and Post", Stages: []Stage{
		{Name: "First", Steps: []Step{commandStep("Create", create), failing, skipped}},
		{Name: "Second", Steps: []Step{reset}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{PipelineID: p.ID}
	plan, err := s.Preview(t.Context(), request)
	if err != nil || len(plan.Problems) != 0 {
		t.Fatalf("preview: %v, %v", plan.Problems, err)
	}
	if len(plan.Steps) != 6 || plan.Steps[1].Args[0] != plan.Dir || plan.Steps[2].WorkDir != "nested" ||
		plan.Steps[3].WorkDir != "." || plan.Steps[4].PostFor != 2 || plan.Steps[5].PostFor != 3 {
		t.Fatalf("unexpected plan: %+v", plan.Steps)
	}
	request.Approval = plan.Approval
	run, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for Active(run.Status) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		run, err = s.Execution(run.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	var states []string
	for _, step := range run.Steps {
		states = append(states, step.Status)
	}
	if run.Status != Failed || !slices.Equal(states, []string{Succeeded, Failed, Skipped, Succeeded, Succeeded, Skipped}) {
		t.Fatalf("execution = %s %v · %s", run.Status, states, run.Error)
	}
	for _, file := range []string{"finished.txt", "nested/finished.txt"} {
		if _, err := os.Stat(filepath.Join(plan.Dir, file)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestActReadsRootWorkflowAndDockerMatrix(t *testing.T) {
	dir := t.TempDir()
	workflow := `name: Build
on: workflow_dispatch
jobs:
  build:
    runs-on: ${{ matrix.os }}
    strategy:
      matrix:
        os: [ubuntu-latest, darwin-universal]
    steps:
      - run: echo hello
`
	if err := os.WriteFile(filepath.Join(dir, "Act.yml"), []byte(workflow), 0600); err != nil {
		t.Fatal(err)
	}
	run, err := readActRun(dir, dir, map[string]string{
		"mode": "docker", "event": "workflow_dispatch", "matrix": "os=ubuntu-latest", "inputs": "target=hello world",
	})
	if err != nil {
		t.Fatal(err)
	}
	args := run.args(dir, run.Workflow, "", "cache/act", "")
	if run.Workflow != "Act.yml" || !slices.Contains(args, "os:ubuntu-latest") || !slices.Contains(args, "target=hello world") ||
		!slices.Contains(args, "cache/act/actions") || !slices.Contains(args, "workflow_dispatch") {
		t.Fatalf("unexpected Act args: %v", args)
	}
	if _, err := readActRun(dir, dir, map[string]string{"mode": "docker", "matrix": "os=darwin-universal"}); err == nil ||
		!strings.Contains(err.Error(), "darwin-universal") {
		t.Fatalf("Docker accepted the macOS runner: %v", err)
	}
}

package studio

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFileOperationsResolvePreviewAndExecute(t *testing.T) {
	ctx := t.Context()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "staging")
	if err := os.MkdirAll(filepath.Join(dir, "input", "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "input", "nested", "data.txt"), []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	project, err := s.Import(ctx, ImportRequest{Source: "local", Value: dir, Name: "File operations"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveGlobalVariable(ctx, GlobalVariable{Name: "source.path", Value: "input"}); err != nil {
		t.Fatal(err)
	}
	step := func(operation, source, dest string) Step {
		return Step{Name: operation, Component: fileComponent, Settings: map[string]string{
			"operation": operation, "source": source, "destination": dest,
		}}
	}
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "Files", Params: map[string]string{"target": ""}, RequiredParams: []string{"target"},
		Stages: []Stage{{Name: "Files", Steps: []Step{
			step("copy", "${project.dir}/${vars.source.path}", "${params.target}"),
			step("tree", "${params.target}", ""),
			step("move", "${params.target}", "published"),
			step("list", "published", ""),
			step("delete", "${vars.source.path}", ""),
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{ProjectID: project.ID, PipelineID: pipeline.ID}
	plan, err := s.Preview(ctx, request)
	if err != nil || !slices.Contains(plan.Problems, "请填写必填参数 target") {
		t.Fatalf("missing required-parameter validation: %v (%v)", plan.Problems, err)
	}
	request.Params = map[string]string{"target": "../outside"}
	plan, err = s.Preview(ctx, request)
	if err != nil || len(plan.Problems) == 0 {
		t.Fatalf("preview accepted a path outside the working directory: %v", err)
	}
	request.Params["target"] = outside
	plan, err = s.Preview(ctx, request)
	if err != nil || len(plan.Problems) != 0 || plan.Steps[0].Settings["destination"] != outside ||
		!strings.Contains(plan.Steps[0].Detail, outside) {
		t.Fatalf("unexpected file preview: %+v (%v)", plan, err)
	}
	request.Approval = plan.Approval
	run, err := s.Start(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	data, err := os.ReadFile(filepath.Join(dir, "published", "nested", "data.txt"))
	if err != nil || string(data) != "payload" {
		t.Fatalf("unexpected published data: %q (%v)", data, err)
	}
	for _, name := range []string{filepath.Join(dir, "input"), outside} {
		if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be removed: %v", name, err)
		}
	}
	log, err := s.ReadLog(run.ID, 0)
	if err != nil || !strings.Contains(log.Text, "  nested/") || !strings.Contains(log.Text, "    data.txt") {
		t.Fatalf("missing indented directory listing: %s (%v)", log.Text, err)
	}
}

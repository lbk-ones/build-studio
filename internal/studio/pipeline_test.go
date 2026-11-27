package studio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPipelineDefaultVersionRemainsText(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	project, err := s.Import(t.Context(), ImportRequest{Source: "local", Value: t.TempDir(), Name: "Versioned app"})
	if err != nil {
		t.Fatal(err)
	}
	const version = "1.0.0"
	const artifact = "app-1.0.0.txt"
	if err := os.WriteFile(filepath.Join(project.Path, artifact), []byte(version), 0600); err != nil {
		t.Fatal(err)
	}
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "Versioned artifact", Params: map[string]string{"version": version},
		Stages: []Stage{archiveStage("app-${params.version}.txt")},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{ProjectID: project.ID, PipelineID: pipeline.ID}
	plan, err := s.Preview(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Params["version"] != version || plan.Steps[0].Pattern != artifact || len(plan.Problems) != 0 {
		t.Fatalf("unexpected preview: %+v", plan)
	}
	request.Approval = plan.Approval
	run, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	runPlan, err := s.Preview(t.Context(), RunRequest{RerunID: run.ID})
	if err != nil || runPlan.Params["version"] != version || runPlan.Steps[0].Pattern != artifact {
		t.Fatalf("unexpected historical preview: %+v, %v", runPlan, err)
	}
}

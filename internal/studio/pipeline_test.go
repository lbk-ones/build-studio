package studio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCreateProjectPipelineAndListInCreationOrder(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  t.TempDir(),
		Name:   "Example",
	})
	if err != nil {
		t.Fatal(err)
	}
	project.Favorite = true
	project.WorkflowPipelineID = "image-deploy"
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	older, err := s.SavePipeline(Pipeline{
		Name:   "A older",
		Stages: []Stage{archiveStage("app.txt")},
	})
	if err != nil {
		t.Fatal(err)
	}
	template, err := s.pipeline("go")
	if err != nil {
		t.Fatal(err)
	}
	template.ID, template.Name = "", "Example 流水线"
	if _, err := s.CreateProjectPipeline("missing", template); err == nil {
		t.Fatal("created a pipeline for a missing project")
	}
	newer, err := s.CreateProjectPipeline(project.ID, template)
	if err != nil || newer.Builtin || newer.Version != 1 || newer.Params["entry"] != "." || newer.ProjectID != project.ID {
		t.Fatalf("want a custom pipeline copied from the template, got %+v (%v)", newer, err)
	}
	updated, err := s.project(project.ID)
	if err != nil || updated.PipelineID != newer.ID || updated.WorkflowPipelineID != project.WorkflowPipelineID || !updated.Favorite {
		t.Fatalf("want the new default pipeline and other settings preserved, got %+v (%v)", updated, err)
	}
	older.Name = "A updated"
	if _, err := s.SavePipeline(older); err != nil {
		t.Fatal(err)
	}
	all, err := s.Pipelines()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != len(templates)+2 || all[0].ID != newer.ID || all[0].ProjectID != project.ID || all[1].ID != older.ID || all[1].Version != 2 || !all[2].Builtin {
		t.Fatalf("want newest custom pipelines first, then builtins, got %+v", all)
	}
	if err := s.DeleteProject(project.ID); err != nil {
		t.Fatal(err)
	}
	all, err = s.Pipelines()
	if err != nil || len(all) == 0 || all[0].ID != newer.ID || all[0].ProjectID != "" {
		t.Fatalf("want the custom pipeline kept after unlinking the removed project, got %+v (%v)", all, err)
	}
}

func TestPipelineDefaultVersionRemainsText(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  t.TempDir(),
		Name:   "Versioned app",
	})
	if err != nil {
		t.Fatal(err)
	}
	const version = "1.0.0"
	const artifact = "app-1.0.0.txt"
	if err := os.WriteFile(filepath.Join(project.Path, artifact), []byte(version), 0600); err != nil {
		t.Fatal(err)
	}
	pipeline, err := s.SavePipeline(Pipeline{
		Name:   "Versioned artifact",
		Params: map[string]string{"version": version},
		Stages: []Stage{archiveStage("app-${params.version}.txt")},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{
		ProjectID:  project.ID,
		PipelineID: pipeline.ID,
	}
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
	runPlan, err := s.Preview(t.Context(), RunRequest{
		RerunID: run.ID,
	})
	if err != nil || runPlan.Params["version"] != version || runPlan.Steps[0].Pattern != artifact {
		t.Fatalf("unexpected historical preview: %+v, %v", runPlan, err)
	}
}

func TestRestorePipelineVersionPreservesHistory(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	original, err := s.SavePipeline(Pipeline{
		Name: "Original", Params: map[string]string{"name": ""}, RequiredParams: []string{"name"},
		Stages: []Stage{archiveStage("${params.name}")},
	})
	if err != nil {
		t.Fatal(err)
	}
	edited := original
	edited.Name = "Edited"
	edited.RequiredParams = nil
	edited, err = s.SavePipeline(edited)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestorePipelineVersion(original.ID, 1, 1); err == nil {
		t.Fatal("stale rollback overwrote the active version")
	}
	restored, err := s.RestorePipelineVersion(original.ID, 1, 2)
	if err != nil || restored.Version != 3 || restored.Name != original.Name ||
		len(restored.RequiredParams) != 1 || restored.RequiredParams[0] != "name" {
		t.Fatalf("unexpected restored version: %+v (%v)", restored, err)
	}
	history, err := s.PipelineHistory(original.ID)
	if err != nil || len(history) != 3 || history[0].Version != 3 || history[1].Name != "Edited" ||
		history[2].Version != 1 || history[2].Name != "Original" {
		t.Fatalf("history changed after rollback: %+v (%v)", history, err)
	}
}

package studio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunAssociatedWorkflowAfterSuccess(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	dir := t.TempDir()
	for _, file := range []string{"build.txt", "workflow.txt"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(file), 0600); err != nil {
			t.Fatal(err)
		}
	}
	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  dir,
		Name:   "Workflow project",
	})
	if err != nil {
		t.Fatal(err)
	}
	build, err := s.SavePipeline(Pipeline{
		Name:   "Build",
		Stages: []Stage{archiveStage("build.txt")},
	})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := s.SavePipeline(Pipeline{
		Name:   "Workflow",
		TagID:  "qa",
		Params: map[string]string{"output": "default.txt"},
		Stages: []Stage{
			archiveStage("${params.output}"),
			{
				Name: "Deploy",
				Steps: []Step{commandStep("Check source artifact",
					testToolScript(t, "check-source", "test -f \"$1\"", "if not exist \"%~1\" exit /b 1"),
					"${runtime.artifactDir}/001/files/build.txt", "${runtime.artifactId}")},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	project.PipelineID = build.ID
	project.WorkflowPipelineID = "missing"
	if _, err := s.SaveProject(project); err == nil {
		t.Fatal("saved a missing workflow association")
	}
	project.WorkflowPipelineID = workflow.ID
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePipeline(workflow.ID); err == nil {
		t.Fatal("deleted a pipeline associated as a workflow")
	}

	failed := Execution{
		ID:          id(),
		ProjectID:   project.ID,
		ProjectName: project.Name,
		Status:      Failed,
		CreatedAt:   stamp(),
	}
	if err := s.insertExecution(&failed, Plan{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Preview(t.Context(), RunRequest{
		WorkflowSourceID: failed.ID,
	}); err == nil {
		t.Fatal("previewed a workflow from a failed build")
	}

	buildRequest := RunRequest{
		ProjectID: project.ID,
	}
	buildPlan, err := s.Preview(t.Context(), buildRequest)
	if err != nil {
		t.Fatal(err)
	}
	buildRequest.Approval = buildPlan.Approval
	upstream, err := s.Start(t.Context(), buildRequest)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, upstream.ID)

	request := RunRequest{
		WorkflowSourceID: upstream.ID,
		PipelineID:       build.ID,
		Params:           map[string]string{"output": "workflow.txt"},
	}
	plan, err := s.Preview(t.Context(), request)
	if err != nil || len(plan.Problems) != 0 || plan.WorkflowSourceID != upstream.ID ||
		plan.Project.ID != project.ID || plan.Pipeline.ID != workflow.ID || plan.Steps[0].Pattern != "workflow.txt" {
		t.Fatalf("unexpected workflow preview: %+v, %v", plan, err)
	}
	if got := filepath.Clean(plan.Steps[1].Args[0]); got != filepath.Join(s.artifactDir(project.ID, upstream.ID), "001", "files", "build.txt") {
		t.Fatalf("workflow did not use the source artifact directory: %s", got)
	}
	if got := plan.Steps[1].Args[1]; got != upstream.ID {
		t.Fatalf("workflow artifact ID = %q, want %q", got, upstream.ID)
	}
	runs, err := s.Executions()
	if err != nil || len(runs) != 2 {
		t.Fatalf("preview should not start a workflow: %+v, %v", runs, err)
	}
	request.Approval = plan.Approval
	project.WorkflowPipelineID = ""
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Start(t.Context(), request); err == nil {
		t.Fatal("started a workflow after its association was removed")
	}
	project.WorkflowPipelineID = workflow.ID
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	run, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	stored, err := s.Execution(run.ID)
	if err != nil || stored.WorkflowSourceID != upstream.ID || stored.Pipeline != workflow.Name {
		t.Fatalf("unexpected workflow execution: %+v, %v", stored, err)
	}
	if _, err := s.Preview(t.Context(), RunRequest{
		WorkflowSourceID: stored.ID,
	}); err == nil {
		t.Fatal("started a follow-up from a workflow execution")
	}
}

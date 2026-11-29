package studio

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveComponentDeletesMatchingArtifacts(t *testing.T) {
	ctx := t.Context()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"remove.zip", "keep.txt"} {
		if err := os.WriteFile(filepath.Join(dir, "dist", name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	project, err := s.Import(ctx, ImportRequest{Source: "local", Value: dir, Name: "Artifact cleanup"})
	if err != nil {
		t.Fatal(err)
	}
	save := func(name string, stages ...Stage) Pipeline {
		t.Helper()
		pipeline, err := s.SavePipeline(Pipeline{Name: name, Stages: stages})
		if err != nil {
			t.Fatal(err)
		}
		return pipeline
	}
	execute := func(pipeline Pipeline, params map[string]string) Execution {
		t.Helper()
		request := RunRequest{ProjectID: project.ID, PipelineID: pipeline.ID, Params: params}
		plan, err := s.Preview(ctx, request)
		if err != nil || len(plan.Problems) != 0 {
			t.Fatalf("preview: %v (%v)", plan.Problems, err)
		}
		request.Approval = plan.Approval
		run, err := s.Start(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		waitForSuccess(t, s, run.ID)
		return run
	}
	list := func(run Execution) []Artifact {
		t.Helper()
		groups, err := s.ArtifactGroups(ctx, run.ID)
		if err != nil || len(groups) != 1 {
			t.Fatalf("artifact groups: %+v (%v)", groups, err)
		}
		return groups[0].Items
	}
	cleanup := func(target string) Stage {
		return Stage{Name: "Cleanup", Steps: []Step{{
			Name: "Delete ZIP", Component: archiveComponent, Pattern: "${params.cleanup}",
			Settings: map[string]string{"operation": "delete", "executionId": target},
		}}}
	}
	previous := execute(save("Archive only", archiveStage("dist")), nil)
	previousItems := list(previous)
	if len(previousItems) != 2 {
		t.Fatalf("archive mode should create two records: %+v", previousItems)
	}
	current := execute(save("Archive and clean", archiveStage("dist"), cleanup("")), map[string]string{"cleanup": "dist/*.zip"})
	if artifacts := list(current); len(artifacts) != 1 || artifacts[0].Name != "keep.txt" {
		t.Fatalf("cleanup should leave the unmatched artifact: %+v", artifacts)
	}
	deletedCopy := filepath.Join(s.artifactDir(project.ID, current.ID), "001", "files", "dist", "remove.zip")
	if _, err := os.Stat(deletedCopy); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("archived file still present: %v", err)
	}
	if artifacts := list(previous); len(artifacts) != 2 {
		t.Fatalf("default cleanup affected another execution: %+v", artifacts)
	}
	explicit := save("Clean target", cleanup("${params.target}"))
	execute(explicit, map[string]string{"cleanup": "dist/*.zip", "target": previous.ID})
	repeated := execute(explicit, map[string]string{"cleanup": "dist/*.zip", "target": previous.ID})
	if artifacts := list(previous); len(artifacts) != 1 || artifacts[0].Name != "keep.txt" {
		t.Fatalf("explicit cleanup should leave the unmatched artifact: %+v", artifacts)
	}
	log, err := s.ReadLog(repeated.ID, 0)
	if err != nil || !strings.Contains(log.Text, "已删除 0 个制品及其记录") {
		t.Fatalf("repeated cleanup should succeed and log zero removals: %q (%v)", log.Text, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "dist", "remove.zip")); err != nil {
		t.Fatalf("cleanup removed the working directory copy: %v", err)
	}
	project.WorkflowPipelineID = save("Clean source", cleanup("")).ID
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	workflow, err := s.Preview(ctx, RunRequest{
		WorkflowSourceID: previous.ID, Params: map[string]string{"cleanup": "dist"},
	})
	if err != nil || len(workflow.Problems) != 0 || workflow.Steps[0].Settings["executionId"] != previous.ID {
		t.Fatalf("workflow cleanup should target its source execution: %v (%v)", workflow.Problems, err)
	}
	other, err := s.Import(ctx, ImportRequest{Source: "local", Value: t.TempDir(), Name: "Other project"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := s.Preview(ctx, RunRequest{
		ProjectID: other.ID, PipelineID: explicit.ID,
		Params: map[string]string{"cleanup": "dist", "target": previous.ID},
	})
	if err != nil || len(foreign.Problems) != 1 || !strings.Contains(foreign.Problems[0], "不属于当前项目") {
		t.Fatalf("preview should reject another project's execution: %v (%v)", foreign.Problems, err)
	}
}

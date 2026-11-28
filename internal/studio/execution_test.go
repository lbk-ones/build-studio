package studio

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenKeepsVersionTwoData(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	project, importErr := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  t.TempDir(),
		Name:   "Version two project",
	})
	_, versionErr := s.db.Exec(t.Context(), "DROP TABLE custom_tool; DROP TABLE credential; PRAGMA user_version=2;")
	s.Close()
	if importErr != nil || versionErr != nil {
		t.Fatalf("seed database: %v, %v", importErr, versionErr)
	}
	upgraded, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	loaded, err := upgraded.project(project.ID)
	if err != nil || loaded.Name != project.Name || loaded.Path != project.Path {
		t.Fatalf("legacy project was not preserved: %+v, %v", loaded, err)
	}
	if _, err := upgraded.Credentials(); err != nil {
		t.Fatal(err)
	}
	if _, err := upgraded.Tools(); err != nil {
		t.Fatal(err)
	}
}

func TestRerunKeepsPipelineVersionAndArchive(t *testing.T) {
	root := t.TempDir()
	workspace := t.TempDir()
	content := []byte("Build Studio artifact")
	if err := os.WriteFile(filepath.Join(workspace, "app.txt"), content, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  workspace,
		Name:   "Test app",
	})
	if err != nil {
		t.Fatal(err)
	}
	checkPath := testToolScript(t, "check-artifacts", "test -d \"$1\"", "if not exist \"%~1\\.\" exit /b 1")
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "Archive app",
		Stages: []Stage{
			archiveStage("app.txt"),
			{
				Name:  "Check artifacts",
				Steps: []Step{commandStep("Check artifact path", checkPath, "${runtime.artifactDir}", "${runtime.artifactId}")},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	project.PipelineID = pipeline.ID
	if _, err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	request := RunRequest{
		ProjectID: project.ID,
	}
	preview, err := s.Preview(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	request.Approval = preview.Approval
	first, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, first.ID)
	firstDir := s.artifactDir(project.ID, first.ID)
	if got := preview.Steps[1].Args[0]; got != firstDir || !filepath.IsAbs(got) {
		t.Fatalf("preview artifact directory = %q, want %q", got, firstDir)
	}
	if got := preview.Steps[1].Args[1]; got != first.ID {
		t.Fatalf("preview artifact ID = %q, want %q", got, first.ID)
	}

	pipeline.Stages = []Stage{archiveStage("missing.txt")}
	if _, err := s.SavePipeline(pipeline); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Start(t.Context(), request); err == nil {
		t.Fatal("starting with an outdated preview succeeded")
	}

	rerun := RunRequest{
		RerunID: first.ID,
	}
	old, err := s.Preview(t.Context(), rerun)
	if err != nil || old.Pipeline.Version != 1 || old.Steps[0].Pattern != "app.txt" {
		t.Fatalf("unexpected historical plan: %+v, %v", old, err)
	}
	rerun.Approval = old.Approval
	second, err := s.Start(t.Context(), rerun)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, second.ID)
	if got := old.Steps[1].Args[0]; got == firstDir || got != s.artifactDir(project.ID, second.ID) {
		t.Fatalf("rerun artifact directory = %q, execution = %s", got, second.ID)
	}
	if got := old.Steps[1].Args[1]; got != second.ID {
		t.Fatalf("rerun artifact ID = %q, want %q", got, second.ID)
	}
	items, err := s.Artifacts()
	if err != nil || len(items) != 2 {
		t.Fatalf("expected two archives, got %+v, %v", items, err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(content))
	if items[0].Path == items[1].Path || items[0].SHA256 != digest || items[1].SHA256 != digest {
		t.Fatalf("archives should retain their content in distinct paths: %+v", items)
	}
	if err := s.DeleteArtifact(t.Context(), items[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(items[0].Path); !os.IsNotExist(err) {
		t.Fatalf("deleted archive still exists: %v", err)
	}
	if _, err := os.Stat(items[1].Path); err != nil {
		t.Fatalf("unselected archive was affected: %v", err)
	}
	if count, err := s.DeleteAllArtifacts(t.Context()); err != nil || count != 1 {
		t.Fatalf("delete all: %d, %v", count, err)
	}
	if _, err := os.Stat(items[1].Path); !os.IsNotExist(err) {
		t.Fatalf("archive still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "app.txt")); err != nil {
		t.Fatalf("original source was affected: %v", err)
	}
	if overview, err := s.Overview(); err != nil || overview.ArtifactCount != 0 || overview.ArtifactBytes != 0 || len(overview.Recent) != 2 {
		t.Fatalf("unexpected overview after deletion: %+v, %v", overview, err)
	}
}

func waitForSuccess(t *testing.T, s *Studio, id string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(15 * time.Millisecond) {
		run, err := s.Execution(id)
		if err != nil {
			t.Fatal(err)
		}
		if Active(run.Status) {
			continue
		}
		if run.Status != Succeeded {
			t.Fatalf("execution ended with %s: %s", run.Status, run.Error)
		}
		return
	}
	t.Fatal("execution did not finish")
}

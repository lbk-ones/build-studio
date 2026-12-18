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

func TestStandalonePipelineUsesNewWorkDirForEachRun(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	createFile := testToolScript(t, "write-result", "printf done > result.txt", "echo done> result.txt")
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "Standalone archive",
		Stages: []Stage{
			{Name: "Prepare", Steps: []Step{commandStep("Write result", createFile, "${project.dir}")}},
			archiveStage("result.txt"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	start := func(request RunRequest) (Execution, Plan) {
		t.Helper()
		plan, err := s.Preview(t.Context(), request)
		if err != nil || len(plan.Problems) > 0 {
			t.Fatalf("preview standalone pipeline: %v, %v", plan.Problems, err)
		}
		if plan.Project.Source != standalonePipelineSource || plan.Steps[0].Args[0] != plan.Dir {
			t.Fatalf("preview did not resolve the standalone directory: %+v", plan)
		}
		if _, err := os.Stat(plan.Dir); !os.IsNotExist(err) {
			t.Fatalf("preview created the work directory: %v", err)
		}
		request.Approval = plan.Approval
		run, err := s.Start(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		waitForSuccess(t, s, run.ID)
		if run.StandaloneDir != plan.Dir || filepath.Base(plan.Dir) != run.ID {
			t.Fatalf("run directory %q does not match preview %q", run.StandaloneDir, plan.Dir)
		}
		if _, err := os.Stat(filepath.Join(run.StandaloneDir, "result.txt")); err != nil {
			t.Fatal(err)
		}
		return run, plan
	}

	first, _ := start(RunRequest{PipelineID: pipeline.ID})
	pipeline.Stages = []Stage{archiveStage("missing.txt")}
	if _, err := s.SavePipeline(pipeline); err != nil {
		t.Fatal(err)
	}
	second, rerun := start(RunRequest{RerunID: first.ID})
	if second.StandaloneDir == first.StandaloneDir || second.Number != first.Number+1 || rerun.Pipeline.Version != 1 {
		t.Fatalf("rerun should reuse the pipeline snapshot in a new directory: %+v", second)
	}
	if groups, err := s.ArtifactGroups(t.Context(), ""); err != nil || len(groups) != 2 {
		t.Fatalf("expected two standalone execution artifact groups: %+v, %v", groups, err)
	}
	if projects, err := s.Projects(); err != nil || len(projects) != 0 {
		t.Fatalf("standalone executions should not register projects: %+v, %v", projects, err)
	}
}

func TestExecutionPageSortsAndFiltersBeforePaging(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	project, err := s.Import(t.Context(), ImportRequest{Source: "local", Value: t.TempDir(), Name: "Project"})
	if err != nil {
		t.Fatal(err)
	}
	// Insert newest first to exercise sorting by time independently of insert order.
	for day := 23; day >= 1; day-- {
		status := Failed
		if day%2 == 1 {
			status = Succeeded
		}
		projectID := project.ID
		if day%3 == 0 {
			projectID = "removed-project"
		}
		run := Execution{ID: id(), ProjectID: projectID, Status: status, CreatedAt: fmt.Sprintf("2026-01-%02dT00:00:00.000000000Z", day)}
		if err := s.insertExecution(&run, Plan{}); err != nil {
			t.Fatal(err)
		}
	}

	for _, check := range []struct {
		requested, page, total, count int
		status, project, first, last  string
	}{
		{1, 1, 23, 10, "", "", "23", "14"},
		{2, 2, 23, 10, "", "", "13", "04"},
		{7, 3, 23, 3, "", "", "03", "01"},
		{2, 2, 12, 2, Succeeded, "", "03", "01"},
		{2, 1, 0, 0, Cancelled, "", "", ""},
		{2, 2, 16, 6, "", project.ID, "08", "01"},
		{1, 1, 4, 4, Succeeded, "other", "21", "03"},
	} {
		got, err := s.ExecutionPage(t.Context(), check.requested, check.status, check.project, "")
		if err != nil || got.Page != check.page || got.Total != check.total || len(got.Items) != check.count {
			t.Fatalf("page %d (%s): got %+v, %v", check.requested, check.status, got, err)
		}
		if got.ProjectCounts[project.ID] != 16 || got.ProjectCounts["removed-project"] != 7 {
			t.Fatalf("execution totals should cover all statuses and pages: %+v", got.ProjectCounts)
		}
		if check.count > 0 && (got.Items[0].CreatedAt[8:10] != check.first || got.Items[check.count-1].CreatedAt[8:10] != check.last) {
			t.Fatalf("page %d (%s) is out of order: %+v", check.requested, check.status, got.Items)
		}
	}
}

func TestExecutionPageSearch(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	project, err := s.Import(t.Context(), ImportRequest{Source: "local", Value: t.TempDir(), Name: "Project"})
	if err != nil {
		t.Fatal(err)
	}
	for day := 1; day <= 13; day++ {
		run := Execution{
			ID: id(), ProjectID: project.ID, ProjectName: "服务_A", Pipeline: "Build", Status: Succeeded,
			CreatedAt: fmt.Sprintf("2026-01-%02dT00:00:00.000000000Z", day),
		}
		if day == 1 {
			run.Status, run.AgentName, run.Pipeline = Failed, "Linux-01", "发布 100%"
			run.Tag = &PipelineTag{Name: "生产环境", Code: "PRD"}
		}
		if day == 13 {
			run.ProjectID, run.ProjectName = "pipeline-test", "独立执行"
		}
		if err := s.insertExecution(&run, Plan{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, check := range []struct {
		term, status, project string
		page, total, first    int
	}{
		{"  服务_a ", "", "", 2, 12, 2},
		{"bUiLd", Succeeded, project.ID, 2, 11, 2},
		{" #1 ", "", project.ID, 1, 1, 1},
		{"#1", "", "other", 1, 1, 1},
		{"#1", "", "", 1, 2, 1},
		{"linux", Failed, "", 1, 1, 1},
		{"本机", "", "", 1, 12, 1},
		{"prd", "", "", 1, 1, 1},
		{"生产", "", "", 1, 1, 1},
		{"%", "", "", 1, 1, 1},
		{"_", "", "", 1, 12, 12},
		{"发布", Succeeded, "", 1, 0, 0},
		{"' OR 1=1 --", "", "", 1, 0, 0},
	} {
		got, err := s.ExecutionPage(t.Context(), check.page, check.status, check.project, check.term)
		if err != nil || got.Total != check.total || got.Page != check.page ||
			len(got.Items) != min(10, check.total-(check.page-1)*10) ||
			(check.total > 0 && got.Items[0].Number != check.first) ||
			got.ProjectCounts[project.ID] != 12 || got.ProjectCounts["pipeline-test"] != 1 {
			t.Fatalf("search %+v: got %+v, %v", check, got, err)
		}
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

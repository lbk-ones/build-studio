package studio

import (
	"testing"
	"time"
)

func TestQuitOnClosePersists(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		want bool
		next bool
	}{
		{want: false, next: true},
		{want: true, next: false},
		{want: false, next: false},
	} {
		func() {
			s, err := Open(root, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if got := s.QuitOnClose(); got != test.want {
				t.Fatalf("quit on close = %t, want %t", got, test.want)
			}
			if err := s.SetQuitOnClose(t.Context(), test.next); err != nil {
				t.Fatal(err)
			}
			if got := s.QuitOnClose(); got != test.next {
				t.Fatalf("quit on close after save = %t, want %t", got, test.next)
			}
		}()
	}
}

func TestBuildConcurrencyAppliesToQueuedBuilds(t *testing.T) {
	ctx := t.Context()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if limit := s.BuildConcurrency(); limit != 2 {
		t.Fatalf("default build concurrency = %d, want 2", limit)
	}
	for _, limit := range []int{0, buildConcurrencySetting.max + 1} {
		if err := s.SetBuildConcurrency(ctx, limit); err == nil {
			t.Fatalf("accepted invalid build concurrency %d", limit)
		}
	}
	if err := s.SetBuildConcurrency(ctx, 1); err != nil {
		t.Fatal(err)
	}
	project, err := s.Import(ctx, ImportRequest{Source: "local", Name: "Queued project", Value: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	script := testToolScript(t, "build", "exit 0", "exit /b 0")
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "Queued pipeline", Stages: []Stage{{Name: "Build", Steps: []Step{commandStep("Build", script)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	projectRequest := RunRequest{ProjectID: project.ID, PipelineID: pipeline.ID}
	projectPlan, err := s.Preview(ctx, projectRequest)
	if err != nil {
		t.Fatal(err)
	}
	// Occupy the project's directory without depending on how long a subprocess runs.
	key := pathKey(projectPlan.Dir)
	s.mu.Lock()
	s.active[key] = true
	s.mu.Unlock()
	projectRequest.Approval = projectPlan.Approval
	projectRun, err := s.Start(ctx, projectRequest)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetBuildTimeoutMinutes(ctx, 7); err != nil {
		t.Fatal(err)
	}
	independent := RunRequest{PipelineID: pipeline.ID}
	independentPlan, err := s.Preview(ctx, independent)
	if err != nil {
		t.Fatal(err)
	}
	independent.Approval = independentPlan.Approval
	independentRun, err := s.Start(ctx, independent)
	if err != nil {
		t.Fatal(err)
	}
	if run, err := s.Execution(independentRun.ID); err != nil || run.Status != Queued {
		t.Fatalf("expected build to wait for capacity, got %s, %v", run.Status, err)
	}
	s.mu.Lock()
	projectJob, independentJob := s.jobs[projectRun.ID], s.jobs[independentRun.ID]
	s.mu.Unlock()
	if projectJob == nil || independentJob == nil {
		t.Fatal("expected both builds to be queued")
	}
	if projectJob.timeout != time.Hour || independentJob.timeout != 7*time.Minute {
		t.Fatalf("builds should keep the timeout at submission, got %v and %v", projectJob.timeout, independentJob.timeout)
	}
	if err := s.SetBuildConcurrency(ctx, 2); err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, independentRun.ID)
	if run, err := s.Execution(projectRun.ID); err != nil || run.Status != Queued {
		t.Fatalf("expected project build to wait for its directory, got %s, %v", run.Status, err)
	}
	s.mu.Lock()
	delete(s.active, key)
	s.pump()
	s.mu.Unlock()
	waitForSuccess(t, s, projectRun.ID)
}

func TestBuildSettingsPersist(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, minutes := range []int{0, buildTimeoutSetting.max + 1} {
		if err := s.SetBuildTimeoutMinutes(t.Context(), minutes); err == nil {
			s.Close()
			t.Fatalf("accepted invalid build timeout %d minutes", minutes)
		}
	}
	concurrencyErr := s.SetBuildConcurrency(t.Context(), 3)
	timeoutErr := s.SetBuildTimeoutMinutes(t.Context(), 15)
	s.Close()
	if concurrencyErr != nil || timeoutErr != nil {
		t.Fatalf("save build settings: %v, %v", concurrencyErr, timeoutErr)
	}
	reopened, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if concurrency, timeout := reopened.BuildConcurrency(), reopened.BuildTimeoutMinutes(); concurrency != 3 || timeout != 15 {
		t.Fatalf("reopened settings = %d builds, %d minutes, want 3 builds, 15 minutes", concurrency, timeout)
	}
}

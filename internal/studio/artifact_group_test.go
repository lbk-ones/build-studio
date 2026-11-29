package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArtifactGroupsByExecution(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	dir := t.TempDir()
	const filename = "app.txt"
	const content = "Build Studio artifact"
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  dir,
		Name:   "Artifact groups",
	})
	if err != nil {
		t.Fatal(err)
	}
	pipeline, err := s.SavePipeline(Pipeline{
		Name:   "Archive twice",
		TagID:  "qa",
		Stages: []Stage{archiveStage(filename), archiveStage(filename)},
	})
	if err != nil {
		t.Fatal(err)
	}

	var runs []Execution
	for range 2 {
		request := RunRequest{
			ProjectID:  project.ID,
			PipelineID: pipeline.ID,
		}
		plan, err := s.Preview(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		request.Approval = plan.Approval
		run, err := s.Start(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		waitForSuccess(t, s, run.ID)
		runs = append(runs, run)
	}

	groups, err := s.ArtifactGroups(t.Context(), "")
	if err != nil || len(groups) != 2 {
		t.Fatalf("expected two execution groups: %+v, %v", groups, err)
	}
	for i, group := range groups {
		run := runs[len(runs)-1-i]
		if group.ExecutionID != run.ID || group.ProjectID != project.ID || group.Number != run.Number || group.Pipeline != pipeline.Name ||
			group.ProjectName != project.Name || group.Tag == nil || group.Tag.Code != "qa" {
			t.Fatalf("unexpected group metadata: %+v", group)
		}
		if len(group.Items) != 2 || group.Size != 2*int64(len(content)) || group.Items[0].Path == group.Items[1].Path {
			t.Fatalf("group should contain both independently archived files: %+v", group)
		}
		paths := map[string]bool{"001/files/" + filename: true, "002/files/" + filename: true}
		for _, item := range group.Items {
			if !paths[item.RelativePath] {
				t.Fatalf("unexpected path relative to the execution artifact directory: %q", item.RelativePath)
			}
			delete(paths, item.RelativePath)
		}
	}
	selected, err := s.ArtifactGroups(t.Context(), runs[0].ID)
	if err != nil || len(selected) != 1 || selected[0].ExecutionID != runs[0].ID {
		t.Fatalf("unexpected filtered groups: %+v, %v", selected, err)
	}
	if err := s.DeleteArtifact(t.Context(), selected[0].Items[0].ID); err != nil {
		t.Fatal(err)
	}
	selected, err = s.ArtifactGroups(t.Context(), runs[0].ID)
	if err != nil || len(selected) != 1 || len(selected[0].Items) != 1 || selected[0].Size != int64(len(content)) {
		t.Fatalf("group did not reflect deletion: %+v, %v", selected, err)
	}
	if err := os.Remove(selected[0].Items[0].Path); err != nil {
		t.Fatal(err)
	}
	if count, err := s.DeleteAllArtifacts(t.Context()); err != nil || count != 3 {
		t.Fatalf("want to remove all three remaining records including the missing file: %d, %v", count, err)
	}
	if remaining, err := s.ArtifactGroups(t.Context(), ""); err != nil || len(remaining) != 0 {
		t.Fatalf("artifact records remain after bulk deletion: %+v, %v", remaining, err)
	}
	for _, item := range groups[0].Items {
		if _, err := os.Stat(item.Path); !os.IsNotExist(err) {
			t.Fatalf("artifact file still exists after bulk deletion: %s, %v", item.Path, err)
		}
	}
	if _, err := s.Execution(runs[0].ID); err != nil {
		t.Fatalf("bulk deletion affected execution history: %v", err)
	}
}

func TestArchiveMultiplePathsInOneStep(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	files := []string{"dist/app.bin", "dist/nested/readme.txt", "deploy.sh", "config/app settings.yml"}
	for _, name := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  dir,
		Name:   "Multiple archive paths",
	})
	if err != nil {
		t.Fatal(err)
	}
	pipeline, err := s.SavePipeline(Pipeline{
		Name:   "Archive release",
		Params: map[string]string{"config": "config/*.{yaml,yml}"},
		Stages: []Stage{archiveStage(" dist/\r\n./dist/*.bin\r\n\r\ndeploy.sh\r\n${params.config}\r\nmissing/*.zip")},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{
		ProjectID:  project.ID,
		PipelineID: pipeline.ID,
		Params:     map[string]string{"config": "../config.yml"},
	}
	plan, err := s.Preview(t.Context(), request)
	if err != nil || len(plan.Problems) != 1 || !strings.Contains(plan.Problems[0], "../config.yml") {
		t.Fatalf("preview did not reject the invalid rule: %v, %v", plan.Problems, err)
	}
	request.Params = nil
	plan, err = s.Preview(t.Context(), request)
	const rules = "dist/\n./dist/*.bin\ndeploy.sh\nconfig/*.{yaml,yml}\nmissing/*.zip"
	if err != nil || len(plan.Problems) != 0 || plan.Steps[0].Pattern != rules {
		t.Fatalf("unexpected archive preview: %+v, %v", plan, err)
	}
	request.Approval = plan.Approval
	run, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	items, err := s.Artifacts()
	if err != nil || len(items) != len(files) {
		t.Fatalf("expected each matching file to be indexed once: %+v, %v", items, err)
	}
	for _, name := range files {
		content, err := os.ReadFile(filepath.Join(s.artifactDir(project.ID, run.ID), "001", "files", name))
		if err != nil || string(content) != name {
			t.Fatalf("expected %s in the combined archive: %q, %v", name, content, err)
		}
	}
	log, err := s.ReadLog(run.ID, 0)
	if err != nil || !strings.Contains(log.Text, "归档规则未匹配到制品：missing/*.zip") || strings.Contains(log.Text, "归档规则未匹配到制品：./dist/*.bin") {
		t.Fatalf("unexpected archive log: %s, %v", log.Text, err)
	}
}

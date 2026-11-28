package studio

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPipelineTagLifecycle(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tags, err := s.PipelineTags()
	var codes []string
	for _, tag := range tags {
		codes = append(codes, tag.Code)
	}
	if err != nil || !slices.Equal(codes, []string{"dev", "qa", "pre", "prd"}) {
		t.Fatalf("unexpected presets %v: %v", tags, err)
	}
	if err := s.DeletePipelineTag(defaultTagID); err == nil {
		t.Fatal("deleted the default tag")
	}

	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  t.TempDir(),
		Name:   "Tagged app",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project.Path, "result-灰度(canary).txt"), []byte("result"), 0600); err != nil {
		t.Fatal(err)
	}
	config := Pipeline{
		Name:   "Tagged build",
		Stages: []Stage{archiveStage("result-${project.tag}.txt")},
	}
	pipeline, err := s.SavePipeline(config)
	if err != nil || pipeline.TagID != defaultTagID {
		t.Fatalf("unexpected default tag %q: %v", pipeline.TagID, err)
	}
	tag, err := s.SavePipelineTag(PipelineTag{
		Name: "灰度",
		Code: "Canary",
	})
	if err != nil || tag.Code != "canary" {
		t.Fatalf("unexpected tag %+v: %v", tag, err)
	}
	if _, err := s.SavePipelineTag(PipelineTag{
		Name: "重复",
		Code: "CANARY",
	}); err == nil {
		t.Fatal("saved a duplicate tag code")
	}
	config.TagID = "missing"
	if _, err := s.SavePipeline(config); err == nil {
		t.Fatal("accepted an unknown pipeline tag")
	}
	pipeline.TagID = tag.ID
	pipeline, err = s.SavePipeline(pipeline)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePipelineTag(tag.ID); err == nil {
		t.Fatal("deleted a tag in use")
	}

	request := RunRequest{
		ProjectID:  project.ID,
		PipelineID: pipeline.ID,
	}
	plan, err := s.Preview(t.Context(), request)
	if err != nil || plan.Tag == nil || *plan.Tag != tag {
		t.Fatalf("unexpected preview tag %+v: %v", plan.Tag, err)
	}
	if got := plan.Steps[0].Pattern; got != "result-灰度(canary).txt" {
		t.Fatalf("unexpected expanded archive pattern %q", got)
	}
	request.Approval = plan.Approval
	run, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	renamed := tag
	renamed.Name = "灰度发布"
	if _, err := s.SavePipelineTag(renamed); err != nil {
		t.Fatal(err)
	}
	plan, err = s.Preview(t.Context(), request)
	if err != nil || plan.Tag == nil || *plan.Tag != renamed {
		t.Fatalf("updated tag did not reach preview: %+v, %v", plan.Tag, err)
	}
	pipeline.TagID = defaultTagID
	if _, err := s.SavePipeline(pipeline); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePipelineTag(tag.ID); err != nil {
		t.Fatal(err)
	}
	stored, err := s.Execution(run.ID)
	if err != nil || stored.Tag == nil || *stored.Tag != tag {
		t.Fatalf("execution lost its tag snapshot: %+v, %v", stored.Tag, err)
	}
	items, err := s.Artifacts()
	if err != nil || len(items) != 1 || items[0].Tag == nil || *items[0].Tag != tag {
		t.Fatalf("artifact lost its tag snapshot: %+v, %v", items, err)
	}
	historical, err := s.Preview(t.Context(), RunRequest{
		RerunID: run.ID,
	})
	if err != nil || historical.Tag == nil || *historical.Tag != tag {
		t.Fatalf("rerun lost its tag snapshot: %+v, %v", historical.Tag, err)
	}
	if got := historical.Steps[0].Pattern; got != "result-灰度(canary).txt" {
		t.Fatalf("rerun expanded the wrong tag: %q", got)
	}

	if err := s.DeletePipelineTag("qa"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	tags, err = reopened.PipelineTags()
	if err != nil || len(tags) != 3 || slices.ContainsFunc(tags, func(tag PipelineTag) bool { return tag.ID == "qa" }) {
		t.Fatalf("removed preset returned after reopen: %+v, %v", tags, err)
	}
}

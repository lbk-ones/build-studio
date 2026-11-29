package studio

import (
	"slices"
	"strings"
	"testing"
)

func TestGlobalVariableValueTypeMigration(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	original, saveErr := s.SaveGlobalVariable(ctx, GlobalVariable{Name: "legacy", Value: " 旧值\r\n "})
	_, migrationErr := s.db.Exec(ctx, "DELETE FROM global_variable WHERE name <> 'legacy'; ALTER TABLE global_variable DROP COLUMN value_type; PRAGMA user_version = 5;")
	s.Close()
	if saveErr != nil || migrationErr != nil {
		t.Fatalf("seed legacy variables: %v, %v", saveErr, migrationErr)
	}
	s, err = Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	items, err := s.GlobalVariables(ctx)
	if err != nil || !slices.Contains(items, original) || original.ValueType != "text" {
		t.Fatalf("legacy variable was not preserved as text: %+v (%v)", items, err)
	}
}

func TestGlobalVariablesInPreview(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s != nil {
			s.Close()
		}
	})

	defaults, err := s.GlobalVariables(ctx)
	if err != nil {
		t.Fatal(err)
	}
	save := func(variable GlobalVariable) GlobalVariable {
		t.Helper()
		saved, err := s.SaveGlobalVariable(ctx, variable)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	version := save(GlobalVariable{Name: " version ", Value: "v${params.version}", ValueType: "ssh"})
	artifact := save(GlobalVariable{Name: "artifact", Value: "${project.name}-${vars.version}.txt"})
	literal := save(GlobalVariable{Name: "literal", Value: " 001\n "})
	empty := save(GlobalVariable{Name: "empty"})
	if version.Name != "version" || version.ID == "" || version.ValueType != "ssh" {
		t.Fatalf("unexpected saved variable: %+v", version)
	}
	if _, err := s.SaveGlobalVariable(ctx, GlobalVariable{Name: "version"}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("expected duplicate name error, got %v", err)
	}
	if _, err := s.SaveGlobalVariable(ctx, GlobalVariable{Name: "invalid name"}); err == nil {
		t.Fatal("saved a variable with an invalid name")
	}

	s.Close()
	s, err = Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	items, err := s.GlobalVariables(ctx)
	if err != nil || !slices.Equal(items, slices.Concat(defaults, []GlobalVariable{version, artifact, literal, empty})) {
		t.Fatalf("unexpected persisted variables: %+v (%v)", items, err)
	}

	project, err := s.Import(ctx, ImportRequest{Source: "local", Value: t.TempDir(), Name: "app"})
	if err != nil {
		t.Fatal(err)
	}
	pipeline, err := s.SavePipeline(Pipeline{
		Name:   "Archive with variables",
		Params: map[string]string{"file": "${vars.artifact}${vars.empty}", "version": "default"},
		Stages: []Stage{archiveStage("${params.file}")},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{ProjectID: project.ID, PipelineID: pipeline.ID, Params: map[string]string{"version": "001"}}
	preview := func() Plan {
		t.Helper()
		plan, err := s.Preview(ctx, request)
		if err != nil || len(plan.Steps) != 1 {
			t.Fatalf("preview: %+v (%v)", plan, err)
		}
		return plan
	}
	plan := preview()
	if len(plan.Problems) != 0 || plan.Steps[0].Pattern != "app-v001.txt" || plan.Params["file"] != "${vars.artifact}${vars.empty}" {
		t.Fatalf("unexpected variable expansion: %+v", plan)
	}

	version.Value = "build-${params.version}"
	version.ValueType = "typescript"
	version = save(version)
	request.Approval = plan.Approval
	if _, err := s.Start(ctx, request); err == nil || !strings.Contains(err.Error(), "重新预览") {
		t.Fatalf("expected variable update to invalidate approval, got %v", err)
	}
	plan = preview()
	if len(plan.Problems) != 0 || plan.Steps[0].Pattern != "app-build-001.txt" {
		t.Fatalf("preview did not use the updated variable: %+v", plan)
	}
	version.Value = "${vars.artifact}"
	version = save(version)
	plan = preview()
	if len(plan.Problems) != 1 || !strings.Contains(plan.Problems[0], "变量循环引用 ${vars.artifact}") {
		t.Fatalf("expected cyclic reference error, got %v", plan.Problems)
	}

	if err := s.DeleteGlobalVariable(ctx, version.ID); err != nil {
		t.Fatal(err)
	}
	items, err = s.GlobalVariables(ctx)
	if err != nil || !slices.Equal(items, slices.Concat(defaults, []GlobalVariable{artifact, literal, empty})) {
		t.Fatalf("unexpected variables after deletion: %+v (%v)", items, err)
	}
	plan = preview()
	if len(plan.Problems) != 1 || !strings.Contains(plan.Problems[0], "缺少变量 ${vars.version}") {
		t.Fatalf("expected missing reference error, got %v", plan.Problems)
	}
}

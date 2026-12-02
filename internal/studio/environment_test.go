package studio

import (
	"path/filepath"
	"testing"
)

func TestEnvironmentBackupRestoresCredentialsAndKeepsProjects(t *testing.T) {
	ctx := t.Context()
	source, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	target, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	project, err := source.Import(ctx, ImportRequest{Source: "local", Name: "Source project", Value: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	local, err := target.Import(ctx, ImportRequest{Source: "local", Name: "Target project", Value: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	credential, err := source.SaveCredential(CredentialRequest{
		Credential: Credential{Name: "Backup token", Kind: "generic"}, Secret: "portable-credential",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.SaveGlobalVariable(ctx, GlobalVariable{Name: "backup_portable", Value: "value"}); err != nil {
		t.Fatal(err)
	}
	pipeline, err := source.CreateProjectPipeline(project.ID, Pipeline{
		Name: "Portable pipeline", TagID: "qa", Stages: []Stage{{Name: "Stage", Steps: []Step{commandStep("Step", "git")}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	pipeline.Description = "Second version"
	pipeline, err = source.SavePipeline(pipeline)
	if err != nil {
		t.Fatal(err)
	}
	if err := source.SetQuitOnClose(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := source.SetBuildConcurrency(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if err := source.SetBuildTimeoutMinutes(ctx, 90); err != nil {
		t.Fatal(err)
	}
	const password = "backup-test-password"
	path := filepath.Join(t.TempDir(), "settings.zip")
	if err := source.ExportEnvironment(ctx, path, password); err != nil {
		t.Fatal(err)
	}
	if err := target.ImportEnvironment(ctx, path, "wrong password"); err == nil || target.QuitOnClose() {
		t.Fatalf("wrong password changed settings: %v", err)
	}
	for range 2 {
		if err := target.ImportEnvironment(ctx, path, password); err != nil {
			t.Fatal(err)
		}
	}
	if limit := target.BuildConcurrency(); limit != 4 {
		t.Fatalf("imported build concurrency = %d, want 4", limit)
	}
	if minutes := target.BuildTimeoutMinutes(); minutes != 90 {
		t.Fatalf("imported build timeout = %d minutes, want 90", minutes)
	}
	projects, err := target.Projects()
	if err != nil || len(projects) != 1 || projects[0].ID != local.ID {
		t.Fatalf("target projects = %+v, %v", projects, err)
	}
	items, err := target.Pipelines()
	if err != nil || len(items) == 0 || items[0].ID != pipeline.ID || items[0].ProjectID != "" {
		t.Fatalf("restored pipeline list = %+v, %v", items, err)
	}
	revisions, err := target.PipelineHistory(pipeline.ID)
	if err != nil || len(revisions) != 2 || revisions[0].Description != pipeline.Description {
		t.Fatalf("restored revisions = %+v, %v", revisions, err)
	}
	metadata, secret, err := target.credentialSecret(credential.ID, "")
	if err != nil || metadata.Revision == credential.Revision || secret.Secret != "portable-credential" {
		t.Fatalf("portable credential was not restored: %v", err)
	}
	variables, err := target.GlobalVariables(ctx)
	if err != nil || !target.QuitOnClose() {
		t.Fatalf("configuration not restored: %v", err)
	}
	for _, variable := range variables {
		if variable.Name == "backup_portable" && variable.Value == "value" {
			return
		}
	}
	t.Fatal("global variable absent from restored configuration")
}

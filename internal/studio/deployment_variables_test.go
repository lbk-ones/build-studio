package studio

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestDeploymentVariablesShellSyntax(t *testing.T) {
	bash, err := resolveTool("bash", "", nil, nil)
	if err != nil {
		t.Skip(err)
	}
	for _, variable := range deploymentVariables {
		t.Run(variable.Name, func(t *testing.T) {
			command := exec.CommandContext(t.Context(), bash, "--posix", "-n")
			command.Stdin = strings.NewReader(variable.Value)
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("deployment script syntax: %s (%v)", output, err)
			}
		})
	}
}

func TestDeploymentVariableDefaultsUpgrade(t *testing.T) {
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

	// Simulate the previous presets with an edited Java script and a missing Python script.
	if _, err := s.db.Exec(ctx, "DELETE FROM global_variable; PRAGMA user_version = 7;"); err != nil {
		t.Fatal(err)
	}
	saved, err := s.SaveGlobalVariable(ctx, GlobalVariable{Name: "deploy.java", Value: "echo custom", ValueType: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	items, err := s.GlobalVariables(ctx)
	migrated := saved
	migrated.Name += "_"
	migrated.ID = builtinVariableIDPrefix + migrated.Name
	migrated.Builtin = true
	if err != nil || len(items) != 4 || !slices.Contains(items, migrated) {
		t.Fatalf("upgrade did not migrate the edited Java script and restore missing defaults: %+v (%v)", items, err)
	}
	goVariable := slices.IndexFunc(items, func(item GlobalVariable) bool { return item.Name == "deploy.go_" })
	pythonVariable := slices.IndexFunc(items, func(item GlobalVariable) bool { return item.Name == "deploy.python_" })
	if goVariable < 0 || pythonVariable < 0 {
		t.Fatalf("missing deployment variables: %+v", items)
	}
	edited := items[goVariable]
	edited.Value = "echo updated"
	if updated, err := s.SaveGlobalVariable(ctx, edited); err != nil || updated != edited {
		t.Fatalf("editing the default script failed: %+v (%v)", updated, err)
	}
	renamed := edited
	renamed.Name = "custom.go"
	renamed.Builtin = false
	if _, err := s.SaveGlobalVariable(ctx, renamed); err == nil {
		t.Fatal("a default variable was renamed")
	}
	if err := s.DeleteGlobalVariable(ctx, items[pythonVariable].ID); err == nil {
		t.Fatal("a default variable was deleted")
	}
	s.Close()
	s, err = Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	items, err = s.GlobalVariables(ctx)
	if err != nil || len(items) != 4 || !slices.Contains(items, edited) ||
		!slices.ContainsFunc(items, func(item GlobalVariable) bool { return item.Name == "deploy.python_" && item.Builtin }) {
		t.Fatalf("reopening the workspace changed the edited or protected variables: %+v (%v)", items, err)
	}
}

func TestDeploymentVariablesInSSHPreview(t *testing.T) {
	ctx := t.Context()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	project, err := s.Import(ctx, ImportRequest{Source: "local", Value: t.TempDir(), Name: "Deployment fixture"})
	if err != nil {
		t.Fatal(err)
	}
	credential, err := s.SaveCredential(CredentialRequest{
		Credential: Credential{Name: "SSH preview", Kind: "ssh", Host: "preview.invalid", Username: "deployer", Auth: "password"},
		Secret:     "preview-fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	template := deploymentTemplate(false)
	steps := template.Stages[0].Steps
	ssh := steps[slices.IndexFunc(steps, func(step Step) bool { return step.Component == sshComponent })]
	ssh.CredentialID = credential.ID
	pipeline, err := s.SavePipeline(Pipeline{
		Name:   "Deployment preview",
		Params: template.Params,
		Stages: []Stage{{Name: "Publish", Steps: []Step{ssh}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	defaults, err := s.GlobalVariables(ctx)
	if err != nil || len(defaults) != 4 {
		t.Fatalf("new workspace is missing default scripts: %+v (%v)", defaults, err)
	}
	for _, variable := range defaults {
		t.Run(variable.Name, func(t *testing.T) {
			if !variable.Builtin || !strings.HasSuffix(variable.Name, "_") || variable.ValueType != "ssh" {
				t.Fatalf("invalid default deployment variable: %q (%s)", variable.Name, variable.ValueType)
			}
			const commandPrefix = "DEPLOY_ROOT='/srv/app'; DEPLOY_SERVICE='app.service'; "
			for _, name := range []string{variable.Name, strings.TrimSuffix(variable.Name, "_")} {
				request := RunRequest{
					ProjectID: project.ID, PipelineID: pipeline.ID,
					Params: map[string]string{
						"remoteDir":     "/srv/app/releases/example",
						"deployCommand": commandPrefix + "${vars." + name + "}",
					},
				}
				plan, err := s.Preview(ctx, request)
				if err != nil || len(plan.Problems) != 0 || len(plan.Steps) != 1 {
					t.Fatalf("unexpected preview for %q: %v (%v)", name, plan.Problems, err)
				}
				script := plan.Steps[0].Settings["script"]
				if !strings.Contains(script, "cd '/srv/app/releases/example'\ntar -xf ") ||
					!strings.HasSuffix(script, "\n"+commandPrefix+variable.Value) {
					t.Fatalf("deployment variable %q did not expand after extraction: %q", name, script)
				}
			}
		})
	}
}

package studio

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDockerDeliveryUsesScopedRegistryAuthentication(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	t.Setenv("DOCKER_CONTEXT", "")
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	docker := testToolScript(t, "docker", "printf '%s\\n' \"$*\"", "echo %*")
	if err := s.SetTool("docker", docker); err != nil {
		t.Fatal(err)
	}
	const secret = "fixture-registry-token"
	credential, err := s.SaveCredential(CredentialRequest{
		Credential: Credential{
			Name:     "Harbor fixture",
			Kind:     "registry",
			Host:     "harbor.example.test",
			Username: "robot",
		},
		Secret: secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "Dockerfile"), []byte("FROM scratch"), 0600); err != nil {
		t.Fatal(err)
	}
	image := "harbor.example.test/build/app:test"
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "Docker delivery",
		Stages: []Stage{{
			Name: "Publish",
			Steps: []Step{
				{
					Name:      "Build",
					Component: dockerBuildComponent,
					Settings:  map[string]string{"image": image},
				},
				{
					Name:         "Push",
					Component:    dockerPushComponent,
					CredentialID: credential.ID,
					Settings:     map[string]string{"image": image},
				},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  work,
		Name:   "Docker fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{
		ProjectID:  project.ID,
		PipelineID: pipeline.ID,
	}
	plan, err := s.Preview(t.Context(), request)
	if err != nil || len(plan.Problems) != 0 {
		t.Fatalf("preview: %v, %v", plan.Problems, err)
	}
	if !slices.Equal(plan.Steps[0].Args, []string{"build", "--file", "Dockerfile", "--tag", image, "--", "."}) ||
		!slices.Equal(plan.Steps[1].Args, []string{"push", "--", image}) {
		t.Fatalf("unexpected Docker commands: %+v", plan.Steps)
	}
	request.Approval = plan.Approval
	run, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	log, err := s.ReadLog(run.ID, 0)
	if err != nil || !strings.Contains(strings.ReplaceAll(log.Text, `"`, ""), "push -- "+image) || strings.Contains(log.Text, secret) {
		t.Fatalf("unexpected log: %q, %v", log.Text, err)
	}
	matches, err := filepath.Glob(filepath.Join(s.Root(), ".docker-auth-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("registry config leaked: %v, %v", matches, err)
	}
	configDir := t.TempDir()
	if err := writeDockerConfig(configDir, credential, credentialSecret{
		Secret: secret,
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	var config struct{ Auths map[string]map[string]string }
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	auth, err := base64.StdEncoding.DecodeString(config.Auths[credential.Host]["auth"])
	if err != nil || string(auth) != "robot:"+secret || len(config.Auths) != 1 {
		t.Fatal("the Docker config did not scope authentication to the chosen registry")
	}
}

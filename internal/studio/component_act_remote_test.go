package studio

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/pkg/sftp"
)

func TestActRemoteTransfersWorkspaceAndArchivesArtifacts(t *testing.T) {
	const password = "act-remote-test-password"
	var files *sftp.Client
	ready := make(chan struct{})
	artifactArg := regexp.MustCompile(`'--artifact-server-path' '([^']+)'`)
	host, fingerprint := testSSHServer(t, password, func(command string) error {
		<-ready
		artifactPath := artifactArg.FindStringSubmatch(command)
		if len(artifactPath) != 2 || !strings.Contains(command, "'windows-latest=-self-hosted'") ||
			!strings.Contains(command, "/test-act/cache/act/actions") {
			return fmt.Errorf("unexpected remote Act command: %s", command)
		}
		temp := path.Dir(artifactPath[1])
		if _, err := files.Stat(path.Join(temp, "workspace", "Act.yml")); err != nil {
			return err
		}
		file, err := files.Create(path.Join(artifactPath[1], "result.zip"))
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = file.Write([]byte("remote output"))
		return err
	})
	ctx := t.Context()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	item, err := s.SaveCredential(CredentialRequest{Credential: Credential{
		Name: "Remote runner", Kind: "ssh", Host: host, Username: "tester", Auth: "password", HostKey: fingerprint,
	}, Secret: password})
	if err != nil {
		t.Fatal(err)
	}
	client, err := connectSSH(ctx, item, credentialSecret{Secret: password})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	files, err = sftp.NewClient(client)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	close(ready)
	workspace := t.TempDir()
	workflow := "on: push\njobs:\n  build:\n    runs-on: windows-latest\n    steps:\n      - run: echo test\n"
	if err := os.WriteFile(filepath.Join(workspace, "Act.yml"), []byte(workflow), 0600); err != nil {
		t.Fatal(err)
	}
	project, err := s.Import(ctx, ImportRequest{Source: "local", Name: "Act project", Value: workspace})
	if err != nil {
		t.Fatal(err)
	}
	pipeline, err := s.SavePipeline(Pipeline{Name: "Act remote", Stages: []Stage{{Name: "Build", Steps: []Step{{
		Name: "Run Act", Component: actComponent, CredentialID: item.ID,
		Settings: map[string]string{"mode": "remote", "remoteDataDir": "/test-act", "artifacts": "true"},
	}}}}})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{ProjectID: project.ID, PipelineID: pipeline.ID}
	plan, err := s.Preview(ctx, request)
	if err != nil || len(plan.Problems) > 0 {
		t.Fatalf("Act preview: %v, %v", plan.Problems, err)
	}
	request.Approval = plan.Approval
	run, err := s.Start(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	groups, err := s.ArtifactGroups(ctx, run.ID)
	if err != nil || len(groups) != 1 || len(groups[0].Items) != 1 {
		t.Fatalf("Act artifacts: %+v, %v", groups, err)
	}
	data, err := os.ReadFile(groups[0].Items[0].Path)
	if err != nil || string(data) != "remote output" {
		t.Fatalf("Act artifact did not survive transfer: %q, %v", data, err)
	}
	if entries, err := files.ReadDir("/test-act/runs"); err != nil || len(entries) != 0 {
		t.Fatalf("temporary remote workspace remains: %+v, %v", entries, err)
	}
}

package agentruntime

import (
	"context"
	"encoding/pem"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"build-studio/internal/toolpreset"
	p "build-studio/pkg/agentprotocol"
)

func TestGitPresetCheckout(t *testing.T) {
	if os.Getenv("BUILDSTUDIO_TEST_GIT_PRESET") != "1" {
		t.Skip("requires GitHub release and repository access")
	}
	id := p.ID()
	agent, err := Open(filepath.Join(t.TempDir(), "git test"), "git-test", Config{Listen: "127.0.0.1:0", AgentID: id, Password: "git-test-password"})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	versions := toolpreset.Versions("git", runtime.GOOS, runtime.GOARCH)
	if len(versions) == 0 {
		t.Skip("unsupported platform")
	}
	t.Setenv("PATH", t.TempDir())
	spec := p.ToolSpec{ToolRef: p.ToolRef{Name: "git", Version: versions[0]}, Platform: runtime.GOOS + "-" + runtime.GOARCH, Preset: true}
	git, err := agent.installTool(t.Context(), agent.controllers[id], spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if path, err := agent.defaultTool("git"); err != nil || path != git {
		t.Fatalf("default Git: %s, %v", path, err)
	}
	task, err := createTaskJournal(agent.controllers[id].taskDir(), storedTask{TaskRef: p.TaskRef{TaskID: p.ID(), Attempt: 1}})
	if err != nil {
		t.Fatal(err)
	}
	workspace := p.Workspace{Mode: p.GitBranch, Repository: "https://github.com/desktop/dugite-native.git", Branch: "main"}
	if err := agent.checkout(t.Context(), task, &workspace, t.TempDir()); err != nil {
		for seq := uint64(1); seq <= task.seq; seq++ {
			if event, readErr := task.read(seq); readErr == nil {
				t.Log(event.Event.Data)
			}
		}
		t.Fatal(err)
	}
	if !commitPattern.MatchString(workspace.Commit) {
		t.Fatalf("invalid Git commit %q", workspace.Commit)
	}
}

func TestCheckoutUsesApprovedCommit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git executable unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	gitRun := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, git, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	serverRoot := t.TempDir()
	repo := filepath.Join(serverRoot, "fixture.git")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	gitRun(repo, "init", "-q")
	gitRun(repo, "config", "user.email", "fixture@example.invalid")
	gitRun(repo, "config", "user.name", "Fixture")
	filename := filepath.Join(repo, "source.txt")
	if err := os.WriteFile(filename, []byte("approved\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(repo, "add", "source.txt")
	gitRun(repo, "commit", "-qm", "approved")
	commit := gitRun(repo, "rev-parse", "HEAD")
	if err := os.WriteFile(filename, []byte("new HEAD\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(repo, "commit", "-qam", "new HEAD")
	gitRun(repo, "branch", "release/latest")
	latest := gitRun(repo, "rev-parse", "HEAD")
	gitRun(repo, "checkout", "-q", "--detach", commit)
	backendName := "git-http-backend"
	if runtime.GOOS == "windows" {
		backendName += ".exe"
	}
	backend := filepath.Join(gitRun(repo, "--exec-path"), backendName)
	if _, err := os.Stat(backend); err != nil {
		t.Skipf("Git HTTP backend unavailable: %v", err)
	}
	server := httptest.NewTLSServer(&cgi.Handler{Path: backend, Root: "/", Env: []string{
		"GIT_PROJECT_ROOT=" + filepath.ToSlash(serverRoot), "GIT_HTTP_EXPORT_ALL=1",
	}})
	defer server.Close()
	root := t.TempDir()
	ca := filepath.Join(root, "git-ca.crt")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", ca)
	agentID := p.ID()
	agent, err := Open(root, "git-test", Config{Listen: "127.0.0.1:0", AgentID: agentID, Password: "git-test-password"})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	task, err := createTaskJournal(agent.controllers[agentID].taskDir(), storedTask{TaskRef: p.TaskRef{TaskID: p.ID(), Attempt: 1}})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	err = agent.checkout(ctx, task, &p.Workspace{Repository: server.URL + "/fixture.git", Commit: commit}, target)
	if err != nil {
		for seq := uint64(1); seq <= task.seq; seq++ {
			if event, readErr := task.read(seq); readErr == nil {
				t.Log(event.Event.Data)
			}
		}
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(target, "source.txt"))
	if err != nil || string(content) != "approved\n" {
		t.Fatalf("checkout: %q, %v", content, err)
	}
	branch := p.Workspace{Mode: p.GitBranch, Repository: server.URL + "/fixture.git", Branch: "release/latest"}
	branchDir := t.TempDir()
	if err := agent.checkout(ctx, task, &branch, branchDir); err != nil {
		t.Fatal(err)
	}
	if got := gitRun(branchDir, "rev-parse", "HEAD"); got != latest || branch.Commit != latest {
		t.Fatalf("got %s want %s", got, latest)
	}
	for _, invalid := range []string{"", "--upload-pack", "refs/heads/main", "main~1", "a..b", "v1:main", "a//b", ".hidden", "bad name", "foo.lock"} {
		branch.Branch = invalid
		if err := agent.checkout(ctx, task, &branch, branchDir); err == nil || !strings.Contains(err.Error(), "invalid Git branch") {
			t.Fatalf("accepted %q: %v", invalid, err)
		}
	}
}

package studio

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/toolpreset"
	p "build-studio/pkg/agentprotocol"
)

func testServerCertificate(t *testing.T) *AgentCertificate {
	t.Helper()
	cert, err := GenerateAgentCertificate("127.0.0.1", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func testClientCertificate(t *testing.T, s *Studio, id string) string {
	t.Helper()
	cert, err := s.AgentControllerCertificate(id)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func testAgentHTTP(t *testing.T, server *AgentCertificate, identity ...tls.Certificate) *http.Client {
	t.Helper()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(server.PEM)) {
		t.Fatal("invalid server certificate")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: roots, Certificates: identity,
	}}, Timeout: 5 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

func TestOneAgentServesTwoControllers(t *testing.T) {
	first, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	credentials := make(map[string]string)
	cert := testServerCertificate(t)
	pins := make(map[string]string)
	add := func(s *Studio) string {
		t.Helper()
		password := s.GenerateAgentPassword()
		id := p.ID()
		pins[id] = testClientCertificate(t, s, id)
		node, err := s.AddAgent(AgentNodeRequest{ID: id, Name: "shared", MaxConcurrency: 2, Enabled: true,
			Address: "https://" + listener.Addr().String(), Password: password, TLSCertificate: &cert.PEM})
		if err != nil {
			t.Fatal(err)
		}
		credentials[node.ID] = password
		return node.ID
	}
	firstID, secondID := add(first), add(second)
	agent, err := agentruntime.Open(t.TempDir(), "multi-test", agentruntime.Config{
		Listen: listener.Addr().String(), Controllers: credentials, MaxConcurrency: 2,
		TLSCertFile: cert.CertificatePath, TLSKeyFile: cert.KeyPath, ControllerCertificates: pins,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	done := make(chan error, 1)
	go func() { done <- agent.Serve(ctx, listener) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		agent.Close()
	}()
	waitAgent(t, ctx, func() bool { return first.agents.online(firstID) && second.agents.online(secondID) })
	_, identity, err := first.controllerIdentity(firstID, false)
	if err != nil {
		t.Fatal(err)
	}
	client := testAgentHTTP(t, cert, identity)
	for _, route := range []string{p.WebSocketPath, p.TransfersPath} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+listener.Addr().String()+route, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(secondID, credentials[secondID])
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("controller A certificate used with B credentials: %s", resp.Status)
		}
	}
	cmd := "sh"
	waitArgs, buildArgs := []string{"-c", "echo first-controller; exec sleep 30"},
		[]string{"-c", "echo second-controller; echo second-controller > artifact.txt"}
	if runtime.GOOS == "windows" {
		cmd = "cmd.exe"
		waitArgs = []string{"/c", "echo first-controller && ping -n 31 127.0.0.1 > nul"}
		buildArgs = []string{"/c", "echo second-controller && echo second-controller>artifact.txt"}
	}
	start := func(s *Studio, nodeID string, steps []Step) Execution {
		t.Helper()
		pipeline, err := s.SavePipeline(Pipeline{Name: "multi-controller", Stages: []Stage{{Name: "Build", Steps: steps}}})
		if err != nil {
			t.Fatal(err)
		}
		return startAgentTest(t, ctx, s, RunRequest{PipelineID: pipeline.ID, Worker: &WorkerSelection{Mode: "agent", AgentID: nodeID}})
	}
	runA := start(first, firstID, []Step{{Name: "Wait", Component: processComponent, Command: cmd, Args: waitArgs}})
	waitAgent(t, ctx, func() bool {
		page, _ := first.ReadLog(runA.ID, 0)
		return strings.Contains(page.Text, "first-controller")
	})
	runA2 := start(first, firstID, []Step{{Name: "Wait", Component: processComponent, Command: cmd, Args: waitArgs}})
	waitAgent(t, ctx, func() bool {
		execution, _ := first.Execution(runA2.ID)
		return execution.Status == Running
	})
	runB := start(second, secondID, []Step{
		{Name: "Build", Component: processComponent, Command: cmd, Args: buildArgs},
		{Name: "Archive", Component: archiveComponent, Pattern: "artifact.txt"},
	})
	waitAgent(t, ctx, func() bool {
		row, _ := second.db.Model("agent_command").Where("task_id", runB.ID).Where("kind", p.TaskAssign).One()
		return strings.Contains(row["result"].String(), "\"status\":\"busy\"")
	})
	second.agents.disconnect(secondID)
	if err := first.TestAgent(ctx, firstID); err != nil {
		t.Fatalf("second controller reconnect affected the first session: %v", err)
	}
	waitAgent(t, ctx, func() bool { return second.agents.online(secondID) })
	if err := first.Cancel(runA.ID); err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool {
		a, _ := first.Execution(runA.ID)
		b, _ := second.Execution(runB.ID)
		if p.Terminal(b.Status) && b.Status != Succeeded {
			t.Fatalf("second controller build: %+v", b)
		}
		return a.Status == Cancelled && b.Status == Succeeded
	})
	logA, _ := first.ReadLog(runA.ID, 0)
	logB, _ := second.ReadLog(runB.ID, 0)
	if strings.Contains(logA.Text, "second-controller") || strings.Contains(logB.Text, "first-controller") ||
		!strings.Contains(logB.Text, "second-controller") {
		t.Fatalf("logs did not stay with their controller: %q / %q", logA.Text, logB.Text)
	}
	filesA, errA := first.Artifacts()
	filesB, errB := second.Artifacts()
	if errA != nil || errB != nil || len(filesA) != 0 || len(filesB) != 1 || filesB[0].ExecutionID != runB.ID {
		t.Fatalf("artifact ownership: first=%+v (%v), second=%+v (%v)", filesA, errA, filesB, errB)
	}
	if a, _ := first.Execution(runA2.ID); a.Status != Running {
		t.Fatalf("second controller did not finish alongside the first controller's remaining task: %+v", a)
	}
	if err := first.Cancel(runA2.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteAgentBuildAndRecovery(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	address := "https://" + listener.Addr().String()
	cert := testServerCertificate(t)
	template, err := s.CreateAgentConfig()
	if err != nil {
		t.Fatal(err)
	}
	var generated agentruntime.Config
	if err := json.Unmarshal([]byte(template), &generated); err != nil {
		t.Fatal(err)
	}
	password := generated.Password
	node, err := s.AddAgent(AgentNodeRequest{ID: generated.AgentID, Name: "builder", Tags: []string{"ci"}, MaxConcurrency: 2,
		Enabled: true, Address: address, Password: password, TLSCertificate: &cert.PEM})
	if err != nil {
		t.Fatal(err)
	}
	nodeID := generated.AgentID
	if node.ID != nodeID {
		t.Fatalf("added node ID %q, want %q", node.ID, nodeID)
	}
	agentRoot := t.TempDir()
	source := t.TempDir()
	config := agentruntime.Config{Listen: listener.Addr().String(), AgentID: nodeID, Password: password,
		TLSCertFile: cert.CertificatePath, TLSKeyFile: cert.KeyPath, ControllerCertificates: generated.ControllerCertificates,
		MaxConcurrency: 2, RedactEnv: []string{"BUILDSTUDIO_TEST_SECRET"},
		Directories: map[string]string{"fixture": source}}
	t.Setenv("BUILDSTUDIO_TEST_SECRET", "secret-test-value")
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	agent, err := agentruntime.Open(agentRoot, "test", config)
	if err != nil {
		t.Fatal(err)
	}
	agentContext, stopAgent := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- agent.Serve(agentContext, listener) }()
	defer func() {
		stopAgent()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		agent.Close()
	}()
	waitAgent(t, ctx, func() bool { return s.agents.online(nodeID) })
	if err := s.TestAgent(ctx, nodeID); err != nil {
		t.Fatal(err)
	}
	_, err = s.selectAgent(Plan{Worker: WorkerSelection{Mode: "agent", AgentID: nodeID}, Steps: []PlannedStep{
		{Path: "go", Tool: "Go", ToolVersion: "0.0.0"},
	}})
	if err == nil || !strings.Contains(err.Error(), "builder") || !strings.Contains(err.Error(), "go 0.0.0") {
		t.Fatalf("expected the selected Agent and its missing tool version, got %v", err)
	}
	_, identity, err := s.controllerIdentity(nodeID, false)
	if err != nil {
		t.Fatal(err)
	}
	client := testAgentHTTP(t, cert, identity)
	for _, target := range []string{p.WebSocketPath, p.TransfersPath} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+target, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(nodeID, "wrong-password")
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("invalid Basic credentials accepted by %s: HTTP %d", target, response.StatusCode)
		}
	}
	executable, script := "bin/fixture", "#!/bin/sh\nprintf 'remote-build secret-test-value\\n'; sleep 4; printf 'after-reconnect\\n'\n"
	if runtime.GOOS == "windows" {
		executable, script = "bin/fixture.cmd", "@echo off\r\necho remote-build secret-test-value\r\nping -n 5 127.0.0.1 > nul\r\necho after-reconnect\r\n"
	}
	packagePath := filepath.Join(t.TempDir(), "fixture.zip")
	file, err := os.Create(packagePath)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	header := &zip.FileHeader{Name: executable}
	header.SetMode(0700)
	entry, err := z.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte(script)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(z.Close(), file.Close()); err != nil {
		t.Fatal(err)
	}
	packageData, err := os.ReadFile(packagePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InstallAgentTool(ctx, AgentToolInstall{AgentID: nodeID, Name: "go", Version: "1.99.0",
		PackagePath: packagePath, SHA256: fmt.Sprintf("%x", sha256.Sum256(packageData)), InstallType: "zip", Executable: executable}); err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool {
		page, _ := s.AgentOperations(ctx, nodeID, 1)
		ops := page.Items
		if len(ops) > 0 && ops[0].Status == Failed {
			t.Fatalf("remote install failed: %+v", ops[0])
		}
		if len(ops) > 0 && ops[0].Status == Succeeded && (ops[0].Progress == nil || ops[0].Progress.Stage != p.ToolInstalling) {
			t.Fatalf("remote install did not report its installation stage: %+v", ops[0])
		}
		entries, _ := s.Agents()
		return len(ops) > 0 && ops[0].Status == Succeeded && len(entries) == 1 && hasAgentTool(entries[0].Capabilities.Toolchains, "go", "1.99.0")
	})
	content := strings.Repeat("binary build content\n", 300000)
	if err := os.WriteFile(filepath.Join(source, "payload.bin"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	project, err := s.Import(ctx, ImportRequest{Source: "local", Value: source, Name: "Remote project"})
	if err != nil {
		t.Fatal(err)
	}
	longCommand, longArgs := "sh", []string{"-c", "sleep 30"}
	if runtime.GOOS == "windows" {
		longCommand, longArgs = "ping.exe", []string{"-n", "31", "127.0.0.1"}
	}
	pipeline, err := s.SavePipeline(Pipeline{Name: "Remote", Worker: &WorkerSelection{Mode: "labels", Tags: []string{"ci"}}, Stages: []Stage{{Name: "Build", Steps: []Step{
		{Name: "Run", Component: processComponent, Command: "go", ToolVersion: "1.99.0"},
		{Name: "Collect", Component: archiveComponent, Pattern: "payload*.bin"},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{ProjectID: project.ID, PipelineID: pipeline.ID}
	if err := s.SetBuildTimeoutMinutes(ctx, 17); err != nil {
		t.Fatal(err)
	}
	run := startAgentTest(t, ctx, s, request)
	var spec p.TaskSpec
	waitAgent(t, ctx, func() bool {
		spec, err = readJSON[p.TaskSpec](s.db.Model("agent_command").Where("task_id", run.ID).Where("kind", p.TaskAssign), "payload")
		return err == nil
	})
	if spec.TimeoutSeconds <= 0 || spec.TimeoutSeconds > 17*60 {
		t.Fatalf("remote build timeout = %d seconds, want %d: %v", spec.TimeoutSeconds, 17*60, err)
	}
	waitAgent(t, ctx, func() bool {
		page, _ := s.ReadLog(run.ID, 0)
		return strings.Contains(page.Text, "remote-build ***")
	})
	if err := s.RemoveAgentTool(nodeID, "go", "1.99.0"); err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool {
		page, err := s.AgentOperations(ctx, nodeID, 1)
		ops := page.Items
		if err != nil || len(ops) == 0 {
			return false
		}
		if ops[0].Status == Succeeded {
			t.Fatal("removed a tool version used by a running task")
		}
		return ops[0].Kind == p.ToolRemove && ops[0].Status == Failed && strings.Contains(ops[0].Message, "in use")
	})
	s.agents.disconnect(nodeID)
	// Emulate a lost command ACK. The durable assignment may be delivered again.
	if _, err := s.db.Model("agent_command").Where("task_id", run.ID).Where("kind", p.TaskAssign).
		Update(map[string]any{"status": "PENDING"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool {
		current, _ := s.Execution(run.ID)
		if p.Terminal(current.Status) && current.Status != Succeeded {
			t.Fatalf("remote build: %+v", current)
		}
		return current.Status == Succeeded
	})
	page, err := s.ReadLog(run.ID, 0)
	if err != nil || strings.Count(page.Text, "remote-build ***") != 1 || !strings.Contains(page.Text, "after-reconnect") || strings.Contains(page.Text, "secret-test-value") {
		t.Fatalf("unexpected remote log: %+v, %v", page, err)
	}
	artifacts, err := s.Artifacts()
	if err != nil || len(artifacts) != 1 {
		t.Fatalf("artifacts: %+v, %v", artifacts, err)
	}
	data, err := os.ReadFile(artifacts[0].Path)
	if err != nil || string(data) != content {
		t.Fatalf("returned artifact differs (%d bytes): %v", len(data), err)
	}
	pageOfRuns, err := s.AgentExecutions(ctx, nodeID, 1)
	runs := pageOfRuns.Items
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("Agent execution list: %+v, %v", runs, err)
	}
	pipeline, err = s.SavePipeline(Pipeline{Name: "Cancel", Stages: []Stage{{Name: "Build", Steps: []Step{
		{Name: "Wait", Component: processComponent, Command: longCommand, Args: longArgs},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool { return s.agents.online(nodeID) })
	run = startAgentTest(t, ctx, s, RunRequest{PipelineID: pipeline.ID, Worker: &WorkerSelection{
		Mode: "agent", AgentID: nodeID, SourceMode: p.AuthorizedDirectory, Directory: "fixture",
		Tags: []string{"obsolete-tag"}, Requirements: p.Requirements{OS: "obsolete-os", Arch: "obsolete-arch"},
	}})
	waitAgent(t, ctx, func() bool {
		current, _ := s.Execution(run.ID)
		return len(current.Steps) == 1 && current.Steps[0].Status == Running
	})
	if err := s.QueryAgentTask(run.ID); err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool {
		row, _ := s.db.Model("agent_command").Where("task_id", run.ID).Where("kind", p.TaskQuery).One()
		return row["status"].String() == Succeeded && strings.Contains(row["result"].String(), `"state":"RUNNING"`)
	})
	if err := s.Cancel(run.ID); err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool {
		current, _ := s.Execution(run.ID)
		return current.Status == Cancelled
	})
	if err := s.RemoveAgentTool(nodeID, "go", "1.99.0"); err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool {
		page, _ := s.AgentOperations(ctx, nodeID, 1)
		ops := page.Items
		entries, _ := s.Agents()
		return len(ops) > 0 && ops[0].Kind == p.ToolRemove && ops[0].Status == Succeeded &&
			len(entries) == 1 && !hasAgentTool(entries[0].Capabilities.Toolchains, "go", "1.99.0")
	})
	pipeline, err = s.SavePipeline(Pipeline{Name: "Timed step", Stages: []Stage{{Name: "Build", Steps: []Step{
		{Name: "Wait", Component: processComponent, Command: longCommand, Args: longArgs, Timeout: 1},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	run = startAgentTest(t, ctx, s, RunRequest{PipelineID: pipeline.ID, Worker: &WorkerSelection{Mode: "auto"}})
	waitAgent(t, ctx, func() bool {
		current, _ := s.Execution(run.ID)
		return current.Status == Failed && len(current.Steps) == 1 && current.Steps[0].Status == TimedOut
	})
	t.Run("local Git then remote archive", func(t *testing.T) { testLocalGitBundle(t, ctx, s, nodeID) })
}

func testLocalGitBundle(t *testing.T, ctx context.Context, s *Studio, nodeID string) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	origin, projectDir := t.TempDir(), t.TempDir()
	git := func(dir string, args ...string) string {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "user.name=Build Test", "-c", "user.email=test@example.org", "-c", "commit.gpgSign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(origin, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git(origin, "init", "-b", "main")
	write("latest.txt", "old")
	git(origin, "add", ".")
	git(origin, "commit", "-m", "initial")
	git(projectDir, "clone", origin, ".")
	write("latest.txt", "new")
	write("private.txt", "not for upload")
	write("ignored.txt", "ignored")
	git(origin, "add", ".")
	write(".gitignore", "ignored.txt\n")
	git(origin, "add", ".gitignore")
	git(origin, "commit", "-m", "new")
	head := git(origin, "rev-parse", "HEAD")
	project, err := s.Import(ctx, ImportRequest{Source: "local", Value: projectDir, Name: "Git bundle"})
	if err != nil {
		t.Fatal(err)
	}
	worker := &WorkerSelection{Mode: "agent", AgentID: nodeID, SourceMode: p.SourceBundle, Excludes: "private.txt"}
	command, args := "echo", []string{"revision-${git.commit}"}
	if runtime.GOOS == "windows" {
		command, args = "cmd.exe", []string{"/c", "echo", "revision-${git.commit}"}
	}
	build := func(ref string) Execution {
		pipeline, err := s.SavePipeline(Pipeline{Name: "Prepare " + ref, Worker: worker, Stages: []Stage{{Name: "test", Steps: []Step{
			{Name: "local pull", Local: true, Component: gitComponent, Settings: map[string]string{"operation": "pull", "ref": ref},
				Post: &Step{Name: "Check", Component: gitComponent, Settings: map[string]string{"operation": "status"}}},
			{Name: "remote archive", Component: archiveComponent, Pattern: "*.txt", Post: &Step{Name: "revision", Component: processComponent, Command: command, Args: args}},
		}}}})
		if err != nil {
			t.Fatal(err)
		}
		run := startAgentTest(t, ctx, s, RunRequest{ProjectID: project.ID, PipelineID: pipeline.ID})
		waitAgent(t, ctx, func() bool {
			current, err := s.Execution(run.ID)
			if err != nil || Active(current.Status) {
				return false
			}
			run = current
			return true
		})
		return run
	}
	failed := build("missing")
	if failed.Status != Failed || failed.Steps[0].Status != Failed || failed.Steps[1].Status != Succeeded || failed.Steps[2].Status != Skipped {
		t.Fatalf("expected local failure: %+v", failed)
	}
	for _, table := range []string{"agent_command", "agent_transfer", "agent_remote_task"} {
		if n, err := s.db.Model(table).Where("task_id", failed.ID).Count(); err != nil || n != 0 {
			t.Fatalf("%s after failed pull: %d %v", table, n, err)
		}
	}
	log, err := s.ReadLog(failed.ID, 0)
	if err != nil || !strings.Contains(log.Text, "local pull") {
		t.Fatalf("missing local log %+v %v", log, err)
	}
	run := build("main")
	if run.Status != Succeeded || run.SourceCommit != head || run.SourceBytes == 0 || run.SourceBytes != run.SourceTotal || run.Phase != "building" {
		t.Fatalf("hybrid run: %+v", run)
	}
	spec, err := readJSON[p.TaskSpec](s.db.Model("agent_command").Where("task_id", run.ID).Where("kind", p.TaskAssign), "payload")
	if err != nil || len(spec.Steps) != 2 || spec.Steps[0].ID != "3" || spec.Steps[1].PostFor != 1 || spec.Workspace.Bundle == nil {
		t.Fatalf("remote steps: %+v %v", spec, err)
	}
	log, err = s.ReadLog(run.ID, 0)
	if err != nil || !strings.Contains(log.Text, "local pull") || !strings.Contains(log.Text, "revision-"+head) {
		t.Fatalf("combined log %+v %v", log, err)
	}
	items, err := s.Artifacts()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, item := range items {
		if item.ExecutionID != run.ID {
			continue
		}
		data, err := os.ReadFile(item.Path)
		if err != nil || string(data) != "new" {
			t.Fatalf("unexpected uploaded content %q %v", data, err)
		}
		count++
	}
	if count != 1 {
		t.Fatalf("expected one returned file, got %d", count)
	}

	// An independent pipeline can clone into its empty directory with local credentials.
	git(origin, "update-server-info")
	const password = "test-local-clone-token"
	files := http.StripPrefix("/fixture.git/", http.FileServer(http.Dir(filepath.Join(origin, ".git"))))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, secret, ok := r.BasicAuth(); !ok || user != "builder" || secret != password {
			w.Header().Set("WWW-Authenticate", "Basic")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		files.ServeHTTP(w, r)
	}))
	defer server.Close()
	credential, err := s.SaveCredential(CredentialRequest{Credential: Credential{Name: "Clone token", Kind: "git", Host: server.Listener.Addr().String(), Username: "builder"}, Secret: password})
	if err != nil {
		t.Fatal(err)
	}
	pipeline, err := s.SavePipeline(Pipeline{Name: "Standalone clone", Worker: worker, Stages: []Stage{{Name: "clone and build", Steps: []Step{
		{Name: "clone", Local: true, Component: gitComponent, CredentialID: credential.ID, Settings: map[string]string{"operation": "clone", "url": server.URL + "/fixture.git"}},
		{Name: "archive", Component: archiveComponent, Pattern: "latest.txt"},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	clone := startAgentTest(t, ctx, s, RunRequest{PipelineID: pipeline.ID})
	waitAgent(t, ctx, func() bool {
		current, err := s.Execution(clone.ID)
		if err != nil || Active(current.Status) {
			return false
		}
		clone = current
		return true
	})
	if clone.Status != Succeeded || clone.SourceCommit != head {
		t.Fatalf("clone run: %+v", clone)
	}
	payload, err := s.db.Model("agent_command").Where("task_id", clone.ID).Where("kind", p.TaskAssign).Value("payload")
	if err != nil || payload.IsEmpty() {
		t.Fatalf("missing remote spec %v", err)
	}
	for _, local := range []string{server.URL, password, credential.ID, clone.StandaloneDir} {
		if strings.Contains(payload.String(), local) {
			t.Fatal("local Git inputs sent to agent")
		}
	}
}

func TestLocalPreparationRequiresOneUploadBoundary(t *testing.T) {
	s := &Studio{}
	local := PlannedStep{Local: true, Component: gitComponent}
	remote := PlannedStep{Component: processComponent}
	for _, test := range []struct {
		mode  string
		steps []PlannedStep
		want  string
	}{
		{p.SourceBundle, []PlannedStep{remote, local}, "之前"},
		{p.SourceBundle, []PlannedStep{local}, "至少保留一个"},
		{p.GitBranch, []PlannedStep{local, remote}, "上传本地源码包"},
		{p.EmptyWorkspace, []PlannedStep{local, remote}, "上传本地源码包"},
	} {
		plan := Plan{Worker: WorkerSelection{Mode: "auto", SourceMode: test.mode}, Steps: test.steps}
		s.previewRemote(&plan)
		if !strings.Contains(strings.Join(plan.Problems, " "), test.want) {
			t.Errorf("expected %q in %v", test.want, plan.Problems)
		}
	}
}

func TestPipelineWorkerDefaultAndRunOverride(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	command, args := "sh", []string{"-c", "echo local"}
	if runtime.GOOS == "windows" {
		command, args = "cmd.exe", []string{"/c", "echo local"}
	}
	worker := &WorkerSelection{Mode: "agent", AgentID: p.ID(), SourceMode: p.EmptyWorkspace}
	pipeline, err := s.SavePipeline(Pipeline{Name: "Worker defaults", Worker: worker,
		Stages: []Stage{{Name: "Build", Steps: []Step{{Name: "Run", Component: processComponent, Command: command, Args: args}}}}})
	if err != nil {
		t.Fatal(err)
	}
	inherited, err := s.Preview(ctx, RunRequest{PipelineID: pipeline.ID})
	if err != nil || inherited.Worker.AgentID != worker.AgentID || inherited.Worker.Mode != "agent" || len(inherited.Problems) == 0 {
		t.Fatalf("offline default should be visible in preview: %+v, %v", inherited, err)
	}
	request := RunRequest{PipelineID: pipeline.ID, Worker: &WorkerSelection{Mode: "local"}}
	local, err := s.Preview(ctx, request)
	if err != nil || local.Worker.Mode != "local" || len(local.Problems) != 0 {
		t.Fatalf("local override: %+v, %v", local, err)
	}
	request.Approval = local.Approval
	run, err := s.Start(ctx, request)
	if err != nil || run.AgentID != "" {
		t.Fatalf("start local override: %+v, %v", run, err)
	}
	saved, err := s.pipeline(pipeline.ID)
	if err != nil || saved.Worker == nil || saved.Worker.AgentID != worker.AgentID {
		t.Fatalf("run override altered pipeline: %+v, %v", saved, err)
	}
	rerun, err := s.Preview(ctx, RunRequest{RerunID: run.ID})
	if err != nil || rerun.Worker.Mode != "local" || len(rerun.Problems) != 0 {
		t.Fatalf("rerun did not use recorded execution node: %+v, %v", rerun, err)
	}
	pipeline.Worker = nil
	pipeline, err = s.SavePipeline(pipeline)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := s.Preview(ctx, RunRequest{PipelineID: pipeline.ID})
	if err != nil || legacy.Worker.remote() || len(legacy.Problems) != 0 {
		t.Fatalf("pipeline without a default: %+v, %v", legacy, err)
	}
}

func TestAgentPresetQueueSelectsReportedPlatform(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	node := AgentNode{ID: p.ID(), Name: "Linux builder", Management: agentEnabled, Capabilities: p.Capabilities{
		Platform: p.Platform{OS: "linux", Arch: "arm64"}, ToolPresets: true,
	}}
	versions := toolpreset.Versions("go", "linux", "arm64")
	node.Capabilities.Toolchains = []p.ToolRef{{Name: "go", Version: versions[0]}}
	if err := writeAgentNode(s.db, node); err != nil {
		t.Fatal(err)
	}
	session := &agentSession{ready: true, cancel: func() {}}
	session.last.Store(time.Now().Unix())
	s.agents.mu.Lock()
	s.agents.sessions[node.ID] = session
	s.agents.mu.Unlock()

	presets, err := s.AgentToolPresets(node.ID)
	if err != nil || !slices.ContainsFunc(presets, func(item AgentToolPreset) bool {
		return item.Name == "go" && slices.Equal(item.Versions, versions)
	}) {
		t.Fatalf("Agent presets: %+v, %v", presets, err)
	}
	if _, err := s.InstallAgentToolPresets(ctx, node.ID, "go", []string{versions[1], "unlisted"}); err == nil {
		t.Fatal("accepted a version outside the reported platform's presets")
	}
	queued, err := s.InstallAgentToolPresets(ctx, node.ID, "go", versions)
	if err != nil || queued != len(versions)-1 {
		t.Fatalf("queued %d versions, error %v", queued, err)
	}
	rows, err := s.db.Model("agent_command").Where("agent_id", node.ID).Order("rowid").All()
	if err != nil || len(rows) != queued {
		t.Fatalf("commands: %+v, %v", rows, err)
	}
	for i, row := range rows {
		var spec p.ToolSpec
		err := json.Unmarshal(row["payload"].Bytes(), &spec)
		if err != nil || !spec.Preset || spec.Platform != "linux-arm64" || spec.Version != versions[i+1] || spec.Package != nil {
			t.Fatalf("queued preset: %+v, %v", spec, err)
		}
	}
	if queued, err := s.InstallAgentToolPresets(ctx, node.ID, "go", versions); err != nil || queued != 0 {
		t.Fatalf("duplicate install queued %d versions, error %v", queued, err)
	}
	for _, name := range []string{"git", "pnpm", "yarn"} {
		versions := toolpreset.Versions(name, "linux", "arm64")
		if len(versions) == 0 || !slices.ContainsFunc(presets, func(item AgentToolPreset) bool {
			return item.Name == name && slices.Equal(item.Versions, versions)
		}) {
			t.Fatalf("missing %s in Agent presets: %+v", name, presets)
		}
		if queued, err := s.InstallAgentToolPresets(ctx, node.ID, name, versions[:1]); err != nil || queued != 1 {
			t.Fatalf("%s install queued %d versions, error %v", name, queued, err)
		}
	}
}

func TestAgentConfigCreationAndRegistration(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	template, err := s.CreateAgentConfig()
	if err != nil {
		t.Fatal(err)
	}
	var config agentruntime.Config
	if err := json.Unmarshal([]byte(template), &config); err != nil {
		t.Fatal(err)
	}
	if !p.ValidID(config.AgentID) || config.Password == "" || config.Listen != "0.0.0.0:18765" {
		t.Fatal("configuration template should include credentials and listen on 0.0.0.0:18765 by default")
	}
	public := config.ControllerCertificates[config.AgentID]
	if public == "" || public != testClientCertificate(t, s, config.AgentID) || strings.Contains(template, "PRIVATE KEY") {
		t.Fatal("template must contain only the public part of the persisted client identity")
	}
	row, err := s.db.Model("agent_controller_identity").Where("agent_id", config.AgentID).One()
	if err != nil || row.IsEmpty() {
		t.Fatal("missing client identity", err)
	}
	sealed, err := base64.StdEncoding.DecodeString(row["secret"].String())
	if err != nil || len(sealed) == 0 || bytes.Contains(sealed, []byte("PRIVATE KEY")) {
		t.Fatal("unencrypted client key")
	}
	if config.MaxConcurrency != 10 || config.Controllers == nil || config.Directories == nil || config.RedactEnv == nil || config.SystemTools == nil {
		t.Fatal("configuration template should include all options and default to 10 concurrent builds")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(template), &fields); err != nil || string(fields["workDir"]) != `""` {
		t.Fatalf("expected an explicit empty workDir in generated configuration: %v", err)
	}
	var shell map[string]json.RawMessage
	if err := json.Unmarshal(fields["shell"], &shell); err != nil || string(shell["enabled"]) != "false" ||
		shell["native"] != nil || string(shell["allowlistEnabled"]) != "false" || string(shell["allowlist"]) != "{}" {
		t.Fatal("expected Shell and allowlist off by default and no native setting")
	}
	agent, err := agentruntime.Open(t.TempDir(), "config-test", config)
	if err != nil {
		t.Fatalf("Agent rejected the generated configuration: %v", err)
	}
	agent.Close()
	if nodes, err := s.Agents(); err != nil || len(nodes) != 0 {
		t.Fatalf("creating a template created a registered node: %d, %v", len(nodes), err)
	}
	request := AgentNodeRequest{Name: "Original", MaxConcurrency: 1, Address: "https://127.0.0.1:18765", Password: config.Password}
	if _, err := s.AddAgent(request); err == nil {
		t.Fatal("registration succeeded without a node ID")
	}
	request.ID = config.AgentID
	if _, err := s.SaveAgent(request); err == nil {
		t.Fatal("editing registered a new node")
	}
	node, err := s.AddAgent(request)
	if err != nil || node.ID != config.AgentID {
		t.Fatalf("registration did not retain the supplied node ID: %q, %v", node.ID, err)
	}
	request.Name = "Renamed"
	if _, err := s.AddAgent(request); err == nil {
		t.Fatal("registration silently replaced an existing node")
	}
	request.Password = ""
	node, err = s.SaveAgent(request)
	if err != nil || node.ID != config.AgentID || node.Name != "Renamed" {
		t.Fatalf("editing did not preserve identity: %q, %q, %v", node.ID, node.Name, err)
	}
	if err := s.DeleteAgent(node.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.controllerIdentity(node.ID, false); err == nil {
		t.Fatal("removed node retained its client key")
	}
	if testClientCertificate(t, s, node.ID) == public {
		t.Fatal("reused revoked identity")
	}
	request.Password = config.Password
	node, err = s.AddAgent(request)
	if err != nil || node.ID != config.AgentID {
		t.Fatalf("re-registration did not preserve identity: %q, %v", node.ID, err)
	}
}

func TestLegacyAgentNodeKeepsIdentityWhenAddingDirectConnection(t *testing.T) {
	root := t.TempDir()
	before, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	original := AgentNode{ID: p.ID(), Name: "legacy", Tags: []string{"ci"}, MaxConcurrency: 2, Management: agentEnabled,
		LastSeen: "2026-12-01T00:00:00Z"}
	if err := writeAgentNode(before.db, original); err != nil {
		before.Close()
		t.Fatal(err)
	}
	_, err = before.db.Exec(t.Context(), "CREATE TABLE agent_pair (agent_id TEXT NOT NULL); PRAGMA user_version = 10")
	before.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	nodes, err := s.Agents()
	if err != nil || len(nodes) != 1 || nodes[0].ID != original.ID || nodes[0].Connection != "OFFLINE" ||
		nodes[0].Name != original.Name || nodes[0].LastSeen != original.LastSeen || nodes[0].MaxConcurrency != original.MaxConcurrency {
		t.Fatalf("legacy node: %+v, %v", nodes, err)
	}
	request := AgentNodeRequest{ID: original.ID, Name: original.Name, Tags: original.Tags,
		MaxConcurrency: original.MaxConcurrency, Address: "https://127.0.0.1:18765", Password: s.GenerateAgentPassword()}
	saved, err := s.SaveAgent(request)
	if err != nil || saved.ID != original.ID || saved.Address != request.Address || saved.Management != agentDisabled {
		t.Fatalf("direct node: %+v, %v", saved, err)
	}
	row, err := s.db.Model("agent_connection").Where("agent_id", original.ID).One()
	if err != nil || row.IsEmpty() || strings.Contains(row["secret"].String(), request.Password) {
		t.Fatalf("connection password was not sealed: %v", err)
	}
	encrypted := row["secret"].String()
	request.Name, request.Password = "renamed", ""
	if _, err := s.SaveAgent(request); err != nil {
		t.Fatal(err)
	}
	row, err = s.db.Model("agent_connection").Where("agent_id", original.ID).One()
	if err != nil || row["secret"].String() != encrypted {
		t.Fatalf("editing node lost its saved credentials: %v", err)
	}
}

func startAgentTest(t *testing.T, ctx context.Context, s *Studio, request RunRequest) Execution {
	t.Helper()
	plan, err := s.Preview(ctx, request)
	if err != nil || len(plan.Problems) != 0 {
		nodes, _ := s.Agents()
		t.Fatalf("remote preview: %v, %v; steps: %+v; nodes: %+v", plan.Problems, err, plan.Steps, nodes)
	}
	request.Approval = plan.Approval
	run, err := s.Start(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func waitAgent(t *testing.T, ctx context.Context, ready func() bool) {
	t.Helper()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatal("remote Agent did not reach expected state before deadline")
		case <-ticker.C:
		}
	}
}

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == agentruntime.SupervisorArgument {
		os.Exit(agentruntime.SuperviseProcess())
	}
	os.Exit(m.Run())
}

func TestRemoteAgentProcessRestart(t *testing.T) {
	if root := os.Getenv("BUILDSTUDIO_TEST_AGENT_CHILD"); root != "" {
		var cfg agentruntime.Config
		if err := json.Unmarshal([]byte(os.Getenv("BUILDSTUDIO_TEST_AGENT_CONFIG")), &cfg); err != nil {
			t.Fatal(err)
		}
		cfg.SuperviseProcesses = true
		agent, err := agentruntime.Open(root, "process-test", cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer agent.Close()
		if err := agent.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	password := s.GenerateAgentPassword()
	cert := testServerCertificate(t)
	cfg, err := s.defaultAgentConfig(p.ID(), password)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Listen, cfg.TLSCertFile, cfg.TLSKeyFile = listen, cert.CertificatePath, cert.KeyPath
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	node, err := s.AddAgent(AgentNodeRequest{ID: cfg.AgentID, Name: "process-restart", MaxConcurrency: 1,
		Enabled: true, Address: "https://" + listen, Password: password, TLSCertificate: &cert.PEM})
	if err != nil {
		t.Fatal(err)
	}
	nodeID := node.ID
	root := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runChild := func() *exec.Cmd {
		cmd := exec.CommandContext(ctx, self, "-test.run=^TestRemoteAgentProcessRestart$")
		cmd.Env = append(os.Environ(), "BUILDSTUDIO_TEST_AGENT_CHILD="+root, "BUILDSTUDIO_TEST_AGENT_CONFIG="+string(data))
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		return cmd
	}
	child := runChild()
	waitAgent(t, ctx, func() bool { return s.agents.online(nodeID) })
	command, args := "sh", []string{"-c", "echo agent-before-kill; sleep 10; echo agent-after-kill"}
	if runtime.GOOS == "windows" {
		command, args = "cmd.exe", []string{"/d", "/c", "echo agent-before-kill & ping -n 11 127.0.0.1 > nul & echo agent-after-kill"}
	}
	pipeline, err := s.SavePipeline(Pipeline{Name: "Crash test", Stages: []Stage{{Name: "Build", Steps: []Step{
		{Name: "Wait", Component: processComponent, Command: command, Args: args},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	run := startAgentTest(t, ctx, s, RunRequest{PipelineID: pipeline.ID, Worker: &WorkerSelection{Mode: "auto"}})
	waitAgent(t, ctx, func() bool {
		page, _ := s.ReadLog(run.ID, 0)
		return strings.Contains(page.Text, "agent-before-kill")
	})
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	waitAgent(t, ctx, func() bool { return !s.agents.online(nodeID) })
	if current, err := s.Execution(run.ID); err != nil || current.Status != Running {
		t.Fatalf("controller finalized disconnected task prematurely: %+v, %v", current, err)
	}
	runChild()
	waitAgent(t, ctx, func() bool {
		current, _ := s.Execution(run.ID)
		return current.Status == Interrupted
	})
	page, err := s.ReadLog(run.ID, 0)
	if err != nil || strings.Count(page.Text, "agent-before-kill") != 1 || strings.Contains(page.Text, "agent-after-kill") {
		t.Fatalf("unexpected log after Agent restart: %+v, %v", page, err)
	}
}

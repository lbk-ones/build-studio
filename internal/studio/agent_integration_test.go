package studio

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	p "build-studio/pkg/agentprotocol"
)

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
	address := "http://" + listener.Addr().String()
	password := s.GenerateAgentPassword()
	node, err := s.SaveAgent(AgentNodeRequest{Name: "builder", Tags: []string{"ci"}, MaxConcurrency: 2,
		Enabled: true, Address: address, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	nodeID := node.ID
	agentRoot := t.TempDir()
	source := t.TempDir()
	config := agentruntime.Config{Listen: listener.Addr().String(), AgentID: nodeID, Password: password,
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
	for _, target := range []string{p.WebSocketPath, p.TransfersPath} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+target, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(nodeID, "wrong-password")
		response, err := http.DefaultClient.Do(req)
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
		ops, _ := s.AgentOperations(nodeID)
		if len(ops) > 0 && ops[0].Status == Failed {
			t.Fatalf("remote install failed: %+v", ops[0])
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
	pipeline, err := s.SavePipeline(Pipeline{Name: "Remote", Stages: []Stage{{Name: "Build", Steps: []Step{
		{Name: "Run", Component: processComponent, Command: "go", ToolVersion: "1.99.0"},
		{Name: "Collect", Component: archiveComponent, Pattern: "payload*.bin"},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{ProjectID: project.ID, PipelineID: pipeline.ID, Worker: &WorkerSelection{Mode: "labels", Tags: []string{"ci"}}}
	run := startAgentTest(t, ctx, s, request)
	waitAgent(t, ctx, func() bool {
		page, _ := s.ReadLog(run.ID, 0)
		return strings.Contains(page.Text, "remote-build ***")
	})
	if err := s.RemoveAgentTool(nodeID, "go", "1.99.0"); err != nil {
		t.Fatal(err)
	}
	waitAgent(t, ctx, func() bool {
		ops, err := s.AgentOperations(nodeID)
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
	runs, err := s.AgentExecutions(nodeID)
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
		ops, _ := s.AgentOperations(nodeID)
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
		MaxConcurrency: original.MaxConcurrency, Address: "http://127.0.0.1:18765", Password: s.GenerateAgentPassword()}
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
		agent, err := agentruntime.Open(root, "process-test", agentruntime.Config{
			Listen: os.Getenv("BUILDSTUDIO_TEST_AGENT_LISTEN"), AgentID: os.Getenv("BUILDSTUDIO_TEST_AGENT_ID"),
			Password: os.Getenv("BUILDSTUDIO_TEST_AGENT_PASSWORD"), SuperviseProcesses: true,
		})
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
	node, err := s.SaveAgent(AgentNodeRequest{Name: "process-restart", MaxConcurrency: 1,
		Enabled: true, Address: "http://" + listen, Password: password})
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
		cmd.Env = append(os.Environ(), "BUILDSTUDIO_TEST_AGENT_CHILD="+root, "BUILDSTUDIO_TEST_AGENT_LISTEN="+listen, "BUILDSTUDIO_TEST_AGENT_ID="+nodeID, "BUILDSTUDIO_TEST_AGENT_PASSWORD="+password)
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

package studio

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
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
	if err := s.StartAgentGateway("127.0.0.1:0", "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAgent("", "builder", []string{"ci"}, 2, true); err != nil {
		t.Fatal(err)
	}
	nodes, err := s.Agents()
	if err != nil || len(nodes) != 1 {
		t.Fatalf("nodes: %+v, %v", nodes, err)
	}
	nodeID := nodes[0].ID
	pair, err := s.PairAgent(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	agentRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentRoot, "ca.crt"), []byte(pair.CACertificate), 0600); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	config := agentruntime.Config{Gateway: pair.Gateway, MaxConcurrency: 2, RedactEnv: []string{"BUILDSTUDIO_TEST_SECRET"},
		Directories: map[string]string{"fixture": source}}
	t.Setenv("BUILDSTUDIO_TEST_SECRET", "secret-test-value")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	agent, err := agentruntime.Open(agentRoot, "test", config)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Pair(ctx, pair.Code); err != nil {
		agent.Close()
		t.Fatal(err)
	}
	otherRoot := t.TempDir()
	config.CAFile = filepath.Join(agentRoot, "ca.crt")
	other, err := agentruntime.Open(otherRoot, "test", config)
	if err != nil {
		agent.Close()
		t.Fatal(err)
	}
	if err := other.Pair(ctx, pair.Code); err == nil {
		other.Close()
		agent.Close()
		t.Fatal("pair code worked for a second identity")
	}
	other.Close()
	agentContext, stopAgent := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- agent.Run(agentContext, "") }()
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
	address := strings.TrimSuffix(strings.TrimPrefix(pair.Gateway, "wss://"), p.WebSocketPath)
	s.Close()
	s, err = Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.StartAgentGateway(address, "127.0.0.1"); err != nil {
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
			Gateway: os.Getenv("BUILDSTUDIO_TEST_AGENT_GATEWAY"), SuperviseProcesses: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer agent.Close()
		if err := agent.Run(context.Background(), ""); err != nil {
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
	if err := s.StartAgentGateway("127.0.0.1:0", "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAgent("", "process-restart", nil, 1, true); err != nil {
		t.Fatal(err)
	}
	nodes, err := s.Agents()
	if err != nil || len(nodes) != 1 {
		t.Fatalf("nodes: %+v, %v", nodes, err)
	}
	nodeID := nodes[0].ID
	pair, err := s.PairAgent(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "ca.crt"), []byte(pair.CACertificate), 0600); err != nil {
		t.Fatal(err)
	}
	agent, err := agentruntime.Open(root, "process-test", agentruntime.Config{Gateway: pair.Gateway})
	if err != nil {
		t.Fatal(err)
	}
	err = agent.Pair(ctx, pair.Code)
	agent.Close()
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runChild := func() *exec.Cmd {
		cmd := exec.CommandContext(ctx, self, "-test.run=^TestRemoteAgentProcessRestart$")
		cmd.Env = append(os.Environ(), "BUILDSTUDIO_TEST_AGENT_CHILD="+root, "BUILDSTUDIO_TEST_AGENT_GATEWAY="+pair.Gateway)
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

package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/gogf/gf/v2/database/gdb"
)

type WorkerSelection struct {
	Mode         string         `json:"mode,omitempty"`
	AgentID      string         `json:"agentId,omitempty"`
	Tags         []string       `json:"tags,omitempty"`
	SourceMode   string         `json:"sourceMode,omitempty"`
	Repository   string         `json:"repository,omitempty"`
	Directory    string         `json:"directory,omitempty"`
	Requirements p.Requirements `json:"requirements"`
}

func (w WorkerSelection) remote() bool { return w.Mode != "" && w.Mode != "local" }

func (s *Studio) selectAgent(plan Plan) (AgentNode, error) {
	nodes, err := s.Agents()
	if err != nil {
		return AgentNode{}, err
	}
	r := plan.Worker.Requirements
	var chosen AgentNode
	load := 65
	for _, node := range nodes {
		c := node.Capabilities
		if plan.Worker.Mode == "agent" && node.ID != plan.Worker.AgentID || node.Connection != "ONLINE" ||
			node.Management != agentEnabled || r.OS != "" && c.Platform.OS != r.OS || r.Arch != "" && c.Platform.Arch != r.Arch ||
			node.Health.Resources.MemoryAvailable < r.MinMemory || node.Health.Resources.DiskAvailable < r.MinDisk ||
			!slices.Contains(c.Executors, "process") {
			continue
		}
		compatible := true
		for _, tag := range plan.Worker.Tags {
			compatible = compatible && slices.Contains(node.Tags, tag)
		}
		if plan.Worker.SourceMode == p.AuthorizedDirectory {
			compatible = compatible && slices.Contains(c.AuthorizedDirectories, plan.Worker.Directory)
		}
		if plan.Worker.SourceMode == p.GitCommit {
			compatible = compatible && hasAgentTool(c.Toolchains, "git", "")
		}
		for _, step := range plan.Steps {
			if step.ToolVersion != "" || step.Tool != "" {
				compatible = compatible && hasAgentTool(c.Toolchains, step.Path, step.ToolVersion)
			}
		}
		for _, tool := range remoteToolRefs(plan) {
			compatible = compatible && hasAgentTool(c.Toolchains, tool.Name, tool.Version)
		}
		if !compatible {
			continue
		}
		active, err := s.db.Model("agent_remote_task t").InnerJoin("execution e", "e.id=t.task_id").
			Where("t.agent_id", node.ID).WhereIn("e.status", []string{Queued, Preparing, Running, Cancelling}).Count()
		if err != nil {
			return AgentNode{}, err
		}
		capacity := min(node.MaxConcurrency, c.MaxConcurrency)
		if active < capacity && active < load {
			chosen, load = node, active
		}
	}
	if chosen.ID == "" {
		return chosen, fmt.Errorf("没有在线且满足工具链、标签和资源要求的可用 Agent")
	}
	return chosen, nil
}

func hasAgentTool(tools []p.ToolRef, name, version string) bool {
	for _, tool := range tools {
		if tool.Name == name && (version == "" || tool.Version == version) {
			return true
		}
	}
	return false
}

func remoteToolRefs(plan Plan) []p.ToolRef {
	result := []p.ToolRef{}
	for _, name := range slices.Sorted(maps.Keys(plan.Project.ToolVersions)) {
		if version := plan.Project.ToolVersions[name]; version != "" {
			result = append(result, p.ToolRef{Name: name, Version: version})
		}
	}
	for _, step := range plan.Steps {
		if step.ToolVersion == "" {
			continue
		}
		tool := p.ToolRef{Name: step.Path, Version: step.ToolVersion}
		if !slices.Contains(result, tool) {
			result = append(result, tool)
		}
	}
	return result
}

var gitObjectID = regexp.MustCompile(`^(?:[a-fA-F0-9]{40}|[a-fA-F0-9]{64})$`)

func (s *Studio) previewRemote(plan *Plan) {
	switch plan.Worker.Mode {
	case "agent":
		if !p.ValidID(plan.Worker.AgentID) {
			plan.Problems = append(plan.Problems, "请选择远程节点")
		}
	case "labels":
		if len(plan.Worker.Tags) == 0 {
			plan.Problems = append(plan.Problems, "请填写至少一个节点标签")
		}
	case "auto":
	default:
		plan.Problems = append(plan.Problems, "未知的执行节点选择方式")
	}
	mode := plan.Worker.SourceMode
	if mode == "" {
		mode = p.SourceBundle
		if plan.Project.Source == standalonePipelineSource {
			mode = p.EmptyWorkspace
		}
		plan.Worker.SourceMode = mode
	}
	switch mode {
	case p.EmptyWorkspace:
	case p.SourceBundle:
		if plan.Project.Source == standalonePipelineSource {
			plan.Problems = append(plan.Problems, "独立流水线没有可打包的本地项目")
		}
	case p.AuthorizedDirectory:
		if !p.ValidLabel(plan.Worker.Directory) {
			plan.Problems = append(plan.Problems, "请选择 Agent 已授权的目录别名")
		}
	case p.GitCommit:
		if plan.Worker.Repository == "" {
			plan.Worker.Repository = plan.Project.Remote
		}
		repo, err := url.Parse(plan.Worker.Repository)
		if err != nil || repo.Scheme != "https" || repo.Host == "" || repo.User != nil || repo.RawQuery != "" || repo.Fragment != "" || !gitObjectID.MatchString(plan.Project.Commit) {
			plan.Problems = append(plan.Problems, "Git 模式要求无内嵌凭据的 HTTPS 仓库地址和有效提交")
		}
	default:
		plan.Problems = append(plan.Problems, "未知的远程源码模式")
	}
	if plan.WorkflowSourceID != "" {
		plan.Problems = append(plan.Problems, "关联工作流使用控制端制品，请选择本机执行")
	}
	if len(plan.Problems) == 0 {
		node, err := s.selectAgent(*plan)
		if err != nil {
			plan.Problems = append(plan.Problems, err.Error())
		} else {
			plan.AgentID, plan.AgentName = node.ID, node.Name
		}
	}
}

func remoteStep(step Step) error {
	if step.CredentialID != "" {
		return fmt.Errorf("含凭证的组件需要在本机执行")
	}
	switch step.Component {
	case processComponent, "shell-script", "python-script", "js-script", "groovy-script", "taskfile":
		return nil
	case archiveComponent:
		if step.Settings["operation"] != "delete" {
			return nil
		}
	}
	return fmt.Errorf("组件 %s 需要在本机执行", step.Component)
}

func (s *Studio) startRemote(ctx context.Context, run *Execution, plan Plan) error {
	spec := p.TaskSpec{
		TaskRef: p.TaskRef{TaskID: run.ID, Attempt: 1}, CommandID: p.ID(), ExecutionID: run.ID, SpecVersion: p.Version,
		Requirements: plan.Worker.Requirements, TimeoutSeconds: 3600, Toolchains: remoteToolRefs(plan), Steps: []p.Step{},
		Workspace: p.Workspace{Mode: plan.Worker.SourceMode, Repository: plan.Worker.Repository, Commit: plan.Project.Commit},
	}
	for i, step := range plan.Steps {
		item := p.Step{ID: strconv.Itoa(i + 1), Name: step.Stage + " / " + step.Name, Type: "process", Executable: step.Path,
			Arguments: step.Args, WorkingDirectory: filepath.ToSlash(step.WorkDir), ToolVersion: step.ToolVersion,
			TimeoutSeconds: step.Timeout, Always: step.Always, PostFor: step.PostFor, Environment: step.Env}
		if step.Component == archiveComponent {
			item.Type, item.ArtifactPatterns = "archive", archivePatterns(step.Pattern)
		}
		item.Script, item.ScriptFile, item.ScriptMode = step.Settings["script"], filepath.ToSlash(step.Settings["file"]), step.Settings["remoteScriptMode"]
		spec.Steps = append(spec.Steps, item)
	}
	var transfer transferRecord
	cleanup := false
	defer func() {
		if cleanup {
			_ = os.RemoveAll(s.agents.transferDir(transfer.ID))
		}
	}()
	switch spec.Workspace.Mode {
	case p.SourceBundle:
		dir, err := workDir(plan.Project)
		if err != nil || dir != plan.Dir {
			return fmt.Errorf("项目工作目录已变化，请重新预览")
		}
		controlRoot, err := canonicalDir(s.root)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(dir, controlRoot)
		reverse, reverseErr := filepath.Rel(controlRoot, dir)
		if err == nil && filepath.IsLocal(relative) || reverseErr == nil && filepath.IsLocal(reverse) {
			return fmt.Errorf("源码目录与 Build Studio 数据目录重叠")
		}
		transfer, err = s.agents.prepareDownload(ctx, plan.AgentID, run.ID, "source.zip", func(w io.Writer) error {
			return agentwire.Bundle(ctx, dir, w)
		})
		if err != nil {
			return err
		}
		cleanup = true
		spec.Workspace.Bundle = &transfer.Transfer
	case p.AuthorizedDirectory:
		spec.Workspace.Path = plan.Worker.Directory
	case p.GitCommit:
		spec.Workspace.Path = filepath.ToSlash(plan.Project.WorkDir)
	}
	hash, err := spec.Hash()
	if err != nil {
		return err
	}
	spec.SpecHash = hash
	if err := spec.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(spec)
	if err != nil || len(data) > p.FrameLimit/2 {
		return fmt.Errorf("远程任务配置超过协议大小限制")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.restarting {
		return fmt.Errorf("执行引擎正在退出")
	}
	node, err := s.selectAgent(plan)
	if err != nil || node.ID != plan.AgentID {
		return fmt.Errorf("执行节点状态已变化，请重新预览")
	}
	err = s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		current, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", node.ID), "record")
		if err != nil || current.Management != agentEnabled {
			return fmt.Errorf("执行节点已停用")
		}
		if err := insertExecutionRecord(tx, run, plan); err != nil {
			return err
		}
		if transfer.ID != "" {
			if err := insertTransfer(tx, transfer); err != nil {
				return err
			}
		}
		if _, err := tx.Model("agent_remote_task").Insert(gdb.Map{"task_id": run.ID, "agent_id": node.ID, "attempt": 1}); err != nil {
			return err
		}
		return queueAgentCommand(tx, node.ID, run.ID, p.TaskAssign, spec.CommandID, data)
	})
	if err == nil {
		cleanup = false
		s.changed()
	}
	return err
}

func queueAgentCommand(db modeler, agentID, taskID, kind, commandID string, data []byte) error {
	_, err := db.Model("agent_command").Insert(gdb.Map{"id": commandID, "agent_id": agentID, "task_id": taskID,
		"kind": kind, "payload": string(data)})
	return err
}

func (s *Studio) cancelRemote(id string) error {
	var agentID, cancelledAssignment string
	err := s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		run, err := readJSON[Execution](tx.Model("execution").Where("id", id), "record")
		if errors.Is(err, errRecordMissing) || err == nil && (run.AgentID == "" || !Active(run.Status)) {
			return fmt.Errorf("任务已结束")
		}
		if err != nil || run.Status == Cancelling {
			return err
		}
		row, err := tx.Model("agent_remote_task").Where("task_id", id).One()
		if err != nil {
			return err
		}
		assign := tx.Model("agent_command").Where("task_id", id).Where("kind", p.TaskAssign)
		initial, err := assign.One()
		if err != nil {
			return err
		}
		if initial["status"].String() == "PENDING" {
			agentID, cancelledAssignment = run.AgentID, initial["id"].String()
			if _, err := assign.Update(gdb.Map{"status": "CANCELLED"}); err != nil {
				return err
			}
			run.Status, run.FinishedAt = Cancelled, stamp()
			for i := range run.Steps {
				run.Steps[i].Status = Skipped
			}
			return writeExecutionRecord(tx, run)
		}
		command := p.TaskCommand{TaskRef: p.TaskRef{TaskID: id, Attempt: row["attempt"].Int()}, CommandID: p.ID()}
		data, err := json.Marshal(command)
		if err != nil {
			return err
		}
		if err := queueAgentCommand(tx, run.AgentID, id, p.TaskCancel, command.CommandID, data); err != nil {
			return err
		}
		run.Status = Cancelling
		return writeExecutionRecord(tx, run)
	})
	if err == nil {
		if cancelledAssignment != "" {
			s.agents.cancelFileUpload(agentID, cancelledAssignment)
		}
		s.changed()
	}
	return err
}

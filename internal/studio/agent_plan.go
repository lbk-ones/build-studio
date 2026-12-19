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
	"strings"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/gogf/gf/v2/database/gdb"
)

type WorkerSelection struct {
	Branch         string         `json:"branch,omitempty"`
	Excludes       string         `json:"excludes,omitempty"`
	IncludeIgnored bool           `json:"includeIgnored,omitempty"`
	Mode           string         `json:"mode,omitempty"`
	AgentID        string         `json:"agentId,omitempty"`
	Tags           []string       `json:"tags,omitempty"`
	SourceMode     string         `json:"sourceMode,omitempty"`
	Repository     string         `json:"repository,omitempty"`
	Directory      string         `json:"directory,omitempty"`
	Requirements   p.Requirements `json:"requirements"`
}

func (w WorkerSelection) remote() bool { return w.Mode != "" && w.Mode != "local" }

func (w WorkerSelection) forExecution() WorkerSelection {
	if w.Mode == "agent" {
		w.Tags = nil
		w.Requirements.OS = ""
		w.Requirements.Arch = ""
	}
	return w
}

func (s *Studio) selectAgent(plan Plan) (AgentNode, error) {
	nodes, err := s.Agents()
	if err != nil {
		return AgentNode{}, err
	}
	worker := plan.Worker.forExecution()
	specific := worker.Mode == "agent"
	required := requiredAgentTools(plan)
	var chosen AgentNode
	load := 65
	for _, node := range nodes {
		if specific && node.ID != worker.AgentID {
			continue
		}
		if s.agents.isUpdating(node.ID) {
			if specific {
				return AgentNode{}, errors.New("指定的 Agent 正在维护，请稍后再试")
			}
			continue
		}
		if problem := agentReadinessProblem(node, worker, required); problem != "" {
			if specific {
				return AgentNode{}, fmt.Errorf("Agent「%s」%s", node.Name, problem)
			}
			continue
		}
		active, err := s.db.Model("agent_remote_task t").InnerJoin("execution e", "e.id=t.task_id").
			Where("t.agent_id", node.ID).WhereIn("e.status", []string{Queued, Preparing, Running, Cancelling}).Count()
		if err != nil {
			return AgentNode{}, err
		}
		capacity := min(node.MaxConcurrency, node.Capabilities.MaxConcurrency)
		if active >= capacity {
			if specific {
				return AgentNode{}, fmt.Errorf("Agent「%s」已达到并发上限（%d/%d）", node.Name, active, capacity)
			}
			continue
		}
		if specific {
			return node, nil
		}
		if active < load {
			chosen, load = node, active
		}
	}
	if chosen.ID == "" {
		if specific {
			return chosen, fmt.Errorf("指定的 Agent 不存在或已移除，请重新选择")
		}
		return chosen, fmt.Errorf("没有在线且满足工具链、标签和资源要求的可用 Agent")
	}
	return chosen, nil
}

func requiredAgentTools(plan Plan) []p.ToolRef {
	required := remoteToolRefs(plan)
	for _, step := range plan.Steps {
		if step.Local || step.ToolVersion == "" && step.Tool == "" {
			continue
		}
		ref := p.ToolRef{Name: step.Path, Version: step.ToolVersion}
		if !slices.Contains(required, ref) {
			required = append(required, ref)
		}
	}
	git := p.ToolRef{Name: "git"}
	if (plan.Worker.SourceMode == p.GitCommit || plan.Worker.SourceMode == p.GitBranch) && !slices.Contains(required, git) {
		required = append(required, git)
	}
	return required
}

func agentReadinessProblem(node AgentNode, worker WorkerSelection, required []p.ToolRef) string {
	if node.Management != agentEnabled {
		return "尚未启用，请在「远程 Agent」检查节点配置"
	}
	if node.Connection != "ONLINE" {
		return "当前离线，请在「远程 Agent」测试连接"
	}
	c, r := node.Capabilities, worker.Requirements
	if r.OS != "" && c.Platform.OS != r.OS || r.Arch != "" && c.Platform.Arch != r.Arch {
		return "不符合系统或架构要求"
	}
	for _, tag := range worker.Tags {
		if !slices.Contains(node.Tags, tag) {
			return "缺少标签 " + tag
		}
	}
	if node.Health.Resources.MemoryAvailable < r.MinMemory || node.Health.Resources.DiskAvailable < r.MinDisk {
		return "可用内存或磁盘空间低于任务要求"
	}
	if !slices.Contains(c.Executors, "process") {
		return "未上报进程执行能力，请检查 Agent 版本和连接状态"
	}
	if worker.SourceMode == p.AuthorizedDirectory && !slices.Contains(c.AuthorizedDirectories, worker.Directory) {
		return fmt.Sprintf("未配置授权目录 %q", worker.Directory)
	}
	var missing []string
	for _, tool := range required {
		if !hasAgentTool(c.Toolchains, tool.Name, tool.Version) {
			missing = append(missing, strings.TrimSpace(tool.Name+" "+tool.Version))
		}
	}
	if len(missing) != 0 {
		return fmt.Sprintf("缺少工具链：%s。请在「远程 Agent」安装或检测工具后，重新预览。", strings.Join(missing, "、"))
	}
	return ""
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
		if name == "git" && slices.ContainsFunc(plan.Steps, func(step PlannedStep) bool { return step.Local && step.Component == gitComponent }) {
			// Remote commands with a pinned Git version are added below.
			continue
		}
		if version := plan.Project.ToolVersions[name]; version != "" {
			result = append(result, p.ToolRef{Name: name, Version: version})
		}
	}
	for _, step := range plan.Steps {
		if step.Local || step.ToolVersion == "" {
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

func workerProblems(worker WorkerSelection) []string {
	var problems []string
	switch worker.Mode {
	case "", "local":
		return nil
	case "agent":
		if !p.ValidID(worker.AgentID) {
			problems = append(problems, "请选择远程节点")
		}
	case "labels":
		if len(worker.Tags) == 0 {
			problems = append(problems, "请填写至少一个节点标签")
		}
		for _, tag := range worker.Tags {
			if !p.ValidLabel(tag) {
				problems = append(problems, fmt.Sprintf("无效的节点标签 %q", tag))
			}
		}
	case "auto":
	default:
		problems = append(problems, "未知的执行节点选择方式")
	}
	switch worker.SourceMode {
	case "", p.SourceBundle:
		if err := agentwire.ValidateExcludes(worker.Excludes); err != nil {
			problems = append(problems, err.Error())
		}
	case p.EmptyWorkspace:
	case p.AuthorizedDirectory:
		if !p.ValidLabel(worker.Directory) {
			problems = append(problems, "请填写 Agent 已授权的目录别名")
		}
	case p.GitCommit, p.GitBranch:
		if worker.SourceMode == p.GitBranch && worker.Branch != "" && !p.ValidGitBranch(worker.Branch) {
			problems = append(problems, "请输入有效的 Git 分支名，例如 main 或 release/v1")
		}
		if worker.Repository != "" && !validWorkerRepository(worker.Repository) {
			problems = append(problems, "Git 模式要求无内嵌凭据的 HTTPS 仓库地址")
		}
	default:
		problems = append(problems, "未知的远程源码模式")
	}
	return problems
}

func validWorkerRepository(address string) bool {
	repo, err := url.Parse(address)
	return err == nil && repo.Scheme == "https" && repo.Hostname() != "" && repo.User == nil &&
		repo.RawQuery == "" && !repo.ForceQuery && repo.Fragment == ""
}

func (s *Studio) previewRemote(plan *Plan) {
	plan.Problems = append(plan.Problems, workerProblems(plan.Worker)...)
	var local, remote bool
	for _, step := range plan.Steps {
		if step.PostFor != 0 {
			continue
		}
		if step.Local {
			if remote {
				plan.Problems = append(plan.Problems, "本机准备步骤必须连续放在所有 Agent 步骤之前")
				break
			}
			local = true
		} else {
			remote = true
		}
	}
	if local && !remote {
		plan.Problems = append(plan.Problems, "请至少保留一个在 Agent 上执行的步骤")
	}
	mode := plan.Worker.SourceMode
	if mode == "" {
		mode = p.SourceBundle
		if !local && plan.Project.Source == standalonePipelineSource {
			mode = p.EmptyWorkspace
		}
		plan.Worker.SourceMode = mode
	}
	if local && mode != p.SourceBundle {
		plan.Problems = append(plan.Problems, "有本机准备步骤时，请选择「上传本地源码包」")
	}
	switch mode {
	case p.EmptyWorkspace:
	case p.SourceBundle:
		if !local && plan.Project.Source == standalonePipelineSource {
			plan.Problems = append(plan.Problems, "独立流水线没有可打包的本地项目")
		}
	case p.GitCommit, p.GitBranch:
		if plan.Worker.Repository == "" {
			plan.Worker.Repository = plan.Project.Remote
		}
		if mode == p.GitBranch {
			if plan.Worker.Branch == "" {
				plan.Worker.Branch = plan.Project.Branch
			}
			if !p.ValidGitBranch(plan.Worker.Branch) || !validWorkerRepository(plan.Worker.Repository) {
				plan.Problems = append(plan.Problems, "请指定 HTTPS Git 仓库和要拉取的分支")
			}
		} else if !validWorkerRepository(plan.Worker.Repository) || !gitObjectID.MatchString(plan.Project.Commit) {
			plan.Problems = append(plan.Problems, "Git 模式要求无内嵌凭据的 HTTPS 仓库地址和有效提交")
		}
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

func (s *Studio) startRemote(ctx context.Context, run *Execution, plan Plan, timeoutSeconds int) error {
	spec := p.TaskSpec{
		TaskRef: p.TaskRef{TaskID: run.ID, Attempt: 1}, CommandID: p.ID(), ExecutionID: run.ID, SpecVersion: p.Version,
		Requirements: plan.Worker.Requirements, TimeoutSeconds: timeoutSeconds, Toolchains: remoteToolRefs(plan), Steps: []p.Step{},
		Workspace: p.Workspace{Mode: plan.Worker.SourceMode},
	}
	positions := make([]int, len(plan.Steps))
	for i, step := range plan.Steps {
		if step.Local {
			continue
		}
		positions[i] = len(spec.Steps) + 1
		if step.PostFor > 0 {
			step.PostFor = positions[step.PostFor-1]
		}
		item := p.Step{ID: strconv.Itoa(i + 1), Name: step.Stage + " / " + step.Name, Type: "process", Executable: step.Path,
			Arguments: step.Args, WorkingDirectory: filepath.ToSlash(step.WorkDir), ToolVersion: step.ToolVersion,
			TimeoutSeconds: step.Timeout, Always: step.Always, PostFor: step.PostFor, Environment: step.Env}
		if step.Component == archiveComponent {
			item.Type, item.ArtifactPatterns = "archive", archivePatterns(step.Pattern)
		}
		item.Script, item.ScriptFile, item.ScriptMode = step.Settings["script"], filepath.ToSlash(step.Settings["file"]), step.Settings["remoteScriptMode"]
		if plan.Worker.SourceMode == p.SourceBundle {
			item = item.WithCommit(run.SourceCommit)
		}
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
		standalone := plan.Project.Source == standalonePipelineSource && dir == filepath.Join(controlRoot, pipelineRunsDir, run.ID)
		if err == nil && filepath.IsLocal(relative) || !standalone && reverseErr == nil && filepath.IsLocal(reverse) {
			return fmt.Errorf("源码目录与 Build Studio 数据目录重叠")
		}
		transfer, err = s.agents.prepareDownload(ctx, plan.AgentID, run.ID, "source.zip", func(w io.Writer) error {
			return agentwire.BundleSource(ctx, plan.Project.Path, dir, w, plan.Worker.IncludeIgnored, plan.Worker.Excludes)
		})
		if err != nil {
			return err
		}
		cleanup = true
		spec.Workspace.Bundle = &transfer.Transfer
	case p.AuthorizedDirectory:
		spec.Workspace.Path = plan.Worker.Directory
	case p.GitCommit, p.GitBranch:
		spec.Workspace.Repository = plan.Worker.Repository
		if spec.Workspace.Mode == p.GitBranch {
			spec.Workspace.Branch = plan.Worker.Branch
		} else {
			spec.Workspace.Commit = plan.Project.Commit
		}
		run.Phase = "checkout"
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
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed || s.restarting {
		return fmt.Errorf("执行引擎正在退出")
	}
	node, err := s.selectAgent(plan)
	if err != nil {
		return err
	}
	if node.ID != plan.AgentID {
		return fmt.Errorf("执行节点状态已变化，请重新预览")
	}
	err = s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		current, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", node.ID), "record")
		if err != nil || current.Management != agentEnabled {
			return fmt.Errorf("执行节点已停用")
		}
		var logBytes int64
		if transfer.ID == "" {
			if err := insertExecutionRecord(tx, run, plan); err != nil {
				return err
			}
		} else {
			info, err := os.Stat(s.logPath(run.ID))
			if err != nil {
				return err
			}
			logBytes = info.Size()
			run.Phase, run.SourceTotal = "uploading", transfer.Size
			if err := writeExecutionRecord(tx, *run); err != nil {
				return err
			}
			if err := insertTransfer(tx, transfer); err != nil {
				return err
			}
		}
		if _, err := tx.Model("agent_remote_task").Insert(gdb.Map{"task_id": run.ID, "agent_id": node.ID, "attempt": 1, "log_bytes": logBytes}); err != nil {
			return err
		}
		return queueAgentCommand(tx, node.ID, run.ID, p.TaskAssign, spec.CommandID, data)
	})
	if err == nil {
		cleanup = false
		delete(s.jobs, run.ID)
		s.changed()
	}
	return err
}

func queueAgentCommand(db modeler, agentID, taskID, kind, commandID string, data []byte) error {
	_, err := db.Model("agent_command").Insert(gdb.Map{"id": commandID, "agent_id": agentID, "task_id": taskID,
		"kind": kind, "payload": string(data), "created_at": stamp()})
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
				if run.Steps[i].Status == Queued {
					run.Steps[i].Status = Skipped
				}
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

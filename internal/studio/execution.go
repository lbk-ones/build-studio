package studio

import (
	"build-studio/internal/workflow"
	p "build-studio/pkg/agentprotocol"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
)

// job 保存一次构建的后台执行状态。plan 是入队时确认的计划快照，run 随执行进度更新。
// ctx 和 cancel 贯穿排队与执行阶段，使引擎可以通过同一个取消信号处理两类任务。
type job struct {
	run     Execution
	plan    Plan
	ctx     context.Context
	cancel  context.CancelFunc
	timeout time.Duration
}

// Start 使用用户确认时的构建变量重新生成计划，校验通过后将执行记录落库并入队。
// 返回的是入队时的执行记录。后台任务使用独立的上下文，由 Cancel 或引擎退出触发取消。
func (s *Studio) Start(ctx context.Context, request RunRequest) (Execution, error) {
	// 确认串依次包含构建时间、UUID、雪花键、执行 ID 和计划摘要。
	// 沿用预览时的前四项，避免动态变量在重新计算计划时发生变化。
	parts := strings.SplitN(request.Approval, ".", 5)
	if len(parts) != 5 || !validID(parts[3]) {
		return Execution{}, fmt.Errorf("执行配置有变化，请重新预览并确认")
	}
	build := buildVariables{
		date:        parts[0],
		uuid:        parts[1],
		snowKey:     parts[2],
		executionID: parts[3],
	}
	plan, err := s.preview(ctx, request, build)
	if err != nil {
		return Execution{}, err
	}
	if len(plan.Problems) > 0 {
		return Execution{}, errors.New(plan.Problems[0])
	}
	if request.Approval == "" || request.Approval != plan.Approval {
		return Execution{}, fmt.Errorf("执行配置有变化，请重新预览并确认")
	}
	run := Execution{
		ID:               build.executionID,
		ProjectID:        plan.Project.ID,
		ProjectName:      plan.Project.Name,
		Pipeline:         plan.Pipeline.Name,
		WorkflowSourceID: plan.WorkflowSourceID,
		Tag:              plan.Tag,
		Version:          plan.Pipeline.Version,
		Status:           Queued,
		CreatedAt:        stamp(),
	}
	bundle := plan.Worker.remote() && plan.Worker.SourceMode == p.SourceBundle
	if (!plan.Worker.remote() || bundle) && plan.Project.Source == standalonePipelineSource {
		run.StandaloneDir = plan.Dir
	}
	for _, step := range plan.Steps {
		run.Steps = append(run.Steps, StepResult{
			Local:  step.Local,
			Stage:  step.Stage,
			Name:   step.Name,
			Status: Queued,
		})
	}
	timeoutMinutes := s.BuildTimeoutMinutes()
	if plan.Worker.remote() {
		run.AgentID, run.AgentName = plan.AgentID, plan.AgentName
		if !bundle {
			if err := s.startRemote(ctx, &run, plan, timeoutMinutes*60); err != nil {
				return Execution{}, err
			}
			return run, nil
		}
		run.Phase = "waiting"
	}
	// 检查引擎状态、落库和入队与关闭串行。
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.restarting {
		return Execution{}, fmt.Errorf("执行引擎正在退出")
	}
	if run.AgentID != "" && s.agents.isUpdating(run.AgentID) {
		return Execution{}, fmt.Errorf("执行节点正在维护，请稍后重试")
	}
	// 初始记录与计划快照提交成功后才开始调度，后台更新和后续重跑都依赖该记录。
	if err := s.insertExecution(&run, plan); err != nil {
		return Execution{}, err
	}
	jobCtx, cancel := context.WithCancel(context.Background())
	j := &job{
		run:     run,
		plan:    plan,
		ctx:     jobCtx,
		cancel:  cancel,
		timeout: time.Duration(timeoutMinutes) * time.Minute,
	}
	// 复制步骤切片，避免后台写入步骤状态时同时修改调用方拿到的执行记录。
	j.run.Steps = append([]StepResult{}, run.Steps...)
	s.jobs[run.ID] = j
	s.queue = append(s.queue, j)
	s.pump()
	s.changed()
	return run, nil
}

// Cancel 为指定执行发出取消信号，并立即处理仍在队列中的取消任务。
// 已开始的任务在后台收尾时写入终态，任务 ID 已从调度器移除时返回错误。
func (s *Studio) Cancel(id string) error {
	s.mu.Lock()
	j, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return s.cancelRemote(id)
	}
	j.cancel()
	s.pump()
	s.mu.Unlock()
	return nil
}

// pump 扫描等候队列，清理已取消的任务，并在容量允许时启动可以执行的任务。
// 调用方必须持有 s.mu。并发数由本机构建设置决定，同一工作目录最多执行一个任务。
// 扫描会越过暂时无法启动的任务，允许其他目录的后续任务使用剩余容量。
func (s *Studio) pump() {
	waiting := s.queue[:0]
	for _, j := range s.queue {
		key := pathKey(j.plan.Dir)
		switch {
		case j.ctx.Err() != nil:
			// 排队期间的取消直接写入终态，所有步骤标记为跳过。
			j.run.Status, j.run.FinishedAt = Cancelled, stamp()
			for i := range j.run.Steps {
				j.run.Steps[i].Status = Skipped
			}
			s.update(j.run)
			delete(s.jobs, j.run.ID)
		case len(s.active) < s.buildConcurrency && !s.active[key]:
			// 启动前登记目录占用。后台返回后先释放容量和任务索引，再调度下一批。
			s.active[key] = true
			s.wg.Go(func() {
				s.execute(j)
				j.cancel()
				s.mu.Lock()
				delete(s.active, key)
				delete(s.jobs, j.run.ID)
				s.pump()
				s.mu.Unlock()
			})
		default:
			waiting = append(waiting, j)
		}
	}
	// 原地保留仍在等待的任务，清除尾部引用以便已移出队列的任务被回收。
	clear(s.queue[len(waiting):])
	s.queue = waiting
}

// execute 运行单个任务，依次完成执行前检查、步骤执行和最终状态写入。
// 任务使用提交时的整体时限。各步骤继承取消信号和截止时间，可另设更短的时限。
func (s *Studio) execute(j *job) {
	run := &j.run
	remote := j.plan.Worker.remote()
	if remote {
		run.Phase = "local"
	}
	run.StartedAt, run.Status = stamp(), Preparing
	s.update(*run)
	output, failure := s.openLog(run.ID, true)
	if failure == nil {
		defer output.Close()
	}
	ctx, cancel := context.WithTimeout(j.ctx, j.timeout)
	defer cancel()
	if failure == nil && ctx.Err() == nil && run.StandaloneDir != "" {
		failure = s.createPipelineWorkDir(run.ID)
	}
	// 排队期间项目目录可能被移动或重新指向。执行前重新解析目录并比对已确认路径。
	if failure == nil {
		dir, err := workDir(j.plan.Project)
		if err == nil && dir != j.plan.Dir {
			err = fmt.Errorf("工作目录已变化，请重新预览")
		}
		failure = err
	}
	// 刷新 Git 状态并比对提交、分支和工作区是否有未提交改动。
	if failure == nil && run.StandaloneDir == "" {
		current := j.plan.Project
		refreshGit(ctx, &current)
		if current.Commit != j.plan.Project.Commit || current.Branch != j.plan.Project.Branch || current.Dirty != j.plan.Project.Dirty {
			failure = fmt.Errorf("排队期间 Git 状态已变化，请重新预览并执行")
		}
	}
	if failure == nil && ctx.Err() == nil {
		var indices []int
		var policies []workflow.Policy
		for i, step := range j.plan.Steps {
			if remote && !step.Local {
				continue
			}
			// Local main steps form a prefix, so their PostFor positions stay valid.
			indices = append(indices, i)
			policies = append(policies, workflow.Policy{TimeoutSeconds: step.Timeout, Always: step.Always, PostFor: step.PostFor})
		}
		if len(indices) != 0 {
			run.Status = Running
			s.update(*run)
		}
		failure = workflow.Run(ctx, policies, func(stepCtx context.Context, i int) (error, error) {
			i = indices[i]
			step := j.plan.Steps[i]
			record := &run.Steps[i]
			record.StartedAt, record.Status = stamp(), Running
			s.update(*run)
			output.Note("%s / %s", step.Stage, step.Name)
			exitCode, err := executeStep(stepCtx, stepExecution{
				studio: s,
				plan:   j.plan,
				run:    *run,
				index:  i,
				step:   step,
				output: output,
			})
			record.Status, record.ExitCode = Succeeded, exitCode
			// 步骤返回错误时，优先按步骤上下文区分失败、取消和超时。
			// 保留首个步骤错误供任务收尾时记录，每个失败步骤仍各自记录日志。
			if err != nil {
				record.Status = Failed
				if stepCtx.Err() != nil {
					record.Status = cancelled(stepCtx)
				}
				output.Note("%s", err)
				err = fmt.Errorf("%s: %w", step.Name, err)
			}
			record.FinishedAt = stamp()
			s.update(*run)
			return err, nil
		})
	}
	if remote && failure == nil && ctx.Err() == nil {
		run.Status, run.Phase = Preparing, "packing"
		s.update(*run)
		current := j.plan.Project
		current.Path = j.plan.Dir
		for _, step := range j.plan.Steps {
			if step.Local && step.Component == gitComponent && step.Settings["operation"] == "clone" {
				current.Path = filepath.Join(j.plan.Dir, step.WorkDir, step.Settings["destination"])
			}
		}
		refreshGit(ctx, &current)
		if gitObjectID.MatchString(current.Commit) {
			run.SourceCommit = current.Commit
		}
		output.Note("打包本地工作区并上传至 %s · %s", run.AgentName, run.SourceCommit)
		if failure = output.Sync(); failure == nil {
			deadline, _ := ctx.Deadline()
			remaining := max(1, int(time.Until(deadline).Round(time.Second)/time.Second))
			if failure = s.startRemote(ctx, run, j.plan, remaining); failure == nil {
				// From here the Agent event stream owns the record and appends to the local log.
				return
			}
		}
	}
	// 因准备失败、步骤失败或取消而始终未开始的步骤，统一标记为跳过。
	for i, step := range run.Steps {
		if step.Status == Queued {
			run.Steps[i].Status = Skipped
		}
	}
	// 落库前同步日志。同步失败会成为任务失败原因，任务上下文取消或超时优先决定终态。
	run.Status, run.FinishedAt = Succeeded, stamp()
	if output != nil {
		if err := output.Sync(); err != nil {
			failure = fmt.Errorf("写入日志失败: %w", err)
		}
	}
	switch {
	case ctx.Err() != nil:
		run.Status, run.Error = cancelled(ctx), ctx.Err().Error()
	case failure != nil:
		run.Status, run.Error = Failed, failure.Error()
	}
	s.update(*run)
}

func (s *Studio) createPipelineWorkDir(executionID string) error {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(pipelineRunsDir, 0700); err != nil {
		return err
	}
	if err := root.Mkdir(filepath.Join(pipelineRunsDir, executionID), 0700); err != nil {
		return fmt.Errorf("创建流水线工作目录 · %w", err)
	}
	return nil
}

// executeStep 通过注册表调用组件，并统一检查日志写入错误。
// 能产生进程退出码的组件通过注册信息声明该能力。
func executeStep(ctx context.Context, input stepExecution) (*int, error) {
	if err := input.output.Err(); err != nil {
		return nil, err
	}
	if input.step.WorkDir != "" {
		dir, err := workspaceSubdir(input.plan.Dir, input.step.WorkDir)
		if err != nil {
			return nil, fmt.Errorf("切换工作目录 %q · %w", input.step.WorkDir, err)
		}
		input.plan.Dir = dir
	}
	component, err := stepComponents.lookup(input.step.Component)
	if err != nil {
		return nil, err
	}
	err = component.handler.execute(ctx, input)
	if writeErr := input.output.Err(); writeErr != nil {
		return nil, fmt.Errorf("写入日志失败: %w", writeErr)
	}
	if component.reportsExitCode {
		return stepExitCode(err), err
	}
	return nil, err
}

// stepExitCode 读取本地或远程进程的退出码。启动失败等没有实际退出码的错误返回 nil。
func stepExitCode(err error) *int {
	if err == nil {
		code := 0
		return &code
	}
	var local *exec.ExitError
	if errors.As(err, &local) {
		code := local.ExitCode()
		return &code
	}
	var remote interface{ ExitStatus() int }
	if errors.As(err, &remote) {
		code := remote.ExitStatus()
		return &code
	}
	return nil
}

// insertExecution 在同一个事务中分配项目内的下一次执行编号，并写入初始记录与计划快照。
// record 保存供历史查询读取的执行状态，snapshot 保存已确认的计划，供后续重跑读取。
func (s *Studio) insertExecution(run *Execution, plan Plan) error {
	tx, err := s.db.Begin(context.Background())
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertExecutionRecord(tx, run, plan); err != nil {
		return err
	}
	return tx.Commit()
}

func insertExecutionRecord(tx gdb.TX, run *Execution, plan Plan) error {
	number, err := tx.Model("execution").Where("project_id", run.ProjectID).Value("COALESCE(MAX(number),0)+1")
	if err != nil {
		return err
	}
	run.Number = number.Int()
	record, err := json.Marshal(run)
	if err != nil {
		return err
	}
	snapshot, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	if _, err := tx.Model("execution").Insert(gdb.Map{"id": run.ID, "project_id": run.ProjectID, "number": run.Number,
		"created_at": run.CreatedAt, "status": run.Status, "record": string(record), "snapshot": string(snapshot)}); err != nil {
		return err
	}
	return nil
}

// writeExecution 按执行 ID 更新可用于筛选的状态列和完整的 JSON 执行记录。
func (s *Studio) writeExecution(run Execution) error {
	return writeExecutionRecord(s.db, run)
}

func writeExecutionRecord(db modeler, run Execution) error {
	data, err := json.Marshal(run)
	if err != nil {
		return err
	}
	_, err = db.Model("execution").Where("id", run.ID).Update(gdb.Map{"status": run.Status, "record": string(data)})
	return err
}

// update 尝试持久化进度，并通过变更回调通知界面刷新。
// 持久化失败会写入应用日志，当前任务仍会进入后续执行或收尾流程。
func (s *Studio) update(run Execution) {
	if err := s.writeExecution(run); err != nil {
		log.Printf("persist execution %s: %v", run.ID, err)
	}
	s.changed()
}

// Executions 从数据库读取所有执行记录，按创建时间从新到旧排列。
func (s *Studio) Executions() ([]Execution, error) {
	return listJSON[Execution](s.db.Model("execution").Order("created_at DESC, rowid DESC"), "record")
}

// ExecutionPage 按创建时间倒序分页，先按状态、项目和关键字筛选。侧栏计数始终覆盖全部记录。
// projectID 为 other 时包含独立执行和已移除项目的记录。
func (s *Studio) ExecutionPage(ctx context.Context, page int, status, projectID, keyword string) (ExecutionPage, error) {
	const pageSize = 10
	const noProject = "NOT EXISTS (SELECT 1 FROM project WHERE project.id = execution.project_id)"
	result := ExecutionPage{Items: []Execution{}, ProjectCounts: make(map[string]int)}
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		counts, err := tx.GetAll("SELECT project_id, COUNT(*) AS total FROM execution GROUP BY project_id")
		if err != nil {
			return err
		}
		for _, row := range counts {
			result.ProjectCounts[row["project_id"].String()] = row["total"].Int()
		}

		query := tx.Model("execution")
		if status != "" {
			query = query.Where("status", status)
		}
		switch projectID {
		case "":
		case "other":
			query = query.Where(noProject)
		default:
			query = query.Where("project_id", projectID)
		}
		if term := strings.TrimSpace(keyword); term != "" {
			// # 后跟数字时精确匹配项目内编号，其余文本用 instr 按字面搜索，保留 % 和 _。
			if number, err := strconv.Atoi(strings.TrimPrefix(term, "#")); strings.HasPrefix(term, "#") && err == nil {
				query = query.Where("number", number)
			} else {
				query = query.Where(`(instr(lower(json_extract(record, '$.projectName')), lower(?)) > 0
					OR instr(lower(json_extract(record, '$.pipeline')), lower(?)) > 0
					OR instr(lower(coalesce(nullif(json_extract(record, '$.agentName'), ''), '本机')), lower(?)) > 0
					OR instr(lower(json_extract(record, '$.tag.name')), lower(?)) > 0
					OR instr(lower(json_extract(record, '$.tag.code')), lower(?)) > 0)`,
					term, term, term, term, term)
			}
		}
		result.Total, err = query.Count()
		if err != nil {
			return err
		}
		result.Page = min(max(1, page), max(1, (result.Total+pageSize-1)/pageSize))
		result.Items, err = listJSON[Execution](query.Order("created_at DESC, rowid DESC").Page(result.Page, pageSize), "record")
		return err
	})
	return result, err
}

// Execution 按 ID 读取一条已持久化的执行记录，包括当前状态和每个步骤的结果。
func (s *Studio) Execution(id string) (Execution, error) {
	return readJSON[Execution](s.db.Model("execution").Where("id", id), "record")
}

// Overview 汇总项目、最近六条执行记录、当前运行和排队数量、制品数量和大小，以及最近七天的执行趋势。
// 这些数据来自数据库，执行趋势按应用所在时区的自然日统计。
func (s *Studio) Overview() (Overview, error) {
	var overview Overview
	var err error
	overview.Projects, err = s.Projects()
	if err != nil {
		return overview, err
	}
	overview.Recent, err = listJSON[Execution](s.db.Model("execution").OrderDesc("created_at").Limit(6), "record")
	if err != nil {
		return overview, err
	}
	// 准备中、运行中和取消中都计入运行数量，排队数量单独统计。
	counts, err := s.db.Model("execution").Fields(`COALESCE(SUM(status IN ('PREPARING','RUNNING','CANCELLING')),0) AS running,
		COALESCE(SUM(status='QUEUED'),0) AS queued`).One()
	if err != nil {
		return overview, err
	}
	overview.Running, overview.Queued = counts["running"].Int(), counts["queued"].Int()
	artifacts, err := s.db.Model("artifact").Fields("COUNT(*) AS total,COALESCE(SUM(size),0) AS bytes").One()
	if err != nil {
		return overview, err
	}
	overview.ArtifactCount, overview.ArtifactBytes = artifacts["total"].Int(), artifacts["bytes"].Int64()
	// 日期按本地零点划分，再将每个区间的边界转换为数据库使用的 UTC 字符串格式。
	// 趋势按任务创建时间归属日期，失败和超时计入失败数。
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for n := -6; n <= 0; n++ {
		start, end := today.AddDate(0, 0, n), today.AddDate(0, 0, n+1)
		day := Day{
			Date: start.Format(time.DateOnly),
		}
		counts, err := s.db.Model("execution").Fields("COALESCE(SUM(status='SUCCEEDED'),0) AS succeeded,COALESCE(SUM(status IN ('FAILED','TIMED_OUT')),0) AS failed").
			Where("created_at >= ? AND created_at < ?", start.UTC().Format("2006-01-02T15:04:05.000000000Z"), end.UTC().Format("2006-01-02T15:04:05.000000000Z")).One()
		if err != nil {
			return overview, err
		}
		day.Succeeded, day.Failed = counts["succeeded"].Int(), counts["failed"].Int()
		overview.Trend = append(overview.Trend, day)
	}
	return overview, nil
}

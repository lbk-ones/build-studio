package studio

import (
	"build-studio/internal/process"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
)

type job struct {
	run    Execution
	plan   Plan
	ctx    context.Context
	cancel context.CancelFunc
}

func (s *Studio) Start(ctx context.Context, request RunRequest) (Execution, error) {
	parts := strings.SplitN(request.Approval, ".", 5)
	if len(parts) != 5 || !validID(parts[3]) {
		return Execution{}, fmt.Errorf("执行配置有变化，请重新预览并确认")
	}
	build := buildVariables{date: parts[0], uuid: parts[1], snowKey: parts[2], executionID: parts[3]}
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Execution{}, fmt.Errorf("执行引擎正在退出")
	}
	run := Execution{ID: build.executionID, ProjectID: plan.Project.ID, ProjectName: plan.Project.Name,
		Pipeline: plan.Pipeline.Name, WorkflowSourceID: plan.WorkflowSourceID,
		Tag: plan.Tag, Version: plan.Pipeline.Version, Status: Queued, CreatedAt: stamp()}
	for _, step := range plan.Steps {
		run.Steps = append(run.Steps, StepResult{Stage: step.Stage, Name: step.Name, Status: Queued})
	}
	if err := s.insertExecution(&run, plan); err != nil {
		return Execution{}, err
	}
	jobCtx, cancel := context.WithCancel(context.Background())
	j := &job{run: run, plan: plan, ctx: jobCtx, cancel: cancel}
	j.run.Steps = append([]StepResult{}, run.Steps...)
	s.jobs[run.ID] = j
	s.queue = append(s.queue, j)
	s.pump()
	s.changed()
	return run, nil
}

func (s *Studio) Cancel(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return fmt.Errorf("任务已结束")
	}
	j.cancel()
	s.pump()
	return nil
}

func (s *Studio) pump() {
	waiting := s.queue[:0]
	for _, j := range s.queue {
		key := pathKey(j.plan.Dir)
		switch {
		case j.ctx.Err() != nil:
			j.run.Status, j.run.FinishedAt = Cancelled, stamp()
			for i := range j.run.Steps {
				j.run.Steps[i].Status = Skipped
			}
			s.update(j.run)
			delete(s.jobs, j.run.ID)
		case len(s.active) < 2 && !s.active[key]:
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
	clear(s.queue[len(waiting):])
	s.queue = waiting
}

func (s *Studio) execute(j *job) {
	run := &j.run
	run.StartedAt, run.Status = stamp(), Preparing
	s.update(*run)
	output, failure := s.openLog(run.ID, true)
	if failure == nil {
		defer output.Close()
	}
	ctx, cancel := context.WithTimeout(j.ctx, time.Hour)
	defer cancel()
	if failure == nil {
		dir, err := workDir(j.plan.Project)
		if err == nil && dir != j.plan.Dir {
			err = fmt.Errorf("工作目录已变化，请重新预览")
		}
		failure = err
	}
	if failure == nil {
		current := j.plan.Project
		refreshGit(ctx, &current)
		if current.Commit != j.plan.Project.Commit || current.Branch != j.plan.Project.Branch || current.Dirty != j.plan.Project.Dirty {
			failure = fmt.Errorf("排队期间 Git 状态已变化，请重新预览并执行")
		}
	}
	if failure == nil && ctx.Err() == nil {
		run.Status = Running
		s.update(*run)
		for i, step := range j.plan.Steps {
			if ctx.Err() != nil || (failure != nil && !step.Always) {
				continue
			}
			record := &run.Steps[i]
			record.StartedAt, record.Status = stamp(), Running
			s.update(*run)
			output.Note("%s / %s", step.Stage, step.Name)
			stepCtx, stop := context.WithCancel(ctx)
			if step.Timeout > 0 {
				stop()
				stepCtx, stop = context.WithTimeout(ctx, time.Duration(step.Timeout)*time.Second)
			}
			err := s.executeStep(stepCtx, j.plan, *run, i, step, output)
			record.Status = Succeeded
			if step.Component == processComponent || scriptTool(step.Component) != "" || step.Component == dockerBuildComponent || step.Component == dockerPushComponent || step.Component == sshComponent {
				switch {
				case err == nil:
					code := 0
					record.ExitCode = &code
				default:
					var exited *exec.ExitError
					if errors.As(err, &exited) {
						code := exited.ExitCode()
						record.ExitCode = &code
					} else {
						var remote interface{ ExitStatus() int }
						if errors.As(err, &remote) {
							code := remote.ExitStatus()
							record.ExitCode = &code
						}
					}
				}
			}
			if err != nil {
				record.Status = Failed
				if stepCtx.Err() != nil {
					record.Status = cancelled(stepCtx)
				}
				if failure == nil {
					failure = fmt.Errorf("%s: %w", step.Name, err)
				}
				output.Note("%s", err)
			}
			stop()
			record.FinishedAt = stamp()
			s.update(*run)
		}
	}
	for i, step := range run.Steps {
		if step.Status == Queued {
			run.Steps[i].Status = Skipped
		}
	}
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

func (s *Studio) executeStep(ctx context.Context, plan Plan, run Execution, index int, step PlannedStep, output *logWriter) error {
	if err := output.Err(); err != nil {
		return err
	}
	if step.Component == archiveComponent {
		return s.archive(ctx, plan, run, index, step, output)
	}
	var err error
	switch step.Component {
	case processComponent:
		err = process.Run(ctx, step.Path, plan.Dir, step.Args, environmentPairs(step.Env), output, output)
	case jsScriptComponent, pythonScriptComponent, shellScriptComponent:
		err = executeScript(ctx, plan.Dir, step, output)
	default:
		err = s.executeDelivery(ctx, plan.Dir, step, output)
	}
	if writeErr := output.Err(); writeErr != nil {
		return fmt.Errorf("写入日志失败: %w", writeErr)
	}
	return err
}

func (s *Studio) insertExecution(run *Execution, plan Plan) error {
	tx, err := s.db.Begin(context.Background())
	if err != nil {
		return err
	}
	defer tx.Rollback()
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
	return tx.Commit()
}

func (s *Studio) writeExecution(run Execution) error {
	data, err := json.Marshal(run)
	if err != nil {
		return err
	}
	_, err = s.db.Model("execution").Where("id", run.ID).Update(gdb.Map{"status": run.Status, "record": string(data)})
	return err
}

func (s *Studio) update(run Execution) {
	if err := s.writeExecution(run); err != nil {
		log.Printf("persist execution %s: %v", run.ID, err)
	}
	s.changed()
}

func (s *Studio) Executions() ([]Execution, error) {
	return listJSON[Execution](s.db.Model("execution").OrderDesc("created_at"), "record")
}

func (s *Studio) Execution(id string) (Execution, error) {
	return readJSON[Execution](s.db.Model("execution").Where("id", id), "record")
}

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
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for n := -6; n <= 0; n++ {
		start, end := today.AddDate(0, 0, n), today.AddDate(0, 0, n+1)
		day := Day{Date: start.Format(time.DateOnly)}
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

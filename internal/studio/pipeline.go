package studio

import (
	p "build-studio/pkg/agentprotocol"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gogf/gf/v2/database/gdb"
)

var variable = regexp.MustCompile(`\$\{([^{}]+)\}`)

const currentDateLayout = "20060102150405"
const standalonePipelineSource = "pipeline"
const pipelineRunsDir = "pipeline-runs"

func (s *Studio) Pipelines() ([]Pipeline, error) {
	// A pipeline keeps its original row as new revisions are saved.
	query := pipelineVersions(s.db).LeftJoin("project_pipeline", "pp", "pp.pipeline_id=p.id").OrderDesc("p.rowid")
	custom, err := listJSON[Pipeline](query, "json_patch(pv.definition, json_object('projectId', pp.project_id))")
	if err != nil {
		return nil, err
	}
	for i := range custom {
		custom[i].TagID = pipelineTagID(custom[i].TagID)
	}
	return append(custom, templates...), nil
}

func pipelineTagID(tagID string) string {
	if tagID == "" {
		return defaultTagID
	}
	return tagID
}

// pipeline 按 ID 取得可执行的流水线定义，查询范围包括内置模板和数据库中的当前版本。
func (s *Studio) pipeline(pipelineID string) (Pipeline, error) {
	return pipelineDefinition(s.db, pipelineID)
}

// pipelineVersions 将流水线主表与对应的当前版本关联，供读取定义或检查引用的查询复用。
func pipelineVersions(db modeler) *gdb.Model {
	return db.Model("pipeline", "p").InnerJoin("pipeline_version", "pv", "pv.id=p.id AND pv.version=p.version")
}

// pipelineDefinition 优先匹配内置模板，否则查询已登记流水线的当前版本。找不到时返回面向界面的错误。
func pipelineDefinition(db modeler, pipelineID string) (Pipeline, error) {
	for _, template := range templates {
		if template.ID == pipelineID {
			return template, nil
		}
	}
	p, err := readJSON[Pipeline](pipelineVersions(db).Where("p.id", pipelineID), "pv.definition")
	if err == errRecordMissing {
		return p, fmt.Errorf("流水线不存在")
	}
	return p, err
}

func (s *Studio) SavePipeline(p Pipeline) (Pipeline, error) {
	return s.savePipeline(p, "")
}

func (s *Studio) CreateProjectPipeline(projectID string, p Pipeline) (Pipeline, error) {
	if projectID == "" || p.ID != "" {
		return p, fmt.Errorf("请选择项目并创建新流水线")
	}
	return s.savePipeline(p, projectID)
}

func (s *Studio) savePipeline(p Pipeline, projectID string) (Pipeline, error) {
	if err := s.normalizePipeline(&p); err != nil {
		return p, err
	}
	err := s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		if err := writePipeline(tx, &p); err != nil {
			return err
		}
		if projectID == "" {
			return nil
		}
		if err := linkProjectPipeline(tx, projectID, p.ID); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE project SET definition = json_set(definition, '$.pipelineId', ?) WHERE id = ?", p.ID, projectID)
		return err
	})
	if err != nil {
		return p, err
	}
	p.ProjectID = projectID
	s.changed()
	return p, nil
}

func (s *Studio) normalizePipeline(p *Pipeline) error {
	p.Name = strings.TrimSpace(p.Name)
	if err := validateName(p.Name); err != nil {
		return err
	}
	if len(p.Stages) == 0 {
		return fmt.Errorf("请添加至少一个阶段")
	}
	if p.Worker != nil {
		if problems := workerProblems(*p.Worker); len(problems) > 0 {
			return errors.New(problems[0])
		}
		if !p.Worker.remote() {
			p.Worker = nil
		} else {
			worker := p.Worker.forExecution()
			p.Worker = &worker
		}
	}
	p.RequiredParams = slices.Compact(slices.Sorted(slices.Values(p.RequiredParams)))
	for _, key := range p.RequiredParams {
		if _, ok := p.Params[key]; !ok || !globalVariableName.MatchString(key) {
			return fmt.Errorf("必填参数 %q 必须先在默认参数中定义", key)
		}
	}
	for stageIndex := range p.Stages {
		stage := &p.Stages[stageIndex]
		if strings.TrimSpace(stage.Name) == "" || len(stage.Steps) == 0 {
			return fmt.Errorf("每个阶段都需要名称和至少一个步骤")
		}
		for stepIndex := range stage.Steps {
			step := &stage.Steps[stepIndex]
			if err := s.normalizePipelineStep(step); err != nil {
				return err
			}
			if step.Post != nil {
				if step.Post.Post != nil {
					return fmt.Errorf("步骤 %s 的 Post 只能配置一个组件", step.Name)
				}
				step.Post.Always = false
				if err := s.normalizePipelineStep(step.Post); err != nil {
					return fmt.Errorf("步骤 %s 的 Post · %w", step.Name, err)
				}
			}
		}
	}
	return nil
}

func writePipeline(tx gdb.TX, p *Pipeline) error {
	p.TagID = pipelineTagID(p.TagID)
	if _, err := pipelineTag(tx, p.TagID); err != nil {
		return err
	}
	p.Builtin = false
	p.ProjectID = ""
	if p.ID == "" {
		p.ID, p.Version = id(), 1
		if _, err := tx.Model("pipeline").Insert(gdb.Map{"id": p.ID, "version": p.Version}); err != nil {
			return err
		}
	} else {
		version, err := tx.Model("pipeline").Where("id", p.ID).Value("version")
		if err != nil {
			return err
		}
		if version.IsNil() {
			return fmt.Errorf("请先复制内置模板")
		}
		if p.Version != version.Int() {
			return fmt.Errorf("流水线版本已更新，请重新打开编辑器")
		}
		p.Version++
		if _, err := tx.Model("pipeline").Where("id", p.ID).Update(gdb.Map{"version": p.Version}); err != nil {
			return err
		}
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.Model("pipeline_version").Insert(gdb.Map{"id": p.ID, "version": p.Version, "definition": string(data)})
	return err
}

func linkProjectPipeline(tx gdb.TX, projectID, pipelineID string) error {
	result, err := tx.Exec("INSERT INTO project_pipeline (pipeline_id, project_id) SELECT ?, id FROM project WHERE id = ?", pipelineID, projectID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("项目不存在")
	}
	return nil
}

func (s *Studio) normalizePipelineStep(step *Step) error {
	step.Name = strings.TrimSpace(step.Name)
	step.WorkDir = strings.TrimSpace(step.WorkDir)
	if step.Timeout < 0 || step.Timeout > 3600 || step.Name == "" {
		return fmt.Errorf("请填写步骤名称，超时范围为 0–3600 秒")
	}
	if step.WorkDir != "" && !variable.MatchString(step.WorkDir) && !filepath.IsLocal(step.WorkDir) {
		return fmt.Errorf("步骤 %s 的工作目录必须是项目内的相对路径", step.Name)
	}
	component, err := stepComponents.lookup(step.Component)
	if err != nil {
		return fmt.Errorf("步骤 %s · %w", step.Name, err)
	}
	return component.handler.normalize(s, step)
}

func (s *Studio) DeletePipeline(pipelineID string) error {
	tx, err := s.db.Begin(context.Background())
	if err != nil {
		return err
	}
	defer tx.Rollback()
	count, err := tx.Model("project").
		Where("json_extract(definition, '$.pipelineId') = ? OR json_extract(definition, '$.workflowPipelineId') = ?", pipelineID, pipelineID).Count()
	if err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("请先解除 %d 个项目的流水线关联", count)
	}
	if _, err := tx.Model("pipeline").Where("id", pipelineID).Delete(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.changed()
	return nil
}

// Preview 为新一轮预览生成构建时间、UUID、雪花键和执行 ID，再用它们解析计划。
func (s *Studio) Preview(ctx context.Context, request RunRequest) (Plan, error) {
	return s.preview(ctx, request, newBuildVariables(time.Now()))
}

// preview 解析执行请求，生成包含项目、流水线版本、工作目录、已展开步骤及校验问题的计划。
// 传入的构建变量参与步骤解析和确认串计算，Start 会沿用预览时的变量重新计算并比对确认串。
func (s *Studio) preview(ctx context.Context, request RunRequest, build buildVariables) (Plan, error) {
	plan := Plan{
		Params:   make(map[string]string),
		Steps:    []PlannedStep{},
		Problems: []string{},
	}
	if request.Worker != nil {
		plan.Worker = *request.Worker
	}
	var err error
	// 历史重跑以已保存的快照为基础，复用项目、流水线版本、标签和参数。
	// 关联工作流只能从成功的普通构建发起，并读取其项目当前绑定的工作流。
	if request.RerunID != "" {
		if request.WorkflowSourceID != "" {
			return plan, fmt.Errorf("请从执行详情选择重跑或执行工作流")
		}
		previous, err := readJSON[Plan](s.db.Model("execution").Where("id", request.RerunID).Ctx(ctx), "snapshot")
		if err != nil {
			return plan, err
		}
		plan.Project, plan.Pipeline, plan.Tag = previous.Project, previous.Pipeline, previous.Tag
		plan.WorkflowSourceID = previous.WorkflowSourceID
		if request.Worker == nil {
			plan.Worker = previous.Worker
		}
		merge(plan.Params, previous.Params)
	} else {
		if request.WorkflowSourceID != "" {
			source, err := s.Execution(request.WorkflowSourceID)
			if err != nil {
				return plan, fmt.Errorf("读取来源执行 · %w", err)
			}
			if source.Status != Succeeded || source.WorkflowSourceID != "" {
				return plan, fmt.Errorf("仅成功的构建可以执行关联工作流")
			}
			if strings.HasPrefix(source.ProjectID, "pipeline-") {
				return plan, fmt.Errorf("独立流水线没有项目关联的工作流")
			}
			request.ProjectID = source.ProjectID
			plan.WorkflowSourceID = source.ID
		}
		pipelineID := request.PipelineID
		if request.ProjectID != "" {
			plan.Project, err = s.project(request.ProjectID)
			if err != nil {
				return plan, err
			}
		} else if pipelineID == "" {
			return plan, fmt.Errorf("请选择项目或流水线")
		}
		if plan.WorkflowSourceID != "" {
			pipelineID = plan.Project.WorkflowPipelineID
			if pipelineID == "" {
				return plan, fmt.Errorf("项目尚未关联执行工作流")
			}
		}
		if pipelineID == "" {
			pipelineID = plan.Project.PipelineID
		}
		plan.Pipeline, err = s.pipeline(pipelineID)
		if err != nil {
			return plan, err
		}
		if request.Worker == nil && plan.WorkflowSourceID == "" && plan.Pipeline.Worker != nil {
			plan.Worker = *plan.Pipeline.Worker
		}
		if request.ProjectID == "" {
			// 保留每条流水线独立的执行编号和制品命名空间，无需登记项目。
			plan.Project = Project{
				ID: "pipeline-" + plan.Pipeline.ID, Name: plan.Pipeline.Name,
				Source: standalonePipelineSource, WorkDir: ".",
			}
		}
		plan.Pipeline.TagID = pipelineTagID(plan.Pipeline.TagID)
		tag, err := pipelineTag(s.db, plan.Pipeline.TagID)
		if err != nil {
			return plan, err
		}
		plan.Tag = &tag
		merge(plan.Params, plan.Pipeline.Params)
		merge(plan.Params, plan.Project.Params)
	}
	plan.Worker = plan.Worker.forExecution()
	// 请求参数最后合并，覆盖流水线、项目或历史快照提供的同名参数。
	merge(plan.Params, request.Params)
	var git gitVariables
	if plan.Project.Source == standalonePipelineSource {
		root, err := canonicalDir(s.root)
		if err != nil {
			return plan, err
		}
		// 预览与启动使用同一个执行 ID，重跑则使用新的工作目录。
		plan.Dir = filepath.Join(root, pipelineRunsDir, build.executionID)
		plan.Project.Path = plan.Dir
	} else {
		plan.Dir, err = workDir(plan.Project)
		if err != nil {
			return plan, err
		}
		refreshGitWithDetails(ctx, &plan.Project, &git)
	}
	if err := ctx.Err(); err != nil {
		return plan, err
	}
	short := plan.Project.Commit
	if len(short) > 8 {
		short = short[:8]
	}
	// 普通构建的制品变量指向本次执行，关联工作流的制品变量指向来源构建。
	artifactExecutionID := build.executionID
	if plan.WorkflowSourceID != "" {
		artifactExecutionID = plan.WorkflowSourceID
	}
	values := map[string]string{
		"project.name": plan.Project.Name, "project.dir": plan.Dir,
		"project.tag":  "未标记",
		"current.date": build.date,
		"global.uuid":  build.uuid, "global.snowKey": build.snowKey,
		"git.tag": git.tag, "git.log": git.log,
		"git.branch": plan.Project.Branch, "git.commit": plan.Project.Commit, "git.shortCommit": short,
		"runtime.artifactDir":   s.artifactDir(plan.Project.ID, artifactExecutionID),
		"runtime.artifactId":    artifactExecutionID,
		"runtime.workspacePath": plan.Dir,
	}
	if plan.Tag != nil {
		values["project.tag"] = plan.Tag.Name + "(" + plan.Tag.Code + ")"
	}
	for key, value := range plan.Params {
		values["params."+key] = value
	}
	variables, err := s.GlobalVariables(ctx)
	if err != nil {
		return plan, fmt.Errorf("读取全局变量 · %w", err)
	}
	for _, variable := range variables {
		values["vars."+variable.Name] = variable.Value
	}
	// 旧部署变量名仍可引用默认脚本。同名自定义变量优先。
	for _, variable := range variables {
		if variable.Builtin {
			alias := "vars." + strings.TrimSuffix(variable.Name, "_")
			if _, exists := values[alias]; !exists {
				values[alias] = variable.Value
			}
		}
	}
	localValues := values
	if plan.Worker.remote() {
		values = maps.Clone(values)
		values["project.dir"] = p.WorkspaceVariable
		values["runtime.workspacePath"] = p.WorkspaceVariable
		values["runtime.artifactDir"] = p.ArtifactVariable
		if plan.Worker.SourceMode == p.GitBranch && plan.Worker.Branch != "" {
			values["git.branch"] = plan.Worker.Branch
		}
		if plan.Worker.SourceMode == p.GitBranch || slices.ContainsFunc(plan.Pipeline.Stages, func(stage Stage) bool {
			return slices.ContainsFunc(stage.Steps, func(step Step) bool { return step.Local && step.Component == gitComponent })
		}) {
			values["git.commit"], values["git.shortCommit"] = p.CommitVariable, p.ShortCommitVariable
		}
	}
	for _, key := range plan.Pipeline.RequiredParams {
		value, err := expand(plan.Params[key], values, make(map[string]bool))
		if err != nil {
			plan.Problems = append(plan.Problems, fmt.Sprintf("必填参数 %s · %v", key, err))
		} else if strings.TrimSpace(value) == "" {
			plan.Problems = append(plan.Problems, "请填写必填参数 "+key)
		}
	}
	globalTools, versions, err := s.toolConfiguration()
	if err != nil {
		return plan, err
	}
	catalog, err := s.toolCatalog()
	if err != nil {
		return plan, err
	}
	toolLabels := make(map[string]string, len(catalog))
	for _, tool := range catalog {
		toolLabels[tool.Name] = tool.Label
	}
	// 显式的项目工具路径优先于项目版本配置。暂存缺失版本错误，等步骤解析完后再按固定版本的使用情况补充问题。
	projectTools := make(map[string]string)
	missingProjectVersions := make(map[string]error)
	merge(projectTools, plan.Project.Tools)
	for name, version := range plan.Project.ToolVersions {
		if version == "" || projectTools[name] != "" {
			continue
		}
		item, err := availableToolVersion(versions[name], name, version)
		if err != nil {
			missingProjectVersions[name] = err
			continue
		}
		projectTools[name] = item.Path
	}
	planning := componentPlan{
		remote:             plan.Worker.remote(),
		remoteToolVersions: plan.Project.ToolVersions,
		studio:             s,
		dir:                plan.Dir,
		projectID:          plan.Project.ID,
		pipeline:           plan.Pipeline,
		values:             values,
		projectTools:       projectTools,
		globalTools:        globalTools,
		toolLabels:         toolLabels,
		versions:           versions,
	}
	// 按流水线定义顺序展开阶段和步骤。单步解析错误加入 Problems，供界面在预览中集中展示。
	var toolSteps int
	pinnedSteps := make(map[string]int)
	var posts, localPosts []PlannedStep
	var workspaceCleanups []PlannedStep
	var relativeDir string
	planOne := func(stage Stage, step Step, inherited string, post bool) (PlannedStep, string) {
		if tool, ok := stepComponents[step.Component].handler.(pinnableTool); ok {
			toolSteps++
			if step.ToolVersion != "" {
				pinnedSteps[tool.toolName(step)]++
			}
		}
		stepPlanning := planning
		if step.Local {
			stepPlanning.remote, stepPlanning.values = false, localValues
		}
		if step.WorkDir != "" {
			dir, err := stepPlanning.resolve(step.WorkDir)
			if err != nil || !filepath.IsLocal(dir) {
				if err == nil {
					err = fmt.Errorf("工作目录必须是项目内的相对路径")
				}
				plan.Problems = append(plan.Problems, step.Name+" · "+err.Error())
			} else {
				inherited = filepath.Clean(dir)
			}
		}
		if post && plan.Project.Source == standalonePipelineSource {
			stepPlanning.cleanupDir = plan.Dir
		}
		if inherited != "" {
			if stepPlanning.remote {
				stepPlanning.dir = p.WorkspaceVariable + "/" + filepath.ToSlash(inherited)
			} else {
				stepPlanning.dir = filepath.Join(plan.Dir, inherited)
				if dir, err := workspaceSubdir(plan.Dir, inherited); err == nil {
					stepPlanning.dir = dir
				} else if !errors.Is(err, os.ErrNotExist) {
					plan.Problems = append(plan.Problems, step.Name+" · "+err.Error())
				}
			}
		} else if stepPlanning.remote {
			stepPlanning.dir = p.WorkspaceVariable
		}
		planned, err := stepPlanning.planStep(stage, step)
		if err != nil {
			plan.Problems = append(plan.Problems, step.Name+" · "+err.Error())
		}
		planned.Local = planning.remote && step.Local
		planned.WorkDir = inherited
		return planned, inherited
	}
	for _, stage := range plan.Pipeline.Stages {
		for _, step := range stage.Steps {
			planned, nextDir := planOne(stage, step, relativeDir, false)
			relativeDir = nextDir
			plan.Steps = append(plan.Steps, planned)
			if step.Post != nil {
				post := *step.Post
				post.Local = step.Local
				post.Name = step.Name + " / Post / " + post.Name
				postPlan, _ := planOne(stage, post, relativeDir, true)
				postPlan.PostFor = len(plan.Steps)
				if plan.Project.Source == standalonePipelineSource && postPlan.Component == fileComponent &&
					postPlan.Settings["operation"] == "delete" && sameWorkspacePath(plan.Dir, postPlan.Settings["source"]) {
					if postPlan.Local {
						plan.Problems = append(plan.Problems, "本机 Post 会在上传前执行，请移除清理整个工作目录的 Post")
					}
					workspaceCleanups = append(workspaceCleanups, postPlan)
				} else if postPlan.Local {
					localPosts = append(localPosts, postPlan)
				} else {
					posts = append(posts, postPlan)
				}
			}
		}
	}
	// Display the local Post steps before the upload boundary, in execution order.
	if len(localPosts) > 0 {
		firstRemote := slices.IndexFunc(plan.Steps, func(step PlannedStep) bool { return !step.Local })
		if firstRemote < 0 {
			firstRemote = len(plan.Steps)
		}
		plan.Steps = slices.Insert(plan.Steps, firstRemote, localPosts...)
		for i := range posts {
			posts[i].PostFor += len(localPosts)
		}
	}
	plan.Steps = append(plan.Steps, posts...)
	plan.Steps = append(plan.Steps, workspaceCleanups...)
	if planning.remote {
		s.previewRemote(&plan)
	} else {
		for _, name := range slices.Sorted(maps.Keys(missingProjectVersions)) {
			if pinnedSteps[name] == 0 || pinnedSteps[name] != toolSteps {
				plan.Problems = append(plan.Problems, "项目指定的工具 · "+missingProjectVersions[name].Error())
			}
		}
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return plan, err
	}
	// 将可复用的构建变量放在确认串前缀，并对前缀与计划 JSON 计算 SHA-256 摘要。
	prefix := build.date + "." + build.uuid + "." + build.snowKey + "." + build.executionID + "."
	plan.Approval = fmt.Sprintf("%s%x", prefix, sha256.Sum256(append([]byte(prefix), data...)))
	return plan, nil
}

// planStep 填写阶段、名称和执行策略等公共字段，再交给已注册组件解析专用配置。
func (p componentPlan) planStep(stage Stage, step Step) (PlannedStep, error) {
	result := PlannedStep{
		Stage:     stage.Name,
		Name:      step.Name,
		Component: step.Component,
		Timeout:   step.Timeout,
		Always:    step.Always,
		Args:      []string{},
	}
	component, err := stepComponents.lookup(step.Component)
	if err != nil {
		return result, err
	}
	result.Version = component.definition.Version
	if p.remote {
		if err := remoteStep(step); err != nil {
			return result, err
		}
	}
	err = component.handler.plan(p, step, &result)
	return result, err
}

// merge 将源映射的所有键值写入目标映射，后合并的同名项覆盖已有值。
func merge(dst, src map[string]string) {
	for key, value := range src {
		dst[key] = value
	}
}

// expand 递归展开形如 ${名称} 的变量，使用当前展开路径检测循环引用。
// Git 日志、Git 标签及制品目录的值按原样插入，避免其中出现的变量语法被再次解释。
func expand(input string, values map[string]string, stack map[string]bool) (string, error) {
	return expandReferences(input, values, stack, variable)
}

func expandReferences(input string, values map[string]string, stack map[string]bool, pattern *regexp.Regexp) (string, error) {
	var failure error
	result := pattern.ReplaceAllStringFunc(input, func(token string) string {
		key := token[2 : len(token)-1]
		if failure != nil {
			return token
		}
		value, ok := values[key]
		switch {
		case !ok:
			failure = fmt.Errorf("缺少变量 %s", token)
		case stack[key]:
			failure = fmt.Errorf("变量循环引用 %s", token)
		case key == "git.log" || key == "git.tag" || key == "runtime.artifactDir" || key == "runtime.workspacePath":
			return value
		default:
			stack[key] = true
			value, failure = expandReferences(value, values, stack, pattern)
			delete(stack, key)
			return value
		}
		return token
	})
	return result, failure
}

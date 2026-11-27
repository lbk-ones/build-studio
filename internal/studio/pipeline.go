package studio

import (
	"context"
	"crypto/sha256"
	"encoding/json"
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

func (s *Studio) pipeline(pipelineID string) (Pipeline, error) {
	return pipelineDefinition(s.db, pipelineID)
}

func pipelineVersions(db modeler) *gdb.Model {
	return db.Model("pipeline", "p").InnerJoin("pipeline_version", "pv", "pv.id=p.id AND pv.version=p.version")
}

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
	p.Name = strings.TrimSpace(p.Name)
	if err := validateName(p.Name); err != nil {
		return p, err
	}
	if len(p.Stages) == 0 {
		return p, fmt.Errorf("请添加至少一个阶段")
	}
	for stageIndex := range p.Stages {
		stage := &p.Stages[stageIndex]
		if strings.TrimSpace(stage.Name) == "" || len(stage.Steps) == 0 {
			return p, fmt.Errorf("每个阶段都需要名称和至少一个步骤")
		}
		for stepIndex := range stage.Steps {
			step := &stage.Steps[stepIndex]
			if step.Timeout < 0 || step.Timeout > 3600 || strings.TrimSpace(step.Name) == "" {
				return p, fmt.Errorf("请填写步骤名称，超时范围为 0–3600 秒")
			}
			switch step.Component {
			case processComponent:
				step.Settings, step.CredentialID = nil, ""
				if strings.TrimSpace(step.Command) == "" {
					return p, fmt.Errorf("步骤 %s 缺少可执行程序", step.Name)
				}
				if step.ToolVersion != "" {
					if _, err := s.findTool(step.Command); err != nil || !versionLabel.MatchString(step.ToolVersion) {
						return p, fmt.Errorf("步骤 %s 的工具或版本无效", step.Name)
					}
				}
			case archiveComponent:
				step.Settings, step.CredentialID, step.ToolVersion = nil, "", ""
				if strings.TrimSpace(step.Pattern) == "" {
					return p, fmt.Errorf("步骤 %s 缺少归档规则", step.Name)
				}
			case jsScriptComponent, pythonScriptComponent, shellScriptComponent:
				settings, err := scriptSettings(step.Settings)
				if err != nil {
					return p, fmt.Errorf("步骤 %s · %w", step.Name, err)
				}
				if step.ToolVersion != "" && !versionLabel.MatchString(step.ToolVersion) {
					return p, fmt.Errorf("步骤 %s 的解释器版本无效", step.Name)
				}
				step.Settings, step.Command, step.Pattern, step.CredentialID = settings, "", "", ""
			default:
				if err := validateDelivery(step.Component, step.CredentialID, step.Settings); err != nil {
					return p, fmt.Errorf("步骤 %s · %w", step.Name, err)
				}
				settings := make(map[string]string)
				for _, key := range deliveryFields(step.Component) {
					settings[key] = step.Settings[key]
				}
				step.Settings, step.Command, step.ToolVersion = settings, "", ""
				step.Args, step.Pattern = nil, ""
			}
		}
	}
	tx, err := s.db.Begin(context.Background())
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	p.TagID = pipelineTagID(p.TagID)
	if _, err := pipelineTag(tx, p.TagID); err != nil {
		return p, err
	}
	p.Builtin = false
	p.ProjectID = ""
	if p.ID == "" {
		p.ID, p.Version = id(), 1
		_, err = tx.Model("pipeline").Insert(gdb.Map{"id": p.ID, "version": p.Version})
	} else {
		version, err := tx.Model("pipeline").Where("id", p.ID).Value("version")
		if err != nil {
			return p, err
		}
		if version.IsNil() {
			return p, fmt.Errorf("请先复制内置模板")
		}
		if p.Version != version.Int() {
			return p, fmt.Errorf("流水线版本已更新，请重新打开编辑器")
		}
		p.Version++
		if _, err := tx.Model("pipeline").Where("id", p.ID).Update(gdb.Map{"version": p.Version}); err != nil {
			return p, err
		}
	}
	if err != nil {
		return p, err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	if _, err = tx.Model("pipeline_version").Insert(gdb.Map{"id": p.ID, "version": p.Version, "definition": string(data)}); err != nil {
		return p, err
	}
	if projectID != "" {
		result, err := tx.Exec("INSERT INTO project_pipeline (pipeline_id, project_id) SELECT ?, id FROM project WHERE id = ?", p.ID, projectID)
		if err != nil {
			return p, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return p, err
		}
		if count == 0 {
			return p, fmt.Errorf("项目不存在")
		}
	}
	if err := tx.Commit(); err != nil {
		return p, err
	}
	p.ProjectID = projectID
	s.changed()
	return p, nil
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

func (s *Studio) Components() []Component { return append([]Component{}, components...) }

func (s *Studio) Preview(ctx context.Context, request RunRequest) (Plan, error) {
	return s.preview(ctx, request, newBuildVariables(time.Now()))
}

func (s *Studio) preview(ctx context.Context, request RunRequest, build buildVariables) (Plan, error) {
	plan := Plan{Params: make(map[string]string), Steps: []PlannedStep{}, Problems: []string{}}
	var err error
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
			request.ProjectID = source.ProjectID
			plan.WorkflowSourceID = source.ID
		}
		plan.Project, err = s.project(request.ProjectID)
		if err != nil {
			return plan, err
		}
		pipelineID := request.PipelineID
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
		plan.Pipeline.TagID = pipelineTagID(plan.Pipeline.TagID)
		tag, err := pipelineTag(s.db, plan.Pipeline.TagID)
		if err != nil {
			return plan, err
		}
		plan.Tag = &tag
		merge(plan.Params, plan.Pipeline.Params)
		merge(plan.Params, plan.Project.Params)
	}
	merge(plan.Params, request.Params)
	plan.Dir, err = workDir(plan.Project)
	if err != nil {
		return plan, err
	}
	var git gitVariables
	refreshGitWithDetails(ctx, &plan.Project, &git)
	if err := ctx.Err(); err != nil {
		return plan, err
	}
	short := plan.Project.Commit
	if len(short) > 8 {
		short = short[:8]
	}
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
		"runtime.artifactDir": s.artifactDir(plan.Project.ID, artifactExecutionID),
		"runtime.artifactId":  artifactExecutionID,
	}
	if plan.Tag != nil {
		values["project.tag"] = plan.Tag.Name + "(" + plan.Tag.Code + ")"
	}
	for key, value := range plan.Params {
		values["params."+key] = value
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
	var processSteps int
	pinnedSteps := make(map[string]int)
	for _, stage := range plan.Pipeline.Stages {
		for _, step := range stage.Steps {
			name := scriptTool(step.Component)
			if step.Component == processComponent {
				name = step.Command
			}
			if name != "" || step.Component == processComponent {
				processSteps++
				if step.ToolVersion != "" {
					pinnedSteps[name]++
				}
			}
			planned, err := s.planStep(plan, stage, step, values, projectTools, globalTools, toolLabels, versions)
			if err != nil {
				plan.Problems = append(plan.Problems, step.Name+" · "+err.Error())
			}
			plan.Steps = append(plan.Steps, planned)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(missingProjectVersions)) {
		if pinnedSteps[name] == 0 || pinnedSteps[name] != processSteps {
			plan.Problems = append(plan.Problems, "项目指定的工具 · "+missingProjectVersions[name].Error())
		}
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return plan, err
	}
	prefix := build.date + "." + build.uuid + "." + build.snowKey + "." + build.executionID + "."
	plan.Approval = fmt.Sprintf("%s%x", prefix, sha256.Sum256(append([]byte(prefix), data...)))
	return plan, nil
}

func (s *Studio) planStep(plan Plan, stage Stage, step Step, values, projectTools, globalTools, toolLabels map[string]string, versions map[string][]ToolVersion) (PlannedStep, error) {
	result := PlannedStep{Stage: stage.Name, Name: step.Name, Component: step.Component,
		Version: "1.0.0", Timeout: step.Timeout, Always: step.Always, Args: []string{}}
	resolve := func(input string) (string, error) {
		return expand(input, values, make(map[string]bool))
	}
	switch step.Component {
	case processComponent, jsScriptComponent, pythonScriptComponent, shellScriptComponent:
		name := scriptTool(step.Component)
		if name == "" {
			var err error
			name, err = resolve(step.Command)
			if err != nil {
				return result, err
			}
		} else if err := planScript(&result, plan.Dir, step, resolve); err != nil {
			return result, err
		}
		result.Path = name
		result.Tool = toolLabels[name]
		var pinnedPath string
		if step.ToolVersion != "" {
			item, err := availableToolVersion(versions[name], name, step.ToolVersion)
			if err != nil {
				return result, err
			}
			pinnedPath = item.Path
			projectTools = maps.Clone(projectTools)
			projectTools[name] = pinnedPath
		}
		path, err := resolveTool(name, plan.Dir, projectTools, globalTools)
		if err != nil {
			return result, err
		}
		result.Path = path
		result.ToolVersion = toolVersionAtPath(versions[name], path)
		for _, arg := range step.Args {
			value, err := resolve(arg)
			if err != nil {
				return result, err
			}
			result.Args = append(result.Args, value)
		}
		if step.Component == processComponent && plan.Pipeline.Builtin && plan.Pipeline.ID == "npm" && len(result.Args) == 1 && result.Args[0] == "ci" {
			if _, err := os.Stat(filepath.Join(plan.Dir, "package-lock.json")); os.IsNotExist(err) {
				if _, err := os.Stat(filepath.Join(plan.Dir, "npm-shrinkwrap.json")); os.IsNotExist(err) {
					result.Args = []string{"install"}
				}
			}
		}
		result.Env, err = toolEnvironment(name, pinnedPath, projectTools, globalTools, versions)
		if err != nil {
			return result, err
		}
		if step.Component == pythonScriptComponent {
			if result.Env == nil {
				result.Env = make(map[string]string)
			}
			result.Env["PYTHONIOENCODING"] = "utf-8"
		}
	case archiveComponent:
		pattern, err := resolve(step.Pattern)
		if err != nil {
			return result, err
		}
		patterns := archivePatterns(pattern)
		result.Pattern = strings.Join(patterns, "\n")
		if len(patterns) == 0 {
			return result, fmt.Errorf("缺少归档规则")
		}
		for _, rule := range patterns {
			if err := validatePattern(rule); err != nil {
				return result, fmt.Errorf("归档规则 %q · %w", rule, err)
			}
		}
	default:
		if err := s.planDelivery(&result, step, resolve, projectTools, globalTools, versions); err != nil {
			return result, err
		}
	}
	return result, nil
}

func merge(dst, src map[string]string) {
	for key, value := range src {
		dst[key] = value
	}
}

func expand(input string, values map[string]string, stack map[string]bool) (string, error) {
	var failure error
	result := variable.ReplaceAllStringFunc(input, func(token string) string {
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
		case key == "git.log" || key == "git.tag" || key == "runtime.artifactDir":
			return value
		default:
			stack[key] = true
			value, failure = expand(value, values, stack)
			delete(stack, key)
			return value
		}
		return token
	})
	return result, failure
}

package studio

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// component_test 是用于验证注册机制的最小组件，通过配置、预览详情和日志观察三个阶段的调用结果。
type component_test struct{}

// normalize 去除测试文本首尾的空白，供测试核对保存阶段确实调用了组件。
func (component_test) normalize(_ *Studio, step *Step) error {
	step.Settings = map[string]string{"text": strings.TrimSpace(step.Settings["text"])}
	return nil
}

// plan 展开测试文本中的项目变量，并把结果写到预览详情中。
func (component_test) plan(p componentPlan, step Step, result *PlannedStep) error {
	text, err := p.resolve(step.Settings["text"])
	result.Detail = text
	return err
}

// execute 将已确认的预览详情写到本次执行日志，供测试核对组件收到的参数。
func (component_test) execute(_ context.Context, input stepExecution) error {
	input.output.Note("%s", input.step.Detail)
	return nil
}

// TestDedicatedComponentHandlers 检查各脚本以及 Docker 的两种操作都通过自己的类型注册。
func TestDedicatedComponentHandlers(t *testing.T) {
	cases := []struct {
		id      string
		handler stepComponent
	}{
		{
			id:      jsScriptComponent,
			handler: componentJavascript{},
		},
		{
			id:      pythonScriptComponent,
			handler: componentPython{},
		},
		{
			id:      shellScriptComponent,
			handler: componentShell{},
		},
		{
			id:      dockerBuildComponent,
			handler: component_docker_build{},
		},
		{
			id:      dockerPushComponent,
			handler: component_docker_push{},
		},
	}
	for _, test := range cases {
		t.Run(test.id, func(t *testing.T) {
			entry, err := stepComponents.lookup(test.id)
			if err != nil {
				t.Fatal(err)
			}
			if reflect.TypeOf(entry.handler) != reflect.TypeOf(test.handler) {
				t.Fatalf("registered handler = %T, want %T", entry.handler, test.handler)
			}
		})
	}
}

// TestRegisteredComponentLifecycle 验证仅注册组件即可通过应用的正常入口完成保存、预览和执行。
func TestRegisteredComponentLifecycle(t *testing.T) {
	const componentID = "registered-test-step"
	entry := componentRegistration{
		definition: Component{
			ID:      componentID,
			Name:    "测试组件",
			Version: "2.0.0",
		},
		handler: component_test{},
		order:   1000,
	}
	// 测试临时注册组件并在结束后移除，保持后续测试读取的目录一致。
	stepComponents.register(entry)
	t.Cleanup(func() { delete(stepComponents, componentID) })

	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	expectedIDs := []string{
		processComponent, jsScriptComponent, pythonScriptComponent, groovyScriptComponent, shellScriptComponent, taskfileComponent, archiveComponent, fileComponent,
		uploadComponent, s3UploadComponent, sshComponent, notifyComponent, dockerBuildComponent, dockerPushComponent,
	}
	// 验证新增注册自动出现在目录中，且既有组件的显示顺序不变。
	catalog := s.Components()
	if !slices.Contains(catalog, entry.definition) {
		t.Fatalf("registration missing from component catalog: %+v", catalog)
	}
	previousIndex := -1
	for _, id := range expectedIDs {
		index := slices.IndexFunc(catalog, func(component Component) bool { return component.ID == id })
		if index <= previousIndex {
			t.Fatalf("component %q is missing or out of order: %+v", id, catalog)
		}
		previousIndex = index
	}

	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  t.TempDir(),
		Name:   "Registry fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 使用正常保存入口写入测试配置，验证规范化后的文本仍保留待展开的变量。
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "Registered component",
		Stages: []Stage{{
			Name: "Test",
			Steps: []Step{{
				Name:      "Registered step",
				Component: componentID,
				Settings:  map[string]string{"text": "  hello ${project.name}  "},
			}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if text := pipeline.Stages[0].Steps[0].Settings["text"]; text != "hello ${project.name}" {
		t.Fatalf("unexpected normalized settings: %q", text)
	}
	request := RunRequest{
		ProjectID:  project.ID,
		PipelineID: pipeline.ID,
	}
	plan, err := s.Preview(t.Context(), request)
	if err != nil || len(plan.Problems) != 0 || len(plan.Steps) != 1 {
		t.Fatalf("preview: %v, %v, %v", plan.Steps, plan.Problems, err)
	}
	const expandedText = "hello Registry fixture"
	if step := plan.Steps[0]; step.Version != entry.definition.Version || step.Detail != expandedText {
		t.Fatalf("unexpected planned step: %+v", step)
	}

	// 使用预览返回的确认串提交任务，再读取实际执行日志，核对确认后的文本传到了组件。
	request.Approval = plan.Approval
	run, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	log, err := s.ReadLog(run.ID, 0)
	if err != nil || !strings.Contains(log.Text, expandedText) {
		t.Fatalf("unexpected execution log: %q, %v", log.Text, err)
	}
}

package studio

import (
	"cmp"
	"context"
	"fmt"
	"slices"
)

// stepComponent 定义组件在保存、预览和执行三个阶段的行为。
// 组件实例在启动时注册，可能被多次并发调用。单次调用的数据通过参数传入。
type stepComponent interface {
	// normalize 在保存前校验组件专用配置，并将步骤字段整理为可持久化的形式。
	// 步骤名称和超时等公共字段已由流水线保存流程校验。
	normalize(*Studio, *Step) error
	// plan 在预览和提交确认时解析组件配置，补充工具路径、参数或预览详情等计划字段。
	// 阶段、名称、版本和超时等公共字段由调用方填入。
	plan(componentPlan, Step, *PlannedStep) error
	// execute 按已确认的计划运行步骤。耗时操作应响应传入上下文的取消和超时，并将执行错误交回调度器。
	execute(context.Context, stepExecution) error
}

// pinnableTool 由可固定工具版本的组件实现，供预览检查步骤是否用固定版本覆盖了项目的工具配置。
type pinnableTool interface {
	// toolName 返回用于检查固定版本的工具键。本地命令使用步骤中填写的命令，脚本使用组件绑定的解释器名称。
	toolName(Step) string
}

// componentPlan 保存本次预览共享的流水线、变量和工具链配置，供各步骤解析计划时使用。
type componentPlan struct {
	remote             bool
	remoteToolVersions map[string]string
	// studio 提供预览所需的数据访问，例如读取凭证元数据。
	studio *Studio
	// dir 是已解析的项目工作目录，用来定位可执行程序或解析相对路径。
	dir string
	// cleanupDir 是独立流水线 Post 可删除的本次执行专用目录。
	cleanupDir string
	// projectID 是本次预览所属的项目，用于限制对其他执行记录的访问。
	projectID string
	// pipeline 是本次预览采用的流水线定义，供组件识别特定的内置模板行为。
	pipeline Pipeline
	// values 保存项目、Git、构建和请求参数等可展开的变量。
	values map[string]string
	// projectTools 和 globalTools 分别保存项目工具路径和全局默认路径。
	projectTools, globalTools map[string]string
	// toolLabels 按工具标识提供用于显示的名称。
	toolLabels map[string]string
	// versions 按工具标识保存已登记版本及其路径和可用状态。
	versions map[string][]ToolVersion
}

// resolve 按本次预览的变量表展开字段内容。每次展开独立跟踪引用路径，遇到缺失变量或循环引用时返回错误。
func (p componentPlan) resolve(input string) (string, error) {
	return expand(input, p.values, make(map[string]bool))
}

// stepExecution 保存调用组件执行方法时所需的数据，包含已确认计划、执行记录和当前步骤日志。
type stepExecution struct {
	// studio 提供执行所需的凭证、制品和桌面通知能力。
	studio *Studio
	// plan 保存已确认的项目和工作目录等信息，供执行时查阅。
	plan Plan
	// run 是当前执行记录的快照，组件可读取其项目与执行 ID 等归属信息。
	run Execution
	// index 是当前步骤在计划中的零基索引，归档组件用它确定本步骤的制品目录。
	index int
	// step 包含本次执行已经解析并确认的组件参数。
	step PlannedStep
	// output 汇集步骤说明、标准输出和标准错误，供执行详情读取。
	output *logWriter
}

// componentRegistration 将编辑器元数据、组件实现及其调度能力绑定到同一个组件 ID。
type componentRegistration struct {
	// definition 提供编辑器目录中的名称、说明和版本，版本也会写入执行计划。
	definition Component
	// handler 实现组件的保存、预览和执行行为。
	handler stepComponent
	// order 控制编辑器中的显示顺序，数值相同时按组件 ID 排序。
	order int
	// reportsExitCode 表示调度器可记录该组件的本地或远程进程退出码。
	reportsExitCode bool
}

// componentRegistry 以组件 ID 为键保存注册项，供流水线按配置选择对应实现。
type componentRegistry map[string]componentRegistration

// stepComponents 是进程内共享的组件注册表。生产代码在包初始化时完成注册，运行期间只读取。
var stepComponents = make(componentRegistry)

// register 由各组件在包初始化时调用。组件 ID 同时用于编辑器和已保存的流水线，必须唯一。
// 缺少 ID、版本或组件实现，以及重复注册同一 ID，都会立即触发 panic。
func (r componentRegistry) register(entry componentRegistration) {
	id := entry.definition.ID
	if id == "" || entry.definition.Version == "" || entry.handler == nil {
		panic(fmt.Sprintf("组件注册不完整: %q", id))
	}
	if _, exists := r[id]; exists {
		panic(fmt.Sprintf("组件重复注册: %s", id))
	}
	r[id] = entry
}

// lookup 按组件 ID 获取注册信息。ID 未登记时返回可展示给用户的错误。
func (r componentRegistry) lookup(id string) (componentRegistration, error) {
	entry, exists := r[id]
	if !exists {
		return entry, fmt.Errorf("组件 %s 不可用", id)
	}
	return entry, nil
}

// Components 返回已注册组件的编辑器元数据。排序规则由注册项定义，与各文件的初始化顺序无关。
func (s *Studio) Components() []Component {
	// 先收集注册项再排序，使目录顺序独立于映射遍历顺序。最后返回编辑器可用的元数据副本。
	entries := make([]componentRegistration, 0, len(stepComponents))
	for _, entry := range stepComponents {
		entries = append(entries, entry)
	}
	slices.SortFunc(entries, func(a, b componentRegistration) int {
		if order := cmp.Compare(a.order, b.order); order != 0 {
			return order
		}
		return cmp.Compare(a.definition.ID, b.definition.ID)
	})
	definitions := make([]Component, 0, len(entries))
	for _, entry := range entries {
		definitions = append(definitions, entry.definition)
	}
	return definitions
}

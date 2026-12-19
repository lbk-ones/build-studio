package studio

const (
	Queued      = "QUEUED"
	Preparing   = "PREPARING"
	Running     = "RUNNING"
	Cancelling  = "CANCELLING"
	Succeeded   = "SUCCEEDED"
	Failed      = "FAILED"
	Cancelled   = "CANCELLED"
	TimedOut    = "TIMED_OUT"
	Interrupted = "INTERRUPTED"
	Skipped     = "SKIPPED"
)

// Project 保存已导入项目的本地位置、Git 状态和默认构建配置。
type Project struct {
	// ID 是项目的唯一标识，用于关联执行记录和制品。
	ID string `json:"id"`
	// Name 是项目在界面上的显示名称。
	Name string `json:"name"`
	// Kind 是根据项目文件识别或手动设置的构建类型，例如 go、maven 或 custom。
	Kind string `json:"kind"`
	// Source 是项目导入方式，local 表示本地目录，git 表示克隆远程仓库，pipeline 表示流水线项目。
	Source string `json:"source"`
	// Path 是项目根目录的绝对路径。流水线项目登记时留空，执行时分配目录。
	Path string `json:"path"`
	// WorkDir 是相对于项目根目录的构建工作目录，空值和 "." 都表示根目录。
	WorkDir string `json:"workDir"`
	// Remote 是最近一次读取并清理后的 Git origin 地址，未找到可用地址时为空。
	Remote string `json:"remote"`
	// Branch 是最近一次读取到的 Git 分支名，分离 HEAD 时为空。
	Branch string `json:"branch"`
	// Commit 是最近一次读取到的 Git HEAD 完整提交哈希。
	Commit string `json:"commit"`
	// Dirty 表示最近一次检查发现 Git 工作树或暂存区有未提交的变更，包括未跟踪的文件。
	Dirty bool `json:"dirty"`
	// Group 是项目在列表中的分组名称，空值表示未分组。
	Group string `json:"group"`
	// Favorite 表示项目是否已收藏。
	Favorite bool `json:"favorite"`
	// PipelineID 是发起普通构建时默认使用的流水线标识。
	PipelineID string `json:"pipelineId"`
	// WorkflowPipelineID 是成功构建后可由用户发起的关联工作流的流水线标识，空值表示未配置。
	WorkflowPipelineID string `json:"workflowPipelineId,omitempty"`
	// Params 按参数名保存项目级参数值，构建时覆盖流水线的同名默认值。
	Params map[string]string `json:"params"`
	// Tools 按工具标识保存本项目指定的可执行文件路径，优先于同一工具的项目版本设置。
	Tools map[string]string `json:"tools"`
	// ToolVersions 按工具标识保存本项目选定的已配置工具版本。
	ToolVersions map[string]string `json:"toolVersions"`
}

// ImportRequest 提供添加本地、Git 或流水线项目所需的输入。
type ImportRequest struct {
	// Source 指定导入方式，可取 local、git 或 pipeline。
	Source string `json:"source"`
	// Value 是目录路径、Git 仓库地址或已有流水线 ID。
	Value string `json:"value"`
	// Name 是可选的项目显示名称，留空时从目录名或仓库名推导。
	Name string `json:"name"`
	// CredentialID 是 HTTP 或 HTTPS 克隆时可选的已保存 Git 凭证标识，留空时交由 Git 默认认证机制处理。
	CredentialID string `json:"credentialId,omitempty"`
	// Pipeline 是随流水线项目一起创建的新流水线，与 Value 二选一。
	Pipeline *Pipeline `json:"pipeline,omitempty"`
}

// ProjectImportSource 是添加项目时可再次使用的本地目录、Git 地址或流水线。
type ProjectImportSource struct {
	Source string `json:"source"`
	Value  string `json:"value"`
	Name   string `json:"name,omitempty"`
}

// Component 描述流水线编辑器中可选的一种步骤组件。
type Component struct {
	// ID 是组件标识，流水线步骤使用它指定执行方式。
	ID string `json:"id"`
	// Name 是组件在界面上的显示名称。
	Name string `json:"name"`
	// Category 是组件在选择列表中的分类。
	Category string `json:"category"`
	// Description 说明组件的用途及配置要求。
	Description string `json:"description"`
	// Version 是组件自身的版本号。
	Version string `json:"version"`
}

// Step 是流水线中单个步骤的配置，执行前会按组件类型解析为 PlannedStep。
type Step struct {
	Local bool `json:"local,omitempty"`
	// Name 是步骤在编辑器、执行详情和日志中的显示名称。
	Name string `json:"name"`
	// Component 是执行该步骤的组件标识，例如本地命令、脚本或制品归档组件的标识。
	Component string `json:"component"`
	// Command 是本地命令步骤指定的工具标识或可执行程序路径。
	Command string `json:"command"`
	// ToolVersion 指定本地命令或脚本解释器的版本，留空时采用项目或全局的工具解析规则。
	ToolVersion string `json:"toolVersion,omitempty"`
	// CredentialID 是部署、上传或通知等组件使用的已保存凭证标识。
	CredentialID string `json:"credentialId,omitempty"`
	// Settings 保存组件专用配置，例如脚本来源、目标目录或镜像名称。
	Settings map[string]string `json:"settings,omitempty"`
	// Args 是按顺序传给本地命令或脚本的参数，各元素独立传递并可引用变量。
	Args []string `json:"args"`
	// Pattern 是制品归档使用的匹配规则，每行填写一个相对于工作目录的路径或 Glob 表达式。
	Pattern string `json:"pattern"`
	// Timeout 是步骤的独立超时，单位为秒，取值范围为 0 至 3600。为 0 时沿用整次执行的时限。
	Timeout int `json:"timeout"`
	// Always 表示前序步骤失败后仍可执行此步骤，整次执行取消或超时后会跳过。
	Always bool `json:"always"`
	// WorkDir 为空时沿用前一步的目录，否则是相对于当前项目工作目录的路径。
	WorkDir string `json:"workDir,omitempty"`
	// Post 是在主流程结束后执行的单个组件。
	Post *Step `json:"post,omitempty"`
}

// Stage 将流水线中的一组步骤按执行顺序组织起来。
type Stage struct {
	// Name 是阶段在界面和日志中的显示名称。
	Name string `json:"name"`
	// Steps 保存该阶段内按列表顺序执行的步骤。
	Steps []Step `json:"steps"`
}

// Pipeline 描述某个版本的流水线，包含默认参数和按顺序执行的阶段。
type Pipeline struct {
	// ID 是流水线的稳定标识，同一条流水线的各版本共用此标识。
	ID string `json:"id"`
	// Name 是流水线在界面和执行记录中的显示名称。
	Name string `json:"name"`
	// Description 是流水线用途及适用场景的说明。
	Description string `json:"description"`
	// Version 是流水线的修订号，自定义流水线从 1 开始，每次成功保存后递增。
	Version int `json:"version"`
	// Builtin 表示这是应用自带的模板，用户可复制后编辑。
	Builtin bool `json:"builtin"`
	// TagID 是关联的流水线标签标识，空值按默认标签处理。
	TagID string `json:"tagId,omitempty"`
	// ProjectID 是列表查询返回的来源项目标识，从项目派生的流水线建立此关联。
	ProjectID string `json:"projectId,omitempty"`
	// Worker 保存流水线的默认执行节点配置。
	Worker *WorkerSelection `json:"worker,omitempty"`
	// Params 按参数名保存流水线默认值，可由项目配置及单次执行请求覆盖。
	Params map[string]string `json:"params"`
	// ParamComments 按参数名保存供编辑器展示的参数说明。
	ParamComments map[string]string `json:"paramComments,omitempty"`
	// RequiredParams 保存预览时必须解析为非空值的参数名。
	RequiredParams []string `json:"requiredParams,omitempty"`
	// Stages 保存流水线的有序阶段，预览时按此顺序展开各阶段的步骤。
	Stages []Stage `json:"stages"`
}

// PipelineTag 是流水线分类标签，其名称和代码会随执行与制品记录一起保存。
type PipelineTag struct {
	// ID 是流水线配置引用此标签时使用的唯一标识。
	ID string `json:"id"`
	// Name 是标签在界面上的显示名称。
	Name string `json:"name"`
	// Code 是标签的简短代码，可通过 project.tag 变量与标签名称一起引用。
	Code string `json:"code"`
}

// GlobalVariable 是可在任意流水线中以 ${vars.<name>} 引用的变量。
type GlobalVariable struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Value     string `json:"value"`
	ValueType string `json:"valueType"`
	Builtin   bool   `json:"builtin"`
}

// Tool 汇总一种工具的目录信息、当前解析结果及版本配置。
type Tool struct {
	// Name 是解析命令及保存工具配置时使用的标识，例如 go 或 java。
	Name string `json:"name"`
	// Label 是工具在界面上的显示名称。
	Label string `json:"label"`
	// Path 是按全局路径配置或系统环境解析出的可执行文件路径，找不到时为空。
	Path string `json:"path"`
	// Configured 是已保存的全局默认路径，未设置全局默认路径时为空。
	Configured string `json:"configured"`
	// Version 是检测命令输出的首行文本，由工具探测操作填充。
	Version    string `json:"version"`
	CheckError string `json:"checkError,omitempty"`
	// VersionArg 是运行版本检测命令时传入的参数，仅供后端使用。
	VersionArg []string `json:"-"`
	// DefaultVersion 是全局默认路径匹配到的已记录版本，匹配不到时为空。
	DefaultVersion string `json:"defaultVersion"`
	// Presets 是应用为该工具提供的一键安装版本列表。
	Presets []string `json:"presets"`
	// Versions 是已登记的工具版本，包含应用安装的版本和用户手动登记的版本。
	Versions []ToolVersion `json:"versions"`
}

// ToolVersion 表示某个工具版本的安装位置、来源和当前可用状态。
type ToolVersion struct {
	// Version 是用户或安装器登记的版本标识。
	Version string `json:"version"`
	// Path 是该版本对应的可执行文件路径。
	Path string `json:"path"`
	// Managed 表示该版本由应用安装和管理。
	Managed bool `json:"managed"`
	// Available 表示检查时该版本登记的可执行文件路径有效。
	Available       bool   `json:"available"`
	DetectedVersion string `json:"detectedVersion,omitempty"`
	CheckError      string `json:"checkError,omitempty"`
}

// ToolDefinition 定义用户添加的自定义工具及其版本检测方式。
type ToolDefinition struct {
	// Name 是工具在命令和配置中使用的唯一标识，保存时转换为小写。
	Name string `json:"name"`
	// Label 是工具在界面上的显示名称。
	Label string `json:"label"`
	// Path 是添加工具时提供的可执行文件路径，校验后保存为该工具的全局默认路径。
	Path string `json:"path"`
	// VersionArgs 是检测版本时传给工具的参数，留空时使用 --version。
	VersionArgs []string `json:"versionArgs"`
}

// RunRequest 用于预览或启动项目构建、独立流水线、历史重跑及关联工作流。
type RunRequest struct {
	Worker *WorkerSelection `json:"worker,omitempty"`
	// ProjectID 是项目构建的目标项目标识，独立流水线留空，关联工作流从来源执行中确定项目。
	ProjectID string `json:"projectId"`
	// PipelineID 是所选流水线标识，项目构建留空时使用项目默认流水线。
	PipelineID string `json:"pipelineId"`
	// RerunID 是重跑所引用的历史执行标识，用于读取当时的项目、流水线和参数快照。
	RerunID string `json:"rerunId"`
	// WorkflowSourceID 是触发关联工作流的成功构建标识，与 RerunID 互斥。
	WorkflowSourceID string `json:"workflowSourceId,omitempty"`
	// Params 是本次请求指定的参数值，覆盖合并后的同名参数。
	Params map[string]string `json:"params"`
	// Approval 是预览返回的确认令牌，启动执行时用于校验配置与预览一致。
	Approval string `json:"approval"`
}

// PlannedStep 是步骤经过变量展开、工具定位和组件校验后的执行配置。
type PlannedStep struct {
	Local bool `json:"local,omitempty"`
	// Stage 是此步骤所属阶段的显示名称。
	Stage string `json:"stage"`
	// Name 是步骤在预览、执行详情和日志中的显示名称。
	Name string `json:"name"`
	// Component 是执行器用于选择步骤处理逻辑的组件标识。
	Component string `json:"component"`
	// Version 是计划中记录的组件版本号。
	Version string `json:"version"`
	// Tool 是步骤使用的已知工具的显示名称，未能识别时为空。
	Tool string `json:"tool,omitempty"`
	// ToolVersion 是解析出的可执行文件路径对应的已登记版本，匹配不到时为空。
	ToolVersion string `json:"toolVersion,omitempty"`
	// CredentialID 是执行步骤时用来读取已保存凭证的标识。
	CredentialID string `json:"credentialId,omitempty"`
	// CredentialName 是预览中显示的凭证名称。
	CredentialName string `json:"credentialName,omitempty"`
	// CredentialRevision 是预览时的凭证修订标识，用于检测预览后发生的凭证更新。
	CredentialRevision string `json:"credentialRevision,omitempty"`
	// Detail 是组件生成的预览说明，例如上传目标、远程命令或镜像名称。
	Detail string `json:"detail,omitempty"`
	// Settings 保存组件执行所需的配置，其中支持变量的字段会在预览时展开。
	Settings map[string]string `json:"settings,omitempty"`
	// Path 是需要启动本地进程的步骤所使用的可执行文件路径。
	Path string `json:"path"`
	// Args 是执行时传给本地进程的参数，包含解析后的用户参数和组件补充的参数。
	Args []string `json:"args"`
	// Pattern 是展开变量并规范化后的制品归档匹配规则，每行一条。
	Pattern string `json:"pattern"`
	// Timeout 是步骤独立超时的秒数，0 表示沿用整次执行的时限。
	Timeout int `json:"timeout"`
	// Always 表示整次执行仍有效时，即使前序步骤失败也可以执行此步骤。
	Always bool `json:"always"`
	// Env 保存启动本地进程时需要额外设置的环境变量，例如工具链路径。
	Env     map[string]string `json:"env"`
	WorkDir string            `json:"workDir,omitempty"`
	// PostFor 是所属主步骤在计划中的位置（从 1 开始）。普通步骤为 0。
	PostFor int `json:"postFor,omitempty"`
}

// Plan 保存一次执行的预览结果，也作为实际执行及后续重跑的配置快照。
type Plan struct {
	Worker    WorkerSelection `json:"worker"`
	AgentID   string          `json:"agentId,omitempty"`
	AgentName string          `json:"agentName,omitempty"`
	// Project 是项目和 Git 状态快照，独立流水线使用临时的执行配置。
	Project Project `json:"project"`
	// Pipeline 是预览时采用的特定版本流水线定义。
	Pipeline Pipeline `json:"pipeline"`
	// Tag 是预览时读取的流水线标签快照，缺少标签快照时为空。
	Tag *PipelineTag `json:"tag,omitempty"`
	// WorkflowSourceID 是关联工作流所引用的成功构建标识，也用于定位来源制品。
	WorkflowSourceID string `json:"workflowSourceId,omitempty"`
	// Params 保存合并后的参数值，步骤中的变量引用以此为基础进行展开。
	Params map[string]string `json:"params"`
	// Dir 是解析后的绝对工作目录，本地命令在此运行，脚本和归档规则中的相对路径从此处解析。
	Dir string `json:"dir"`
	// Steps 是按阶段顺序展平的步骤执行配置。
	Steps []PlannedStep `json:"steps"`
	// Problems 保存预览发现的配置问题，有问题时不能启动执行。
	Problems []string `json:"problems"`
	// Approval 是由执行变量和预览快照生成的确认令牌，启动时重新计算并校验。
	Approval string `json:"approval"`
}

// StepResult 记录一次执行中单个步骤的状态、时间和进程退出结果。
type StepResult struct {
	Local bool `json:"local,omitempty"`
	// Stage 是该步骤所属阶段的名称快照。
	Stage string `json:"stage"`
	// Name 是该步骤的名称快照。
	Name string `json:"name"`
	// Status 是当前步骤状态，例如排队、运行中、成功、失败或已跳过。
	Status string `json:"status"`
	// StartedAt 是步骤开始时间，采用 UTC 时间字符串，尚未开始时为空。
	StartedAt string `json:"startedAt"`
	// FinishedAt 是步骤结束时间，采用 UTC 时间字符串，未结束或被跳过时为空。
	FinishedAt string `json:"finishedAt"`
	// ExitCode 是可获取的本地进程或远程命令退出码，未产生退出码时为 nil。
	ExitCode *int `json:"exitCode"`
}

// Execution 是一次流水线运行的持久化记录，包含状态、时间和各步骤的结果。
type Execution struct {
	Phase        string `json:"phase,omitempty"`
	SourceBytes  int64  `json:"sourceBytes,omitempty"`
	SourceTotal  int64  `json:"sourceTotal,omitempty"`
	SourceCommit string `json:"sourceCommit,omitempty"`
	AgentID      string `json:"agentId,omitempty"`
	AgentName    string `json:"agentName,omitempty"`
	// ID 是执行的唯一标识，用于关联配置快照、日志及制品。
	ID string `json:"id"`
	// Number 是同一项目内递增的执行序号。
	Number int `json:"number"`
	// ProjectID 标识所属项目，独立执行使用流水线专用的标识。
	ProjectID string `json:"projectId"`
	// ProjectName 是项目显示名称，独立执行时使用流水线名称。
	ProjectName string `json:"projectName"`
	// StandaloneDir 是独立执行自动生成的绝对工作目录。
	StandaloneDir string `json:"standaloneDir,omitempty"`
	// Pipeline 是启动执行时保存的流水线显示名称。
	Pipeline string `json:"pipeline"`
	// WorkflowSourceID 是关联工作流所引用的来源构建标识，普通构建时为空。
	WorkflowSourceID string `json:"workflowSourceId,omitempty"`
	// Tag 是执行采用的流水线标签快照。
	Tag *PipelineTag `json:"tag,omitempty"`
	// Version 是本次执行使用的流水线修订号。
	Version int `json:"version"`
	// Status 是整次执行的当前状态，例如排队、准备中、运行中、成功或失败。
	Status string `json:"status"`
	// CreatedAt 是执行记录创建并进入队列的时间，采用 UTC 时间字符串。
	CreatedAt string `json:"createdAt"`
	// StartedAt 是执行离开队列并进入准备阶段的时间，采用 UTC 时间字符串，未开始时为空。
	StartedAt string `json:"startedAt"`
	// FinishedAt 是执行结束的时间，采用 UTC 时间字符串，未结束时为空。
	FinishedAt string `json:"finishedAt"`
	// Error 是执行记录中的错误原因，没有错误信息时为空。
	Error string `json:"error"`
	// Steps 按计划中的顺序保存各步骤的执行结果。
	Steps []StepResult `json:"steps"`
}

// ExecutionPage 保存当前页、匹配记录总数和按创建时间倒序排列的执行记录。
type ExecutionPage struct {
	Page          int            `json:"page"`
	Total         int            `json:"total"`
	Items         []Execution    `json:"items"`
	ProjectCounts map[string]int `json:"projectCounts"`
}

// Artifact 是一个已归档文件的记录，保存其来源、位置及用于校验的摘要。
type Artifact struct {
	// ID 是单个制品的唯一标识。
	ID string `json:"id"`
	// ExecutionID 是产生该制品的执行标识。
	ExecutionID string `json:"executionId"`
	// ProjectName 是来源执行记录中的项目显示名称。
	ProjectName string `json:"projectName"`
	// Tag 是来源执行记录中的流水线标签快照。
	Tag *PipelineTag `json:"tag,omitempty"`
	// Name 是制品的基本文件名，有扩展名时一并保留。
	Name string `json:"name"`
	// Path 是制品在应用托管归档目录中的绝对路径。
	Path string `json:"path"`
	// RelativePath 是分组查询时计算的相对路径，以该次执行的制品目录为根，使用 / 分隔。
	RelativePath string `json:"relativePath,omitempty"`
	// Commit 是归档计划中项目的 Git 提交哈希，无可用 Git 提交时为空。
	Commit string `json:"commit"`
	// Size 是归档文件的字节数。
	Size int64 `json:"size"`
	// SHA256 是制品内容的十六进制 SHA-256 摘要。
	SHA256 string `json:"sha256"`
	// CreatedAt 是该文件归档记录的创建时间，采用 UTC 时间字符串。
	CreatedAt string `json:"createdAt"`
}

// ArtifactGroup 将同一次执行产生的制品汇总在一起，供界面按执行记录浏览。
type ArtifactGroup struct {
	AgentName string `json:"agentName,omitempty"`
	// ExecutionID 是此组制品共同关联的执行标识。
	ExecutionID string `json:"executionId"`
	// ProjectID 是执行记录所属项目的标识。
	ProjectID string `json:"projectId"`
	// ProjectName 是来源项目的显示名称快照。
	ProjectName string `json:"projectName"`
	// Number 是来源执行在所属项目中的执行序号。
	Number int `json:"number"`
	// Pipeline 是来源执行所用流水线的显示名称快照。
	Pipeline string `json:"pipeline"`
	// Tag 是来源执行所用流水线的标签快照。
	Tag *PipelineTag `json:"tag,omitempty"`
	// Size 是组内所有制品的总字节数。
	Size int64 `json:"size"`
	// CreatedAt 是组内最新制品的归档时间，采用 UTC 时间字符串。
	CreatedAt string `json:"createdAt"`
	// Items 是该次执行的制品文件列表。
	Items []Artifact `json:"items"`
}

// Day 汇总按本地日历日期划分的每日执行趋势，按执行创建时间归入对应日期。
type Day struct {
	// Date 是统计日期，格式为 YYYY-MM-DD。
	Date string `json:"date"`
	// Succeeded 是该日创建且当前状态为成功的执行次数。
	Succeeded int `json:"succeeded"`
	// Failed 是该日创建且当前状态为失败或超时的执行次数。
	Failed int `json:"failed"`
}

// Overview 汇总首页所需的项目列表、近期执行、趋势和制品统计。
type Overview struct {
	// Projects 是已导入的项目列表。
	Projects []Project `json:"projects"`
	// Recent 是按创建时间从新到旧排列的最近执行记录，最多六条。
	Recent []Execution `json:"recent"`
	// Trend 是含当天在内的最近七个本地日历日的执行统计，按日期从旧到新排列。
	Trend []Day `json:"trend"`
	// Running 是状态为准备中、运行中或正在取消的执行数。
	Running int `json:"running"`
	// Queued 是正在排队等待执行的任务数。
	Queued int `json:"queued"`
	// ArtifactBytes 是所有已登记制品的总字节数。
	ArtifactBytes int64 `json:"artifactBytes"`
	// ArtifactCount 是已登记的制品文件数。
	ArtifactCount int `json:"artifactCount"`
}

// LogPage 是按字节偏移量读取的一段执行日志，可用于分页加载和持续追踪输出。
type LogPage struct {
	// Text 是本页解码为 UTF-8 的日志文本。
	Text string `json:"text"`
	// Offset 是读取完本页后下一次应使用的字节偏移量。
	Offset int64 `json:"offset"`
	// Size 是读取本页时日志文件的总字节数，执行过程中可能继续增长。
	Size int64 `json:"size"`
}

func Active(status string) bool {
	switch status {
	case Queued, Preparing, Running, Cancelling:
		return true
	default:
		return false
	}
}

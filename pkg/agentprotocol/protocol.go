// Package agentprotocol 定义 Build Studio 控制端与远程 Agent 共用的消息和校验规则。
package agentprotocol

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Version 是任务快照和会话协商使用的协议版本。
const Version = 1
const Protocol = "buildstudio.agent.v1"
const WebSocketPath = "/agent/v1/ws"
const TransfersPath = "/agent/v1/transfers"

// FrameLimit 限制单条 WebSocket 消息大小，大文件通过 HTTP 传输。
const FrameLimit = 4 << 20

// WebSocket 消息类型。Agent 发起握手，控制端下发命令，Agent 回报状态和结果。
const (
	Hello              = "agent.hello"
	Welcome            = "agent.welcome"
	Heartbeat          = "agent.heartbeat"
	Ping               = "agent.ping"
	Pong               = "agent.pong"
	ShellRun           = "shell.run"
	ShellCancel        = "shell.cancel"
	ShellUpdate        = "shell.update"
	Resume             = "agent.resume"
	ResumeResult       = "agent.resume.result"
	AgentError         = "agent.error"
	CapabilitiesReport = "agent.capabilities.report"
	TaskAssign         = "task.assign"
	TaskCancel         = "task.cancel"
	TaskQuery          = "task.query"
	TaskQueryResult    = "task.query.result"
	TaskState          = "task.state"
	TaskProgress       = "task.progress"
	TaskLogBatch       = "task.log.batch"
	TaskResult         = "task.result"
	CommandAck         = "command.ack"
	CommandResult      = "command.result"
	EventAck           = "event.ack"
	ToolInspect        = "toolchain.inspect"
	ToolInstall        = "toolchain.install"
	ToolRemove         = "toolchain.remove"
	ToolUpdate         = "toolchain.update"
	ToolReport         = "toolchain.report"
	ToolResult         = "toolchain.result"
	ToolProgress       = "toolchain.progress"
	TransferPrepare    = "transfer.prepare"
	TransferProgress   = "transfer.progress"
	TransferComplete   = "transfer.complete"
	TransferFailed     = "transfer.failed"
)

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

// Terminal 判断 state 是否为任务终态。SKIPPED 是步骤状态。
func Terminal(state string) bool {
	switch state {
	case Succeeded, Failed, Cancelled, TimedOut, Interrupted:
		return true
	}
	return false
}

// Envelope 封装 WebSocket 消息的协议标识、关联 ID 和 JSON 对象载荷。
type Envelope struct {
	Protocol string `json:"protocol"`
	// MessageID 每条消息独立生成的 ID。
	MessageID string `json:"messageId"`
	// CorrelationID 关联同一请求与回包，例如命令确认沿用命令 ID。
	CorrelationID string `json:"correlationId"`
	Type          string `json:"type"`
	// Timestamp 消息或事件生成的 UTC 时间。
	Timestamp time.Time `json:"timestamp"`
	// Payload 按 Type 解码的 JSON 对象。
	Payload json.RawMessage `json:"payload"`
}

// ID 生成 16 字节随机标识，并编码为 32 位小写十六进制字符串。
func ID() string {
	var data [16]byte
	_, _ = rand.Read(data[:])
	return hex.EncodeToString(data[:])
}

var idPattern = regexp.MustCompile("^[a-f0-9]{32}$")
var shaPattern = regexp.MustCompile("^[a-f0-9]{64}$")
var labelPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$")

// ValidID 检查 value 是否符合协议的节点、任务或命令 ID 格式。
func ValidID(value string) bool { return idPattern.MatchString(value) }

// ValidSHA 检查 value 是否为不带前缀的 64 位小写十六进制 SHA-256 值。
func ValidSHA(value string) bool { return shaPattern.MatchString(value) }

var toolVersionPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.+\\-]{0,79}$")

// ValidToolVersion 检查 value 是否为可用于定位托管工具的版本标识。
func ValidToolVersion(value string) bool { return toolVersionPattern.MatchString(value) }

// ValidLabel 检查 value 是否可以作为工具名、标签或授权目录别名。
func ValidLabel(value string) bool {
	return labelPattern.MatchString(value) && value != "." && value != ".."
}

// Message 把 payload 编码为对象载荷，并构造 kind 类型的消息。correlation 为空时生成新的关联 ID。
func Message(kind, correlation string, payload any) (Envelope, error) {
	if correlation == "" {
		correlation = ID()
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{Protocol, ID(), correlation, kind, time.Now().UTC(), data}, nil
}

// Validate 校验协议必填字段和版本。具体载荷的字段由接收方按消息类型检查。
func (e Envelope) Validate() error {
	_, offset := e.Timestamp.Zone()
	if e.Protocol != Protocol || !ValidID(e.MessageID) || e.CorrelationID == "" ||
		e.Type == "" || e.Timestamp.IsZero() || offset != 0 || len(e.Payload) == 0 || e.Payload[0] != '{' {
		return fmt.Errorf("invalid agent envelope")
	}
	return nil
}

// Decode 将消息 e 的载荷解码为调用方指定的类型 T。
func Decode[T any](e Envelope) (T, error) {
	var payload T
	err := json.Unmarshal(e.Payload, &payload)
	return payload, err
}

// Platform 描述 Agent 所在系统与 CPU 架构。
type Platform struct {
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname,omitempty"`
}

// Handshake 由 Agent 发送，声明认证节点 ID、支持的协议版本及待同步任务。
type Handshake struct {
	// AgentID 当前控制端用 Basic 凭据认证的节点 ID。
	AgentID            string            `json:"agentId"`
	AgentVersion       string            `json:"agentVersion"`
	ProtocolVersions   []int             `json:"protocolVersions"`
	Platform           Platform          `json:"platform"`
	ActiveTasks        []Status          `json:"activeTasks"`
	LastEventSequences map[string]uint64 `json:"lastEventSequences"`
}

// SessionInfo 由控制端返回，协商当前会话的协议、心跳和可选能力。
type SessionInfo struct {
	SessionID       string `json:"sessionId"`
	ProtocolVersion int    `json:"protocolVersion"`
	// HeartbeatInterval 应用心跳间隔，单位为秒。
	HeartbeatInterval int       `json:"heartbeatInterval"`
	ServerTime        time.Time `json:"serverTime"`
	MaxConcurrency    int       `json:"maxConcurrency"`
	// RetryWhenBusy 允许 Agent 在并发满时返回 busy，控制端稍后重试。
	RetryWhenBusy bool `json:"retryWhenBusy,omitempty"`
	ToolProgress  bool `json:"toolProgress,omitempty"`
}

// Resources 记录 Agent 的资源快照。内存与磁盘使用字节，CPUUsage 为百分比。
type Resources struct {
	CPUCount        int     `json:"cpuCount"`
	CPUUsage        float64 `json:"cpuUsage"`
	MemoryTotal     uint64  `json:"memoryTotal"`
	MemoryAvailable uint64  `json:"memoryAvailable"`
	DiskAvailable   uint64  `json:"diskAvailable"`
	DiskTotal       uint64  `json:"diskTotal,omitempty"`
}

// Health 随心跳上报资源和当前控制端的执行情况。
type Health struct {
	Resources      Resources    `json:"resources"`
	Host           *HostMetrics `json:"host,omitempty"`
	RunningTasks   int          `json:"runningTasks"`
	MaxConcurrency int          `json:"maxConcurrency"`
}

// ToolRef 标识一个工具及其可选的托管版本。
type ToolRef struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// Capabilities 描述 Agent 可用的执行器、工具和授权目录。
type Capabilities struct {
	Database              *DatabasePolicy `json:"database,omitempty"`
	Shell                 *ShellPolicy    `json:"shell,omitempty"`
	Platform              Platform        `json:"platform"`
	Resources             Resources       `json:"resources"`
	Toolchains            []ToolRef       `json:"toolchains"`
	ToolPresets           bool            `json:"toolPresets,omitempty"`
	Executors             []string        `json:"executors"`
	Plugins               []ToolRef       `json:"plugins"`
	AuthorizedDirectories []string        `json:"authorizedDirectories"`
	MaxConcurrency        int             `json:"maxConcurrency"`
}

// ShellPolicy 只公开命令别名，程序路径和参数由节点保管。
type ShellPolicy struct {
	Enabled bool `json:"enabled"`
	// Native 是节点根据当前模式计算的协议能力，用于识别不支持原生终端的旧节点。
	Native           bool     `json:"native,omitempty"`
	AllowlistEnabled *bool    `json:"allowlistEnabled,omitempty"`
	Commands         []string `json:"commands"`
}

const ShellOutputLimit = 4 << 20

type ShellRequest struct {
	Name string `json:"name"`
}

// ShellEvent 的输出和终态按连接内顺序传递，不落入构建日志和重发队列。
type ShellEvent struct {
	State    string `json:"state"`
	Data     string `json:"data,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Error    string `json:"error,omitempty"`
}

// Requirements 定义任务要求的系统、架构和最低可用资源，空值表示没有要求。
type Requirements struct {
	OS        string `json:"os,omitempty"`
	Arch      string `json:"arch,omitempty"`
	MinMemory uint64 `json:"minMemory,omitempty"`
	MinDisk   uint64 `json:"minDisk,omitempty"`
}

const (
	SourceBundle        = "source_bundle"
	GitCommit           = "git_commit"
	GitBranch           = "git_branch"
	AuthorizedDirectory = "authorized_directory"
	EmptyWorkspace      = "empty"
	CommitVariable      = "__BUILDSTUDIO_GIT_COMMIT__"
	ShortCommitVariable = "__BUILDSTUDIO_GIT_SHORT_COMMIT__"
	WorkspaceVariable   = "__BUILDSTUDIO_WORKSPACE__"
	ArtifactVariable    = "__BUILDSTUDIO_ARTIFACT_DIR__"
)

// Workspace 描述如何在 Agent 上准备任务工作区。
type Workspace struct {
	Branch     string    `json:"branch,omitempty"`
	Mode       string    `json:"mode"`
	Path       string    `json:"path,omitempty"`
	Repository string    `json:"repository,omitempty"`
	Commit     string    `json:"commit,omitempty"`
	Bundle     *Transfer `json:"bundle,omitempty"`
}

// Step 描述一条进程步骤或归档步骤。
type Step struct {
	ID               string            `json:"stepId"`
	Type             string            `json:"type"`
	Name             string            `json:"name"`
	Executable       string            `json:"executable,omitempty"`
	Arguments        []string          `json:"arguments,omitempty"`
	WorkingDirectory string            `json:"workingDirectory,omitempty"`
	Environment      map[string]string `json:"environment,omitempty"`
	ToolVersion      string            `json:"toolVersion,omitempty"`
	ScriptMode       string            `json:"scriptMode,omitempty"`
	Script           string            `json:"script,omitempty"`
	ScriptFile       string            `json:"scriptFile,omitempty"`
	ArtifactPatterns []string          `json:"artifactPatterns,omitempty"`
	TimeoutSeconds   int               `json:"timeoutSeconds,omitempty"`
	// Always 允许步骤在前序失败后继续执行。
	Always bool `json:"always,omitempty"`
	// PostFor 所对应主步骤从 1 开始的位置，普通步骤为 0。
	PostFor int `json:"postFor,omitempty"`
}

// WithCommit resolves the fetched revision without modifying the approved template.
func (s Step) WithCommit(commit string) Step {
	replace := strings.NewReplacer(CommitVariable, commit, ShortCommitVariable, commit[:min(8, len(commit))]).Replace
	s.Arguments = slices.Clone(s.Arguments)
	for i, arg := range s.Arguments {
		s.Arguments[i] = replace(arg)
	}
	s.Environment = maps.Clone(s.Environment)
	for k, v := range s.Environment {
		s.Environment[k] = replace(v)
	}
	s.ArtifactPatterns = slices.Clone(s.ArtifactPatterns)
	for i, pattern := range s.ArtifactPatterns {
		s.ArtifactPatterns[i] = replace(pattern)
	}
	s.Script, s.ScriptFile = replace(s.Script), replace(s.ScriptFile)
	s.WorkingDirectory = replace(s.WorkingDirectory)
	return s
}

// TaskRef 以任务 ID 和尝试次数唯一标识同一控制端的一次任务执行。
type TaskRef struct {
	TaskID string `json:"taskId"`
	// Attempt 从 1 开始的尝试编号。
	Attempt int `json:"attempt"`
}

// Valid 检查任务 ID 格式和尝试编号。
func (r TaskRef) Valid() bool { return ValidID(r.TaskID) && r.Attempt > 0 }

// Key 返回可用于日志与重连游标的任务尝试键。
func (r TaskRef) Key() string { return fmt.Sprintf("%s.%d", r.TaskID, r.Attempt) }

// ArtifactRules 保存任务级的制品匹配规则。
type ArtifactRules struct {
	Include []string `json:"include,omitempty"`
}

// TaskSpec 保存控制端确认后下发的任务快照，供 Agent 校验与执行。
type TaskSpec struct {
	TaskRef
	CommandID   string `json:"commandId"`
	ExecutionID string `json:"executionId"`
	SpecVersion int    `json:"specVersion"`
	// SpecHash 执行快照的 SHA-256 摘要，包含算法前缀。
	SpecHash       string        `json:"specHash"`
	Requirements   Requirements  `json:"requirements"`
	Workspace      Workspace     `json:"workspace"`
	Toolchains     []ToolRef     `json:"toolchains"`
	Steps          []Step        `json:"steps"`
	Artifacts      ArtifactRules `json:"artifacts"`
	TimeoutSeconds int           `json:"timeoutSeconds"`
}

// Hash 计算任务快照摘要，供 Agent 验证内容及识别重复下发。
func (s TaskSpec) Hash() (string, error) {
	// 排除摘要自身和命令 ID，使同一快照的重复下发具有相同摘要。
	s.SpecHash = ""
	s.CommandID = ""
	data, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data)), nil
}

// Validate 在接收任务前核验身份、快照摘要、超时和每一步的基本配置。
func (s TaskSpec) Validate() error {
	if s.Workspace.Mode == GitBranch && !ValidGitBranch(s.Workspace.Branch) {
		return fmt.Errorf("invalid Git branch")
	}
	hash, err := s.Hash()
	if err != nil || !s.TaskRef.Valid() || !ValidID(s.ExecutionID) || !ValidID(s.CommandID) ||
		s.SpecVersion != Version || hash != s.SpecHash || s.TimeoutSeconds < 1 || s.TimeoutSeconds > 86400 {
		return fmt.Errorf("invalid task specification or hash")
	}
	// PostFor 只能引用前面的步骤。按类型检查各执行器所需的输入。
	for i, step := range s.Steps {
		if step.ID == "" || step.PostFor < 0 || step.PostFor > i || step.TimeoutSeconds < 0 || step.TimeoutSeconds > 86400 {
			return fmt.Errorf("invalid task step %d", i+1)
		}
		switch step.Type {
		case "process":
			if step.Executable == "" {
				return fmt.Errorf("missing executable for step %s", step.ID)
			}
		case "archive":
			if len(step.ArtifactPatterns) == 0 {
				return fmt.Errorf("missing artifact rules for step %s", step.ID)
			}
		default:
			return fmt.Errorf("unsupported step type %q", step.Type)
		}
	}
	return nil
}

// ValidGitBranch accepts short branch names only. The Agent fetches an explicit refs/heads/ ref.
func ValidGitBranch(name string) bool {
	if name == "" || name == "@" || name == "HEAD" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "refs/") ||
		strings.ContainsAny(name, "~^:?*[\\") || strings.Contains(name, "..") || strings.Contains(name, "@{") || strings.HasSuffix(name, ".") {
		return false
	}
	for _, c := range name {
		if c <= ' ' || c == 127 {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// TaskCommand 标识取消、查询等控制命令及其目标任务。
type TaskCommand struct {
	TaskRef
	CommandID string `json:"commandId"`
}

// Ack 回报命令接收结果或执行结果。
type Ack struct {
	CommandID string `json:"commandId"`
	Status    string `json:"status"`
	Message   string `json:"message"`
}

// Status 保存任务当前状态与 Agent 已生成的最新事件序号。
type Status struct {
	TaskRef
	State        string `json:"state"`
	LastEventSeq uint64 `json:"lastEventSeq"`
}

// ResumeRequest 在重连后上报仍运行或仍有待确认事件的任务。
type ResumeRequest struct {
	ActiveTasks []Status `json:"activeTasks"`
}

// ResumeResponse 返回控制端已持久化的事件游标，键为 TaskRef.Key()。
type ResumeResponse struct {
	LastEventSequences map[string]uint64 `json:"lastEventSequences"`
}

// Cursor 确认同一次任务尝试中截至 ThroughSequence 的事件均已持久化。
type Cursor struct {
	TaskRef
	// ThroughSequence 控制端已持久化的最后一个事件序号，包含该序号。
	ThroughSequence uint64 `json:"throughSequence"`
}

// Event 保存状态、日志或结果，按任务内连续递增的序号回放。
type Event struct {
	TaskRef
	EventSeq uint64 `json:"eventSeq"`
	State    string `json:"state,omitempty"`
	StepID   string `json:"stepId,omitempty"`
	// Timestamp 消息或事件生成的 UTC 时间。
	Timestamp  time.Time  `json:"timestamp"`
	Stream     string     `json:"stream,omitempty"`
	Data       string     `json:"data,omitempty"`
	ExitCode   *int       `json:"exitCode,omitempty"`
	DurationMS int64      `json:"durationMs,omitempty"`
	Artifacts  []Artifact `json:"artifacts,omitempty"`
	Error      string     `json:"error,omitempty"`
}

// LogBatch 合并同一次任务尝试的连续日志事件。
type LogBatch struct {
	TaskRef
	Records []Event `json:"records"`
}

// Artifact 描述 Agent 暂存的制品及控制端拉取制品时所需的信息。
type Artifact struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	TransferID string `json:"transferId"`
	// Token 传输级授权令牌，与节点的 Basic 凭据一起使用。
	Token  string `json:"token,omitempty"`
	StepID string `json:"stepId"`
	Path   string `json:"path"`
}

// Transfer 描述 HTTP 分块传输所用的文件、校验值和授权令牌。
type Transfer struct {
	ID string `json:"transferId"`
	// Direction 方向按 Agent 视角记录，download 对应输入包，upload 对应构建制品。
	Direction string `json:"direction"`
	FileName  string `json:"fileName"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	// ChunkSize 每块的字节数，最后一块可以更短。
	ChunkSize int64     `json:"chunkSize"`
	ExpiresAt time.Time `json:"expiresAt"`
	// Token 传输级授权令牌，与节点的 Basic 凭据一起使用。
	Token string `json:"token"`
}

// TransferStatus 回报接收端已保存的块和整文件校验结果。
type TransferStatus struct {
	// Received 从 0 开始的已接收分块索引。
	Received []int `json:"received"`
	// Complete 表示整个文件已通过校验并可读取。
	Complete bool `json:"complete"`
}

// ToolSpec 描述工具链安装请求，支持预设、已传包和 HTTPS 下载。
type ToolSpec struct {
	CommandID string `json:"commandId"`
	ID        string `json:"toolchainId"`
	ToolRef
	// Preset 使用 Agent 对应平台的内置安装预设。
	Preset          bool      `json:"preset,omitempty"`
	Platform        string    `json:"platform"`
	Package         *Transfer `json:"package,omitempty"`
	DownloadURL     string    `json:"downloadUrl,omitempty"`
	SHA256          string    `json:"sha256,omitempty"`
	InstallType     string    `json:"installType"`
	Executable      string    `json:"executable"`
	VerifyCommand   string    `json:"verifyCommand"`
	VerifyArguments []string  `json:"verifyArguments"`
}

// ToolOutcome 回报工具链操作结果和可用的安装路径。
type ToolOutcome struct {
	Ack
	ID            string `json:"toolchainId"`
	InstalledPath string `json:"installedPath,omitempty"`
	Version       string `json:"version,omitempty"`
}

const (
	ToolUploading    = "uploading"
	ToolUploadVerify = "upload_verify"
	ToolDownloading  = "downloading"
	ToolInstalling   = "installing"
	ToolVerifying    = "verifying"
)

// ToolInstallProgress 按阶段上报工具链分发进度，字节总数未知时为零。
type ToolInstallProgress struct {
	Stage string `json:"stage"`
	// Bytes 当前传输阶段已处理的字节数。
	Bytes int64 `json:"bytes"`
	// Total 当前传输阶段的总字节数，未知时为 0。
	Total int64 `json:"total"`
}

// ToolRemoval 指定待卸载的工具和托管版本。
type ToolRemoval struct {
	CommandID string `json:"commandId"`
	ToolRef
}

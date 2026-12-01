package agentprotocol

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"time"
)

const Version = 1
const Protocol = "buildstudio.agent.v1"
const WebSocketPath = "/agent/v1/ws"
const TransfersPath = "/agent/v1/transfers"
const FrameLimit = 4 << 20

const (
	Hello              = "agent.hello"
	Welcome            = "agent.welcome"
	Heartbeat          = "agent.heartbeat"
	Ping               = "agent.ping"
	Pong               = "agent.pong"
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

func Terminal(state string) bool {
	switch state {
	case Succeeded, Failed, Cancelled, TimedOut, Interrupted:
		return true
	}
	return false
}

type Envelope struct {
	Protocol      string          `json:"protocol"`
	MessageID     string          `json:"messageId"`
	CorrelationID string          `json:"correlationId"`
	Type          string          `json:"type"`
	Timestamp     time.Time       `json:"timestamp"`
	Payload       json.RawMessage `json:"payload"`
}

func ID() string {
	var data [16]byte
	_, _ = rand.Read(data[:])
	return hex.EncodeToString(data[:])
}

var idPattern = regexp.MustCompile("^[a-f0-9]{32}$")
var shaPattern = regexp.MustCompile("^[a-f0-9]{64}$")
var labelPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$")

func ValidID(value string) bool  { return idPattern.MatchString(value) }
func ValidSHA(value string) bool { return shaPattern.MatchString(value) }

var toolVersionPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.+\\-]{0,79}$")

func ValidToolVersion(value string) bool { return toolVersionPattern.MatchString(value) }

func ValidLabel(value string) bool {
	return labelPattern.MatchString(value) && value != "." && value != ".."
}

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

func (e Envelope) Validate() error {
	_, offset := e.Timestamp.Zone()
	if e.Protocol != Protocol || !ValidID(e.MessageID) || e.CorrelationID == "" ||
		e.Type == "" || e.Timestamp.IsZero() || offset != 0 || len(e.Payload) == 0 || e.Payload[0] != '{' {
		return fmt.Errorf("invalid agent envelope")
	}
	return nil
}

func Decode[T any](e Envelope) (T, error) {
	var payload T
	err := json.Unmarshal(e.Payload, &payload)
	return payload, err
}

type Platform struct {
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname,omitempty"`
}

type Handshake struct {
	AgentID            string            `json:"agentId"`
	AgentVersion       string            `json:"agentVersion"`
	ProtocolVersions   []int             `json:"protocolVersions"`
	Platform           Platform          `json:"platform"`
	ActiveTasks        []Status          `json:"activeTasks"`
	LastEventSequences map[string]uint64 `json:"lastEventSequences"`
}

type SessionInfo struct {
	SessionID         string    `json:"sessionId"`
	ProtocolVersion   int       `json:"protocolVersion"`
	HeartbeatInterval int       `json:"heartbeatInterval"`
	ServerTime        time.Time `json:"serverTime"`
	MaxConcurrency    int       `json:"maxConcurrency"`
	RetryWhenBusy     bool      `json:"retryWhenBusy,omitempty"`
	ToolProgress      bool      `json:"toolProgress,omitempty"`
}

type Resources struct {
	CPUCount        int     `json:"cpuCount"`
	CPUUsage        float64 `json:"cpuUsage"`
	MemoryTotal     uint64  `json:"memoryTotal"`
	MemoryAvailable uint64  `json:"memoryAvailable"`
	DiskAvailable   uint64  `json:"diskAvailable"`
}

type Health struct {
	Resources      Resources `json:"resources"`
	RunningTasks   int       `json:"runningTasks"`
	MaxConcurrency int       `json:"maxConcurrency"`
}

type ToolRef struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type Capabilities struct {
	Platform              Platform  `json:"platform"`
	Resources             Resources `json:"resources"`
	Toolchains            []ToolRef `json:"toolchains"`
	ToolPresets           bool      `json:"toolPresets,omitempty"`
	Executors             []string  `json:"executors"`
	Plugins               []ToolRef `json:"plugins"`
	AuthorizedDirectories []string  `json:"authorizedDirectories"`
	MaxConcurrency        int       `json:"maxConcurrency"`
}

type Requirements struct {
	OS        string `json:"os,omitempty"`
	Arch      string `json:"arch,omitempty"`
	MinMemory uint64 `json:"minMemory,omitempty"`
	MinDisk   uint64 `json:"minDisk,omitempty"`
}

const (
	SourceBundle        = "source_bundle"
	GitCommit           = "git_commit"
	AuthorizedDirectory = "authorized_directory"
	EmptyWorkspace      = "empty"
	WorkspaceVariable   = "__BUILDSTUDIO_WORKSPACE__"
	ArtifactVariable    = "__BUILDSTUDIO_ARTIFACT_DIR__"
)

type Workspace struct {
	Mode       string    `json:"mode"`
	Path       string    `json:"path,omitempty"`
	Repository string    `json:"repository,omitempty"`
	Commit     string    `json:"commit,omitempty"`
	Bundle     *Transfer `json:"bundle,omitempty"`
}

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
	Always           bool              `json:"always,omitempty"`
	PostFor          int               `json:"postFor,omitempty"`
}

type TaskRef struct {
	TaskID  string `json:"taskId"`
	Attempt int    `json:"attempt"`
}

func (r TaskRef) Valid() bool { return ValidID(r.TaskID) && r.Attempt > 0 }
func (r TaskRef) Key() string { return fmt.Sprintf("%s.%d", r.TaskID, r.Attempt) }

type ArtifactRules struct {
	Include []string `json:"include,omitempty"`
}

type TaskSpec struct {
	TaskRef
	CommandID      string        `json:"commandId"`
	ExecutionID    string        `json:"executionId"`
	SpecVersion    int           `json:"specVersion"`
	SpecHash       string        `json:"specHash"`
	Requirements   Requirements  `json:"requirements"`
	Workspace      Workspace     `json:"workspace"`
	Toolchains     []ToolRef     `json:"toolchains"`
	Steps          []Step        `json:"steps"`
	Artifacts      ArtifactRules `json:"artifacts"`
	TimeoutSeconds int           `json:"timeoutSeconds"`
}

func (s TaskSpec) Hash() (string, error) {
	s.SpecHash = ""
	s.CommandID = ""
	data, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data)), nil
}

func (s TaskSpec) Validate() error {
	hash, err := s.Hash()
	if err != nil || !s.TaskRef.Valid() || !ValidID(s.ExecutionID) || !ValidID(s.CommandID) ||
		s.SpecVersion != Version || hash != s.SpecHash || s.TimeoutSeconds < 1 || s.TimeoutSeconds > 86400 {
		return fmt.Errorf("invalid task specification or hash")
	}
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

type TaskCommand struct {
	TaskRef
	CommandID string `json:"commandId"`
}

type Ack struct {
	CommandID string `json:"commandId"`
	Status    string `json:"status"`
	Message   string `json:"message"`
}

type Status struct {
	TaskRef
	State        string `json:"state"`
	LastEventSeq uint64 `json:"lastEventSeq"`
}

type ResumeRequest struct {
	ActiveTasks []Status `json:"activeTasks"`
}

type ResumeResponse struct {
	LastEventSequences map[string]uint64 `json:"lastEventSequences"`
}

type Cursor struct {
	TaskRef
	ThroughSequence uint64 `json:"throughSequence"`
}

type Event struct {
	TaskRef
	EventSeq   uint64     `json:"eventSeq"`
	State      string     `json:"state,omitempty"`
	StepID     string     `json:"stepId,omitempty"`
	Timestamp  time.Time  `json:"timestamp"`
	Stream     string     `json:"stream,omitempty"`
	Data       string     `json:"data,omitempty"`
	ExitCode   *int       `json:"exitCode,omitempty"`
	DurationMS int64      `json:"durationMs,omitempty"`
	Artifacts  []Artifact `json:"artifacts,omitempty"`
	Error      string     `json:"error,omitempty"`
}

type LogBatch struct {
	TaskRef
	Records []Event `json:"records"`
}

type Artifact struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	TransferID string `json:"transferId"`
	Token      string `json:"token,omitempty"`
	StepID     string `json:"stepId"`
	Path       string `json:"path"`
}

type Transfer struct {
	ID        string    `json:"transferId"`
	Direction string    `json:"direction"`
	FileName  string    `json:"fileName"`
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
	ChunkSize int64     `json:"chunkSize"`
	ExpiresAt time.Time `json:"expiresAt"`
	Token     string    `json:"token"`
}

type TransferStatus struct {
	Received []int `json:"received"`
	Complete bool  `json:"complete"`
}

type ToolSpec struct {
	CommandID string `json:"commandId"`
	ID        string `json:"toolchainId"`
	ToolRef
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

type ToolInstallProgress struct {
	Stage string `json:"stage"`
	Bytes int64  `json:"bytes"`
	Total int64  `json:"total"`
}

type ToolRemoval struct {
	CommandID string `json:"commandId"`
	ToolRef
}

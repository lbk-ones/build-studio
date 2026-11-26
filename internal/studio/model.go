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

type Project struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Kind         string            `json:"kind"`
	Source       string            `json:"source"`
	Path         string            `json:"path"`
	WorkDir      string            `json:"workDir"`
	Remote       string            `json:"remote"`
	Branch       string            `json:"branch"`
	Commit       string            `json:"commit"`
	Dirty        bool              `json:"dirty"`
	Group        string            `json:"group"`
	Favorite     bool              `json:"favorite"`
	PipelineID   string            `json:"pipelineId"`
	Params       map[string]string `json:"params"`
	Tools        map[string]string `json:"tools"`
	ToolVersions map[string]string `json:"toolVersions"`
}

type ImportRequest struct {
	Source       string `json:"source"`
	Value        string `json:"value"`
	Name         string `json:"name"`
	CredentialID string `json:"credentialId,omitempty"`
}

type Component struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
	Version     string `json:"version"`
}

type Step struct {
	Name         string            `json:"name"`
	Component    string            `json:"component"`
	Command      string            `json:"command"`
	ToolVersion  string            `json:"toolVersion,omitempty"`
	CredentialID string            `json:"credentialId,omitempty"`
	Settings     map[string]string `json:"settings,omitempty"`
	Args         []string          `json:"args"`
	Pattern      string            `json:"pattern"`
	Timeout      int               `json:"timeout"`
	Always       bool              `json:"always"`
}

type Stage struct {
	Name  string `json:"name"`
	Steps []Step `json:"steps"`
}

type Pipeline struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Version     int               `json:"version"`
	Builtin     bool              `json:"builtin"`
	Params      map[string]string `json:"params"`
	Stages      []Stage           `json:"stages"`
}

type Tool struct {
	Name           string        `json:"name"`
	Label          string        `json:"label"`
	Path           string        `json:"path"`
	Configured     string        `json:"configured"`
	Version        string        `json:"version"`
	VersionArg     []string      `json:"-"`
	DefaultVersion string        `json:"defaultVersion"`
	Presets        []string      `json:"presets"`
	Versions       []ToolVersion `json:"versions"`
}

type ToolVersion struct {
	Version   string `json:"version"`
	Path      string `json:"path"`
	Managed   bool   `json:"managed"`
	Available bool   `json:"available"`
}

type ToolDefinition struct {
	Name        string   `json:"name"`
	Label       string   `json:"label"`
	Path        string   `json:"path"`
	VersionArgs []string `json:"versionArgs"`
}

type RunRequest struct {
	ProjectID  string            `json:"projectId"`
	PipelineID string            `json:"pipelineId"`
	RerunID    string            `json:"rerunId"`
	Params     map[string]string `json:"params"`
	Approval   string            `json:"approval"`
}

type PlannedStep struct {
	Stage              string            `json:"stage"`
	Name               string            `json:"name"`
	Component          string            `json:"component"`
	Version            string            `json:"version"`
	Tool               string            `json:"tool,omitempty"`
	ToolVersion        string            `json:"toolVersion,omitempty"`
	CredentialID       string            `json:"credentialId,omitempty"`
	CredentialName     string            `json:"credentialName,omitempty"`
	CredentialRevision string            `json:"credentialRevision,omitempty"`
	Detail             string            `json:"detail,omitempty"`
	Settings           map[string]string `json:"settings,omitempty"`
	Path               string            `json:"path"`
	Args               []string          `json:"args"`
	Pattern            string            `json:"pattern"`
	Timeout            int               `json:"timeout"`
	Always             bool              `json:"always"`
	Env                map[string]string `json:"env"`
}

type Plan struct {
	Project  Project           `json:"project"`
	Pipeline Pipeline          `json:"pipeline"`
	Params   map[string]string `json:"params"`
	Dir      string            `json:"dir"`
	Steps    []PlannedStep     `json:"steps"`
	Problems []string          `json:"problems"`
	Approval string            `json:"approval"`
}

type StepResult struct {
	Stage      string `json:"stage"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt"`
	ExitCode   *int   `json:"exitCode"`
}

type Execution struct {
	ID          string       `json:"id"`
	Number      int          `json:"number"`
	ProjectID   string       `json:"projectId"`
	ProjectName string       `json:"projectName"`
	Pipeline    string       `json:"pipeline"`
	Version     int          `json:"version"`
	Status      string       `json:"status"`
	CreatedAt   string       `json:"createdAt"`
	StartedAt   string       `json:"startedAt"`
	FinishedAt  string       `json:"finishedAt"`
	Error       string       `json:"error"`
	Steps       []StepResult `json:"steps"`
}

type Artifact struct {
	ID          string `json:"id"`
	ExecutionID string `json:"executionId"`
	ProjectName string `json:"projectName"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	Commit      string `json:"commit"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	CreatedAt   string `json:"createdAt"`
}

type Day struct {
	Date      string `json:"date"`
	Succeeded int    `json:"succeeded"`
	Failed    int    `json:"failed"`
}

type Overview struct {
	Projects      []Project   `json:"projects"`
	Recent        []Execution `json:"recent"`
	Trend         []Day       `json:"trend"`
	Running       int         `json:"running"`
	Queued        int         `json:"queued"`
	ArtifactBytes int64       `json:"artifactBytes"`
	ArtifactCount int         `json:"artifactCount"`
}

type LogPage struct {
	Text   string `json:"text"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
}

func Active(status string) bool {
	switch status {
	case Queued, Preparing, Running, Cancelling:
		return true
	default:
		return false
	}
}

package agentprotocol

// Native terminal messages are scoped to one live WebSocket. They never enter
// the durable build queue, task journal, or replay path.
const (
	TerminalCall   = "terminal.call"
	TerminalReply  = "terminal.reply"
	TerminalOutput = "terminal.output"
	TerminalExit   = "terminal.exit"

	TermOpen   = "open"
	TermInput  = "input"
	TermResize = "resize"
	TermFile   = "file"
	TermClose  = "close"
	TermAck    = "ack"

	TerminalWindow     = 16
	TerminalChunk      = 32 << 10
	TerminalInputLimit = 256 << 10
)

type TerminalRequest struct {
	SessionID string `json:"sessionId"`
	Action    string `json:"action"`
	FilesOnly bool   `json:"filesOnly,omitempty"`
	// TermOpen opts into host paths only when the Agent replies with file.home.
	HostFiles bool         `json:"hostFiles,omitempty"`
	Cols      int          `json:"cols,omitempty"`
	Rows      int          `json:"rows,omitempty"`
	Data      []byte       `json:"data,omitempty"`
	Credits   int          `json:"credits,omitempty"`
	File      *FileRequest `json:"file,omitempty"`
}

func (r TerminalRequest) ValidSize() bool {
	return r.Cols > 0 && r.Cols <= 1000 && r.Rows > 0 && r.Rows <= 1000
}

type TerminalResponse struct {
	SessionID string     `json:"sessionId"`
	Error     string     `json:"error,omitempty"`
	Data      []byte     `json:"data,omitempty"`
	File      *FileReply `json:"file,omitempty"`
}

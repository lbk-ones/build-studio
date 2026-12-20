package agentprotocol

// 文件操作使用终端所属的 WebSocket，每次请求只处理一个目录页或一个文件分块。
const (
	FileList     = "list"
	FileListMore = "list.more"
	FileMkdir    = "mkdir"
	FileRename   = "rename"
	FileRemove   = "remove"
	FileUpload   = "upload"
	FileDownload = "download"
	FileWrite    = "write"
	FileRead     = "read"
	FileFinish   = "finish"
	FileAbort    = "abort"

	FileChunkSize = 256 << 10
	FilePageSize  = 512
)

type FileRequest struct {
	Operation   string `json:"operation"`
	Path        string `json:"path,omitempty"`
	Destination string `json:"destination,omitempty"`
	TransferID  string `json:"transferId,omitempty"`
	Offset      int64  `json:"offset,omitempty"`
	Size        int64  `json:"size,omitempty"`
	Data        []byte `json:"data,omitempty"`
}

type FileReply struct {
	// Initial host directory on TermOpen. Windows paths use /C:/dir, with / listing drives.
	Home    string      `json:"home,omitempty"`
	Entries []FileEntry `json:"entries,omitempty"`
	More    bool        `json:"more,omitempty"`
	Size    int64       `json:"size,omitempty"`
	Data    []byte      `json:"data,omitempty"`
}

type FileEntry struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Modified  int64  `json:"modified"`
	Mode      string `json:"mode"`
	Directory bool   `json:"directory"`
	Link      bool   `json:"link"`
}

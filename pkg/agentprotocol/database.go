package agentprotocol

// Database messages are scoped to a live, authenticated connection. They must
// never enter the durable command, event or retry queues.
const (
	DatabaseCall         = "database.call"
	DatabaseCancel       = "database.cancel"
	DatabaseReply        = "database.reply"
	DatabaseProgress     = "database.progress"
	DatabaseExpired      = "database.expired"
	DatabasePageLimit    = 1000
	DatabasePayloadLimit = 2800 << 10
)

// DBRequest carries typed parameters separately from SQL. A nil cell means
// SQL NULL. Strings preserve precision for decimals and 64-bit identifiers.
type DBRequest struct {
	Sticky       bool        `json:"sticky,omitempty"`
	Lane         string      `json:"lane,omitempty"`
	Label        string      `json:"label,omitempty"`
	OperationID  string      `json:"operationId,omitempty"`
	WorkerID     string      `json:"workerId,omitempty"`
	LastActive   int64       `json:"lastActive,omitempty"`
	Action       string      `json:"action"`
	SQL          string      `json:"sql"`
	Catalog      string      `json:"catalog"`
	Schema       string      `json:"schema"`
	Table        string      `json:"table"`
	ObjectType   string      `json:"objectType"`
	OwnerTable   string      `json:"ownerTable,omitempty"`
	SpecificName string      `json:"specificName,omitempty"`
	Cursor       string      `json:"cursor"`
	Search       string      `json:"search"`
	Params       []*string   `json:"params"`
	Batch        [][]*string `json:"batch"`
	ParamTypes   []string    `json:"paramTypes"`
	Limit        int         `json:"limit"`
	Offset       int         `json:"offset"`
	Timeout      int         `json:"timeout"`
}

// DBTiming contains nested monotonic durations, never wall clock timestamps.
// Optional for older Agents. Only the desktop measures the two outer spans.
type DBTiming struct {
	DesktopUS  int64       `json:"desktopUs,omitempty"`
	RemoteUS   int64       `json:"remoteUs,omitempty"`
	ExecutorUS int64       `json:"executorUs,omitempty"`
	AcquireUS  int64       `json:"acquireUs,omitempty"`
	ValidateUS int64       `json:"validateUs,omitempty"`
	WorkerUS   int64       `json:"workerUs,omitempty"`
	JDBC       *JDBCTiming `json:"jdbc,omitempty"`
}

type JDBCTiming struct {
	RequestUS int64 `json:"requestUs"`
	JavaUS    int64 `json:"javaUs"`
	ExecuteUS int64 `json:"executeUs"`
	RowsUS    int64 `json:"rowsUs"`
	EncodeUS  int64 `json:"encodeUs"`
	DecodeUS  int64 `json:"decodeUs"`
	CheckUS   int64 `json:"checkUs"`
	Bytes     int   `json:"bytes"`
}

type DBResponse struct {
	Timing          *DBTiming          `json:"timing,omitempty"`
	Metadata        *DBMetadata        `json:"metadata,omitempty"`
	WorkerID        string             `json:"workerId,omitempty"`
	ResetRequired   bool               `json:"resetRequired,omitempty"`
	InvalidCursors  []string           `json:"invalidCursors,omitempty"`
	ServerID        string             `json:"-"`
	Streaming       bool               `json:"-"` // Only the local pool needs to reserve this physical connection.
	Pooled          bool               `json:"pooled,omitempty"`
	Lane            string             `json:"lane,omitempty"`
	Lost            bool               `json:"lost,omitempty"`
	TransactionLost bool               `json:"transactionLost,omitempty"`
	Connections     []DBConnectionInfo `json:"connections,omitempty"`
	MaxConnections  int                `json:"maxConnections,omitempty"`
	LostLanes       []string           `json:"lostLanes,omitempty"`
	ReadOnly        bool               `json:"readOnly"`
	SessionID       string             `json:"sessionId"`
	Cursor          string             `json:"cursor"`
	Message         string             `json:"message"`
	DDL             string             `json:"ddl"`
	Catalog         string             `json:"catalog"`
	Schema          string             `json:"schema"`
	Compatibility   string             `json:"compatibility"`
	Product         string             `json:"product"`
	Version         string             `json:"version"`
	SQLState        string             `json:"sqlState"`
	Error           string             `json:"error"`
	ErrorCode       int                `json:"errorCode"`
	Affected        int64              `json:"affected"`
	ElapsedMS       int64              `json:"elapsedMs"`
	More            bool               `json:"more"`
	Truncated       bool               `json:"truncated"`
	InTransaction   bool               `json:"inTransaction"`
	NativeDDL       bool               `json:"nativeDdl"`
	Columns         []DBColumn         `json:"columns"`
	Rows            [][]*string        `json:"rows"`
	Objects         []DBObject         `json:"objects"`
	Dependencies    []DBObject         `json:"dependencies,omitempty"`
	Indexes         []DBIndex          `json:"indexes"`
	ForeignKeys     []DBForeignKey     `json:"foreignKeys"`
}

// DBMetadata is negotiated on open and updated when a fixed ancestor changes.
// Kinds are supported object types, independent of UI groups. Globals
// distinguishes database-wide, server and storage kinds from schema objects.
type DBMetadata struct {
	Namespaces  []DBNamespace     `json:"namespaces"`
	Kinds       []string          `json:"kinds"`
	Definitions []string          `json:"definitions,omitempty"`
	Globals     map[string]string `json:"globals,omitempty"`
}

// DBNamespace describes one step from the connection to an object. Field
// binds a logical level to a JDBC context value, the connection database
// or an adapter-discovered ancestor (context).
// A fixed level contributes to identity but cannot be switched by browsing.
type DBNamespace struct {
	Kind       string `json:"kind"`
	Field      string `json:"field"`
	Name       string `json:"name,omitempty"`
	Selectable bool   `json:"selectable,omitempty"`
}

type DBObject struct {
	Catalog      string `json:"catalog"`
	Schema       string `json:"schema"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	Comment      string `json:"comment"`
	OwnerTable   string `json:"ownerTable,omitempty"`
	SpecificName string `json:"specificName,omitempty"`
}

type DBColumn struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	Default       string `json:"default"`
	Comment       string `json:"comment"`
	Nullable      bool   `json:"nullable"`
	PrimaryKey    bool   `json:"primaryKey"`
	AutoIncrement bool   `json:"autoIncrement"`
	Generated     bool   `json:"generated"`
	Size          int    `json:"size"`
	Scale         *int   `json:"scale,omitempty"`
	JDBCType      int    `json:"jdbcType"`
}

type DBIndex struct {
	Name    string   `json:"name"`
	Unique  bool     `json:"unique"`
	Columns []string `json:"columns"`
}

// DBForeignKey lists local and referenced columns in constraint order.
// Catalog, Schema and Table identify the referenced object.
type DBForeignKey struct {
	Name              string   `json:"name"`
	Catalog           string   `json:"catalog"`
	Schema            string   `json:"schema"`
	Table             string   `json:"table"`
	OnUpdate          string   `json:"onUpdate"`
	OnDelete          string   `json:"onDelete"`
	Columns           []string `json:"columns"`
	ReferencedColumns []string `json:"referencedColumns"`
}

type DatabasePolicy struct {
	Pooled      bool `json:"pooled,omitempty"`
	JDBCOptions bool `json:"jdbcOptions,omitempty"`
	Enabled     bool `json:"enabled"`
	ReadOnly    bool `json:"readOnly"`
	FileAccess  bool `json:"fileAccess"`
	MaxSessions int  `json:"maxSessions"`
	IdleMinutes int  `json:"idleMinutes"`
}

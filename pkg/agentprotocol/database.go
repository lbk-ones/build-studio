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
	Sticky      bool        `json:"sticky,omitempty"`
	Lane        string      `json:"lane,omitempty"`
	Label       string      `json:"label,omitempty"`
	OperationID string      `json:"operationId,omitempty"`
	WorkerID    string      `json:"workerId,omitempty"`
	LastActive  int64       `json:"lastActive,omitempty"`
	Action      string      `json:"action"`
	SQL         string      `json:"sql"`
	Catalog     string      `json:"catalog"`
	Schema      string      `json:"schema"`
	Table       string      `json:"table"`
	ObjectType  string      `json:"objectType"`
	Cursor      string      `json:"cursor"`
	Search      string      `json:"search"`
	Params      []*string   `json:"params"`
	Batch       [][]*string `json:"batch"`
	ParamTypes  []string    `json:"paramTypes"`
	Limit       int         `json:"limit"`
	Offset      int         `json:"offset"`
	Timeout     int         `json:"timeout"`
}

type DBResponse struct {
	WorkerID        string             `json:"workerId,omitempty"`
	ResetRequired   bool               `json:"resetRequired,omitempty"`
	InvalidCursors  []string           `json:"invalidCursors,omitempty"`
	ServerID        string             `json:"-"`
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
	Indexes         []DBIndex          `json:"indexes"`
	ForeignKeys     []DBForeignKey     `json:"foreignKeys"`
}

type DBObject struct {
	Catalog string `json:"catalog"`
	Schema  string `json:"schema"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Comment string `json:"comment"`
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

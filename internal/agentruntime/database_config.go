package agentruntime

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
)

// The physical budget is shared by all workspaces on a node. A workspace
// without a worker holds no slot, but its lifetime and count remain bounded.
const (
	DefaultDatabaseConnections = 12
	maxDatabaseWorkspaces      = 32
)

// DatabaseConfig is local policy. The desktop never chooses a JDBC URL, a
// driver path, JVM options or the directory used for embedded databases.
type DatabaseConfig struct {
	Enabled      bool     `json:"enabled"`
	ReadOnly     bool     `json:"readOnly"`
	FileAccess   bool     `json:"fileAccess"`
	AllowedHosts []string `json:"allowedHosts"`
	MaxSessions  int      `json:"maxSessions"`
	IdleMinutes  int      `json:"idleMinutes"`
	Java         string   `json:"java,omitempty"`
}

// ValidateDatabase applies defaults and checks the policy before deployment
// and on startup so an invalid policy cannot take a working node offline.
func (c *Config) ValidateDatabase() error {
	d := &c.Database
	if !d.Enabled {
		return nil
	}
	if c.TLSCertFile == "" || c.TLSKeyFile == "" {
		return errors.New("database requires TLS: set tlsCertFile and tlsKeyFile")
	}
	if d.MaxSessions == 0 {
		d.MaxSessions = DefaultDatabaseConnections
	}
	if d.IdleMinutes == 0 {
		d.IdleMinutes = 30
	}
	if d.MaxSessions < 1 || d.MaxSessions > 32 || d.IdleMinutes < 1 || d.IdleMinutes > 1440 {
		return errors.New("database.maxSessions must be 1..32 and database.idleMinutes must be 1..1440")
	}
	if d.Java != "" && !filepath.IsAbs(d.Java) {
		return errors.New("database.java must be the absolute path to a JDK java executable")
	}
	for _, value := range d.AllowedHosts {
		host, port, err := net.SplitHostPort(value)
		n, parseErr := strconv.Atoi(port)
		if err != nil || parseErr != nil || n < 1 || n > 65535 || host == "" || strings.ContainsAny(host, "* \r\n\t/?#;") ||
			net.JoinHostPort(host, strconv.Itoa(n)) != value {
			return fmt.Errorf("database.allowedHosts must contain exact host:port entries, invalid %q", value)
		}
	}
	return nil
}

func (d DatabaseConfig) policy() *p.DatabasePolicy {
	return &p.DatabasePolicy{Enabled: d.Enabled, ReadOnly: d.ReadOnly, FileAccess: d.FileAccess, JDBCOptions: true, Pooled: true,
		MaxSessions: d.MaxSessions, IdleMinutes: d.IdleMinutes}
}

func (r *Runtime) databaseTarget(owner string, e agentwire.DatabaseEndpoint) (string, error) {
	d := r.config.Database
	if !dbdrivers.FileEngine(e.Engine) {
		target := net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
		if len(d.AllowedHosts) != 0 && !slices.ContainsFunc(d.AllowedHosts, func(s string) bool { return strings.EqualFold(s, target) }) {
			return "", errors.New("目标不在 Agent 的 database.allowedHosts 中")
		}
		return e.Database, nil
	}
	// Even in-memory databases can issue server-side file operations via SQL.
	if !d.FileAccess {
		return "", errors.New("使用文件数据库需要在可信 Agent 开启 database.fileAccess")
	}
	if e.Database == ":memory:" {
		return e.Database, nil
	}
	if !p.ValidID(owner) {
		return "", errors.New("无效的控制端标识")
	}
	return managedDatabaseFile(r.root, owner, e, d.ReadOnly || e.ReadOnly)
}

// A bare file name belongs to a private directory of the requesting controller
// or to the desktop. The remote entry point never accepts an absolute path.
func managedDatabaseFile(root, owner string, e agentwire.DatabaseEndpoint, readOnly bool) (string, error) {
	file := e.Database
	if e.Engine == "h2" {
		file = dbdrivers.H2BaseName(file)
	}
	if !filepath.IsLocal(file) || file == "" || strings.HasPrefix(file, ".") ||
		strings.ContainsAny(file, "/\\:;?%#&\x00\r\n") || strings.TrimSpace(file) != file || strings.HasSuffix(file, ".") || len(file) > 180 {
		return "", errors.New("请填写独立数据库文件名，不含目录、分隔符或连接参数")
	}
	// The configured Agent root is trusted. Check each child before creating
	// its descendants. Comparing absolute strings after EvalSymlinks rejects
	// normal Windows paths with a different case or a redirected home directory.
	dir := root
	for _, segment := range []string{"database", "files", owner} {
		dir = filepath.Join(dir, segment)
		if !readOnly {
			if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
				return "", err
			}
		}
		info, err := os.Lstat(dir)
		if readOnly && os.IsNotExist(err) {
			return "", errMissingDatabaseFile
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("数据库文件目录不能经过符号链接")
		}
	}
	return checkDatabaseFile(filepath.Join(dir, file), e.Engine, readOnly)
}

var errMissingDatabaseFile = errors.New("只读连接需要已有的数据库文件")

func checkDatabaseFile(path, engine string, readOnly bool) (string, error) {
	required := path
	if engine == "h2" {
		required += ".mv.db"
	}
	suffixes := []string{"", ".mv.db", ".trace.db", ".lock.db", ".temp.db", "-journal", "-wal", "-shm"}
	if engine == "duckdb" {
		suffixes = []string{"", ".wal"}
	}
	for _, suffix := range suffixes {
		fi, err := os.Lstat(path + suffix)
		if readOnly && path+suffix == required && os.IsNotExist(err) {
			return "", errMissingDatabaseFile
		}
		if err != nil && !os.IsNotExist(err) || err == nil && !fi.Mode().IsRegular() {
			return "", errors.New("数据库路径必须是普通文件，不能是目录或符号链接")
		}
	}
	return path, nil
}

// Set file modes before driver.connect. Connection.setReadOnly alone is
// advisory for H2 and too late to prevent SQLite from creating a new file.
func databaseFileOptions(engine, database string, readOnly bool) map[string]string {
	if database == ":memory:" {
		return nil
	}
	switch engine {
	case "duckdb":
		if readOnly {
			return map[string]string{"duckdb.read_only": "true"}
		}
	case "h2":
		options := map[string]string{"TRACE_LEVEL_FILE": "0"}
		if readOnly {
			options["IFEXISTS"] = "TRUE"
			options["ACCESS_MODE_DATA"] = "r"
		}
		return options
	case "sqlite":
		if readOnly {
			return map[string]string{"open_mode": "1"} // SQLITE_OPEN_READONLY
		}
	}
	return nil
}

func databaseJDK(version, file string) bool {
	if !regularFile(filepath.Join(filepath.Dir(file), "javac"+filepath.Ext(file))) {
		return false
	}
	major := databaseJavaMajor(file, version)
	return major == 0 || major >= 17
}

// Reading the JDK release file avoids executing java just to render a driver
// list. Unknown versions remain selectable and are checked by the worker.
func databaseJavaMajor(file, version string) int {
	if target, err := filepath.EvalSymlinks(file); err == nil {
		file = target
	}
	// Prefer the actual JDK's version over a user-assigned toolchain label.
	path := filepath.Join(filepath.Dir(file), "..", "release")
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() <= 128<<10 {
		data, _ := os.ReadFile(path)
		for line := range strings.SplitSeq(string(data), "\n") {
			if value, ok := strings.CutPrefix(line, "JAVA_VERSION="); ok {
				version = strings.Trim(strings.TrimSpace(value), "\"")
				break
			}
		}
	}
	var major int
	version = strings.TrimPrefix(strings.TrimPrefix(version, "jdk-"), "1.")
	if _, err := fmt.Sscanf(version, "%d", &major); err != nil || major < 1 {
		return 0
	}
	return major
}

// Reserve exactly the JDK used by the JDBC process. Keep other toolchains
// removable and leave system Java and explicit external paths unmanaged.
func (r *Runtime) databaseJava() (string, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	java := r.config.Database.Java
	if java == "" {
		var err error
		java, err = r.matchManagedTool("java", databaseJDK)
		if err != nil {
			java, err = systemTool("java")
			if err != nil {
				return "", nil, errors.New("请先在 Agent 分发工具链中安装 JDK 17 或更高版本")
			}
		}
	}
	relative, err := filepath.Rel(filepath.Join(r.root, "toolchains", "java"), java)
	if err != nil || !filepath.IsLocal(relative) {
		return java, func() {}, nil
	}
	version, _, _ := strings.Cut(filepath.ToSlash(relative), "/")
	ref := p.ToolRef{Name: "java", Version: version}
	r.inUse[ref]++
	return java, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.inUse[ref]--
		if r.inUse[ref] == 0 {
			delete(r.inUse, ref)
		}
	}, nil
}

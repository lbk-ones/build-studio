package agentruntime

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

// controller 保存一个通过双向 TLS 和 Basic 认证的节点身份及其独立的运行状态。
// work 是任务工作目录，journal 存放任务和命令日志，incoming 存放接收中的文件。
// transferMu 协调传输，tasks、running 和 operations 分别记录任务、取消函数和工具链操作进度。
type controller struct {
	id           string
	passwordHash [32]byte
	work         string
	journal      string
	incoming     string
	transferMu   sync.Mutex
	tasks        map[string]*taskJournal
	running      map[string]context.CancelFunc
	operations   map[string]p.ToolInstallProgress
}

// controllerPasswords 合并 config 的顶层凭据和 controllers 映射。
// 返回以节点 ID 为键的口令表，节点 ID 和口令都必须唯一。
func controllerPasswords(config Config) (map[string]string, error) {
	passwords := make(map[string]string, len(config.Controllers)+1)
	if config.AgentID != "" || config.Password != "" {
		passwords[config.AgentID] = config.Password
	}
	for id, password := range config.Controllers {
		if _, exists := passwords[id]; exists {
			return nil, fmt.Errorf("duplicate controller node ID %q", id)
		}
		passwords[id] = password
	}
	if len(passwords) == 0 {
		return nil, fmt.Errorf("configure at least one controller node ID and connection password")
	}
	used := make(map[string]bool, len(passwords))
	for id, password := range passwords {
		if !p.ValidID(id) || !agentwire.ValidPassword(password) {
			return nil, fmt.Errorf("each controller needs a valid node ID and connection password")
		}
		if used[password] {
			return nil, fmt.Errorf("each controller needs a different connection password")
		}
		used[password] = true
	}
	return passwords, nil
}

// openControllers 根据 passwords 中的节点 ID 和口令初始化各身份的目录，并恢复已落盘的任务。
func (r *Runtime) openControllers(passwords map[string]string) error {
	legacy, err := r.legacyOwner()
	if err != nil {
		return err
	}
	for id, password := range passwords {
		root := filepath.Join(r.root, "controllers", id)
		owner := &controller{
			id: id, passwordHash: sha256.Sum256([]byte(password)),
			work: filepath.Join(r.work, id), journal: filepath.Join(root, "journal"),
			incoming: filepath.Join(root, "incoming"), tasks: make(map[string]*taskJournal),
			running: make(map[string]context.CancelFunc), operations: make(map[string]p.ToolInstallProgress),
		}
		// 历史所有者继续使用原有日志和接收目录，保留任务记录和传输状态。
		if id == legacy {
			owner.journal = filepath.Join(r.root, "journal")
			owner.incoming = filepath.Join(r.root, "transfers", "incoming")
		}
		for _, dir := range []string{owner.work, owner.taskDir(), filepath.Join(owner.journal, "commands"), owner.incoming} {
			if err := os.MkdirAll(dir, 0700); err != nil {
				return err
			}
		}
		if err := owner.recoverTasks(); err != nil {
			return err
		}
		r.controllers[id] = owner
		r.secrets = append(r.secrets, password)
	}
	return nil
}

// legacyOwner 返回旧目录所属的节点 ID。首次发现历史数据时，使用顶层 agentId 并持久化归属。
// 没有历史数据时返回空字符串，后续启动优先读取已保存的归属。
func (r *Runtime) legacyOwner() (string, error) {
	path := filepath.Join(r.root, "legacy-controller.json")
	var id string
	if err := agentwire.ReadJSON(path, &id); err == nil {
		if !p.ValidID(id) {
			return "", fmt.Errorf("invalid legacy controller owner")
		}
		return id, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	for _, dir := range []string{filepath.Join(r.root, "journal", "tasks"), filepath.Join(r.root, "journal", "commands"),
		filepath.Join(r.root, "transfers", "incoming")} {
		entries, err := os.ReadDir(dir)
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		if len(entries) == 0 {
			continue
		}
		if !p.ValidID(r.config.AgentID) {
			return "", fmt.Errorf("keep the original top-level agentId and password on the first upgrade to identify existing Agent tasks")
		}
		return r.config.AgentID, agentwire.WriteJSON(path, r.config.AgentID)
	}
	return "", nil
}

// taskDir 返回当前身份的任务日志目录。
func (c *controller) taskDir() string { return filepath.Join(c.journal, "tasks") }

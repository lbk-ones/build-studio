package studio

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"path/filepath"
	"sync"

	"github.com/gogf/gf/v2/database/gdb"
)

type Studio struct {
	db                  gdb.DB
	artifactMu          sync.Mutex
	settingsMu          sync.RWMutex
	quitOnClose         bool
	buildTimeoutMinutes int
	desktopNotifier     func(string, string)
	root                string
	notify              func()
	mu                  sync.Mutex
	buildConcurrency    int
	queue               []*job
	jobs                map[string]*job
	active              map[string]bool
	toolInstalls        map[string]context.CancelFunc
	closed              bool
	restarting          bool
	wg                  sync.WaitGroup
	agents              *agentConnections
	agentDeployCancel   context.CancelFunc
	sshSessions         map[string]*sshSession
	databaseProfileOps  map[string]bool
}

func Open(root string, notify func()) (*Studio, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	db, err := openStore(root)
	if err != nil {
		return nil, err
	}
	quitOnClose, err := db.GetValue(context.Background(), "SELECT value FROM app_setting WHERE key = 'quit_on_close'")
	if err != nil {
		db.Close(context.Background())
		return nil, fmt.Errorf("读取窗口关闭设置: %w", err)
	}
	buildConcurrency, err := buildConcurrencySetting.read(db)
	if err != nil {
		db.Close(context.Background())
		return nil, fmt.Errorf("读取构建并发设置: %w", err)
	}
	buildTimeoutMinutes, err := buildTimeoutSetting.read(db)
	if err != nil {
		db.Close(context.Background())
		return nil, fmt.Errorf("读取单次构建超时设置: %w", err)
	}
	s := &Studio{
		db:                  db,
		quitOnClose:         quitOnClose.Bool(),
		buildConcurrency:    buildConcurrency,
		buildTimeoutMinutes: buildTimeoutMinutes,
		root:                root,
		notify:              notify,
		jobs:                make(map[string]*job),
		active:              make(map[string]bool),
		toolInstalls:        make(map[string]context.CancelFunc),
		sshSessions:         make(map[string]*sshSession),
		databaseProfileOps:  make(map[string]bool),
	}
	s.agents = newAgentConnections(s)
	if err := s.recoverArtifactTrash(); err != nil {
		db.Close(context.Background())
		return nil, err
	}
	if err := s.recover(); err != nil {
		db.Close(context.Background())
		return nil, err
	}
	if err := s.agents.start(); err != nil {
		s.agents.close()
		db.Close(context.Background())
		return nil, err
	}
	return s, nil
}

// Close 停止接收任务，取消所有构建与工具安装，断开 SSH 连接，并处理仍留在队列中的任务。
// 等待后台工作完成后关闭数据库，确保收尾过程仍能保存执行状态。
func (s *Studio) Close() {
	s.mu.Lock()
	s.closed = true
	for _, j := range s.jobs {
		j.cancel()
	}
	for _, cancel := range s.toolInstalls {
		cancel()
	}
	for _, session := range s.sshSessions {
		session.cancel()
	}
	if s.agentDeployCancel != nil {
		s.agentDeployCancel()
	}
	s.pump()
	s.mu.Unlock()
	s.wg.Wait()
	s.agents.close()
	if err := s.db.Close(context.Background()); err != nil {
		log.Print(err)
	}
}

func (s *Studio) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.jobs) > 0 || len(s.toolInstalls) > 0 || len(s.sshSessions) > 0 || s.agentDeployCancel != nil || s.agents.shellBusy() || s.agents.databaseBusy()
}

// RestartWhenIdle reserves the idle engine until the updater hands off to the new process.
func (s *Studio) RestartWhenIdle(restart func() error) error {
	s.mu.Lock()
	if s.agentDeployCancel != nil {
		s.mu.Unlock()
		return fmt.Errorf("请等待 Agent 部署完成后再重启更新")
	}
	if len(s.sshSessions) != 0 {
		s.mu.Unlock()
		return fmt.Errorf("请先断开 SSH 或 Agent 终端会话，再重启更新")
	}
	if s.agents.databaseBusy() {
		s.mu.Unlock()
		return fmt.Errorf("请先断开数据库会话并等待驱动下载结束，再重启更新")
	}
	if s.agents.shellBusy() {
		s.mu.Unlock()
		return fmt.Errorf("请等待 Agent Shell 命令完成后再重启更新")
	}
	if s.closed || s.restarting || len(s.jobs) != 0 || len(s.toolInstalls) != 0 {
		s.mu.Unlock()
		return fmt.Errorf("请等待构建和工具安装完成后再重启更新")
	}
	s.restarting = true
	s.mu.Unlock()
	if err := restart(); err != nil {
		s.mu.Lock()
		s.restarting = false
		s.mu.Unlock()
		return err
	}
	return nil
}

func (s *Studio) Root() string { return s.root }

func (s *Studio) SetDesktopNotifier(notify func(string, string)) { s.desktopNotifier = notify }

// changed 调用已注册的数据变更回调，供桌面端通知前端重新查询状态。
func (s *Studio) changed() {
	if s.notify != nil {
		s.notify()
	}
}

func id() string {
	value := make([]byte, 16)
	_, _ = rand.Read(value)
	return hex.EncodeToString(value)
}

// validID 验证标识是否为 32 个十六进制字符，对应 16 字节的标识格式。
func validID(value string) bool {
	if len(value) != 32 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// recover 将上次退出时仍处于活动状态的执行标记为中断。
// 正在运行的步骤标记为中断并补写结束时间，排队步骤标记为跳过。
func (s *Studio) recover() error {
	runs, err := listJSON[Execution](s.db.Model("execution").WhereIn("status", []string{Queued, Preparing, Running, Cancelling}), "record")
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.AgentID != "" && run.Phase != "waiting" && run.Phase != "local" && run.Phase != "packing" {
			continue
		}
		now := stamp()
		run.Status, run.FinishedAt, run.Error = Interrupted, now, "上次退出时任务尚未结束"
		for i, step := range run.Steps {
			switch step.Status {
			case Running:
				run.Steps[i].Status, run.Steps[i].FinishedAt = Interrupted, now
			case Queued:
				run.Steps[i].Status = Skipped
			}
		}
		if err := s.writeExecution(run); err != nil {
			return err
		}
	}
	return nil
}

// cancelled 将上下文超时映射为 TimedOut，其余取消情况映射为 Cancelled。
func cancelled(ctx context.Context) string {
	if ctx.Err() == context.DeadlineExceeded {
		return TimedOut
	}
	return Cancelled
}

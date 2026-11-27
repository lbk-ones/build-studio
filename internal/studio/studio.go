package studio

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"path/filepath"
	"sync"

	"github.com/gogf/gf/v2/database/gdb"
)

type Studio struct {
	db              gdb.DB
	artifactMu      sync.Mutex
	desktopNotifier func(string, string)
	root            string
	notify          func()
	mu              sync.Mutex
	queue           []*job
	jobs            map[string]*job
	active          map[string]bool
	toolInstalls    map[string]context.CancelFunc
	closed          bool
	wg              sync.WaitGroup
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
	s := &Studio{db: db, root: root, notify: notify, jobs: make(map[string]*job), active: make(map[string]bool),
		toolInstalls: make(map[string]context.CancelFunc)}
	if err := s.recoverArtifactTrash(); err != nil {
		db.Close(context.Background())
		return nil, err
	}
	if err := s.recover(); err != nil {
		db.Close(context.Background())
		return nil, err
	}
	return s, nil
}

func (s *Studio) Close() {
	s.mu.Lock()
	s.closed = true
	for _, j := range s.jobs {
		j.cancel()
	}
	for _, cancel := range s.toolInstalls {
		cancel()
	}
	s.pump()
	s.mu.Unlock()
	s.wg.Wait()
	if err := s.db.Close(context.Background()); err != nil {
		log.Print(err)
	}
}

func (s *Studio) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.jobs) > 0 || len(s.toolInstalls) > 0
}

func (s *Studio) Root() string { return s.root }

func (s *Studio) SetDesktopNotifier(notify func(string, string)) { s.desktopNotifier = notify }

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

func validID(value string) bool {
	if len(value) != 32 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (s *Studio) recover() error {
	runs, err := listJSON[Execution](s.db.Model("execution").WhereIn("status", []string{Queued, Preparing, Running, Cancelling}), "record")
	if err != nil {
		return err
	}
	for _, run := range runs {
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

func cancelled(ctx context.Context) string {
	if ctx.Err() == context.DeadlineExceeded {
		return TimedOut
	}
	return Cancelled
}

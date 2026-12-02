package studio

import (
	"context"
	"fmt"
	"strconv"

	"github.com/gogf/gf/v2/database/gdb"
)

type buildSetting struct {
	key, label        string
	defaultValue, max int
}

var (
	buildConcurrencySetting = buildSetting{key: "build_concurrency", label: "构建并发", defaultValue: 2, max: 64}
	// Agent 任务协议最多接受 24 小时的构建时限。
	buildTimeoutSetting = buildSetting{key: "build_timeout_minutes", label: "单次构建超时", defaultValue: 60, max: 24 * 60}
)

func (s *Studio) QuitOnClose() bool {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.quitOnClose
}

func (s *Studio) SetQuitOnClose(ctx context.Context, enabled bool) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if _, err := s.db.Exec(ctx, `
		INSERT INTO app_setting (key, value) VALUES ('quit_on_close', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, enabled); err != nil {
		return err
	}
	s.quitOnClose = enabled
	return nil
}

func (setting buildSetting) read(db modeler) (int, error) {
	value, err := db.Model("app_setting").Where("key", setting.key).Value("value")
	if err != nil {
		return 0, err
	}
	limit, err := strconv.Atoi(value.String())
	if err != nil || limit < 1 || limit > setting.max {
		return 0, fmt.Errorf("%s必须是 1 至 %d 的整数", setting.label, setting.max)
	}
	return limit, nil
}

func (setting buildSetting) save(ctx context.Context, db gdb.DB, value int) error {
	if value < 1 || value > setting.max {
		return fmt.Errorf("%s必须是 1 至 %d 的整数", setting.label, setting.max)
	}
	_, err := db.Exec(ctx, `
		INSERT INTO app_setting (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, setting.key, value)
	return err
}

func (s *Studio) BuildConcurrency() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buildConcurrency
}

func (s *Studio) SetBuildConcurrency(ctx context.Context, limit int) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if err := buildConcurrencySetting.save(ctx, s.db, limit); err != nil {
		return err
	}
	s.applyBuildConcurrency(limit)
	return nil
}

// applyBuildConcurrency 在配置提交后更新调度器。调用方必须持有 settingsMu。
func (s *Studio) applyBuildConcurrency(limit int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.buildConcurrency
	s.buildConcurrency = limit
	if limit > previous && !s.closed {
		s.pump()
	}
}

func (s *Studio) BuildTimeoutMinutes() int {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.buildTimeoutMinutes
}

func (s *Studio) SetBuildTimeoutMinutes(ctx context.Context, minutes int) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if err := buildTimeoutSetting.save(ctx, s.db, minutes); err != nil {
		return err
	}
	s.buildTimeoutMinutes = minutes
	return nil
}

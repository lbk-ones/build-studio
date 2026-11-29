package studio

import "context"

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

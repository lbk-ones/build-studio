//go:build !windows

package desktop

import "context"

func (s *Service) restartStagedUpdate(ctx context.Context) error {
	return s.app.Updater.Restart(ctx)
}

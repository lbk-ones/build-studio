package desktop

import (
	"context"

	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	"build-studio/internal/studio"
	p "build-studio/pkg/agentprotocol"
)

func (s *Service) DatabaseProfiles() ([]studio.DatabaseProfile, error) {
	return s.core.DatabaseProfiles()
}
func (s *Service) DatabaseSave(ctx context.Context, settings studio.DatabaseSettings) (studio.DatabaseProfile, error) {
	return s.core.DatabaseSave(ctx, settings)
}
func (s *Service) DatabaseRemove(id string) error { return s.core.DatabaseRemove(id) }

func (s *Service) DatabaseDrivers(ctx context.Context, agentID string) ([]dbdrivers.Driver, error) {
	return s.core.DatabaseDrivers(ctx, agentID)
}
func (s *Service) DatabaseInstall(ctx context.Context, agentID, driverID string) error {
	return s.core.DatabaseInstall(ctx, agentID, driverID, func(progress agentwire.DatabaseDownload) {
		s.app.Event.Emit("database:driver", progress)
	})
}

// SQL errors include the driver code, SQLState and the current transaction
// state. Preserve the full response for the editor, even on statement failure.
func databaseResponse(value p.DBResponse, err error) (p.DBResponse, error) {
	if value.Error != "" {
		return value, nil
	}
	return value, err
}

func (s *Service) DatabaseTest(ctx context.Context, settings studio.DatabaseSettings) (p.DBResponse, error) {
	return databaseResponse(s.core.DatabaseTest(ctx, settings))
}
func (s *Service) DatabaseOpen(ctx context.Context, id string) (p.DBResponse, error) {
	return databaseResponse(s.core.DatabaseOpen(ctx, id))
}
func (s *Service) DatabaseRun(ctx context.Context, id string, req p.DBRequest) (p.DBResponse, error) {
	return databaseResponse(s.core.DatabaseRun(ctx, id, req))
}
func (s *Service) DatabaseClose(ctx context.Context, id string) error {
	return s.core.DatabaseClose(ctx, id)
}
func (s *Service) DatabaseCancel(id string) error          { return s.core.DatabaseCancel(id) }
func (s *Service) DatabaseNotes(id string) (string, error) { return s.core.DatabaseNotes(id) }
func (s *Service) DatabaseSaveNotes(ctx context.Context, id, notes string) error {
	return s.core.DatabaseSaveNotes(ctx, id, notes)
}

package desktop

import (
	"context"

	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	"build-studio/internal/queryclock"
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
	start := queryclock.Now()
	res, err := s.core.DatabaseRun(ctx, id, req)
	if res.Timing != nil {
		res.Timing.DesktopUS = queryclock.Since(start).Microseconds()
	}
	return databaseResponse(res, err)
}
func (s *Service) DatabaseClose(ctx context.Context, id string) error {
	return s.core.DatabaseClose(ctx, id)
}
func (s *Service) DatabaseCancel(id string) error          { return s.core.DatabaseCancel(id) }
func (s *Service) DatabaseNotes(id string) (string, error) { return s.core.DatabaseNotes(id) }
func (s *Service) DatabaseSaveNotes(ctx context.Context, id, notes string) error {
	return s.core.DatabaseSaveNotes(ctx, id, notes)
}

func (s *Service) DatabaseScripts(profileID string) ([]studio.SQLScript, error) {
	return s.core.DatabaseScripts(profileID)
}
func (s *Service) DatabaseReadScript(profileID, id string) (studio.SQLScript, error) {
	return s.core.DatabaseReadScript(profileID, id)
}
func (s *Service) DatabaseMarkScriptOpened(ctx context.Context, profileID, id, revision string) error {
	return s.core.DatabaseMarkScriptOpened(ctx, profileID, id, revision)
}
func (s *Service) DatabaseStoreScript(ctx context.Context, script studio.SQLScript) (studio.SQLScript, error) {
	return s.core.DatabaseStoreScript(ctx, script)
}
func (s *Service) DatabaseDeleteScript(ctx context.Context, profileID, id, revision string) error {
	return s.core.DatabaseDeleteScript(ctx, profileID, id, revision)
}

func (s *Service) DatabasePickFile() (string, error) {
	return dialogSelection(s.app.Dialog.OpenFile().SetTitle("选择本机数据库文件").CanChooseFiles(true).CanChooseDirectories(false).AttachToWindow(s.window).PromptForSingleSelection())
}

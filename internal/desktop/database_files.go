package desktop

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"build-studio/internal/dbfile"
	"build-studio/internal/studio"
)

func (s *Service) databaseProgress(progress studio.DatabaseFileProgress) {
	s.app.Event.Emit("database:file", progress)
}

func (s *Service) DatabaseExport(ctx context.Context, req studio.DatabaseExport) (*studio.DatabaseFileProgress, error) {
	name := req.Name
	if !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, "\\/:*?\"<>|\r\n\x00") || len(name) > 150 {
		name = "result"
	}
	if req.Options.Format != "csv" && req.Options.Format != "json" {
		return nil, errors.New("请选择 CSV 或 JSON 文件格式")
	}
	ext := "." + req.Options.Format
	path, err := dialogSelection(s.app.Dialog.SaveFile().SetFilename(name+ext).
		AddFilter(strings.ToUpper(req.Options.Format), "*"+ext).
		AttachToWindow(s.window).PromptForSingleSelection())
	if err != nil || path == "" {
		return nil, err
	}
	value, err := s.core.DatabaseExport(ctx, path, req, s.databaseProgress)
	return &value, err
}

// Native file dialogs authorize a single file. The webview can identify that
// file later by token, but cannot supply an arbitrary local filesystem path.
func (s *Service) DatabasePreview(options dbfile.Options) (*studio.DatabasePreview, error) {
	if options.Format != "csv" && options.Format != "json" {
		return nil, errors.New("请选择 CSV 或 JSON 文件格式")
	}
	filter := "*.csv;*.tsv;*.txt"
	if options.Format == "json" {
		filter = "*.json"
	}
	path, err := dialogSelection(s.app.Dialog.OpenFile().SetTitle("选择导入文件").AddFilter(strings.ToUpper(options.Format), filter).
		CanChooseFiles(true).CanChooseDirectories(false).AttachToWindow(s.window).PromptForSingleSelection())
	if err != nil || path == "" {
		return nil, err
	}
	src, view, err := studio.PreviewDatabaseFile(path, options)
	if err != nil {
		return nil, err
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	if s.dbSources == nil {
		s.dbSources = make(map[string]*studio.DatabaseSource)
	}
	if len(s.dbSources) >= 32 {
		return nil, errors.New("打开的预览过多，请先关闭未使用的导入窗口")
	}
	s.dbSources[view.Token] = src
	return &view, nil
}

func (s *Service) DatabaseForgetFile(token string) {
	s.fileMu.Lock()
	delete(s.dbSources, token)
	s.fileMu.Unlock()
}

func (s *Service) DatabaseImport(ctx context.Context, req studio.DatabaseImport) (studio.DatabaseFileProgress, error) {
	s.fileMu.Lock()
	source := s.dbSources[req.Token]
	s.fileMu.Unlock()
	return s.core.DatabaseImport(ctx, source, req, s.databaseProgress)
}

func (s *Service) DatabaseStopTransfer(sessionID string) { s.core.DatabaseStopTransfer(sessionID) }

func (s *Service) DatabaseMockPreview(ctx context.Context, req studio.DatabaseMock) (studio.DatabaseMockPreview, error) {
	return s.core.DatabaseMockPreview(ctx, req)
}

func (s *Service) DatabaseMock(ctx context.Context, req studio.DatabaseMock) studio.DatabaseFileProgress {
	// A rejected bridge call would discard the transaction and partial-write
	// status. Operational failures arrive in the same result as cancellation.
	progress, _ := s.core.DatabaseMock(ctx, req, s.databaseProgress)
	return progress
}

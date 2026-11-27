package desktop

import (
	"build-studio/internal/studio"
	"context"
	"fmt"
	"path/filepath"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type DesktopInfo struct {
	Platform string `json:"platform"`
	DataDir  string `json:"dataDir"`
	Tray     bool   `json:"tray"`
	Version  string `json:"version"`
}

type Service struct {
	core   *studio.Studio
	app    *application.App
	window *application.WebviewWindow
	tray   bool
	quit   func()
}

func New(core *studio.Studio, app *application.App, window *application.WebviewWindow, tray bool, quit func()) *Service {
	return &Service{core: core, app: app, window: window, tray: tray, quit: quit}
}

func (s *Service) Info() DesktopInfo {
	return DesktopInfo{Platform: runtime.GOOS, DataDir: s.core.Root(), Tray: s.tray, Version: "0.1.0"}
}

func (s *Service) PickFolder() (string, error) {
	return s.app.Dialog.OpenFile().SetTitle("选择项目目录").CanChooseFiles(false).
		CanChooseDirectories(true).AttachToWindow(s.window).PromptForSingleSelection()
}

func (s *Service) Quit(action string) error {
	switch action {
	case "tray":
		if !s.tray {
			return fmt.Errorf("当前平台未启用系统托盘")
		}
		s.window.Hide()
	case "exit":
		s.quit()
	default:
		return fmt.Errorf("未知窗口操作")
	}
	return nil
}

func (s *Service) Overview() (studio.Overview, error)  { return s.core.Overview() }
func (s *Service) Projects() ([]studio.Project, error) { return s.core.Projects() }
func (s *Service) Import(ctx context.Context, r studio.ImportRequest) (studio.Project, error) {
	return s.core.Import(ctx, r)
}
func (s *Service) SaveProject(p studio.Project) (studio.Project, error) { return s.core.SaveProject(p) }
func (s *Service) DeleteProject(id string) error                        { return s.core.DeleteProject(id) }
func (s *Service) Pipelines() ([]studio.Pipeline, error)                { return s.core.Pipelines() }
func (s *Service) SavePipeline(p studio.Pipeline) (studio.Pipeline, error) {
	return s.core.SavePipeline(p)
}
func (s *Service) CreateProjectPipeline(projectID string, p studio.Pipeline) (studio.Pipeline, error) {
	return s.core.CreateProjectPipeline(projectID, p)
}
func (s *Service) DeletePipeline(id string) error              { return s.core.DeletePipeline(id) }
func (s *Service) PipelineTags() ([]studio.PipelineTag, error) { return s.core.PipelineTags() }
func (s *Service) SavePipelineTag(tag studio.PipelineTag) (studio.PipelineTag, error) {
	return s.core.SavePipelineTag(tag)
}
func (s *Service) DeletePipelineTag(id string) error         { return s.core.DeletePipelineTag(id) }
func (s *Service) Components() []studio.Component            { return s.core.Components() }
func (s *Service) Tools() ([]studio.Tool, error)             { return s.core.Tools() }
func (s *Service) AddTool(item studio.ToolDefinition) error  { return s.core.AddTool(item) }
func (s *Service) Credentials() ([]studio.Credential, error) { return s.core.Credentials() }
func (s *Service) SaveCredential(request studio.CredentialRequest) (studio.Credential, error) {
	return s.core.SaveCredential(request)
}
func (s *Service) DeleteCredential(id string) error { return s.core.DeleteCredential(id) }
func (s *Service) SetTool(name, path string) error  { return s.core.SetTool(name, path) }
func (s *Service) AddToolVersion(name, version, path string) error {
	return s.core.AddToolVersion(name, version, path)
}
func (s *Service) SetToolVersion(name, version string) error {
	return s.core.SetToolVersion(name, version)
}
func (s *Service) InstallToolVersions(ctx context.Context, name string, versions []string) error {
	return s.core.InstallToolVersions(ctx, name, versions)
}
func (s *Service) CancelToolInstall(name string) { s.core.CancelToolInstall(name) }
func (s *Service) CheckTool(ctx context.Context, name string) (studio.Tool, error) {
	return s.core.CheckTool(ctx, name)
}
func (s *Service) Preview(ctx context.Context, r studio.RunRequest) (studio.Plan, error) {
	return s.core.Preview(ctx, r)
}
func (s *Service) Start(ctx context.Context, r studio.RunRequest) (studio.Execution, error) {
	return s.core.Start(ctx, r)
}
func (s *Service) Cancel(id string) error                        { return s.core.Cancel(id) }
func (s *Service) Executions() ([]studio.Execution, error)       { return s.core.Executions() }
func (s *Service) Execution(id string) (studio.Execution, error) { return s.core.Execution(id) }
func (s *Service) ReadLog(id string, offset int64) (studio.LogPage, error) {
	return s.core.ReadLog(id, offset)
}
func (s *Service) ExportLog(id string) error {
	path, err := s.app.Dialog.SaveFile().SetFilename("build-" + id[:min(len(id), 8)] + ".txt").
		AttachToWindow(s.window).PromptForSingleSelection()
	if err != nil || path == "" {
		return err
	}
	return s.core.ExportLog(id, path)
}
func (s *Service) Artifacts() ([]studio.Artifact, error) { return s.core.Artifacts() }
func (s *Service) ArtifactGroups(ctx context.Context, executionID string) ([]studio.ArtifactGroup, error) {
	return s.core.ArtifactGroups(ctx, executionID)
}
func (s *Service) DeleteArtifact(ctx context.Context, id string) error {
	return s.core.DeleteArtifact(ctx, id)
}
func (s *Service) DeleteAllArtifacts(ctx context.Context) (int, error) {
	return s.core.DeleteAllArtifacts(ctx)
}
func (s *Service) OpenArtifactFolder(id string) error {
	item, err := s.core.Artifact(id)
	if err != nil {
		return err
	}
	return s.app.Browser.OpenFile(filepath.Dir(item.Path))
}
func (s *Service) OpenDataFolder() error { return s.app.Browser.OpenFile(s.core.Root()) }

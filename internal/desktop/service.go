package desktop

import (
	"build-studio/internal/studio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// DesktopInfo 是前端读取的桌面运行信息，包含平台、实际数据目录、托盘能力和应用版本。
// 字段通过 JSON 传给界面，平台值使用 Go 的操作系统标识。
type DesktopInfo struct {
	Platform            string `json:"platform"`
	DataDir             string `json:"dataDir"`
	Tray                bool   `json:"tray"`
	Version             string `json:"version"`
	UpdatesEnabled      bool   `json:"updatesEnabled"`
	AutostartSupported  bool   `json:"autostartSupported"`
	QuitOnClose         bool   `json:"quitOnClose"`
	BuildConcurrency    int    `json:"buildConcurrency"`
	BuildTimeoutMinutes int    `json:"buildTimeoutMinutes"`
}

// Service 是注册到 Wails 的桌面服务。项目、流水线和执行请求交由 Studio 处理，
// 窗口、原生对话框和系统文件管理器由 Wails 提供。
type Service struct {
	core          *studio.Studio
	app           *application.App
	window        *application.WebviewWindow
	tray          bool
	quit          func()
	updateMu      sync.Mutex
	updateDigest  string
	certMu        sync.Mutex
	generatedCert *studio.AgentCertificate
	fileMu        sync.Mutex
	dbSources     map[string]*studio.DatabaseSource
}

// New 创建待注册的桌面服务，绑定构建引擎、Wails 应用和主窗口。
// tray 由启动入口提供，quit 由启动入口负责发起应用退出。
func New(core *studio.Studio, app *application.App, window *application.WebviewWindow, tray bool, quit func()) *Service {
	if core != nil && app != nil {
		core.SetDatabaseExpired(func(id string) { app.Event.Emit("database:expired", id) })
	}
	return &Service{
		core:   core,
		app:    app,
		window: window,
		tray:   tray,
		quit:   quit,
	}
}

// Info 返回当前平台、构建引擎使用的数据目录、系统托盘开关和应用版本。
func (s *Service) Info() DesktopInfo {
	return DesktopInfo{
		Platform:            runtime.GOOS,
		DataDir:             s.core.Root(),
		Tray:                s.tray,
		Version:             Version,
		UpdatesEnabled:      isReleaseBuild(),
		AutostartSupported:  runtime.GOOS == "windows" && isReleaseBuild(),
		QuitOnClose:         s.core.QuitOnClose(),
		BuildConcurrency:    s.core.BuildConcurrency(),
		BuildTimeoutMinutes: s.core.BuildTimeoutMinutes(),
	}
}

// SetQuitOnClose 保存当前工作区的窗口关闭行为。
func (s *Service) SetQuitOnClose(ctx context.Context, enabled bool) error {
	return s.core.SetQuitOnClose(ctx, enabled)
}

// SetBuildConcurrency 保存控制端可以同时运行的本机构建数量。
func (s *Service) SetBuildConcurrency(ctx context.Context, limit int) error {
	return s.core.SetBuildConcurrency(ctx, limit)
}

// SetBuildTimeoutMinutes 保存新提交构建的整体时限，单位为分钟。
func (s *Service) SetBuildTimeoutMinutes(ctx context.Context, minutes int) error {
	return s.core.SetBuildTimeoutMinutes(ctx, minutes)
}

// PickFolder 在主窗口上打开原生目录选择框，供导入本地项目时选择一个目录。
// 返回选择的路径或对话框错误，后续由 Import 校验目录并登记项目。
func (s *Service) PickFolder() (string, error) {
	return dialogSelection(s.app.Dialog.OpenFile().SetTitle("选择项目目录").CanChooseFiles(false).
		CanChooseDirectories(true).AttachToWindow(s.window).PromptForSingleSelection())
}

// Quit 根据前端提交的 action 处理关窗操作。tray 在启用托盘时隐藏窗口，后台任务继续运行。
// exit 遵循窗口关闭设置。quit 对应用户明确确认的退出程序操作。
func (s *Service) Quit(action string) error {
	switch action {
	case "quit":
		s.quit()
	case "tray":
		if !s.tray {
			return fmt.Errorf("当前平台未启用系统托盘")
		}
		s.window.Hide()
	case "exit":
		if s.tray && !s.core.QuitOnClose() {
			s.window.Hide()
		} else {
			s.quit()
		}
	default:
		return fmt.Errorf("未知窗口操作")
	}
	return nil
}

// Overview 返回首页所需的项目、最近执行、运行和排队数量、制品统计及近七天趋势。
func (s *Service) Overview() (studio.Overview, error) { return s.core.Overview() }

// Projects 按项目管理中的顺序读取已登记项目。
func (s *Service) Projects() ([]studio.Project, error) { return s.core.Projects() }

// MoveProject 保存项目相对于目标项目的位置。
func (s *Service) MoveProject(ctx context.Context, projectID, anchorID string, after bool) error {
	return s.core.MoveProject(ctx, projectID, anchorID, after)
}

func (s *Service) MoveProjectInGroup(ctx context.Context, projectID, anchorID string, after bool) error {
	return s.core.MoveProjectInGroup(ctx, projectID, anchorID, after)
}

// Import 根据请求登记本地目录，或先克隆 Git 仓库再登记项目。
// ctx 随调用传入构建引擎，可用于取消克隆和导入期间的 Git 状态查询。
func (s *Service) Import(ctx context.Context, r studio.ImportRequest) (studio.Project, error) {
	return s.core.Import(ctx, r)
}

// ProjectImportHistory 返回添加项目时可以复用的最近来源。
func (s *Service) ProjectImportHistory(ctx context.Context) ([]studio.ProjectImportSource, error) {
	return s.core.ProjectImportHistory(ctx)
}

// SaveProject 更新项目名称、工作目录、关联流水线等可编辑设置，并返回保存后的项目。
// 核心服务会保留原有的项目来源和根目录，校验工作目录及关联流水线。
func (s *Service) SaveProject(p studio.Project) (studio.Project, error) { return s.core.SaveProject(p) }

func (s *Service) CopyProject(sourceID string, p studio.Project) (studio.Project, error) {
	return s.core.CopyProject(sourceID, p)
}

// DeleteProject 按 ID 删除项目登记。
func (s *Service) DeleteProject(id string) error { return s.core.DeleteProject(id) }

// Pipelines 返回自定义流水线的当前版本及内置模板，供列表和编辑器使用。
func (s *Service) Pipelines() ([]studio.Pipeline, error) { return s.core.Pipelines() }

// SavePipeline 创建自定义流水线或保存现有流水线的新版本。
// 更新时核心服务校验提交的版本号，检测编辑期间发生的其他保存。
func (s *Service) SavePipeline(p studio.Pipeline) (studio.Pipeline, error) {
	return s.core.SavePipeline(p)
}

func (s *Service) PipelineHistory(pipelineID string) ([]studio.Pipeline, error) {
	return s.core.PipelineHistory(pipelineID)
}

func (s *Service) RestorePipelineVersion(pipelineID string, version, currentVersion int) (studio.Pipeline, error) {
	return s.core.RestorePipelineVersion(pipelineID, version, currentVersion)
}

// CreateProjectPipeline 新建一条流水线，并将它登记为 projectID 所指项目的专属流水线。
// 传入的流水线必须是新定义，创建和项目关联由核心服务在同一事务完成。
func (s *Service) CreateProjectPipeline(projectID string, p studio.Pipeline) (studio.Pipeline, error) {
	return s.core.CreateProjectPipeline(projectID, p)
}

// DeletePipeline 按 ID 删除自定义流水线。若它仍是项目的构建流水线或执行工作流，核心服务会返回错误。
func (s *Service) DeletePipeline(id string) error { return s.core.DeletePipeline(id) }

// PipelineTags 按登记顺序返回流水线标签，供编辑器选择。
func (s *Service) PipelineTags() ([]studio.PipelineTag, error) { return s.core.PipelineTags() }

// SavePipelineTag 创建或更新流水线标签。核心服务校验名称及标签标识，并返回保存后的标签。
func (s *Service) SavePipelineTag(tag studio.PipelineTag) (studio.PipelineTag, error) {
	return s.core.SavePipelineTag(tag)
}

// DeletePipelineTag 删除指定标签。默认开发标签和仍被流水线引用的标签会触发错误。
func (s *Service) DeletePipelineTag(id string) error { return s.core.DeletePipelineTag(id) }

// GlobalVariables 返回工作区的默认变量、自定义变量及其原始值。
func (s *Service) GlobalVariables(ctx context.Context) ([]studio.GlobalVariable, error) {
	return s.core.GlobalVariables(ctx)
}

// SaveGlobalVariable 新建或更新供流水线预览使用的自定义变量。
func (s *Service) SaveGlobalVariable(ctx context.Context, variable studio.GlobalVariable) (studio.GlobalVariable, error) {
	return s.core.SaveGlobalVariable(ctx, variable)
}

// DeleteGlobalVariable 删除指定的自定义变量。默认变量受保护。
func (s *Service) DeleteGlobalVariable(ctx context.Context, id string) error {
	return s.core.DeleteGlobalVariable(ctx, id)
}

// Components 返回流水线编辑器可用的步骤组件定义，例如命令、脚本和归档。
func (s *Service) Components() []studio.Component { return s.core.Components() }

// Tools 返回工具目录及各工具的当前解析路径、已登记版本和可安装的预设版本。
func (s *Service) Tools() ([]studio.Tool, error) { return s.core.Tools() }

// AddTool 登记自定义工具及其可执行文件路径。未提供版本检测参数时，核心服务使用 --version。
func (s *Service) AddTool(item studio.ToolDefinition) error { return s.core.AddTool(item) }

// Credentials 返回可供项目导入和流水线选择的凭证元数据。密码、令牌和私钥保存在凭证存储中。
func (s *Service) Credentials() ([]studio.Credential, error) { return s.core.Credentials() }

// SaveCredential 创建或更新凭证，核心服务负责校验请求并加密保存敏感字段。
// 返回值包含凭证元数据和新的修订号，供后续编辑或执行计划引用。
func (s *Service) SaveCredential(request studio.CredentialRequest) (studio.Credential, error) {
	return s.core.SaveCredential(request)
}

// DeleteCredential 按 ID 删除凭证。流水线仍在引用该凭证时，核心服务会返回错误。
func (s *Service) DeleteCredential(id string) error { return s.core.DeleteCredential(id) }

// SetTool 配置工具的全局可执行文件路径。空路径会清除显式配置，恢复核心服务的自动查找。
func (s *Service) SetTool(name, path string) error { return s.core.SetTool(name, path) }

// AddToolVersion 为指定工具登记已经存在的本地可执行文件及其版本号。
func (s *Service) AddToolVersion(name, version, path string) error {
	return s.core.AddToolVersion(name, version, path)
}

// SetToolVersion 将某个已登记且路径可用的版本设为工具的全局默认版本。
func (s *Service) SetToolVersion(name, version string) error {
	return s.core.SetToolVersion(name, version)
}

// InstallToolVersions 按当前平台的预设安装指定工具版本，安装期间响应 ctx 和显式取消。
// 同一工具同时只允许一次安装，单个版本失败后仍会尝试其余选定版本并汇总错误。
func (s *Service) InstallToolVersions(ctx context.Context, name string, versions []string) error {
	return s.core.InstallToolVersions(ctx, name, versions)
}

// CancelToolInstall 请求取消指定工具正在进行的安装。当前无安装任务时直接返回。
func (s *Service) CancelToolInstall(name string) { s.core.CancelToolInstall(name) }

// CheckTool 解析工具当前使用的可执行文件并运行版本检测命令，返回路径和检测到的版本信息。
func (s *Service) CheckTool(ctx context.Context, name string) (studio.Tool, error) {
	return s.core.CheckTool(ctx, name)
}

// CheckAllTools 检测所有已找到的工具及已登记的可用版本。
func (s *Service) CheckAllTools(ctx context.Context) ([]studio.Tool, error) {
	return s.core.CheckAllTools(ctx)
}

// Preview 为项目构建、独立流水线、历史重跑或关联工作流生成执行计划。
// 计划中的 Problems 用于展示配置问题，Approval 供用户确认后提交给 Start。
func (s *Service) Preview(ctx context.Context, r studio.RunRequest) (studio.Plan, error) {
	return s.core.Preview(ctx, r)
}

// Start 提交已确认的执行请求。核心服务重新生成计划并校验 Approval，校验通过后返回已入队的执行记录。
func (s *Service) Start(ctx context.Context, r studio.RunRequest) (studio.Execution, error) {
	return s.core.Start(ctx, r)
}

// Cancel 按执行 ID 请求取消排队中或已开始的任务，最终执行状态可通过 Execution 查询。
func (s *Service) Cancel(id string) error { return s.core.Cancel(id) }

// Executions 返回历史执行列表，按创建时间从新到旧排列。
func (s *Service) Executions() ([]studio.Execution, error) { return s.core.Executions() }

// ExecutionPage 返回执行中心当前页的记录及匹配总数。
func (s *Service) ExecutionPage(ctx context.Context, page int, status, projectID, keyword string) (studio.ExecutionPage, error) {
	return s.core.ExecutionPage(ctx, page, status, projectID, keyword)
}

// Execution 按 ID 返回一条执行记录，包括当前任务状态和各步骤的结果。
func (s *Service) Execution(id string) (studio.Execution, error) { return s.core.Execution(id) }

// ReadLog 从指定字节偏移读取一页执行日志。前端可使用返回的 Offset 继续读取新增内容。
func (s *Service) ReadLog(id string, offset int64) (studio.LogPage, error) {
	return s.core.ReadLog(id, offset)
}

// ExportLog 打开绑定主窗口的保存对话框，取执行 ID 的前八个字符生成默认 TXT 文件名。
// 对话框返回空路径时结束操作。选定路径后，由核心服务将日志导出到新文件。
func (s *Service) ExportLog(id string) error {
	path, err := dialogSelection(s.app.Dialog.SaveFile().SetFilename("build-" + id[:min(len(id), 8)] + ".txt").
		AttachToWindow(s.window).PromptForSingleSelection())
	if err != nil || path == "" {
		return err
	}
	return s.core.ExportLog(id, path)
}

// Artifacts 返回所有已登记制品，按创建时间从新到旧排列。
func (s *Service) Artifacts() ([]studio.Artifact, error) { return s.core.Artifacts() }

// ArtifactGroups 按执行记录分组返回制品，包含项目名称、执行编号和组内文件总大小。
// executionID 为空时返回所有分组，否则只查询该次执行的制品。
func (s *Service) ArtifactGroups(ctx context.Context, executionID string) ([]studio.ArtifactGroup, error) {
	return s.core.ArtifactGroups(ctx, executionID)
}

// DeleteArtifact 按制品 ID 删除归档文件和数据库记录，ctx 传入核心删除流程。
func (s *Service) DeleteArtifact(ctx context.Context, id string) error {
	return s.core.DeleteArtifact(ctx, id)
}

// DeleteAllArtifacts 清理全部归档文件及对应的制品记录，返回删除的记录数。
func (s *Service) DeleteAllArtifacts(ctx context.Context) (int, error) {
	return s.core.DeleteAllArtifacts(ctx)
}

// OpenArtifactFolder 按制品 ID 查找归档路径，再通过系统文件管理器打开文件所在目录。
func (s *Service) OpenArtifactFolder(id string) error {
	item, err := s.core.Artifact(id)
	if err != nil {
		return err
	}
	return s.openFolder(filepath.Dir(item.Path))
}

// OpenDataFolder 通过系统文件管理器打开当前构建引擎的数据根目录。
func (s *Service) OpenDataFolder() error { return s.openFolder(s.core.Root()) }

func (s *Service) openFolder(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("路径不是目录：%s", path)
	}
	if runtime.GOOS == "windows" {
		// An explicit directory separator prevents Windows resolving a sibling .exe.
		cmd := exec.Command("explorer.exe", filepath.Clean(path)+string(filepath.Separator))
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
	return s.app.Browser.OpenFile(path)
}

func (s *Service) ExportEnvironment(ctx context.Context, password string) (bool, error) {
	path, err := dialogSelection(s.app.Dialog.SaveFile().SetFilename("BuildStudio-environment.zip").
		AddFilter("Build Studio 环境备份", "*.zip").AttachToWindow(s.window).PromptForSingleSelection())
	if err != nil || path == "" {
		return false, err
	}
	if !strings.EqualFold(filepath.Ext(path), ".zip") {
		path += ".zip"
	}
	err = s.core.ExportEnvironment(ctx, path, password)
	return err == nil, err
}

func (s *Service) ImportEnvironment(ctx context.Context, password string) (bool, error) {
	path, err := dialogSelection(s.app.Dialog.OpenFile().SetTitle("导入环境配置").
		AddFilter("Build Studio 环境备份", "*.zip").AttachToWindow(s.window).PromptForSingleSelection())
	if err != nil || path == "" {
		return false, err
	}
	err = s.core.ImportEnvironment(ctx, path, password)
	return err == nil, err
}

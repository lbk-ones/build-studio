package main

import (
	"build-studio/internal/desktop"
	"build-studio/internal/studio"
	"embed"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var icon []byte

func main() {
	startHidden := isAutostartLaunch(os.Args)
	root := os.Getenv("BUILD_STUDIO_HOME")
	if startHidden && len(os.Args) > 2 && filepath.IsAbs(os.Args[2]) {
		root = os.Args[2]
	}
	if root == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		root = filepath.Join(config, "BuildStudio")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		log.Fatal(err)
	}

	output := io.Writer(os.Stderr)
	logFile, err := openAppLog(root)
	if err != nil {
		log.Printf("打开应用日志失败: %v", err)
	} else {
		defer logFile.Close()
		output = io.MultiWriter(logFile, os.Stderr)
		log.SetOutput(output)
	}

	var window *application.WebviewWindow
	var core *studio.Studio
	var quitting atomic.Bool
	instanceID := "com.buildstudio.desktop"
	if os.Getenv("BUILD_STUDIO_DEV") == "1" {
		instanceID = "com.buildstudio.desktop.dev"
	}
	// Some Linux desktop environments have no system tray.
	traySupported := runtime.GOOS != "linux"
	app := application.New(application.Options{
		Name:        "Build Studio",
		Description: "本地构建与发布工作台",
		Icon:        icon,
		Logger:      slog.New(slog.NewTextHandler(output, nil)),
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: instanceID,
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				if window != nil && !isAutostartLaunch(data.Args) {
					window.Show()
					window.Focus()
				}
			},
		},
		ShouldQuit: func() bool {
			if quitting.Load() || core == nil || !core.Busy() {
				return true
			}
			window.Show()
			appEventClose(window)
			return false
		},
	})
	core, err = studio.Open(root, func() { app.Event.Emit("studio:changed") })
	if err != nil {
		log.Fatalf("启动 Build Studio v%s 失败: %v", desktop.Version, err)
	}
	defer core.Close()
	if address := os.Getenv("BUILD_STUDIO_AGENT_LISTEN"); address != "" {
		host := os.Getenv("BUILD_STUDIO_AGENT_HOST")
		if host == "" {
			host = "localhost"
		}
		if err := core.StartAgentGateway(address, host); err != nil {
			log.Printf("启动 Agent 网关失败: %v", err)
		}
	}
	if err := desktop.ConfigureUpdater(app); err != nil {
		log.Printf("初始化更新器: %v", err)
	}
	core.SetDesktopNotifier(func(title, message string) {
		go app.Dialog.Info().SetTitle(title).SetMessage(message).Show()
	})

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "Build Studio",
		URL:              "/",
		Width:            1352,
		Height:           900,
		MinWidth:         920,
		MinHeight:        620,
		Hidden:           startHidden,
		Frameless:        runtime.GOOS != "darwin",
		BackgroundColour: application.NewRGB(247, 248, 252),
		Mac: application.MacWindow{
			TitleBar: application.MacTitleBarHiddenInset,
		},
	})
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if quitting.Load() {
			return
		}
		if traySupported && !core.QuitOnClose() {
			event.Cancel()
			window.Hide()
		} else if core.Busy() {
			event.Cancel()
			appEventClose(window)
		}
	})

	quit := func() {
		quitting.Store(true)
		app.Quit()
	}
	if traySupported {
		showWindow := func() {
			window.Show()
			if window.IsMinimised() {
				window.UnMinimise()
			}
			window.Focus()
		}
		menu := app.NewMenu()
		menu.Add("打开 Build Studio").OnClick(func(*application.Context) { showWindow() })
		menu.Add("退出").OnClick(func(*application.Context) { quit() })
		app.SystemTray.New().SetIcon(icon).SetMenu(menu).OnClick(showWindow)
	}
	service := desktop.New(core, app, window, traySupported, quit)
	app.RegisterService(application.NewService(service))
	if err := app.Run(); err != nil {
		log.Printf("Build Studio 运行失败: %v", err)
	}
}

func isAutostartLaunch(args []string) bool {
	return runtime.GOOS == "windows" && len(args) > 1 && args[1] == desktop.AutostartArgument
}

func openAppLog(root string) (*os.File, error) {
	dir := filepath.Join(root, "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, "app.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
}

func appEventClose(window *application.WebviewWindow) {
	window.EmitEvent("studio:close-request")
}

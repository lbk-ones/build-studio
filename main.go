package main

import (
	"build-studio/internal/desktop"
	"build-studio/internal/studio"
	"embed"
	"log"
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
	var window *application.WebviewWindow
	var core *studio.Studio
	var quitting atomic.Bool
	app := application.New(application.Options{
		Name:        "Build Studio",
		Description: "本地构建与发布工作台",
		Icon:        icon,
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.buildstudio.desktop",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if window != nil {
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
	root := os.Getenv("BUILD_STUDIO_HOME")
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
	core, err = studio.Open(root, func() { app.Event.Emit("studio:changed") })
	if err != nil {
		log.Fatal(err)
	}
	defer core.Close()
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
		Frameless:        runtime.GOOS != "darwin",
		BackgroundColour: application.NewRGB(247, 248, 252),
		Mac: application.MacWindow{
			TitleBar: application.MacTitleBarHiddenInset,
		},
	})
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if !quitting.Load() && core.Busy() {
			event.Cancel()
			appEventClose(window)
		}
	})

	// Some Linux desktop environments have no system tray, so keep the close dialog usable without one.
	traySupported := runtime.GOOS != "linux"
	if traySupported {
		menu := app.NewMenu()
		menu.Add("打开 Build Studio").OnClick(func(*application.Context) { window.Show(); window.Focus() })
		menu.Add("退出").OnClick(func(*application.Context) { app.Quit() })
		app.SystemTray.New().SetIcon(icon).SetMenu(menu)
	}
	service := desktop.New(core, app, window, traySupported, func() {
		quitting.Store(true)
		app.Quit()
	})
	app.RegisterService(application.NewService(service))
	if err := app.Run(); err != nil {
		log.Print(err)
	}
}

func appEventClose(window *application.WebviewWindow) {
	window.EmitEvent("studio:close-request")
}

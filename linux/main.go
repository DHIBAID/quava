// Command quava-gui is the Quava desktop app: a Wails window over the
// quavad daemon's local IPC socket. All state lives in the daemon; this app
// only shows it and sends commands.
package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed res/icon.png
var icon []byte

//go:embed res/io.quava.Desktop.svg
var iconSVG []byte

// FilesDroppedEvent carries the paths of files dropped on the Files page,
// which sends them to a phone. The webview alone only sees file contents,
// not paths, so the drop is taken natively and forwarded.
const FilesDroppedEvent = "files-dropped"

func init() {
	application.RegisterEvent[string](ThemeEvent)
	application.RegisterEvent[[]string](FilesDroppedEvent)
}

func main() {
	registerDesktopEntry(icon, iconSVG)

	var window *application.WebviewWindow

	app := application.New(application.Options{
		Name:        "Quava",
		Description: "Connect your Android phone to this computer",
		Icon:        icon,
		Services: []application.Service{
			application.NewService(NewDaemonService()),
			application.NewService(&ThemeService{}),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Linux: application.LinuxOptions{
			// Matches the .desktop file name and StartupWMClass, so the dock
			// shows Quava's icon for the window.
			ApplicationID: appID,
		},
		// Launching Quava again brings the open window forward, as the GTK app did.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: appID,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if window != nil {
					window.Show()
					window.Focus()
				}
			},
		},
	})

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "Quava",
		// The page draws its own title bar (wordmark, refresh, minimise and
		// close), so the window manager's title bar would only repeat it in
		// the system theme's colours.
		Frameless:        true,
		Width:            980,
		Height:           670,
		MinWidth:         690,
		MinHeight:        470,
		BackgroundColour: application.NewRGB(26, 25, 21),
		URL:              "/",
		// Only elements marked data-file-drop-target take drops: the Files page.
		EnableFileDrop: true,
	})

	window.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		if files := event.Context().DroppedFiles(); len(files) > 0 {
			app.Event.Emit(FilesDroppedEvent, files)
		}
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

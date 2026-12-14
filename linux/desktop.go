package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const appID = "io.quava.Desktop"

// registerDesktopEntry installs the app's launcher entry and icon for the
// current user. On Wayland the desktop identifies a window by matching its
// app id to an installed .desktop file and ignores icons set on the window,
// so without this a binary run straight from a download shows a generic icon.
// The SVG is what the desktop draws at every size (dock, app grid,
// Alt-Tab); the PNG covers desktops that don't read scalable icons.
// `make install` and the packages install the same files.
func registerDesktopEntry(icon, iconSVG []byte) {
	executable, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}

	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		dataHome = filepath.Join(home, ".local", "share")
	}

	writeIfChanged(filepath.Join(dataHome, "icons", "hicolor", "192x192", "apps", appID+".png"), icon)
	writeIfChanged(filepath.Join(dataHome, "icons", "hicolor", "scalable", "apps", appID+".svg"), iconSVG)
	writeIfChanged(filepath.Join(dataHome, "applications", appID+".desktop"), []byte(desktopEntry(executable)))
}

// desktopEntry renders the launcher entry for the given executable. Exec is
// always a full path: GNOME hides entries whose program it can't find, and
// its PATH usually lacks ~/.local/bin, where make install and install.sh put
// the binary. Inside an AppImage the executable lives on a per-run mount
// (/tmp/.mount_quava-XXXXXX) that vanishes when the app exits, so the
// AppImage file itself ($APPIMAGE) is used instead.
func desktopEntry(executable string) string {
	if appImage := os.Getenv("APPIMAGE"); appImage != "" {
		executable = appImage
	}
	exec := quoteExec(executable)
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=Quava
Comment=Connect your Android phone to this computer
Exec=%s
Icon=%s
Terminal=false
Categories=Utility;Network;
StartupWMClass=%s
`, exec, appID, appID)
}

// quoteExec quotes a path for a desktop entry's Exec key when it needs it.
func quoteExec(path string) string {
	if !strings.ContainsAny(path, " \t\n\"'\\><~|&;$*?#()`") {
		return path
	}
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`)
	return `"` + replacer.Replace(path) + `"`
}

// writeIfChanged keeps launches cheap: the file is only rewritten when its content differs.
func writeIfChanged(path string, data []byte) {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("could not create %s: %v", filepath.Dir(path), err)
		return
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		log.Printf("could not write %s: %v", path, err)
	}
}

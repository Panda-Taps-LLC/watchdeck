package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Panda-Taps-LLC/watchdeck/internal/service"
)

// The macOS app (desktop/macos), where `install.sh --app` puts it, and the
// identifier its Info.plist has.
const (
	macAppPath = "Applications/Watchdeck.app"
	macAppID   = "com.pandataps.watchdeck.app"
)

// isMacApp says whether app is a directory (not a link) whose Info.plist
// names our identifier; build-app.sh writes that file as text.
func isMacApp(app string) bool {
	fi, err := os.Lstat(app)
	if err != nil || !fi.IsDir() {
		return false
	}
	b, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	return err == nil && bytes.Contains(b, []byte("<string>"+macAppID+"</string>"))
}

// planMacApp adds the step that ends and deletes the macOS app and what
// macOS keeps for it: its settings and its web view's storage, which can
// hold the dashboard's token after "Remember me". An app with that name
// that is not ours (no such identifier in its Info.plist) is left alone.
func planMacApp(p *uninstallPlan, home string, run service.Runner) {
	app := filepath.Join(home, macAppPath)
	if !isMacApp(app) {
		return
	}
	p.add(uninstallStep{
		label: "quit and delete the Mac app " + displayHome(app, home) + " and its saved settings",
		what:  "the Mac app", soft: true,
		apply: func() (string, error) {
			// Exit 1 means it was not open.
			_, _ = run.Run("/usr/bin/pkill", "-U", strconv.Itoa(os.Getuid()), "-f", "^"+app+"/Contents/MacOS/Watchdeck")
			if err := os.RemoveAll(app); err != nil {
				return "", err
			}
			lib := filepath.Join(home, "Library")
			for _, d := range []string{
				filepath.Join(lib, "WebKit", macAppID),
				filepath.Join(lib, "Caches", macAppID),
				filepath.Join(lib, "HTTPStorages", macAppID),
				filepath.Join(lib, "Preferences", macAppID+".plist"),
			} {
				if err := os.RemoveAll(d); err != nil {
					return "", err
				}
			}
			return "deleted the Mac app " + displayHome(app, home), nil
		},
	})
}

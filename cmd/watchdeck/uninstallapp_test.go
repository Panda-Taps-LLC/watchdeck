package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type recordRunner struct{ calls []string }

func (r *recordRunner) Run(name string, args ...string) (string, error) {
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	return "", nil
}

func TestUninstallRemovesMacApp(t *testing.T) {
	plist := strings.ReplaceAll(repoFile(t, "desktop", "macos", "Info.plist.in"), "{{VERSION}}", "9.9.9") // before newTestEnv leaves this directory
	e := newTestEnv(t)
	rec := &recordRunner{}
	old := serviceRunner
	serviceRunner = rec
	t.Cleanup(func() { serviceRunner = old })

	app := filepath.Join(e.home, macAppPath)
	writeFile(t, filepath.Join(app, "Contents", "Info.plist"), plist)
	saved := filepath.Join(e.home, "Library", "WebKit", macAppID, "x")
	writeFile(t, saved, "x")
	other := filepath.Join(e.home, "Applications", "Other.app", "x")
	writeFile(t, other, "x")

	c, out := testConsole("", false, false)
	if code := runUninstall(c, uninstallOptions{dryRun: true}); code != 0 || !strings.Contains(out.String(), "the Mac app ~/Applications/Watchdeck.app") {
		t.Fatalf("dry run: %d\n%s", code, out)
	}
	if _, err := os.Stat(app); err != nil || len(rec.calls) != 0 {
		t.Fatalf("a dry run changed something: %v %v", err, rec.calls)
	}

	c, out = testConsole("", false, true)
	if code := runUninstall(c, uninstallOptions{}); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, gone := range []string{app, filepath.Dir(saved)} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Errorf("%s is still there", gone)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("another app was touched: %v", err)
	}
	if !slices.ContainsFunc(rec.calls, func(s string) bool { return strings.HasPrefix(s, "/usr/bin/pkill ") && strings.Contains(s, app) }) {
		t.Errorf("the open app was not ended: %v", rec.calls)
	}
}

// TestUninstallLeavesForeignApp: an app of the same name from someone else,
// and a link, are not ours to delete.
func TestUninstallLeavesForeignApp(t *testing.T) {
	e := newTestEnv(t)
	app := filepath.Join(e.home, macAppPath)
	writeFile(t, filepath.Join(app, "Contents", "Info.plist"), "<plist><string>com.example.other</string></plist>")
	p := &uninstallPlan{}
	planMacApp(p, e.home, &recordRunner{})
	if len(p.steps) != 0 {
		t.Errorf("planned %v", p.steps[0].label)
	}
}

package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/notify"
	"github.com/Panda-Taps-LLC/watchdeck/internal/userconfig"
)

// TestSetupAsksNotify: after the autostart question, a "y" on a terminal
// saves ui.notify: true; a rerun defaults to the saved answer and "n" turns
// it off; --yes asks nothing and keeps it. Skipped where this system has no
// notifier, since setup then does not ask.
func TestSetupAsksNotify(t *testing.T) {
	if notify.System(func(string) string { return "" }) == nil {
		t.Skip("no desktop notifier on this system")
	}
	e := newTestEnv(t)
	passSelfTest(t)
	cfgPath := filepath.Join(e.cfg, "watchdeck", "config.yaml")
	state := func() (bool, bool) {
		cfg, err := userconfig.Load(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.NotifyUI()
	}
	const q = "Show a desktop notification when something new needs you (while the dashboard runs)?"

	// "y" for the rules, "y" for the hooks, "n" for autostart, "y" for notifications
	c, out := testConsole("y\ny\nn\ny\n", true, false)
	if code := runSetup(c, setupOptions{}); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if on, set := state(); !on || !set {
		t.Fatalf("notify after y: on=%v set=%v\n%s", on, set, out)
	}
	if !strings.Contains(out.String(), q+" [y/N]") || !strings.Contains(out.String(), "notifications on (saved in") {
		t.Fatalf("output:\n%s", out)
	}
	if cfg, _ := userconfig.Load(cfgPath); func() bool { on, _ := cfg.AutostartUI(); return on }() {
		t.Fatal("the notify answer changed autostart")
	}

	// rerun: Enter keeps autostart, "n" turns notifications off
	c, out = testConsole("\nn\n", true, false)
	if code := runSetup(c, setupOptions{}); code != 0 {
		t.Fatalf("rerun exit %d\n%s", code, out)
	}
	if !strings.Contains(out.String(), q+" [Y/n]") {
		t.Fatalf("default not the saved answer:\n%s", out)
	}
	if on, set := state(); on || !set {
		t.Fatalf("n did not turn notifications off:\n%s", out)
	}

	// --yes: nothing asked, the current answer named
	c, out = testConsole("", false, true)
	if code := runSetup(c, setupOptions{}); code != 0 {
		t.Fatalf("--yes exit %d\n%s", code, out)
	}
	if strings.Contains(out.String(), q) || !strings.Contains(out.String(), "desktop notifications for new items: off") {
		t.Fatalf("--yes asked or did not report:\n%s", out)
	}
}

// TestDoctorAndUninstallKnowNotify: doctor names notifications when they are
// on, and uninstall turns ui.notify off.
func TestDoctorAndUninstallKnowNotify(t *testing.T) {
	e := newTestEnv(t)
	passSelfTest(t)
	fakeServiceRunner(t)
	cfgPath := filepath.Join(e.cfg, "watchdeck", "config.yaml")
	if d := checkNamed(t, runDoctor(false), "dashboard"); strings.Contains(d.Message, "notifications") {
		t.Errorf("notifications named while off: %+v", d)
	}
	if err := userconfig.SetNotifyUI(cfgPath, true); err != nil {
		t.Fatal(err)
	}
	if d := checkNamed(t, runDoctor(false), "dashboard"); !strings.Contains(d.Message, "autostart off, notifications on") {
		t.Errorf("dashboard check %+v", d)
	}
}

func TestUninstallPlansNotifyOff(t *testing.T) {
	e := newTestEnv(t)
	installedSettings(t, e)
	cfgPath := filepath.Join(e.cfg, "watchdeck", "config.yaml")
	if err := userconfig.SetNotifyUI(cfgPath, true); err != nil {
		t.Fatal(err)
	}
	c, out := testConsole("", false, false)
	if code := runUninstall(c, uninstallOptions{}); code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out.String(), "turn ui.notify off in ") {
		t.Errorf("the plan does not name ui.notify:\n%s", out)
	}
	c, out = testConsole("y\n", true, false)
	if code := runUninstall(c, uninstallOptions{}); code != 0 {
		t.Fatalf("confirmed uninstall exit %d\n%s", code, out)
	}
	if cfg, _ := userconfig.Load(cfgPath); func() bool { on, set := cfg.NotifyUI(); return on || !set }() {
		t.Fatalf("ui.notify not turned off:\n%s", out)
	}
}

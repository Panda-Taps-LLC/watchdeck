package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/runner"
)

// A self-test that Ubuntu stopped: setup prints the commands and writes
// nothing, and doctor names the cause.
func TestSetupAndDoctorExplainABlockedSandbox(t *testing.T) {
	const cmd = "sudo apparmor_parser -r /etc/apparmor.d/bwrap-userns-restrict"
	old := selfTest
	t.Cleanup(func() { selfTest = old })
	selfTest = func(context.Context, map[string]string) runner.SelfTest {
		return runner.SelfTest{Backend: "bwrap", Probe: "python3", Blocked: true, Detail: "Ubuntu stops bubblewrap", Fix: []string{cmd}}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(k, "")
	}

	c, out := testConsole("", false, true)
	if code := runSetup(c, setupOptions{}); code != 1 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{"fail: Ubuntu stops bubblewrap\n", "     " + cmd + "\n", runner.GuideUbuntu, "nothing was changed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("setup lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out.String(), "was not denied") {
		t.Errorf("reports a check that never ran:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); err == nil {
		t.Error("settings written")
	}

	for _, ch := range runDoctor(false).Checks {
		if ch.Name == "sandbox self-test" {
			if ch.Status != statusFail || !strings.HasPrefix(ch.Message, "Ubuntu stops bubblewrap. ") {
				t.Errorf("doctor: %+v", ch)
			}
			return
		}
	}
	t.Error("doctor has no sandbox self-test")
}

// The guide has the section the messages link to, and the same commands.
func TestGuideHasTheUbuntuSection(t *testing.T) {
	b, err := os.ReadFile("../../docs/GUIDE.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\n### Ubuntu blocks bubblewrap\n", "\nsudo apparmor_parser -r /etc/apparmor.d/bwrap-userns-restrict\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("GUIDE.md lacks %q", want)
		}
	}
}

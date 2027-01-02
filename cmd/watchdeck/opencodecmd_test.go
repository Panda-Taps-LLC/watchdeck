package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpencodeInstallAndUninstall(t *testing.T) {
	e := newTestEnv(t)
	p := filepath.Join(e.cfg, "opencode", "plugins", "watchdeck.js")
	if code, out, _ := runCmd(t, "opencode", "install"); code != 0 || !strings.Contains(out, "no rule, sandbox or budget applies") {
		t.Fatalf("install: %d %q", code, out)
	}
	b, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(b), filepath.Join(e.state, "watchdeck", "agents", "opencode")) {
		t.Fatalf("plugin: %v", err)
	}
	if code, out, _ := runCmd(t, "opencode", "status"); code != 0 || !strings.Contains(out, "plugin:  installed\n") {
		t.Fatalf("status: %d %q", code, out)
	}
	if code, out, errOut := runCmd(t, "uninstall", "--yes", "--keep-binary"); code != 0 || !strings.Contains(out, "opencode/plugins/watchdeck.js") {
		t.Fatalf("uninstall: %d %q %q", code, out, errOut)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("the plugin is still there: %v", err)
	}
	if code, _, _ := runCmd(t, "opencode", "on"); code != 3 {
		t.Errorf("unknown subcommand: %d", code)
	}
}

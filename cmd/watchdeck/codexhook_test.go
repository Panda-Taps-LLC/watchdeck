package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/hook"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/settings"
)

func codexCheck(t *testing.T, hp paths.Paths) (status, msg string) {
	t.Helper()
	doctorCodex(func(_, s, f string, a ...any) { status, msg = s, f }, hp, time.Now())
	return status, msg
}

func TestCodexHookInstallDoctorUninstall(t *testing.T) {
	e := newTestEnv(t)
	hp, env, err := hostPaths()
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := codexCheck(t, hp); s != "" || codexHint(hp) != "" {
		t.Fatal("a word about Codex without Codex")
	}
	if err := os.MkdirAll(hp.CodexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if s, m := codexCheck(t, hp); s != statusPass || !strings.Contains(m, "checks nothing") || codexHint(hp) == "" {
		t.Fatalf("not installed: %s %s", s, m)
	}
	if code := enforceCodex("install"); code != 0 {
		t.Fatalf("install exit %d", code)
	}
	if codexHint(hp) != "" {
		t.Error("the hint stays after the install")
	}
	file := codexHooksFile(hp)
	if file != filepath.Join(e.home, ".codex", "hooks.json") {
		t.Fatalf("file %s", file)
	}
	if _, err := os.Stat(filepath.Join(e.claude, "settings.json")); err == nil {
		t.Error("Claude Code's settings were written")
	}
	// registered is not running: Codex waits for the person's trust
	if s, m := codexCheck(t, hp); s != statusWarn || !strings.Contains(m, "never run it") {
		t.Fatalf("installed: %s %s", s, m)
	}
	var out bytes.Buffer
	hook.Run(strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Bash","cwd":"/","tool_input":{"command":"ls"}}`), &out,
		hook.Env{Harness: hook.HarnessCodex, Home: hp.Home, StateDir: hp.StateDir, UserCfgDir: hp.ConfigDir, Environ: env})
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(hp.StateDir, hook.CodexSeenFile), later, later); err != nil {
		t.Fatal(err)
	}
	if s, m := codexCheck(t, hp); s != statusPass || !strings.Contains(m, "last ran it") {
		t.Fatalf("after a call: %s %s", s, m)
	}
	if _, err := settings.CodexInstall(file, "/gone/watchdeck"); err != nil {
		t.Fatal(err)
	}
	if s, m := codexCheck(t, hp); s != statusFail || !strings.Contains(m, "unchecked") {
		t.Fatalf("missing binary: %s %s", s, m)
	}
	p, err := planUninstall(hp, env, uninstallOptions{keepBinary: true})
	if err != nil {
		t.Fatal(err)
	}
	done := false
	for _, s := range p.steps {
		if s.what == "the Codex hook" {
			if _, err := s.apply(); err != nil {
				t.Fatal(err)
			}
			done = true
		}
	}
	if st, err := settings.CodexInspect(file); !done || err != nil || st.Count != 0 {
		t.Fatalf("uninstall: step %v, %+v, %v", done, st, err)
	}
	if code := cmdEnforce([]string{"install", "--codex", "--project"}); code != 3 {
		t.Errorf("--codex --project: exit %d", code)
	}
}

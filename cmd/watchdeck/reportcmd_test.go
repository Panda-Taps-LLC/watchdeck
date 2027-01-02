package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/copylint"
	"github.com/Panda-Taps-LLC/watchdeck/internal/report"
)

func reportCmd(a []string, o, e *bytes.Buffer) int { return cmdReport(a, o, e) }

// TestReportFirstRun: with Claude Code sessions and nothing of watchdeck's on
// the machine, the report works and leaves no file behind.
func TestReportFirstRun(t *testing.T) {
	src := fixtureASrc(t)
	e := newTestEnv(t)
	seedFixtureA(t, e, src)
	at := []string{"--days", "365", "--now", "2026-10-13T12:00:00Z"}
	code, out, errb := call(t, reportCmd, at...)
	if code != 0 || errb != "" || !strings.Contains(out, "1 session, 1 project") || !strings.Contains(out, "/Users/you/proj") {
		t.Fatalf("exit %d %s\n%s", code, errb, out)
	}
	code, share, _ := call(t, reportCmd, append(at, "--share")...)
	if code != 0 || strings.Contains(share, "/Users") || !strings.Contains(share, report.Home) {
		t.Errorf("--share: exit %d\n%s", code, share)
	}
	code, js, _ := call(t, reportCmd, append(at, "--json")...)
	var r report.Report
	if code != 0 || json.Unmarshal([]byte(js), &r) != nil || r.Sessions != 1 || r.Spend.USD <= 0 {
		t.Errorf("--json: exit %d\n%s", code, js)
	}
	for _, d := range []string{e.cfg, e.cache, e.state} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("%s was created (%v)", d, err)
		}
	}
	// the words a person reads follow the copy rules
	for _, h := range copylint.Scan("report.txt", []byte(out+share+reportUsage)) {
		t.Errorf("banned word %q in %q", h.Word, h.Text)
	}
}

// --copy puts exactly the shared text on the clipboard, only from a
// terminal, and says so when it could not.
func TestReportCopy(t *testing.T) {
	src := fixtureASrc(t)
	e := newTestEnv(t)
	seedFixtureA(t, e, src)
	oldSet, oldTTY := setClipboard, stdinIsTerminal
	t.Cleanup(func() { setClipboard, stdinIsTerminal = oldSet, oldTTY })
	var copied []string
	var fail error
	tty := true
	setClipboard = func(s string) error { copied = append(copied, s); return fail }
	stdinIsTerminal = func() bool { return tty }
	args := []string{"--days", "365", "--now", "2026-10-13T12:00:00Z", "--share"}
	_, share, _ := call(t, reportCmd, args...)
	if len(copied) != 0 {
		t.Fatal("--share alone reached the clipboard")
	}
	args = append(args, "--copy")
	code, out, errb := call(t, reportCmd, args...)
	if code != 0 || out != share || len(copied) != 1 || copied[0] != share || !strings.Contains(errb, "Copied") {
		t.Errorf("exit %d, copied %q, stderr %q\n%s", code, copied, errb, out)
	}
	fail = errNoClipboard
	if code, out, errb := call(t, reportCmd, args...); code != 1 || out != share || !strings.Contains(errb, "not copied") {
		t.Errorf("no clipboard: exit %d %q", code, errb)
	}
	copied, tty = nil, false
	if code, out, errb := call(t, reportCmd, args...); code != 1 || out != share || !strings.Contains(errb, "not copied") || len(copied) != 0 {
		t.Errorf("no terminal: exit %d %q, copied %q", code, errb, copied)
	}
}

func TestReportNothingToReport(t *testing.T) {
	newTestEnv(t)
	code, out, _ := call(t, reportCmd)
	if code != 0 || !strings.Contains(out, "No Claude Code sessions in the last 30 days under ") {
		t.Errorf("exit %d: %s", code, out)
	}
	if onWindows {
		return // no file name can hold an escape
	}
	// the shared form names no directory here either, and an escape in the
	// configured one does not reach the terminal
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir()+"/\x1b[31mred")
	if _, out, _ := call(t, reportCmd, "--share"); out != "No Claude Code sessions in the last 30 days.\n" {
		t.Errorf("--share: %q", out)
	}
	if code, _, errb := call(t, reportCmd, "--share", "--copy"); code != 1 || !strings.Contains(errb, "not copied") {
		t.Errorf("--copy with nothing to share: exit %d %q", code, errb)
	}
	if _, out, _ := call(t, reportCmd); strings.Contains(out, "\x1b") || !strings.Contains(out, "?[31mred") {
		t.Errorf("escape: %q", out)
	}
}

func TestReportUsageErrors(t *testing.T) {
	newTestEnv(t)
	for _, a := range [][]string{{"--days", "0"}, {"--days", "366"}, {"--share", "--json"}, {"--copy"}, {"--copy", "--json"}, {"--now", "yesterday"}, {"extra"}, {"--nope"}} {
		if code, out, errb := call(t, reportCmd, a...); code != 3 || out != "" || errb == "" {
			t.Errorf("%v: exit %d out %q err %q", a, code, out, errb)
		}
	}
}

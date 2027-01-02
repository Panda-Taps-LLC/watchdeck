package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestWindowsRefusesWhatDoesNotWork: on Windows a command that would claim
// to protect something says that it does not, writes nothing and fails; the
// hook, which the plugin may still register, gives no opinion instead of
// judging calls with path rules that do not read Windows paths.
func TestWindowsRefusesWhatDoesNotWork(t *testing.T) {
	old := onWindows
	onWindows = true
	defer func() { onWindows = old }()
	for _, args := range [][]string{
		{"setup", "--yes"}, {"enforce", "install"}, {"rules", "add"}, {"run"}, {"demo"}, {"allow", "x"}, {"mcp", "wrap"},
		{"service", "install"}, {"status"}, {"doctor"}, {"uninstall"}, {"init"}, {"advanced", "setup"}, {"advanced", "enforce"},
	} {
		var out, errb bytes.Buffer
		if code := runWith(args, &out, &errb, false); code != 2 || out.Len() != 0 || !strings.Contains(errb.String(), windowsNote) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out.String(), errb.String())
		}
	}
	var out, errb bytes.Buffer
	if code := runWith([]string{"hook"}, &out, &errb, false); code != 0 || out.Len() != 0 || errb.Len() != 0 {
		t.Errorf("hook: exit %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
	if code := runWith([]string{"version"}, &out, &errb, false); code != 0 {
		t.Errorf("version: exit %d", code)
	}
	out.Reset()
	if code := runWith([]string{"help"}, &out, &errb, false); code != 0 || !strings.Contains(out.String(), windowsNote) {
		t.Errorf("help: exit %d, %q", code, out.String())
	}
	errb.Reset()
	if code := runWith([]string{"nonsense"}, &out, &errb, false); code != 3 {
		t.Errorf("an unknown command: exit %d, %q", code, errb.String())
	}
}

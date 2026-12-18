package main

import (
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/runner"
	"github.com/Panda-Taps-LLC/watchdeck/internal/sandbox"
)

// TestRunSubjectFlag: --subject KIND:NAME parsing (M6.3). A malformed value
// is a usage error, an unknown kind or an unknown command subject a policy
// error (125); skill: is an alias of --skill. The last two cases reach the
// runner, which refuses to run unsandboxed (3) before it looks a name up, so
// they are checked only where a sandbox is available (a Linux machine without
// bubblewrap has none).
func TestRunSubjectFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("WATCHDECK_ACTIVITY", "off")
	cases := []struct {
		args    []string
		want    int
		sandbox bool // the answer comes from the runner, after its sandbox check
	}{
		{[]string{"--subject", "nocolon", "-c", "true"}, runner.ExitUsage, false},
		{[]string{"--subject", "command:", "-c", "true"}, runner.ExitUsage, false},
		{[]string{"--subject", "mcpx:thing", "-c", "true"}, runner.ExitPolicy, false},
		{[]string{"--subject", "command:a", "--subject", "command:b", "-c", "true"}, runner.ExitUsage, false},
		{[]string{"--subject", "command:a", "--skill", "pdf", "-c", "true"}, runner.ExitUsage, false},
		{[]string{"--subject", "command:nope", "-c", "true"}, runner.ExitPolicy, true},
		{[]string{"--subject", "skill:nope", "-c", "true"}, runner.ExitPolicy, true},
	}
	for _, c := range cases {
		if c.sandbox && !sandbox.Available() {
			t.Logf("run %v: not checked, no sandbox on this machine", c.args)
			continue
		}
		if got := cmdRun(c.args); got != c.want {
			t.Errorf("run %v = %d, want %d", c.args, got, c.want)
		}
	}
}

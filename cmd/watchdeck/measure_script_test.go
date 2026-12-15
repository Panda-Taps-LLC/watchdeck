package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestMeasureHookScriptHasCheckMode pins the CHECK=1 mode of the latency
// script: CI relies on exit 2 when either acceptance line reads OVER. It
// also pins the spend budget rows (Plan 11): measured, printed, and never
// part of what CHECK=1 reads.
func TestMeasureHookScriptHasCheckMode(t *testing.T) {
	const path = "../../scripts/measure-hook.sh"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"CHECK=1 scripts/measure-hook.sh",
		`if [ "${CHECK:-0}" = 1 ]`,
		`case "$acceptance" in`,
		"*OVER*)",
		"exit 2",
		"(limit +1.00)",
		"(limit +2.00)",
		"set -euo pipefail",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("%s lacks %q", path, want)
		}
	}
	if strings.Contains(s, "| grep -q OVER") {
		t.Errorf("%s pipes into grep -q OVER, which pipefail can turn into a missed exit 2", path)
	}
	acc := strings.Index(s, "== acceptance (no-opinion)")
	exit := strings.LastIndex(s, "exit 2") // the header comment also says it
	if acc < 0 || exit < 0 || exit < acc {
		t.Errorf("exit 2 (at %d) must come after the acceptance block (at %d)", exit, acc)
	}
	// Plan 11: the four spend budget rows are reported before the
	// acceptance and never read by it, so CHECK=1 cannot fail on them.
	// budget-wait (R48) times a call that waits for its issuing row.
	for _, row := range []string{"budget-idle", "budget-warm", "budget-prompt", "budget-wait"} {
		at := strings.Index(s, `"`+row+`" after`)
		if at < 0 || at > acc {
			t.Errorf("%s: the %s row (at %d) must be printed before the acceptance block (at %d)", path, row, at, acc)
		}
		if !strings.Contains(s, `> "$work/res-after-`+row+`"`) {
			t.Errorf("%s does not measure the %s row", path, row)
		}
	}
	if acc >= 0 {
		if tail := s[acc:]; strings.Contains(tail, "res-after-budget") || strings.Contains(tail, "res-before-budget") {
			t.Errorf("%s: the acceptance block reads a budget row; they are reported, never gated", path)
		}
		for _, want := range []string{`< "$work/res-before-noop"`, `< "$work/res-after-noop"`} {
			if !strings.Contains(s[acc:], want) {
				t.Errorf("%s: the acceptance block lacks %s", path, want)
			}
		}
	}
	// the budget rows prove the stage ran: a low cap must stop, and state
	// must exist, before anything is timed
	for _, want := range []string{`*'"continue":false'*)`, `/watchdeck/spend/*.json`, `budget: {session: 100000, day: 100000}`} {
		if !strings.Contains(s, want) {
			t.Errorf("%s lacks %q", path, want)
		}
	}
	if bash, err := exec.LookPath("bash"); err == nil {
		if out, err := exec.Command(bash, "-n", path).CombinedOutput(); err != nil {
			t.Errorf("bash -n: %v\n%s", err, out)
		}
	}
}

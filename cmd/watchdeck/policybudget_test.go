package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
)

// TestPolicyCheckBudget (Plan 11): `policy check` prints one budget: line
// for the budget in force (the caps as the hook will apply them, the
// warning threshold, a pause, extras), says when the project file lowers
// the session cap, and lists the project keys that are ignored: a day cap,
// a warning threshold, a session cap higher than yours, and any budget at
// all when your own file has none.
// A budget the parser refuses is "invalid" with exit 1 and no value echoed.
func TestPolicyCheckBudget(t *testing.T) {
	e := newTestEnv(t)
	t.Setenv("WATCHDECK_ACTIVITY", "off")
	if err := os.MkdirAll(filepath.Join(e.proj, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	user := filepath.Join(e.cfg, "watchdeck", "overrides.yaml")
	project := filepath.Join(e.proj, manifest.ProjectOverridesFile)
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(wantCode int) string {
		t.Helper()
		var out, errb bytes.Buffer
		if code := cmdPolicy([]string{"check"}, &out, &errb); code != wantCode || errb.Len() != 0 {
			t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", code, wantCode, out.String(), errb.String())
		}
		return out.String()
	}
	budgetLine := func(out string) string {
		t.Helper()
		var found []string
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "budget:") {
				found = append(found, l)
			}
		}
		if len(found) > 1 {
			t.Fatalf("%d budget lines:\n%s", len(found), out)
		}
		if len(found) == 0 {
			return ""
		}
		return found[0]
	}

	// no budget: no line
	write(user, "version: 2\n")
	if out := check(0); budgetLine(out) != "" || !strings.Contains(out, "ok: no warnings") {
		t.Fatalf("no budget:\n%s", out)
	}

	// both caps, the default warning
	write(user, "version: 2\nbudget: {session: 5, day: 20.5}\n")
	out := check(0)
	if got, want := budgetLine(out), "budget:       session $5.00, day $20.50, warning at 80%"; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}
	if !strings.Contains(out, "ok: no warnings") {
		t.Fatalf("a plain budget warned:\n%s", out)
	}
	// one cap, a warning of its own, four decimals
	write(user, "version: 2\nbudget: {day: 0.0125, warn: 50}\n")
	if got, want := budgetLine(check(0)), "budget:       day $0.0125, warning at 50%"; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}

	// the project file lowers the session cap; its day cap and warning
	// threshold are ignored and named
	write(user, "version: 2\nbudget: {session: 5, day: 20}\n")
	write(project, "version: 2\nbudget: {session: 2, day: 1, warn: 10}\n")
	out = check(0)
	if got, want := budgetLine(out), "budget:       session $2.00 (the project file lowers it from $5.00), day $20.00, warning at 80%"; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}
	for _, want := range []string{
		"warning: project policy ignored: budget.day (only the user file can set a day budget)",
		"warning: project policy ignored: budget.warn (only the user file can set the warning threshold)",
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "budget.session") || strings.Contains(out, "ok: no warnings") {
		t.Fatalf("a lowering session cap was reported as ignored:\n%s", out)
	}
	// a higher project cap changes nothing, and the check says it is
	// ignored (review of T2: it printed "ok: no warnings")
	write(project, "version: 2\nbudget: {session: 77.77}\n")
	out = check(0)
	if got, want := budgetLine(out), "budget:       session $5.00, day $20.00, warning at 80%"; got != want {
		t.Fatalf("higher project cap: %q\n%s", got, out)
	}
	if !strings.Contains(out, "warning: project policy ignored: budget.session (higher than yours; a project file can only lower it)\n") ||
		strings.Contains(out, "ok: no warnings") || strings.Contains(out, "77.77") {
		t.Fatalf("higher project cap is not reported, or its value is echoed:\n%s", out)
	}
	// the same cap as yours: nothing is ignored
	write(project, "version: 2\nbudget: {session: 5}\n")
	if out = check(0); !strings.Contains(out, "ok: no warnings") {
		t.Fatalf("equal project cap:\n%s", out)
	}
	// your budget has a day cap only: the project's session cap applies
	write(user, "version: 2\nbudget: {day: 20}\n")
	write(project, "version: 2\nbudget: {session: 2}\n")
	if got, want := budgetLine(check(0)), "budget:       session $2.00 (set by the project file), day $20.00, warning at 80%"; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}
	// no budget of your own: the project's is ignored, and said so
	write(user, "version: 2\n")
	out = check(0)
	if budgetLine(out) != "" || !strings.Contains(out, "warning: project policy ignored: budget.session (applies only when your own file sets a budget)\n") {
		t.Fatalf("project-only budget:\n%s", out)
	}
	// a project block with no cap is valid: its keys are named as ignored
	// (whole-branch review B1: the whole project file was "invalid")
	write(user, "version: 2\nbudget: {session: 5}\n")
	write(project, "version: 2\nbudget: {warn: 50}\nrules:\n  - {id: no-curl, tool: Bash, match: {argv0: [curl]}, action: deny}\n")
	out = check(0)
	if got, want := budgetLine(out), "budget:       session $5.00, warning at 80%"; got != want {
		t.Fatalf("warn-only project block: %q\n%s", got, out)
	}
	if !strings.Contains(out, "warning: project policy ignored: budget.warn (only the user file can set the warning threshold)\n") {
		t.Fatalf("warn-only project block is not reported:\n%s", out)
	}
	if err := os.Remove(project); err != nil {
		t.Fatal(err)
	}

	// a pause and extras in force
	now := time.Now().UTC().Truncate(time.Second)
	stamp := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	write(user, "version: 2\nbudget: {session: 5}\ntemporary:\n"+
		"  - {id: t-00000001, kind: budget_extra, session: s1, extra: 2.5, until: \""+stamp(7*time.Hour)+"\", added: \""+stamp(-time.Hour)+"\"}\n"+
		"  - {id: t-00000002, kind: budget_extra, session: s2, extra: 1, until: \""+stamp(7*time.Hour)+"\", added: \""+stamp(-time.Hour)+"\"}\n"+
		"  - {id: t-00000003, kind: budget_extra, session: s3, extra: 1, until: \""+stamp(-time.Minute)+"\", added: \""+stamp(-8*time.Hour)+"\"}\n"+
		"  - {id: t-00000004, kind: budget_pause, until: \""+stamp(time.Hour)+"\", added: \""+stamp(-time.Minute)+"\"}\n")
	if got, want := budgetLine(check(0)), "budget:       session $5.00, warning at 80%; 2 extras in force; paused (watchdeck rules budget resume)"; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}

	// what the parser refuses is invalid, with the field and no value
	for name, text := range map[string]string{
		"exponent":  "version: 2\nbudget: {session: 9191919e2}\n",
		"zero":      "version: 2\nbudget: {day: 0}\n",
		"negative":  "version: 2\nbudget: {day: -9191919}\n",
		"overlarge": "version: 2\nbudget: {day: 9191919}\n",
		"warn":      "version: 2\nbudget: {day: 5, warn: 9191919}\n",
		"no cap":    "version: 2\nbudget: {warn: 50}\n",
		"unknown":   "version: 2\nbudget: {session: 5, weekly: 9191919}\n",
		"extra for a bad session": "version: 2\nbudget: {session: 5}\ntemporary:\n  - {id: t-00000001, kind: budget_extra, session: \"../9191919\", extra: 1, until: \"" +
			stamp(time.Hour) + "\", added: \"" + stamp(-time.Hour) + "\"}\n",
	} {
		write(user, text)
		out := check(1)
		if !strings.HasPrefix(out, "invalid: ") || strings.Contains(out, "9191919") || budgetLine(out) != "" {
			t.Errorf("%s:\n%s", name, out)
		}
	}
	// the same in the project file
	write(user, "version: 2\nbudget: {session: 5}\n")
	write(project, "version: 2\nbudget: {session: 9191919e2}\n")
	if out := check(1); !strings.HasPrefix(out, "invalid: ") || strings.Contains(out, "9191919") {
		t.Fatalf("invalid project budget:\n%s", out)
	}
}

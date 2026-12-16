package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/spend"
)

// Plan 11, T4b: `watchdeck rules budget` (R16), its warning when the hook
// is not registered for every tool (R17) and the policy lock (R26).

const (
	budSessA = "aaaaaaaa-1111-4111-8111-111111111111"
	budSessB = "bbbbbbbb-2222-4222-8222-222222222222"

	budgetOffLine = "spend budget: off (set one with: watchdeck rules budget set --session 5)\n"
	// the notes say where the budget is checked, in doctor's words
	budgetNoHookNote  = "Note: not checked: no hook is registered, so nothing checks the budget (watchdeck setup)\n"
	budgetPartialNote = "Note: hook partial: the hook is not registered for every tool, so the budget is checked at each prompt and on the tools already hooked only: watchdeck enforce install adds it\n"
	budgetNoItemLine  = "No open budget item names this session: if the id is mistyped, the extra raises nothing (watchdeck inbox lists the sessions that were warned or stopped).\n"
)

// budgetClockAt pins the clock and the zone of the budget commands.
func budgetClockAt(t *testing.T, now time.Time) {
	t.Helper()
	prevClock, prevZone := budgetClock, budgetZone
	budgetClock, budgetZone = func() time.Time { return now }, time.UTC
	t.Cleanup(func() { budgetClock, budgetZone = prevClock, prevZone })
}

// userBudget is the user file's budget (nil for none) and its budget
// temporaries; a missing file is no budget.
func userBudget(t *testing.T, e testEnv) (*manifest.Budget, []manifest.Temporary) {
	t.Helper()
	f, _, err := policy.LoadFile(overridesPath(e))
	if err != nil {
		t.Fatal(err)
	}
	var temps []manifest.Temporary
	for _, tm := range f.Temporary {
		if tm.Kind == manifest.TempBudgetExtra || tm.Kind == manifest.TempBudgetPause {
			temps = append(temps, tm)
		}
	}
	return f.Budget, temps
}

// budgetRecord appends a budget record of the hook's shape about a Bash
// call, stamped ago before now.
func budgetRecord(t *testing.T, e testEnv, event, scope, session string, ago time.Duration) {
	t.Helper()
	r := activity.Record{Kind: activity.KindBudget, TS: time.Now().Add(-ago).UTC().Format(time.RFC3339Nano),
		SessionID: session, Cwd: e.proj, ToolName: "Bash", Event: event, Scope: scope, SpentMicro: 5_030_000, CapMicro: 5_000_000}
	if err := activity.Append(e.activityPath(), r); err != nil {
		t.Fatal(err)
	}
}

// absent fails when one of paths exists.
func absent(t *testing.T, what string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s: %s exists (%v)", what, p, err)
		}
	}
}

func spendDir(e testEnv) string { return filepath.Join(e.state, "watchdeck", "spend") }

// TestRulesBudgetShow: bare `rules budget` prints the caps, the warning
// threshold, today's figure, the temporaries in force and whether every
// tool is checked, and writes nothing: no policy file, no lock file, no
// spend state.
func TestRulesBudgetShow(t *testing.T) {
	e := rulesEnv(t)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	budgetClockAt(t, now)
	ov := overridesPath(e)

	code, out, errs := call(t, rulesCmd, "budget")
	if code != 0 || out != budgetOffLine || errs != "" {
		t.Fatalf("no budget: exit %d\n%q\n%q", code, out, errs)
	}
	absent(t, "show without a budget", ov, policy.LockPath(ov), spendDir(e))

	writeFile(t, ov, "version: 2\nbudget:\n  session: 5.00\n  day: 20\n  warn: 70\n")
	before, _ := os.ReadFile(ov)
	code, out, errs = call(t, rulesCmd, "budget")
	// no settings file registers the hook here: nothing checks the budget
	want := "spend budget: session $5.00, day $20.00, warning at 70%\n" +
		"today (2026-12-13): nothing counted yet\n" +
		"no extra or pause in force\n" +
		budgetNoHookNote
	if code != 0 || out != want || errs != "" {
		t.Fatalf("budget: exit %d\ngot  %q\nwant %q\n%q", code, out, want, errs)
	}
	if after, _ := os.ReadFile(ov); string(after) != string(before) {
		t.Error("show changed the policy file")
	}
	absent(t, "show with a budget", policy.LockPath(ov), spendDir(e))
	if n := len(backups(t, ov)); n != 0 {
		t.Errorf("show wrote %d backups", n)
	}

	// a cap that is not set is not shown; the default threshold is
	writeFile(t, ov, "version: 2\nbudget:\n  day: 12.5\n")
	_, out, _ = call(t, rulesCmd, "budget")
	if !strings.HasPrefix(out, "spend budget: day $12.50, warning at 80%\n") {
		t.Errorf("day only:\n%s", out)
	}

	// the temporaries in force, each with the command that ends it
	added, until := now.Add(-time.Hour).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339)
	writeFile(t, ov, "version: 2\nbudget:\n  session: 5\ntemporary:\n"+
		"  - {id: t-0a1b2c3d, kind: budget_extra, session: "+budSessA+", extra: 2.50, until: \""+until+"\", added: \""+added+"\"}\n"+
		"  - {id: t-1b2c3d4e, kind: budget_pause, until: \""+until+"\", added: \""+added+"\"}\n")
	_, out, _ = call(t, rulesCmd, "budget")
	for _, want := range []string{
		"raised by $2.50 for session " + budSessA + " until " + localTime(until) + " (t-0a1b2c3d; end it early with: watchdeck rules resume t-0a1b2c3d)\n",
		"paused for every session until " + localTime(until) + " (t-1b2c3d4e; end it early with: watchdeck rules budget resume)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "no extra or pause") {
		t.Errorf("temporaries in force, yet:\n%s", out)
	}

	// a temporary that has run out is not in force
	old := now.Add(-2 * time.Hour).Format(time.RFC3339)
	writeFile(t, ov, "version: 2\nbudget:\n  session: 5\ntemporary:\n"+
		"  - {id: t-1b2c3d4e, kind: budget_pause, until: \""+added+"\", added: \""+old+"\"}\n")
	if _, out, _ = call(t, rulesCmd, "budget"); !strings.Contains(out, "no extra or pause in force\n") || strings.Contains(out, "paused") {
		t.Errorf("an expired pause is shown:\n%s", out)
	}

	// a project file that lowers the session cap is said, for this project
	writeFile(t, ov, "version: 2\nbudget:\n  session: 5\n")
	if err := os.MkdirAll(filepath.Join(e.proj, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(e.proj, manifest.ProjectOverridesFile), "version: 2\nbudget:\n  session: 2\n")
	if _, out, _ = call(t, rulesCmd, "budget"); !strings.Contains(out, "spend budget: session $5.00, warning at 80%\nin this project: session $2.00 (the project's "+manifest.ProjectOverridesFile+" lowers it)\n") {
		t.Errorf("project lowering:\n%s", out)
	}

	// a policy file that does not load is an error, not "off"
	writeFile(t, ov, "version: 9\n")
	if code, out, errs := call(t, rulesCmd, "budget"); code != 2 || out != "" || !strings.Contains(errs, "watchdeck rules: budget: ") {
		t.Errorf("invalid file: exit %d %q %q", code, out, errs)
	}
}

// copyB1Projects copies the fork-and-compaction fixture into the env's
// projects dir, every file stamped mt.
func copyB1Projects(t *testing.T, e testEnv, mt time.Time) {
	t.Helper()
	// pkgDir: the tests run in a temp project, not in this package's dir
	src := filepath.Join(pkgDir, "..", "..", "internal", "transcript", "testdata", "b1-fork-compact", "projects")
	dst := filepath.Join(e.claude, "projects")
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(to, b, 0o600); err != nil {
			return err
		}
		return os.Chtimes(to, mt, mt)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// countedDay counts the b1 fixture into the day ledger the way the hook
// and the dashboard do (a sweep), so a command that only reads finds
// today's figure: 8599 micro-dollars on 2026-12-13.
func countedDay(t *testing.T, e testEnv, now time.Time) {
	t.Helper()
	copyB1Projects(t, e, now.Add(-time.Hour))
	fig, err := spend.Today(spend.Options{StateDir: filepath.Join(e.state, "watchdeck"), ProjectsDir: filepath.Join(e.claude, "projects"),
		Now: now, Loc: time.UTC, Sweep: true})
	if err != nil || fig.Day != 8599 || fig.Floor != 0 {
		t.Fatalf("the fixture's day: %+v %v", fig, err)
	}
}

// unsweep removes the ledger's record of a finished sweep, as on a day the
// hook has counted sessions and no sweep has finished.
func unsweep(t *testing.T, e testEnv) {
	t.Helper()
	ledgers, _ := filepath.Glob(filepath.Join(spendDir(e), "day-*.log"))
	if len(ledgers) != 1 {
		t.Fatalf("ledgers: %v", ledgers)
	}
	b, err := os.ReadFile(ledgers[0])
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	found := false
	for _, l := range strings.SplitAfter(string(b), "\n") {
		if strings.HasPrefix(l, "swept ") {
			found = true
			continue
		}
		kept = append(kept, l)
	}
	if !found {
		t.Fatalf("the ledger has no swept line:\n%s", b)
	}
	if err := os.WriteFile(ledgers[0], []byte(strings.Join(kept, "")), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tree lists every file under dir with its size and modification time.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		b.WriteString(rel + " " + fi.Mode().String() + " " + fi.ModTime().UTC().Format(time.RFC3339Nano) + " " + itoa(int(fi.Size())) + "\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

const budgetShowGolden = `{
  "set": true,
  "session_micro": 5000000,
  "session_usd": "5.00",
  "day_micro": 20000000,
  "day_usd": "20.00",
  "warn_percent": 75,
  "paused_until": "2026-12-13T13:00:00Z",
  "temporaries": [
    {
      "id": "t-0a1b2c3d",
      "kind": "budget_extra",
      "session": "aaaaaaaa-1111-4111-8111-111111111111",
      "extra_micro": 2500000,
      "extra_usd": "2.50",
      "until": "2026-12-13T19:00:00Z",
      "sentence": "Budget raised by $2.50 for one session"
    },
    {
      "id": "t-1b2c3d4e",
      "kind": "budget_pause",
      "session": "",
      "extra_micro": 0,
      "extra_usd": "",
      "until": "2026-12-13T13:00:00Z",
      "sentence": "Budget paused for every session"
    }
  ],
  "error": "",
  "today": {
    "date": "2026-12-13",
    "spent_micro": 8599,
    "spent_usd": "0.0086",
    "floor": [],
    "incomplete": false
  },
  "today_reason": "",
  "any_tool_hook": false,
  "file": "~/.config/watchdeck/overrides.yaml"
}
`

const budgetShowGoldenOff = `{
  "set": false,
  "session_micro": 0,
  "session_usd": "",
  "day_micro": 0,
  "day_usd": "",
  "warn_percent": 0,
  "paused_until": "",
  "temporaries": [],
  "error": "",
  "today": null,
  "today_reason": "no_budget",
  "any_tool_hook": false,
  "file": "~/.config/watchdeck/overrides.yaml"
}
`

// TestRulesBudgetShowJSON: the --json document, byte for byte, with a
// budget (two temporaries in force and a counted day) and without one; and
// reading the counted day writes nothing to the spend state.
func TestRulesBudgetShowJSON(t *testing.T) {
	e := rulesEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.home, ".config"))
	e.cfg = filepath.Join(e.home, ".config")
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	budgetClockAt(t, now)
	ov := overridesPath(e)

	code, out, errs := call(t, rulesCmd, "budget", "--json")
	if code != 0 || out != budgetShowGoldenOff || errs != "" {
		t.Fatalf("no budget: exit %d\n%s\n%s", code, out, errs)
	}
	absent(t, "show --json without a budget", ov, spendDir(e))

	writeFile(t, ov, "version: 2\nbudget:\n  session: 5.00\n  day: 20\n  warn: 75\ntemporary:\n"+
		"  - {id: t-0a1b2c3d, kind: budget_extra, session: "+budSessA+", extra: 2.50, until: \"2026-12-13T19:00:00Z\", added: \"2026-12-13T11:00:00Z\"}\n"+
		"  - {id: t-1b2c3d4e, kind: budget_pause, until: \"2026-12-13T13:00:00Z\", added: \"2026-12-13T11:30:00Z\"}\n")
	countedDay(t, e, now)
	state := tree(t, filepath.Join(e.state, "watchdeck"))
	code, out, errs = call(t, rulesCmd, "budget", "--json")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d\n%s", code, errs)
	}
	if out != budgetShowGolden {
		t.Errorf("--json:\ngot\n%s\nwant\n%s", out, budgetShowGolden)
	}
	if after := tree(t, filepath.Join(e.state, "watchdeck")); after != state {
		t.Errorf("show changed the state dir:\nbefore\n%s\nafter\n%s", state, after)
	}

	// the same day in words
	_, out, _ = call(t, rulesCmd, "budget")
	if !strings.Contains(out, "\ntoday (2026-12-13): $0.0086 of $20.00, at API list prices\n") {
		t.Errorf("the counted day in words:\n%s", out)
	}
	if after := tree(t, filepath.Join(e.state, "watchdeck")); after != state {
		t.Errorf("show changed the state dir:\nbefore\n%s\nafter\n%s", state, after)
	}

	// the next local day has no ledger: nothing is counted yet, and the
	// figure is marked as not covering every session, never as a plain zero
	budgetClockAt(t, now.Add(24*time.Hour))
	_, out, _ = call(t, rulesCmd, "budget", "--json")
	for _, want := range []string{`"date": "2026-12-14"`, `"spent_micro": 0`, `"incomplete": true`, "\"floor\": [\n      \"day_incomplete\"\n    ]"} {
		if !strings.Contains(out, want) {
			t.Errorf("a day without a ledger lacks %s:\n%s", want, out)
		}
	}

	// a policy file that does not load: the document says so, exit 2
	writeFile(t, ov, "version: 9\n")
	code, out, _ = call(t, rulesCmd, "budget", "--json")
	if code != 2 || !strings.Contains(out, `"set": false`) || strings.Contains(out, `"error": ""`) || !strings.Contains(out, `"today_reason": "no_budget"`) {
		t.Errorf("invalid file: exit %d\n%s", code, out)
	}
	// the error names the file as "file" does, never by its absolute path
	if !strings.Contains(out, `"error": "~/.config/watchdeck/overrides.yaml: `) || strings.Contains(out, e.home) {
		t.Errorf("invalid file: the error names the file by its absolute path:\n%s", out)
	}
	if _, _, errs := call(t, rulesCmd, "budget"); strings.Contains(errs, e.home) || !strings.Contains(errs, "budget: ~/.config/watchdeck/overrides.yaml: ") {
		t.Errorf("invalid file in words: %q", errs)
	}
}

// TestRulesBudgetTodayIsAFloor: a day whose ledger records no finished
// sweep, or a message of a model without a list price, is shown as "at
// least", with the reason.
func TestRulesBudgetTodayIsAFloor(t *testing.T) {
	e := rulesEnv(t)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	budgetClockAt(t, now)
	writeFile(t, overridesPath(e), "version: 2\nbudget:\n  session: 5\n")
	countedDay(t, e, now)
	// the hook has counted sessions, but no sweep has finished today
	unsweep(t, e)
	_, out, _ := call(t, rulesCmd, "budget")
	if !strings.Contains(out, "\ntoday (2026-12-13): at least $0.0086, at API list prices (not every session is counted yet)\n") {
		t.Errorf("a day without a finished sweep:\n%s", out)
	}
	_, out, _ = call(t, rulesCmd, "budget", "--json")
	if !strings.Contains(out, `"spent_micro": 8599`) || !strings.Contains(out, `"incomplete": true`) {
		t.Errorf("--json:\n%s", out)
	}
}

// TestRulesBudgetOnlyAWordChanges: with flags only, `rules budget` never
// writes (the hook's guard lets a model type that form), and a word it
// does not know is a usage error. A subcommand is the first argument.
func TestRulesBudgetOnlyAWordChanges(t *testing.T) {
	e := rulesEnv(t)
	ov := budgetFile(t, e)
	before, _ := os.ReadFile(ov)
	for _, args := range [][]string{
		{"budget", "--yes"},
		{"budget", "--session", "9"},
		{"budget", "--session=9"},
		{"budget", "--day=off"},
		{"budget", "--warn", "50"},
		{"budget", "--off"},
		{"budget", "--for", "1h"},
		{"budget", "--json", "--yes"},
		{"budget", "-json"},
		{"budget", "--json=true"},
		{"budget", "--json", "off"},
		{"budget", "--yes", "off"},
		{"budget", "--yes", "set", "--session", "9"},
		{"budget", "show"},
		{"budget", "help"},
		{"budget", "9"},
		{"budget", "SET", "--session", "9", "--yes"},
		{"budget", "of", "--yes"},
		{"budget", ""},
	} {
		code, out, errs := call(t, rulesCmd, args...)
		if code != 3 || out != "" || !strings.Contains(errs, "usage: watchdeck rules") {
			t.Errorf("%q: exit %d, want 3\n%s", args, code, out)
		}
	}
	for _, args := range [][]string{{"budget", "--help"}, {"budget", "-h"}} {
		if code, out, _ := call(t, rulesCmd, args...); code != 0 || !strings.Contains(out, "budget extend USD") {
			t.Errorf("%q: exit %d\n%s", args, code, out)
		}
	}
	if after, _ := os.ReadFile(ov); string(after) != string(before) {
		t.Fatalf("a flags-only or unknown form changed the policy file:\n%s", after)
	}
	absent(t, "flags only", policy.LockPath(ov))
	if n := len(backups(t, ov)); n != 0 {
		t.Errorf("%d backups", n)
	}
}

// TestRulesBudgetSet: each flag changes its value and keeps the others,
// off removes one cap, the last cap is refused with the hint to use off,
// and every malformed form is a usage error that writes nothing.
func TestRulesBudgetSet(t *testing.T) {
	const s5, s5d20 = "version: 2\nbudget:\n  session: 5.00\n", "version: 2\nbudget:\n  session: 5.00\n  day: 20\n"
	ok := []struct {
		name, start            string
		args                   []string
		session, day           int64
		warn                   int
		out                    string
		backup, nothingChanged bool
	}{
		{"a session cap on a fresh machine", "", []string{"--session", "5"}, 5_000_000, 0, 0,
			"Set the spend budget: session $5.00, warning at 80%.\n", false, false},
		{"a day cap and the threshold keep the session cap", s5, []string{"--day", "20", "--warn", "70"}, 5_000_000, 20_000_000, 70,
			"Set the spend budget: session $5.00, day $20.00, warning at 70%. It was: session $5.00, warning at 80%.\n", true, false},
		{"the = form", "", []string{"--session=2.50", "--day=12", "--warn=95"}, 2_500_000, 12_000_000, 95, "", false, false},
		{"four decimals", "", []string{"--day", "0.0001"}, 0, 100, 0, "Set the spend budget: day $0.0001, warning at 80%.\n", false, false},
		{"off removes one cap", s5d20, []string{"--session", "off"}, 0, 20_000_000, 0,
			"Set the spend budget: day $20.00, warning at 80%. It was: session $5.00, day $20.00, warning at 80%.\n", true, false},
		{"one cap off and the other set", s5, []string{"--session=off", "--day", "9"}, 0, 9_000_000, 0, "", true, false},
		{"the same again", s5, []string{"--session", "5.00"}, 5_000_000, 0, 0,
			"nothing changed: the budget is already session $5.00, warning at 80%\n", false, true},
		{"the default threshold is the same in effect", s5, []string{"--warn", "80"}, 5_000_000, 0, 0,
			"nothing changed: the budget is already session $5.00, warning at 80%\n", false, true},
	}
	for _, c := range ok {
		t.Run(c.name, func(t *testing.T) {
			e := rulesEnv(t)
			ov := overridesPath(e)
			if c.start != "" {
				writeFile(t, ov, c.start)
			}
			// without a terminal and without --yes nothing is written
			if !c.nothingChanged {
				before, _ := os.ReadFile(ov)
				code, out, _ := call(t, rulesCmd, append([]string{"budget", "set"}, c.args...)...)
				if code != 1 || !strings.HasSuffix(out, "Not applied: no terminal to confirm; rerun with --yes.\n") {
					t.Fatalf("no terminal: exit %d\n%s", code, out)
				}
				if after, _ := os.ReadFile(ov); string(after) != string(before) {
					t.Fatal("written without a confirm")
				}
			}
			code, out, errs := call(t, rulesCmd, append([]string{"budget", "set", "--yes"}, c.args...)...)
			if code != 0 || errs != "" {
				t.Fatalf("exit %d\n%s%s", code, out, errs)
			}
			b, _ := userBudget(t, e)
			if b == nil || b.SessionMicro != c.session || b.DayMicro != c.day || b.WarnPercent != c.warn {
				t.Fatalf("budget %+v, want session %d day %d warn %d", b, c.session, c.day, c.warn)
			}
			if c.out != "" && !strings.Contains(out, c.out) {
				t.Errorf("output lacks %q:\n%s", c.out, out)
			}
			if c.nothingChanged {
				if strings.Contains(out, "wrote") || len(backups(t, ov)) != 0 {
					t.Errorf("a no-op wrote:\n%s", out)
				}
				return
			}
			if !strings.Contains(out, "wrote "+ov+"\n") || strings.Contains(out, "backup ") != c.backup || (c.backup && !strings.Contains(out, "backup "+ov+".bak-")) {
				t.Errorf("wrote and backup lines:\n%s", out)
			}
			if !strings.Contains(out, "\nspend budget: ") {
				t.Errorf("the result is not printed:\n%s", out)
			}
		})
	}

	// refusals: usage errors (3) and the last cap (2); nothing is written
	bad := []struct {
		name, start string
		args        []string
		code        int
		errs        string
	}{
		{"no flag", s5, nil, 3, "budget set: give at least one of --session, --day, --warn"},
		{"only --yes", s5, []string{"--yes"}, 3, "budget set: give at least one of --session, --day, --warn"},
		{"a flag without its value", s5, []string{"--session"}, 3, "budget set: --session takes a dollar amount such as 5 or 2.50"},
		{"a flag where a value belongs", s5, []string{"--day", "--yes"}, 3, "budget set: --day takes"},
		{"an empty value", s5, []string{"--session="}, 3, "budget set: --session takes"},
		{"not a number", s5, []string{"--session", "abc"}, 3, "budget set: --session takes"},
		{"zero", s5, []string{"--session", "0"}, 3, "budget set: --session takes"},
		{"a sign", s5, []string{"--session=-5"}, 3, "budget set: --session takes"},
		{"an exponent", s5, []string{"--day", "1e3"}, 3, "budget set: --day takes"},
		{"five decimals", s5, []string{"--day", "1.00001"}, 3, "budget set: --day takes"},
		{"over the ceiling", s5, []string{"--day", "100001"}, 3, "budget set: --day takes"},
		{"a dollar sign", s5, []string{"--session", "$5"}, 3, "budget set: --session takes"},
		{"OFF", s5, []string{"--session", "OFF"}, 3, "budget set: --session takes"},
		{"warn 0", s5, []string{"--warn", "0"}, 3, "budget set: --warn takes a whole percent from 1 to 99"},
		{"warn 100", s5, []string{"--warn", "100"}, 3, "budget set: --warn takes"},
		{"warn with a sign", s5, []string{"--warn", "+80"}, 3, "budget set: --warn takes"},
		{"warn with a percent sign", s5, []string{"--warn", "80%"}, 3, "budget set: --warn takes"},
		{"warn off", s5, []string{"--warn", "off"}, 3, "budget set: --warn takes"},
		{"warn with a fraction", s5, []string{"--warn", "0.8"}, 3, "budget set: --warn takes"},
		{"a positional word", s5, []string{"9"}, 3, "budget set: unexpected argument"},
		{"an unknown flag", s5, []string{"--week", "9"}, 3, `unknown flag "--week"`},
		{"a single dash", s5, []string{"-session", "9"}, 3, `unknown flag "-session"`},
		{"an abbreviation", s5, []string{"--sess", "9"}, 3, `unknown flag "--sess"`},
		{"a flag twice", s5, []string{"--session", "9", "--session", "8"}, 3, "budget set: --session is given twice"},
		{"the last cap", s5, []string{"--session", "off"}, 2, "to remove the budget run: watchdeck rules budget off"},
		{"both caps", s5d20, []string{"--session", "off", "--day", "off"}, 2, "to remove the budget run: watchdeck rules budget off"},
		{"a threshold without a budget", "", []string{"--warn", "70"}, 2, "a budget needs a cap: give --session or --day"},
		{"off without a budget", "", []string{"--day", "off"}, 2, "a budget needs a cap: give --session or --day"},
		{"a file that does not load", "version: 9\n", []string{"--session", "5"}, 2, "watchdeck rules: budget: "},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			e := rulesEnv(t)
			ov := overridesPath(e)
			if c.start != "" {
				writeFile(t, ov, c.start)
			}
			before, _ := os.ReadFile(ov)
			code, out, errs := call(t, rulesCmd, append([]string{"budget", "set", "--yes"}, c.args...)...)
			if code != c.code || !strings.Contains(errs, c.errs) {
				t.Errorf("exit %d, want %d; stderr lacks %q:\n%s%s", code, c.code, c.errs, out, errs)
			}
			if strings.Contains(out, "wrote") {
				t.Errorf("a refusal wrote:\n%s", out)
			}
			if after, _ := os.ReadFile(ov); string(after) != string(before) {
				t.Errorf("a refusal changed the policy file:\n%s", after)
			}
			if n := len(backups(t, ov)); n != 0 {
				t.Errorf("%d backups", n)
			}
		})
	}
}

// TestRulesBudgetOff: off removes the budget with its extras and its
// pause, after a confirm; without a budget it changes nothing.
func TestRulesBudgetOff(t *testing.T) {
	e := rulesEnv(t)
	ov := overridesPath(e)
	if code, out, _ := call(t, rulesCmd, "budget", "off", "--yes"); code != 0 || out != "nothing changed: no budget is set\n" {
		t.Fatalf("no budget: exit %d %q", code, out)
	}
	absent(t, "off without a budget", ov)

	budgetFile(t, e)
	for _, args := range [][]string{{"budget", "extend", "1", "--session", budSessA, "--yes"}, {"budget", "pause", "--yes"}} {
		if code, out, errs := call(t, rulesCmd, args...); code != 0 {
			t.Fatalf("%q: exit %d\n%s%s", args, code, out, errs)
		}
	}
	if _, temps := userBudget(t, e); len(temps) != 2 {
		t.Fatalf("temporaries before off: %+v", temps)
	}
	for _, bad := range [][]string{{"budget", "off", "now"}, {"budget", "off", "--session", "5"}, {"budget", "off", "--force"}} {
		if code, _, _ := call(t, rulesCmd, bad...); code != 3 {
			t.Errorf("%q: exit %d, want 3", bad, code)
		}
	}
	code, out, _ := call(t, rulesCmd, "budget", "off")
	if code != 1 || !strings.Contains(out, "Remove the spend budget (session $5.00, warning at 80%), with every extra and pause") || !strings.HasSuffix(out, "Not applied: no terminal to confirm; rerun with --yes.\n") {
		t.Fatalf("no terminal: exit %d\n%s", code, out)
	}
	if b, temps := userBudget(t, e); b == nil || len(temps) != 2 {
		t.Fatalf("written without a confirm: %+v %+v", b, temps)
	}
	code, out, errs := call(t, rulesCmd, "budget", "off", "--yes")
	if code != 0 || !strings.Contains(out, "wrote "+ov+"\n") || !strings.Contains(out, "backup "+ov+".bak-") || !strings.HasSuffix(out, "spend budget off\n") {
		t.Fatalf("off: exit %d\n%s%s", code, out, errs)
	}
	if b, temps := userBudget(t, e); b != nil || len(temps) != 0 {
		t.Fatalf("after off: %+v %+v", b, temps)
	}
	if _, out, _ := call(t, rulesCmd, "budget"); out != budgetOffLine {
		t.Errorf("show after off: %q", out)
	}
}

// TestRulesBudgetExtend: an extra for the named session, or for the one
// session with an open budget item; none or several is exit 2 with the
// candidates' session ids and never a path.
func TestRulesBudgetExtend(t *testing.T) {
	e := rulesEnv(t)
	ov := overridesPath(e)

	// no budget: nothing to raise
	code, _, errs := call(t, rulesCmd, "budget", "extend", "1", "--session", budSessA, "--yes")
	if code != 2 || !strings.Contains(errs, "budget: no budget is set (set one with: watchdeck rules budget set --session 5)") {
		t.Fatalf("no budget: exit %d %q", code, errs)
	}
	absent(t, "extend without a budget", ov)

	budgetFile(t, e)
	for _, bad := range [][]string{
		{"budget", "extend"},
		{"budget", "extend", "--yes"},
		{"budget", "extend", "--session", budSessA},
		{"budget", "extend", "abc", "--session", budSessA},
		{"budget", "extend", "0", "--session", budSessA},
		{"budget", "extend", "-1", "--session", budSessA},
		{"budget", "extend", "1.00001", "--session", budSessA},
		{"budget", "extend", "100001", "--session", budSessA},
		{"budget", "extend", "off", "--session", budSessA},
		{"budget", "extend", "1", "2"},
		{"budget", "extend", "1", "--session"},
		{"budget", "extend", "1", "--session="},
		{"budget", "extend", "1", "--session", "not a session"},
		{"budget", "extend", "1", "--session", budSessA, "--session", budSessB},
		{"budget", "extend", "1", "--by", "2"},
		{"budget", "extend", "1", "-session", budSessA},
	} {
		if code, _, _ := call(t, rulesCmd, append(bad, "--yes")...); code != 3 {
			t.Errorf("%q: exit %d, want 3", bad, code)
		}
	}
	if _, temps := userBudget(t, e); len(temps) != 0 {
		t.Fatalf("a usage error wrote: %+v", temps)
	}

	// without a terminal and without --yes: the plan, exit 1, nothing written
	code, out, _ := call(t, rulesCmd, "budget", "extend", "2.50", "--session", budSessA)
	if code != 1 || !strings.Contains(out, "Raise the budget by $2.50 for session "+budSessA+", for eight hours at most; extras add up.\n") || !strings.HasSuffix(out, "rerun with --yes.\n") {
		t.Fatalf("no terminal: exit %d\n%s", code, out)
	}
	if _, temps := userBudget(t, e); len(temps) != 0 {
		t.Fatalf("written without a confirm: %+v", temps)
	}

	// the named session
	start := time.Now()
	code, out, errs = call(t, rulesCmd, "budget", "extend", "2.50", "--session="+budSessA, "--yes")
	_, temps := userBudget(t, e)
	if code != 0 || len(temps) != 1 || temps[0].Kind != manifest.TempBudgetExtra || temps[0].Session != budSessA || temps[0].ExtraMicro != 2_500_000 {
		t.Fatalf("extend: exit %d %+v\n%s%s", code, temps, out, errs)
	}
	if d := temps[0].Until.Sub(start); d < 8*time.Hour-2*time.Second || d > 8*time.Hour+2*time.Second {
		t.Errorf("the extra lasts %s, want eight hours", d)
	}
	want := "raised the budget by $2.50 for session " + budSessA + " until " + localTime(temps[0].Until.Format(time.RFC3339)) +
		" (" + temps[0].ID + "; end it early with: watchdeck rules resume " + temps[0].ID + ")\n"
	if !strings.Contains(out, want) || !strings.Contains(out, "wrote "+ov+"\n") || !strings.Contains(out, "backup "+ov+".bak-") {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	// no open budget item names that session: said before the confirm,
	// since a mistyped id raises nothing
	if !strings.Contains(out, "for eight hours at most; extras add up.\n"+budgetNoItemLine) {
		t.Errorf("a session no item names is not said:\n%s", out)
	}
	// extras add up: a second one is a second entry
	if code, _, _ := call(t, rulesCmd, "budget", "extend", "1", "--yes", "--session", budSessA); code != 0 {
		t.Fatalf("second extend: exit %d", code)
	}
	if _, temps := userBudget(t, e); len(temps) != 2 {
		t.Fatalf("after two extends: %+v", temps)
	}
	// the generic resume ends one, as the output says
	if code, _, errs := call(t, rulesCmd, "resume", temps[0].ID, "--yes"); code != 0 {
		t.Fatalf("resume the extra: exit %d %s", code, errs)
	}
	if _, temps := userBudget(t, e); len(temps) != 1 {
		t.Fatalf("after resume: %+v", temps)
	}

	// no --session and no open budget item: exit 2, and it says what to do
	code, out, errs = call(t, rulesCmd, "budget", "extend", "1", "--yes")
	if code != 2 || !strings.Contains(errs, "budget extend: no session has an open budget item in the inbox; name the session with --session <id>") || strings.Contains(out, "wrote") {
		t.Fatalf("no candidate: exit %d\n%s%s", code, out, errs)
	}

	// one session with an open item (an unknown item is not a candidate)
	budgetRecord(t, e, activity.BudgetStop, activity.ScopeSession, budSessB, time.Minute)
	budgetRecord(t, e, activity.BudgetUnknown, activity.ScopeSession, budSessA, time.Minute)
	code, out, errs = call(t, rulesCmd, "budget", "extend", "1.25", "--yes")
	_, temps = userBudget(t, e)
	if code != 0 || len(temps) != 2 || temps[1].Session != budSessB || temps[1].ExtraMicro != 1_250_000 {
		t.Fatalf("one candidate: exit %d %+v\n%s%s", code, temps, out, errs)
	}
	if !strings.Contains(out, "Raise the budget by $1.25 for session "+budSessB) || !strings.Contains(out, "closed inbox item budget:session:"+budSessB+"\n") {
		t.Errorf("one candidate:\n%s", out)
	}
	if _, list, _ := call(t, inboxCmd); strings.Contains(list, "budget:session:"+budSessB) || !strings.Contains(list, "budget:unknown:"+budSessA) {
		t.Errorf("the inbox after the extend:\n%s", list)
	}

	// several: exit 2 naming the session ids, never a path
	budgetRecord(t, e, activity.BudgetStop, activity.ScopeSession, budSessB, 0)
	budgetRecord(t, e, activity.BudgetWarn, activity.ScopeSession, budSessA, 0)
	code, out, errs = call(t, rulesCmd, "budget", "extend", "1", "--yes")
	if code != 2 || !strings.Contains(errs, "budget extend: 2 sessions have an open budget item; name one with --session <id>: ") ||
		!strings.Contains(errs, budSessA+" (most of its budget is used)") || !strings.Contains(errs, budSessB+" (stopped at its budget)") {
		t.Fatalf("several: exit %d\n%s%s", code, out, errs)
	}
	for _, not := range []string{e.proj, e.home, "~/", "proj"} {
		if strings.Contains(errs, not) || strings.Contains(out, not) {
			t.Errorf("the candidates name a path (%q):\n%s%s", not, out, errs)
		}
	}
	if _, temps := userBudget(t, e); len(temps) != 2 {
		t.Fatalf("several candidates wrote: %+v", temps)
	}
	// naming one of them works, and an item names it
	if code, out, _ := call(t, rulesCmd, "budget", "extend", "1", "--session", budSessA, "--yes"); code != 0 || !strings.Contains(out, "closed inbox item budget:session:"+budSessA+"\n") || strings.Contains(out, budgetNoItemLine) {
		t.Fatalf("naming one: exit %d\n%s", code, out)
	}
}

// TestRulesBudgetExtendDayItem: a day item names the session its stop
// came from; that session is the candidate.
func TestRulesBudgetExtendDayItem(t *testing.T) {
	e := rulesEnv(t)
	writeFile(t, overridesPath(e), "version: 2\nbudget:\n  day: 20\n")
	budgetRecord(t, e, activity.BudgetStop, activity.ScopeDay, budSessA, 0)
	code, out, errs := call(t, rulesCmd, "budget", "extend", "3", "--yes")
	_, temps := userBudget(t, e)
	if code != 0 || len(temps) != 1 || temps[0].Session != budSessA || temps[0].ExtraMicro != 3_000_000 {
		t.Fatalf("exit %d %+v\n%s%s", code, temps, out, errs)
	}
	if !strings.Contains(out, "closed inbox item budget:day:") {
		t.Errorf("the day item is not closed:\n%s", out)
	}
}

// TestRulesBudgetExtendDaySeveralSessions: one day cap stops two sessions
// (a tool call in A, a prompt in B). Both are candidates, so extend without
// --session writes nothing and names both, and the day item's fix line
// names both; a session the day cap only warned is not a candidate once
// the item says stopped. Naming B raises B and leaves the item about A
// open, since A is still stopped.
func TestRulesBudgetExtendDaySeveralSessions(t *testing.T) {
	e := rulesEnv(t)
	ov := overridesPath(e)
	writeFile(t, ov, budgetS5D20)
	const sessC = "cccccccc-3333-4333-8333-333333333333"
	day := func(event, session, tool string, ago time.Duration) {
		t.Helper()
		r := activity.Record{Kind: activity.KindBudget, TS: time.Now().Add(-ago).UTC().Format(time.RFC3339Nano), SessionID: session,
			Cwd: e.proj, ToolName: tool, Event: event, Scope: activity.ScopeDay, SpentMicro: 20_050_000, CapMicro: 20_000_000}
		if event == activity.BudgetWarn {
			r.SpentMicro = 16_500_000
		}
		if err := activity.Append(e.activityPath(), r); err != nil {
			t.Fatal(err)
		}
	}
	day(activity.BudgetWarn, sessC, "Read", 30*time.Second) // warned, not stopped
	day(activity.BudgetStop, budSessA, "Bash", 20*time.Second)
	day(activity.BudgetStop, budSessB, "", 10*time.Second) // a blocked prompt

	code, out, errs := call(t, rulesCmd, "budget", "extend", "2", "--yes")
	want := "budget extend: 2 sessions have an open budget item; name one with --session <id>: " +
		budSessA + " (stopped at today's budget), " + budSessB + " (stopped at today's budget)\n"
	if code != 2 || !strings.HasSuffix(errs, want) || strings.Contains(out, "wrote") || strings.Contains(out, "closed") {
		t.Fatalf("two sessions at the day cap: exit %d\n%s%s", code, out, errs)
	}
	if _, temps := userBudget(t, e); len(temps) != 0 {
		t.Fatalf("an ambiguous extend wrote: %+v", temps)
	}
	_, list, _ := call(t, inboxCmd)
	if !strings.Contains(list, "    fix: watchdeck rules budget extend <dollars> --session <id> (one of "+budSessA+", "+budSessB+
		"), or watchdeck rules budget pause; not now: watchdeck inbox resolve budget:day:") || strings.Contains(list, sessC) {
		t.Errorf("the day item's fix line:\n%s", list)
	}

	code, out, errs = call(t, rulesCmd, "budget", "extend", "2", "--session", budSessB, "--yes")
	_, temps := userBudget(t, e)
	if code != 0 || len(temps) != 1 || temps[0].Session != budSessB || temps[0].ExtraMicro != 2_000_000 {
		t.Fatalf("naming B: exit %d %+v\n%s%s", code, temps, out, errs)
	}
	if strings.Contains(out, "closed inbox item budget:day:") {
		t.Errorf("raising B closed the item about A, which is still stopped:\n%s", out)
	}
	if _, list, _ := call(t, inboxCmd); !strings.Contains(list, "budget:day:") {
		t.Errorf("the day item is gone:\n%s", list)
	}
}

// TestRulesBudgetPauseAndResume: a pause for an hour (or eight) for every
// session, replaced by the next one; resume ends it.
func TestRulesBudgetPauseAndResume(t *testing.T) {
	e := rulesEnv(t)
	ov := overridesPath(e)
	if code, _, errs := call(t, rulesCmd, "budget", "pause", "--yes"); code != 2 || !strings.Contains(errs, "budget: no budget is set") {
		t.Fatalf("pause without a budget: exit %d %q", code, errs)
	}
	if code, out, _ := call(t, rulesCmd, "budget", "resume", "--yes"); code != 0 || out != "nothing changed: the budget is not paused\n" {
		t.Fatalf("resume without a budget: exit %d %q", code, out)
	}
	absent(t, "pause and resume without a budget", ov)

	budgetFile(t, e)
	for _, bad := range [][]string{
		{"budget", "pause", "--for"},
		{"budget", "pause", "--for", "2h"},
		{"budget", "pause", "--for=30m"},
		{"budget", "pause", "--for", "session=" + budSessA},
		{"budget", "pause", "--for="},
		{"budget", "pause", "1h"},
		{"budget", "pause", "--for", "1h", "--for", "8h"},
		{"budget", "pause", "--list"},
		{"budget", "resume", "all"},
		{"budget", "resume", "--for", "1h"},
	} {
		if code, _, _ := call(t, rulesCmd, append(bad, "--yes")...); code != 3 {
			t.Errorf("%q: exit %d, want 3", bad, code)
		}
	}
	code, out, _ := call(t, rulesCmd, "budget", "pause")
	if code != 1 || !strings.Contains(out, "Pause the spend budget for an hour, for every session: nothing is warned or stopped until then; what is spent meanwhile still counts afterwards.\n") {
		t.Fatalf("no terminal: exit %d\n%s", code, out)
	}
	if _, temps := userBudget(t, e); len(temps) != 0 {
		t.Fatalf("written without a confirm or by a usage error: %+v", temps)
	}

	start := time.Now()
	code, out, errs := call(t, rulesCmd, "budget", "pause", "--yes")
	_, temps := userBudget(t, e)
	if code != 0 || len(temps) != 1 || temps[0].Kind != manifest.TempBudgetPause || temps[0].Session != "" {
		t.Fatalf("pause: exit %d %+v\n%s%s", code, temps, out, errs)
	}
	if d := temps[0].Until.Sub(start); d < time.Hour-2*time.Second || d > time.Hour+2*time.Second {
		t.Errorf("the pause lasts %s, want an hour", d)
	}
	want := "paused the budget until " + localTime(temps[0].Until.Format(time.RFC3339)) + " (" + temps[0].ID + "; end it early with: watchdeck rules budget resume)\n"
	if !strings.Contains(out, want) || !strings.Contains(out, "wrote "+ov+"\n") {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	if _, show, _ := call(t, rulesCmd, "budget"); !strings.Contains(show, "paused for every session until ") {
		t.Errorf("show while paused:\n%s", show)
	}

	// eight hours replaces the hour
	code, out, _ = call(t, rulesCmd, "budget", "pause", "--for=8h", "--yes")
	_, temps = userBudget(t, e)
	if code != 0 || len(temps) != 1 || !strings.Contains(out, "Pause the spend budget for eight hours") {
		t.Fatalf("pause 8h: exit %d %+v\n%s", code, temps, out)
	}
	if d := temps[0].Until.Sub(start); d < 8*time.Hour-2*time.Second || d > 8*time.Hour+3*time.Second {
		t.Errorf("the pause lasts %s, want eight hours", d)
	}

	code, out, _ = call(t, rulesCmd, "budget", "resume")
	if code != 1 || !strings.Contains(out, "End the budget pause now: sessions are warned and stopped again.\n") {
		t.Fatalf("resume, no terminal: exit %d\n%s", code, out)
	}
	if _, temps := userBudget(t, e); len(temps) != 1 {
		t.Fatal("resume without a confirm ended the pause")
	}
	code, out, errs = call(t, rulesCmd, "budget", "resume", "--yes")
	if code != 0 || !strings.Contains(out, "\nresumed the budget\n") || !strings.Contains(out, "backup "+ov+".bak-") {
		t.Fatalf("resume: exit %d\n%s%s", code, out, errs)
	}
	if b, temps := userBudget(t, e); b == nil || len(temps) != 0 {
		t.Fatalf("after resume: %+v %+v", b, temps)
	}
	if code, out, _ := call(t, rulesCmd, "budget", "resume", "--yes"); code != 0 || out != "nothing changed: the budget is not paused\n" {
		t.Fatalf("resume again: exit %d %q", code, out)
	}
}

// TestRulesBudgetWritesAnswerInboxItems (R14): set, pause and off close
// the budget items they answer and say so; a warn-only set closes warns.
func TestRulesBudgetWritesAnswerInboxItems(t *testing.T) {
	e := rulesEnv(t)
	writeFile(t, overridesPath(e), "version: 2\nbudget:\n  session: 5\n  day: 20\n")
	sessItem, unknownItem := "budget:session:"+budSessA, "budget:unknown:"+budSessB
	open := func() string {
		t.Helper()
		_, out, _ := call(t, inboxCmd)
		return out
	}
	budgetRecord(t, e, activity.BudgetStop, activity.ScopeSession, budSessA, time.Second)
	budgetRecord(t, e, activity.BudgetUnknown, activity.ScopeSession, budSessB, time.Second)
	if list := open(); !strings.Contains(list, sessItem) || !strings.Contains(list, unknownItem) {
		t.Fatalf("inbox:\n%s", list)
	}

	// a day cap answers no session item
	if code, out, _ := call(t, rulesCmd, "budget", "set", "--day", "30", "--yes"); code != 0 || strings.Contains(out, "closed inbox item") {
		t.Fatalf("set --day: exit %d\n%s", code, out)
	}
	// a new session cap answers the session's stop
	code, out, _ := call(t, rulesCmd, "budget", "set", "--session", "10", "--yes")
	if code != 0 || !strings.Contains(out, "closed inbox item "+sessItem+"\n") || strings.Contains(out, unknownItem) {
		t.Fatalf("set --session: exit %d\n%s", code, out)
	}
	if list := open(); strings.Contains(list, sessItem) || !strings.Contains(list, unknownItem) {
		t.Fatalf("inbox after set:\n%s", list)
	}

	// a pause answers every stop and warn
	budgetRecord(t, e, activity.BudgetStop, activity.ScopeSession, budSessA, 0)
	if code, out, _ := call(t, rulesCmd, "budget", "pause", "--yes"); code != 0 || !strings.Contains(out, "closed inbox item "+sessItem+"\n") {
		t.Fatalf("pause: exit %d\n%s", code, out)
	}

	// off answers everything, the unknown item too
	budgetRecord(t, e, activity.BudgetStop, activity.ScopeSession, budSessA, 0)
	code, out, _ = call(t, rulesCmd, "budget", "off", "--yes")
	if code != 0 || !strings.Contains(out, "closed inbox item "+sessItem+"\n") || !strings.Contains(out, "closed inbox item "+unknownItem+"\n") {
		t.Fatalf("off: exit %d\n%s", code, out)
	}
	if list := open(); strings.Contains(list, "budget:") {
		t.Fatalf("inbox after off:\n%s", list)
	}
}

// TestRulesBudgetWarnsWithoutTheAnyToolHook (R17): a budget set while no
// settings file registers the hook for every tool is written all the same,
// with a note that names the command; once it is registered the note goes.
func TestRulesBudgetWarnsWithoutTheAnyToolHook(t *testing.T) {
	e := rulesEnv(t)
	// an install made before the budget: no hook for every tool
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	code, out, errs := call(t, rulesCmd, "budget", "set", "--session", "5", "--yes")
	if code != 0 || !strings.HasSuffix(out, budgetPartialNote) {
		t.Fatalf("set without the hook: exit %d\n%s%s", code, out, errs)
	}
	if b, _ := userBudget(t, e); b == nil || b.SessionMicro != 5_000_000 {
		t.Fatalf("the warning kept the write back: %+v", b)
	}
	for _, args := range [][]string{{"budget", "pause", "--yes"}, {"budget", "extend", "1", "--session", budSessA, "--yes"}, {"budget"}} {
		if code, out, _ := call(t, rulesCmd, args...); code != 0 || !strings.HasSuffix(out, budgetPartialNote) {
			t.Errorf("%q: exit %d\n%s", args, code, out)
		}
	}
	// removing the budget needs no hook
	if code, out, _ := call(t, rulesCmd, "budget", "off", "--yes"); code != 0 || strings.Contains(out, "Note:") {
		t.Errorf("off: exit %d\n%s", code, out)
	}

	// the install after the budget registers every tool
	if code, _, _ := call(t, rulesCmd, "budget", "set", "--session", "5", "--yes"); code != 0 {
		t.Fatal("set again")
	}
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	if code, out, _ := call(t, rulesCmd, "budget", "set", "--day", "20", "--yes"); code != 0 || strings.Contains(out, "Note:") {
		t.Errorf("set with the hook: exit %d\n%s", code, out)
	}
	if _, out, _ := call(t, rulesCmd, "budget"); !strings.HasSuffix(out, "every tool call is checked\n") || strings.Contains(out, "Note:") {
		t.Errorf("show with the hook:\n%s", out)
	}
	if _, out, _ := call(t, rulesCmd, "budget", "--json"); !strings.Contains(out, `"any_tool_hook": true`) {
		t.Errorf("--json with the hook:\n%s", out)
	}
}

// TestRulesBudgetOffNamesTheStrayAnyToolHook (whole-branch review B5): after
// `rules budget off`, a settings file that still registers the hook for
// every tool (the budget's PreToolUse * group) while the policy no longer
// needs it gets a note naming the install that narrows it, for the user's
// file and a project's; doctor's line for the file says the same. Once the
// install has narrowed it, or while the policy still needs every tool, no
// note.
func TestRulesBudgetOffNamesTheStrayAnyToolHook(t *testing.T) {
	e := rulesEnv(t)
	passSelfTest(t)
	user := filepath.Join(e.claude, "settings.json")
	if err := os.MkdirAll(filepath.Join(e.proj, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(e.proj, ".claude", "settings.json")
	note := func(file, flag string) string {
		return "Note: every tool call still runs the hook: " + file + " registers it for every tool (PreToolUse *), which the policy no longer needs; watchdeck enforce install" + flag + " narrows it\n"
	}
	userNote := note(displayHome(user, e.home), "")
	doctorSays := func(label, want string) {
		t.Helper()
		c := checkNamed(t, runDoctor(false), label)
		if want == "" && strings.Contains(c.Message, "PreToolUse *") || want != "" && !strings.HasSuffix(c.Message, "; "+want) {
			t.Errorf("doctor %s: %s %q, want suffix %q", label, c.Status, c.Message, want)
		}
	}
	doctorText := func(flag string) string {
		return "it registers the hook for every tool (PreToolUse *), which the policy no longer needs, so every tool call runs it: watchdeck enforce install" + flag + " narrows it"
	}

	// user scope: the install with a budget registers every tool
	writeFile(t, overridesPath(e), budgetS5)
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	doctorSays("user settings", "")
	code, out, errs := call(t, rulesCmd, "budget", "off", "--yes")
	if code != 0 || !strings.HasSuffix(out, "spend budget off\n"+userNote) {
		t.Fatalf("off: exit %d\n%s%s", code, out, errs)
	}
	doctorSays("user settings", doctorText(""))
	// the install narrows it: no note, and doctor is quiet about it
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	doctorSays("user settings", "")
	writeFile(t, overridesPath(e), budgetS5)
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	// a rule that names every tool still needs the group: no note
	writeFile(t, overridesPath(e), budgetS5+"rules:\n  - {id: every-tool, tool: '*', match: {argv0: [curl]}, action: log}\n")
	if code, out, _ := call(t, rulesCmd, "budget", "off", "--yes"); code != 0 || strings.Contains(out, "Note:") {
		t.Errorf("off with a rule on every tool: exit %d\n%s", code, out)
	}
	doctorSays("user settings", "")

	// project scope: the note names --project
	writeFile(t, user, "{}\n")
	writeFile(t, overridesPath(e), budgetS5)
	if code := cmdEnforce([]string{"install", "--project"}); code != 0 {
		t.Fatalf("enforce install --project exit %d", code)
	}
	code, out, errs = call(t, rulesCmd, "budget", "off", "--yes")
	if want := note(displayHome(proj, e.home), " --project"); code != 0 || !strings.HasSuffix(out, "spend budget off\n"+want) || strings.Contains(out, userNote) {
		t.Fatalf("off, project install: exit %d\n%s%s\nwant suffix %q", code, out, errs, want)
	}
	doctorSays("project settings", doctorText(" --project"))
}

// TestRulesBudgetSaysShadowMode (whole-branch review D3): under shadow mode
// a stop is only recorded, so `rules budget` and the note after set,
// extend, pause and resume say so in doctor's words, beside where the
// budget is checked; without shadow mode they do not. The usage says a cap
// refuses calls only when shadow mode is off.
func TestRulesBudgetSaysShadowMode(t *testing.T) {
	e := rulesEnv(t)
	budgetClockAt(t, time.Now().UTC().Truncate(time.Second))
	shadow := "Note: shadow mode is on, so a stop is only recorded (watchdeck rules shadow off)\n"
	ov := overridesPath(e)
	writeFile(t, ov, "version: 2\nmode: shadow\nbudget:\n  session: 5.00\n")
	if c := checkNamed(t, runDoctor(false), "budget"); !strings.Contains(c.Message, strings.TrimSuffix(strings.TrimPrefix(shadow, "Note: "), "\n")) {
		t.Fatalf("doctor's clause moved: %q", c.Message)
	}
	_, out, _ := call(t, rulesCmd, "budget")
	if !strings.HasSuffix(out, "no extra or pause in force\n"+shadow+budgetNoHookNote) {
		t.Errorf("show under shadow mode:\n%s", out)
	}
	for _, args := range [][]string{
		{"budget", "set", "--day", "20", "--yes"},
		{"budget", "extend", "1", "--session", budSessA, "--yes"},
		{"budget", "pause", "--yes"},
		{"budget", "resume", "--yes"},
	} {
		if code, out, errs := call(t, rulesCmd, args...); code != 0 || !strings.HasSuffix(out, shadow+budgetNoHookNote) {
			t.Errorf("%q under shadow mode: exit %d\n%s%s", args, code, out, errs)
		}
	}
	// with the hook on every tool the show says so after the clause
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	if _, out, _ := call(t, rulesCmd, "budget"); !strings.HasSuffix(out, shadow+"every tool call is checked\n") {
		t.Errorf("show under shadow mode, every tool hooked:\n%s", out)
	}
	// shadow mode off: no clause
	writeFile(t, ov, "version: 2\nbudget:\n  session: 5.00\n")
	if _, out, _ := call(t, rulesCmd, "budget"); strings.Contains(out, "shadow") {
		t.Errorf("show without shadow mode:\n%s", out)
	}
	if code, out, _ := call(t, rulesCmd, "budget", "set", "--day", "30", "--yes"); code != 0 || strings.Contains(out, "shadow") {
		t.Errorf("set without shadow mode: exit %d\n%s", code, out)
	}
	if !strings.Contains(strings.Join(strings.Fields(rulesUsage), " "), "At a cap (not in shadow mode) the session's tool call is refused and its turn ends") {
		t.Errorf("the usage does not say a cap refuses only outside shadow mode")
	}
}

// TestRulesBudgetNoteSaysWhatIsTrue (R17, R27): the note `rules budget`
// prints is doctor's own account of where the budget is checked, in every
// state: no hook at all (nothing checks it), an install without the
// UserPromptSubmit hook (a prompt is not checked), and the plugin's hooks
// alone (the prompt and the plugin's tools only, a known limit; enforce
// install is named only with what it costs beside the plugin).
func TestRulesBudgetNoteSaysWhatIsTrue(t *testing.T) {
	e := rulesEnv(t)
	passSelfTest(t)
	user := filepath.Join(e.claude, "settings.json")
	noPrompt := "; a prompt is not checked: the hook is not registered on UserPromptSubmit, so a stopped session's next prompt is sent (watchdeck enforce install adds it)"
	plugin := "Note: hook partial: the plugin's hooks do not register every tool, so the budget is checked at each prompt and on the plugin's tools only" +
		" (a known limit of the plugin: watchdeck enforce install would add every tool, but beside the plugin each Bash call is then decided twice)\n"
	// same: the show ends with note, and doctor's budget check with its text
	same := func(state, note string) {
		t.Helper()
		if _, out, _ := call(t, rulesCmd, "budget"); !strings.HasSuffix(out, note) {
			t.Errorf("%s: the show does not end with\n%q\n%s", state, note, out)
		}
		c := checkNamed(t, runDoctor(false), "budget")
		if !strings.HasSuffix(c.Message, "; "+strings.TrimSuffix(strings.TrimPrefix(note, "Note: "), "\n")) || c.Status != statusWarn {
			t.Errorf("%s: doctor says otherwise:\n%s %q\nnote %q", state, c.Status, c.Message, note)
		}
	}

	// no hook anywhere: the set and the show say nothing checks the budget
	if code, out, _ := call(t, rulesCmd, "budget", "set", "--session", "5", "--yes"); code != 0 || !strings.HasSuffix(out, budgetNoHookNote) || strings.Contains(out, "at each prompt") {
		t.Errorf("set with no hook: exit %d\n%s", code, out)
	}
	same("no hook", budgetNoHookNote)

	// an install made before the budget and before the lifecycle hooks
	writeFile(t, overridesPath(e), "version: 2\n")
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	dropPromptHook(t, user)
	writeFile(t, overridesPath(e), budgetS5)
	same("partial, no prompt hook", "Note: hook partial: the hook is not registered for every tool, so the budget is checked on the tools already hooked only: watchdeck enforce install adds it"+noPrompt+"\n")

	// every tool, but no prompt hook
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	dropPromptHook(t, user)
	same("every tool, no prompt hook", "Note: checked on every tool call"+noPrompt+"\n")

	// every tool in this project's settings only
	writeFile(t, user, "{}\n")
	if code := cmdEnforce([]string{"install", "--project"}); code != 0 {
		t.Fatalf("enforce install --project exit %d", code)
	}
	same("this project only", "Note: hook partial: only this project's settings register the hook for every tool, so in other projects not every tool call is checked: watchdeck enforce install adds it for every project\n")
	if code := cmdEnforce([]string{"uninstall", "--project"}); code != 0 {
		t.Fatalf("enforce uninstall --project exit %d", code)
	}

	// the plugin's hooks alone
	writeFile(t, user, "{}\n")
	writeFile(t, filepath.Join(e.claude, "plugins", "installed_plugins.json"),
		`{"version":2,"plugins":{"watchdeck@watchdeck":[{"scope":"user","installPath":"/fake/plugin","version":"0.1.0"}]}}`)
	same("plugin only", plugin)
	if code, out, _ := call(t, rulesCmd, "budget", "pause", "--yes"); code != 0 || !strings.HasSuffix(out, plugin) {
		t.Errorf("pause under the plugin: exit %d\n%s", code, out)
	}
	if c := checkNamed(t, runDoctor(false), "plugin gates"); !strings.HasSuffix(c.Message, strings.TrimSuffix(plugin[strings.Index(plugin, " (a known limit"):], "\n")) {
		t.Errorf("plugin gates: %q", c.Message)
	}
}

// TestRulesBudgetUnderABusyPolicyLock (R26): while another watchdeck holds
// the policy file's lock a budget command prints that, exits non-zero and
// writes nothing.
func TestRulesBudgetUnderABusyPolicyLock(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the 2 s lock deadline twice")
	}
	e := rulesEnv(t)
	ov := budgetFile(t, e)
	before, _ := os.ReadFile(ov)
	release := holdPolicyLock(t, ov)
	for _, args := range [][]string{
		{"budget", "set", "--day", "20", "--yes"},
		{"budget", "extend", "1", "--session", budSessA, "--yes"},
	} {
		code, out, errs := call(t, rulesCmd, args...)
		if code != 2 || !strings.Contains(errs, "watchdeck rules: "+policy.ErrPolicyBusy.Error()) {
			t.Errorf("%q: exit %d, want 2 and the busy sentence\n%s%s", args, code, out, errs)
		}
		for _, not := range []string{"wrote", "backup", "raised", "\nspend budget:", "closed", "Note:"} {
			if strings.Contains(out, not) {
				t.Errorf("%q under a held lock printed %q:\n%s", args, not, out)
			}
		}
		if after, _ := os.ReadFile(ov); string(after) != string(before) {
			t.Fatalf("%q wrote while the lock was held:\n%s", args, after)
		}
	}
	release()
	// only the holder's own write is in the file
	b, temps := userBudget(t, e)
	if b == nil || b.SessionMicro != 9_000_000 || b.DayMicro != 0 || len(temps) != 0 {
		t.Fatalf("after the lock: %+v %+v", b, temps)
	}
	// and the same command goes through once the lock is free
	if code, _, errs := call(t, rulesCmd, "budget", "set", "--day", "20", "--yes"); code != 0 {
		t.Fatalf("after release: exit %d %s", code, errs)
	}
}

// TestRulesUsageNamesBudget: the rules usage lists budget with every
// subcommand, documents the --json keys, and never spells an amount with a
// dollar sign (a shell reads $5 as a parameter).
func TestRulesUsageNamesBudget(t *testing.T) {
	for _, want := range []string{
		"| budget | ", "budget [--json]", "budget set [--session USD|off] [--day USD|off] [--warn PCT] [--yes]", "budget off [--yes]",
		"budget extend USD [--session ID] [--yes]", "budget pause [--for 1h|8h] [--yes]", "budget resume [--yes]",
		`"set"`, `"session_micro"`, `"session_usd"`, `"day_micro"`, `"day_usd"`, `"warn_percent"`, `"paused_until"`, `"temporaries"`,
		`"id"`, `"kind"`, `"session"`, `"extra_micro"`, `"extra_usd"`, `"until"`, `"sentence"`, `"error"`, `"today"`, `"date"`,
		`"spent_micro"`, `"spent_usd"`, `"floor"`, `"incomplete"`, `"today_reason"`, `"any_tool_hook"`, `"file"`,
	} {
		if !strings.Contains(rulesUsage, want) {
			t.Errorf("rules usage lacks %s", want)
		}
	}
	if strings.Contains(rulesUsage, "$") {
		t.Error("the rules usage spells an amount with a dollar sign")
	}
	// every key of the document is in the usage text
	for _, line := range strings.Split(budgetShowGolden, "\n") {
		key, _, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && strings.HasPrefix(key, `"`) && !strings.Contains(rulesUsage, key) {
			t.Errorf("the usage does not document the key %s", key)
		}
	}
	if code, _, errs := call(t, rulesCmd, "budget", "nope"); code != 3 || !strings.Contains(errs, `budget: unknown subcommand "nope"`) {
		t.Errorf("unknown subcommand: exit %d %q", code, errs)
	}
}

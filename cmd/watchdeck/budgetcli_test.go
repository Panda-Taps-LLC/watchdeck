package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
)

// Plan 11, T4b: the spend budget on the status screen, in doctor (R16, and
// the two wordings of R27), in `activity --kinds budget` (R30) and in
// `inbox`.

const (
	budgetS5    = "version: 2\nbudget:\n  session: 5.00\n"
	budgetS5D20 = "version: 2\nbudget:\n  session: 5.00\n  day: 20\n"
	// taskGate is a gate on a tool no default install hooks.
	taskGate = "subjects:\n  - {kind: agent, name: x, match: {agent_type: Explore}, tools: {deny: [Task]}}\n"
	// anyToolGate is a gate that names tools by a wildcard.
	anyToolGate = "subjects:\n  - {kind: agent, name: r, match: {agent_type: Explore}, tools: {ask: ['*']}}\n"
	// noteGate names tools by a wildcard that may name any tool, though
	// not Read: so a rule, and not the budget, wants Read hooked.
	noteGate = "subjects:\n  - {kind: agent, name: n, match: {agent_type: Explore}, tools: {ask: ['Note*']}}\n"

	capsS5D20 = "session $5.00, day $20.00, warning at 80%"
)

// statusTop splits the status screen into its unindented lines and the
// indented check lines.
func statusTop(out string) (top, checks []string) {
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if strings.HasPrefix(l, "  ") {
			checks = append(checks, l)
		} else {
			top = append(top, l)
		}
	}
	return top, checks
}

// budgetStatus runs the status screen and returns its Budget line ("" for
// none) and the indented line of the budget check ("" when it passed).
func budgetStatus(t *testing.T, args ...string) (line, check string) {
	t.Helper()
	_, out, _ := call(t, statusCmd, append([]string{"--exit-zero"}, args...)...)
	top, checks := statusTop(out)
	for i, l := range top {
		if !strings.HasPrefix(l, "Budget: ") {
			continue
		}
		if line != "" || i != 3 || len(top) != 6 {
			t.Fatalf("the Budget line is one line, the fourth of six:\n%s", out)
		}
		line = l
	}
	if line == "" && len(top) != 5 {
		t.Fatalf("without a Budget line the screen has five lines:\n%s", out)
	}
	for _, c := range checks {
		if strings.HasPrefix(c, "  warn budget: ") || strings.HasPrefix(c, "  fail budget: ") {
			check = c
		}
	}
	return line, check
}

// TestStatusBudgetLine: the status screen gains one line when a budget is
// set, and only then: the caps, today's figure when the ledger has one
// (read, never swept), and the pause. The JSON keeps its keys.
func TestStatusBudgetLine(t *testing.T) {
	e := rulesEnv(t)
	passSelfTest(t)
	setupYes(t, setupOptions{})
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	budgetClockAt(t, now)
	ov := overridesPath(e)

	// no budget: the five lines, no budget check line
	if line, check := budgetStatus(t); line != "" || check != "" {
		t.Fatalf("no budget: %q %q", line, check)
	}

	// a budget set after the install: the hook is not on every tool yet
	writeFile(t, ov, budgetS5D20)
	line, check := budgetStatus(t)
	if line != "Budget: session $5.00, day $20.00" {
		t.Errorf("line %q", line)
	}
	if !strings.Contains(check, "hook partial") || !strings.Contains(check, "watchdeck enforce install") {
		t.Errorf("check %q", check)
	}
	absent(t, "status", spendDir(e))

	// the install after the budget registers every tool: no warning
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	if line, check := budgetStatus(t); line != "Budget: session $5.00, day $20.00" || check != "" {
		t.Errorf("with the hook on every tool: %q %q", line, check)
	}

	// today's figure, once the ledger has it; reading it writes nothing
	countedDay(t, e, now)
	if line, _ := budgetStatus(t); line != "Budget: session $5.00, day $20.00; today $0.0086" {
		t.Errorf("counted day: %q", line)
	}
	unsweep(t, e)
	state := tree(t, spendDir(e))
	if line, _ := budgetStatus(t); line != "Budget: session $5.00, day $20.00; today at least $0.0086" {
		t.Errorf("a day without a finished sweep: %q", line)
	}
	if after := tree(t, spendDir(e)); after != state {
		t.Errorf("status changed the spend state:\n%s\n%s", state, after)
	}

	// paused
	until := now.Add(time.Hour).Format(time.RFC3339)
	writeFile(t, ov, budgetS5D20+"temporary:\n  - {id: t-1b2c3d4e, kind: budget_pause, until: \""+until+"\", added: \""+now.Add(-time.Minute).Format(time.RFC3339)+"\"}\n")
	line, check = budgetStatus(t)
	if line != "Budget: session $5.00, day $20.00; today at least $0.0086; paused until "+localTime(until) {
		t.Errorf("paused: %q", line)
	}
	if !strings.Contains(check, "paused until "+localTime(until)) {
		t.Errorf("paused check: %q", check)
	}

	// the JSON has no budget key (the shadow precedent): the checks carry it
	_, out, _ := call(t, statusCmd, "--json", "--exit-zero")
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if got := strings.Join(keys, ","); got != "dashboard,doctor,idle,live,needs,needs_enabled,protection,version,waiting" {
		t.Errorf("status --json keys: %s", got)
	}
	if !strings.Contains(out, `"name": "budget"`) {
		t.Errorf("the doctor report in status --json has no budget check:\n%s", out)
	}

	// a policy file that does not load: no Budget line, the check says why
	writeFile(t, ov, "version: 9\n")
	if line, check := budgetStatus(t); line != "" || !strings.HasPrefix(check, "  warn budget: unknown: ") {
		t.Errorf("invalid file: %q %q", line, check)
	}
}

// TestStatusBudgetPluginOnly: under the plugin's hooks alone the Budget
// line is the same and the budget check says what is and is not checked.
func TestStatusBudgetPluginOnly(t *testing.T) {
	e := rulesEnv(t)
	passSelfTest(t)
	setupYes(t, setupOptions{plugin: true, exclusionOnly: true})
	writeFile(t, overridesPath(e), budgetS5)
	line, check := budgetStatus(t, "--plugin")
	if line != "Budget: session $5.00" {
		t.Errorf("line %q", line)
	}
	if !strings.Contains(check, "the plugin's hooks do not register every tool") || !strings.Contains(check, "a known limit of the plugin") ||
		strings.Contains(check, "adds a hook for every tool") {
		t.Errorf("check %q", check)
	}
}

// TestDoctorBudgetLine: doctor's budget check in every state: no budget,
// no hook at all, the plugin's hooks only, an install older than the
// budget ("hook partial", with the command), the hook on every tool, an
// extra, a pause, shadow mode, and a policy file that does not load. A
// warning never fails the report.
func TestDoctorBudgetLine(t *testing.T) {
	e := rulesEnv(t)
	passSelfTest(t)
	ov := overridesPath(e)
	budget := func(plugin bool) doctorCheck {
		t.Helper()
		return checkNamed(t, runDoctor(plugin), "budget")
	}
	is := func(c doctorCheck, status, msg string) {
		t.Helper()
		if c.Status != status || c.Message != msg {
			t.Errorf("got  %s %q\nwant %s %q", c.Status, c.Message, status, msg)
		}
	}
	const partial = "; hook partial: the hook is not registered for every tool, so the budget is checked at each prompt and on the tools already hooked only: watchdeck enforce install adds it"

	is(budget(false), statusPass, "off: no spend budget is set")
	okBefore := runDoctor(false).OK

	writeFile(t, ov, budgetS5D20)
	is(budget(false), statusWarn, capsS5D20+"; not checked: no hook is registered, so nothing checks the budget (watchdeck setup)")
	// the plugin's limit, and never enforce install beside the plugin
	// without what that costs (doctor's registration check warns of it)
	is(budget(true), statusWarn, capsS5D20+"; hook partial: the plugin's hooks do not register every tool, so the budget is checked at each prompt and on the plugin's tools only"+
		" (a known limit of the plugin: watchdeck enforce install would add every tool, but beside the plugin each Bash call is then decided twice)")
	if ok := runDoctor(false).OK; ok != okBefore {
		t.Errorf("a budget warning changed OK: %v to %v", okBefore, ok)
	}

	// an install made before the budget
	writeFile(t, ov, "version: 2\n")
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	is(budget(false), statusPass, "off: no spend budget is set")
	writeFile(t, ov, budgetS5D20)
	is(budget(false), statusWarn, capsS5D20+partial)

	// the install after it
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	is(budget(false), statusPass, capsS5D20+"; checked on every tool call")
	// a settings file that registers every tool covers the plugin's gap too
	is(budget(true), statusPass, capsS5D20+"; checked on every tool call")

	// one cap only
	writeFile(t, ov, "version: 2\nbudget:\n  day: 12.5\n  warn: 60\n")
	is(budget(false), statusPass, "day $12.50, warning at 60%; checked on every tool call")
	writeFile(t, ov, budgetS5D20)

	// an extra is said, and is no warning
	if code, _, errs := call(t, rulesCmd, "budget", "extend", "1", "--session", budSessA, "--yes"); code != 0 {
		t.Fatalf("extend: %s", errs)
	}
	is(budget(false), statusPass, capsS5D20+"; 1 extra in force; checked on every tool call")
	if code, _, errs := call(t, rulesCmd, "budget", "extend", "1", "--session", budSessB, "--yes"); code != 0 {
		t.Fatalf("extend: %s", errs)
	}
	is(budget(false), statusPass, capsS5D20+"; 2 extras in force; checked on every tool call")

	// a pause is a warning: nothing is stopped while it lasts
	if code, _, errs := call(t, rulesCmd, "budget", "pause", "--yes"); code != 0 {
		t.Fatalf("pause: %s", errs)
	}
	_, temps := userBudget(t, e)
	until := localTime(temps[len(temps)-1].Until.Format(time.RFC3339))
	is(budget(false), statusWarn, capsS5D20+"; 2 extras in force; paused until "+until+": no session is warned or stopped until then (end it with: watchdeck rules budget resume); checked on every tool call")
	if code, _, errs := call(t, rulesCmd, "budget", "resume", "--yes"); code != 0 {
		t.Fatalf("resume: %s", errs)
	}

	// shadow mode only records a stop
	writeFile(t, ov, "version: 2\nmode: shadow\nbudget:\n  session: 5.00\n  day: 20\n")
	is(budget(false), statusWarn, capsS5D20+"; shadow mode is on, so a stop is only recorded (watchdeck rules shadow off); checked on every tool call")

	// a policy file that does not load has no budget
	writeFile(t, ov, "version: 9\n")
	c := budget(false)
	if c.Status != statusWarn || !strings.HasPrefix(c.Message, "unknown: ") || !strings.HasSuffix(c.Message, "; no budget is enforced until the policy file loads") {
		t.Errorf("invalid file: %+v", c)
	}
}

// TestDoctorBudgetWhereChecked: the budget check says no more than is
// true when the hook is registered for every tool in this project's
// settings only, and when no settings file registers it on UserPromptSubmit
// (an install from before the lifecycle hooks): then a stopped session's
// next prompt is not blocked, and the check says so instead of "at each
// prompt".
func TestDoctorBudgetWhereChecked(t *testing.T) {
	e := rulesEnv(t)
	passSelfTest(t)
	writeFile(t, overridesPath(e), budgetS5D20)
	budget := func() doctorCheck {
		t.Helper()
		return checkNamed(t, runDoctor(false), "budget")
	}

	// every tool in this project's settings, nothing in the user's
	if code := cmdEnforce([]string{"install", "--project"}); code != 0 {
		t.Fatalf("enforce install --project exit %d", code)
	}
	// the user's own file registers nothing here, so other projects get no
	// check at all: the text claims no prompt and no tool for them
	if c := budget(); c.Status != statusWarn || c.Message != capsS5D20+"; hook partial: only this project's settings register the hook for every tool, so in other projects not every tool call is checked: watchdeck enforce install adds it for every project" {
		t.Errorf("project only: %s %q", c.Status, c.Message)
	}
	if code := cmdEnforce([]string{"uninstall", "--project"}); code != 0 {
		t.Fatalf("enforce uninstall --project exit %d", code)
	}

	// every tool in the user's settings, but no UserPromptSubmit hook
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	user := filepath.Join(e.claude, "settings.json")
	dropPromptHook(t, user)
	noPrompt := "; a prompt is not checked: the hook is not registered on UserPromptSubmit, so a stopped session's next prompt is sent (watchdeck enforce install adds it)"
	if c := budget(); c.Status != statusWarn || c.Message != capsS5D20+"; checked on every tool call"+noPrompt {
		t.Errorf("no prompt hook: %s %q", c.Status, c.Message)
	}

	// an install made before the budget and without the prompt hook: the
	// partial text does not claim the prompt either
	writeFile(t, user, "{}\n")
	writeFile(t, overridesPath(e), "version: 2\n")
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	dropPromptHook(t, user)
	writeFile(t, overridesPath(e), budgetS5D20)
	if c := budget(); c.Status != statusWarn || c.Message != capsS5D20+"; hook partial: the hook is not registered for every tool, so the budget is checked on the tools already hooked only: watchdeck enforce install adds it"+noPrompt {
		t.Errorf("partial, no prompt hook: %s %q", c.Status, c.Message)
	}
	// the plugin registers UserPromptSubmit
	if c := checkNamed(t, runDoctor(true), "budget"); strings.Contains(c.Message, "a prompt is not checked") {
		t.Errorf("with the plugin: %q", c.Message)
	}
}

// dropPromptHook removes the UserPromptSubmit registrations from a
// settings file, as in an install made before the lifecycle hooks.
func dropPromptHook(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	hooks, _ := doc["hooks"].(map[string]any)
	if _, ok := hooks["UserPromptSubmit"]; !ok {
		t.Fatalf("no UserPromptSubmit in %s:\n%s", path, b)
	}
	delete(hooks, "UserPromptSubmit")
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(out)+"\n")
}

// TestDoctorBudgetOnlyWordings (R27): when the only thing that needs the
// hook on every tool is the spend budget, doctor says so in the settings
// file's line and in the file-tools line, instead of naming a rule that
// does not exist; a gate with no hook, or a rule that names every tool,
// keeps the old words.
func TestDoctorBudgetOnlyWordings(t *testing.T) {
	e := rulesEnv(t)
	passSelfTest(t)
	user := filepath.Join(e.claude, "settings.json")
	ov := overridesPath(e)
	// the recommended native rules cover reads, so Read is not hooked
	writeFile(t, user, recommendedSettings(t))
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	lines := func() (file, tools doctorCheck) {
		t.Helper()
		rep := runDoctor(false)
		return checkNamed(t, rep, "user settings"), checkNamed(t, rep, "file tools")
	}
	const credWrites = "hooked for Write, Edit, MultiEdit, NotebookEdit (cred-in-write/aws-access-key-id asks before a write)"
	const budgetOnly = "; but your spend budget needs the hook on every tool, and it is not registered for every tool here (PreToolUse *): until it is, the budget is checked at each prompt and on the tools hooked here; watchdeck enforce install adds it"

	// the budget alone
	writeFile(t, ov, budgetS5)
	file, tools := lines()
	if file.Status != statusWarn || !strings.HasSuffix(file.Message, budgetOnly) || strings.Contains(file.Message, "the policy has rules for tools") {
		t.Errorf("settings line for a budget alone:\n%s %s", file.Status, file.Message)
	}
	if want := credWrites + "; Read not hooked but the spend budget needs it: watchdeck enforce install"; tools.Status != statusWarn || tools.Message != want {
		t.Errorf("file tools for a budget alone:\ngot  %s %q\nwant %s %q", tools.Status, tools.Message, statusWarn, want)
	}

	// the budget and a gate on a tool with no hook: both are said
	writeFile(t, ov, budgetS5+taskGate)
	file, _ = lines()
	if file.Status != statusWarn || !strings.HasSuffix(file.Message, "; but the policy has rules for tools with no hook registered (PreToolUse Task), and your spend budget needs the hook on every tool (PreToolUse *): watchdeck enforce install adds them") {
		t.Errorf("settings line for a budget and a gate:\n%s %s", file.Status, file.Message)
	}

	// the budget and a rule that names every tool: the rule is the reason
	writeFile(t, ov, budgetS5+anyToolGate)
	file, tools = lines()
	if !strings.Contains(tools.Message, "(a rule that names every tool)") || strings.Contains(tools.Message, "the spend budget") {
		t.Errorf("file tools for a budget and a rule on every tool: %q", tools.Message)
	}
	if !strings.Contains(file.Message, "but the policy has rules for tools with no hook registered (PreToolUse *") {
		t.Errorf("settings line for a budget and a rule on every tool: %q", file.Message)
	}
	// a wildcard rule that does not name Read still wants every tool: Read
	// is needed by that rule, not by the budget alone
	writeFile(t, ov, budgetS5+noteGate)
	if _, tools = lines(); !strings.Contains(tools.Message, "Read not hooked but a rule that names every tool needs it") || strings.Contains(tools.Message, "the spend budget") {
		t.Errorf("file tools for a budget and a wildcard rule: %q", tools.Message)
	}

	// no budget: the old words, untouched
	writeFile(t, ov, "version: 2\n"+taskGate)
	file, _ = lines()
	if !strings.HasSuffix(file.Message, "; but the policy has rules for tools with no hook registered (PreToolUse Task): watchdeck enforce install adds them") || strings.Contains(file.Message, "budget") {
		t.Errorf("settings line without a budget: %q", file.Message)
	}
	writeFile(t, ov, "version: 2\n"+anyToolGate)
	if _, tools = lines(); !strings.Contains(tools.Message, "a rule that names every tool") {
		t.Errorf("file tools without a budget: %q", tools.Message)
	}

	// once the hook is on every tool, the budget is the reason it is
	writeFile(t, ov, budgetS5)
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	file, tools = lines()
	if file.Status != statusPass || tools.Status != statusPass || tools.Message != credWrites+"; hooked for Read (the spend budget)" {
		t.Errorf("with the hook on every tool:\n%s %q\n%s %q", file.Status, file.Message, tools.Status, tools.Message)
	}
}

// TestActivityKindsBudget (R30): --kinds takes budget, and a budget record
// is one line: the event, the scope, the amounts in dollars, the floor's
// words, and the tool (or "prompt" for a blocked prompt).
func TestActivityKindsBudget(t *testing.T) {
	e := newTestEnv(t)
	at := seed(t, e.activityPath(), e.proj)
	ts := func(d time.Duration) string { return at.Add(d).Format(time.RFC3339Nano) }
	base := func(d time.Duration, event, scope string, spent, limit int64) activity.Record {
		return activity.Record{Kind: activity.KindBudget, TS: ts(d), SessionID: budSessA, Cwd: e.proj, Event: event, Scope: scope, SpentMicro: spent, CapMicro: limit}
	}
	stop := base(10*time.Second, activity.BudgetStop, activity.ScopeSession, 5_030_000, 5_000_000)
	stop.ToolName = "Bash"
	block := base(11*time.Second, activity.BudgetStop, activity.ScopeDay, 20_100_000, 20_000_000)
	block.Floor = "unpriced deadline"
	warn := base(12*time.Second, activity.BudgetWarn, activity.ScopeSession, 4_020_000, 5_000_000)
	warn.ToolName = "mcp__github__create_issue"
	unknown := base(13*time.Second, activity.BudgetUnknown, activity.ScopeSession, 0, 0)
	unknown.ToolName, unknown.Floor = "Read", "no_transcript"
	shadow := base(14*time.Second, activity.BudgetStop, activity.ScopeSession, 6_000_000, 5_000_000)
	shadow.ToolName, shadow.Shadow, shadow.Decision, shadow.Would = "Task", true, activity.DecisionShadow, "deny"
	// the hook's own unknown on an error: nothing spent, the session cap
	hookUnknown := base(15*time.Second, activity.BudgetUnknown, activity.ScopeSession, 0, 5_000_000)
	hookUnknown.ToolName, hookUnknown.Floor = "Read", "no_transcript"
	// and on a floor: what could be counted, at least
	floorUnknown := base(16*time.Second, activity.BudgetUnknown, activity.ScopeSession, 3_000_000, 5_000_000)
	floorUnknown.ToolName, floorUnknown.Floor = "Bash", "unpriced"
	for _, r := range []activity.Record{stop, block, warn, unknown, shadow, hookUnknown, floorUnknown} {
		if err := activity.Append(e.activityPath(), r); err != nil {
			t.Fatal(err)
		}
	}

	code, out, errs := call(t, activityCmd, "--kinds", "budget")
	want := ts(10*time.Second) + "  budget         -  stop session $5.03 of $5.00  Bash\n" +
		ts(11*time.Second) + "  budget         -  stop day at least $20.10 of $20.00 (unpriced, deadline)  prompt\n" +
		ts(12*time.Second) + "  budget         -  warn session $4.02 of $5.00  mcp__github__create_issue\n" +
		ts(13*time.Second) + "  budget         -  unknown session (no_transcript)  Read\n" +
		ts(14*time.Second) + "  budget         -  stop session $6.00 of $5.00 (shadow: would deny)  Task\n" +
		ts(15*time.Second) + "  budget         -  unknown session (no_transcript)  Read\n" +
		ts(16*time.Second) + "  budget         -  unknown session at least $3.00 of $5.00 (unpriced)  Bash\n"
	if code != 0 || out != want || errs != "" {
		t.Fatalf("--kinds budget: exit %d\ngot\n%s\nwant\n%s\n%s", code, out, want, errs)
	}

	// with another kind, and in the default listing
	_, out, _ = call(t, activityCmd, "--kinds", "denied, budget")
	if n := strings.Count(out, "\n"); n != 8 || !strings.Contains(out, "  denied  ") {
		t.Errorf("--kinds denied,budget: %d lines\n%s", n, out)
	}
	if _, out, _ = call(t, activityCmd); !strings.Contains(out, "stop session $5.03 of $5.00  Bash\n") {
		t.Errorf("the default listing does not render a budget record:\n%s", out)
	}

	// --json carries the record's own fields
	code, out, _ = call(t, activityCmd, "--kinds", "budget", "--json")
	var page activityPage
	if err := json.Unmarshal([]byte(out), &page); code != 0 || err != nil || len(page.Records) != 7 {
		t.Fatalf("--json: exit %d %v\n%s", code, err, out)
	}
	if r := page.Records[1]; r.Kind != activity.KindBudget || r.Event != activity.BudgetStop || r.Scope != activity.ScopeDay || r.SpentMicro != 20_100_000 || r.CapMicro != 20_000_000 || r.Floor != "unpriced deadline" || r.ToolName != "" {
		t.Errorf("--json record: %+v", r)
	}

	// an unknown kind still exits 3, and the message names budget
	if code, _, errs := call(t, activityCmd, "--kinds", "budgets"); code != 3 || !strings.Contains(errs, "want decision, run, skill_invoked, denied, budget") {
		t.Errorf("unknown kind: exit %d %q", code, errs)
	}
	if !strings.Contains(activityUsage, "budget") {
		t.Error("the activity usage does not name the budget kind")
	}

	// a line of kind budget the hook would never write shows none of its text
	f, err := os.OpenFile(e.activityPath(), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"v":1,"kind":"budget","ts":"` + ts(20*time.Second) + `","event":"stop; rm -rf ~","scope":"session","command":"HANDWRITTEN","tool_name":"Bash"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	_, out, _ = call(t, activityCmd, "--kinds", "budget")
	if !strings.HasSuffix(out, ts(20*time.Second)+"  budget         -  not a budget record  -\n") || strings.Contains(out, "HANDWRITTEN") || strings.Contains(out, "rm -rf") {
		t.Errorf("a hand-written line:\n%s", out)
	}
}

// TestInboxBudgetItem: `inbox` lists a budget item with the commands that
// answer it; `inbox resolve` closes it and never raises a cap: add has
// nothing to add, dismiss is an acknowledgement (the next stop opens the
// item again), and an ack closes an item whose record is ahead of the
// clock with one answer.
func TestInboxBudgetItem(t *testing.T) {
	e := rulesEnv(t)
	writeFile(t, overridesPath(e), budgetS5D20)
	id := "budget:session:" + budSessA
	list := func() string {
		t.Helper()
		code, out, errs := call(t, inboxCmd)
		if code != 0 {
			t.Fatalf("inbox: exit %d %s", code, errs)
		}
		return out
	}
	budgetRecord(t, e, activity.BudgetStop, activity.ScopeSession, budSessA, time.Second)
	out := list()
	for _, want := range []string{
		id + "  budget  ", "  Spend budget  this session reached its spend budget and was stopped\n",
		"    fix: watchdeck rules budget extend <dollars> --session " + budSessA + ", or watchdeck rules budget pause; not now: watchdeck inbox resolve " + id + " ack\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("inbox lacks %q:\n%s", want, out)
		}
	}

	// add: nothing to add, nothing raised
	code, out, _ := call(t, inboxCmd, "resolve", id, "add", "--yes")
	if code != 1 || !strings.Contains(out, "this item has no rule to add") || !strings.Contains(out, "(raise the budget with: watchdeck rules budget extend <dollars> --session "+budSessA) {
		t.Fatalf("resolve add: exit %d\n%s", code, out)
	}
	// no claim that only the person can (whole-branch review D2): anything
	// that can write the policy file can raise it
	if strings.Contains(strings.ToLower(out), "only you") {
		t.Fatalf("resolve add claims exclusivity:\n%s", out)
	}
	if b, temps := userBudget(t, e); b.SessionMicro != 5_000_000 || b.DayMicro != 20_000_000 || len(temps) != 0 {
		t.Fatalf("inbox resolve changed the budget: %+v %+v", b, temps)
	}
	if !strings.Contains(list(), id) {
		t.Fatal("resolve add closed the item")
	}

	// dismiss is an acknowledgement here: it closes this item only
	code, out, _ = call(t, inboxCmd, "resolve", id, "dismiss")
	if code != 0 || !strings.Contains(out, "resolved "+id+" (acknowledge)\n") || !strings.Contains(out, "a budget item cannot be dismissed for good") {
		t.Fatalf("resolve dismiss: exit %d\n%s", code, out)
	}
	if strings.Contains(list(), id) {
		t.Fatal("dismiss left the item open")
	}
	budgetRecord(t, e, activity.BudgetStop, activity.ScopeSession, budSessA, 0)
	if !strings.Contains(list(), id) {
		t.Fatal("after a dismiss the next stop does not open the item again")
	}

	// an ack closes an item whose newest record is ahead of the clock
	budgetRecord(t, e, activity.BudgetStop, activity.ScopeSession, budSessA, -20*time.Second)
	if code, out, _ := call(t, inboxCmd, "resolve", id, "ack"); code != 0 || !strings.Contains(out, "resolved "+id+" (acknowledge)\n") {
		t.Fatalf("resolve ack: exit %d\n%s", code, out)
	}
	if strings.Contains(list(), id) {
		t.Fatal("one ack did not close an item whose record is ahead of the clock")
	}
	if b, temps := userBudget(t, e); b.SessionMicro != 5_000_000 || len(temps) != 0 {
		t.Fatalf("inbox resolve changed the budget: %+v %+v", b, temps)
	}

	// an item that names no cap to raise: only the ack
	budgetRecord(t, e, activity.BudgetUnknown, activity.ScopeSession, budSessB, 0)
	unknown := "budget:unknown:" + budSessB
	if out := list(); !strings.Contains(out, "    fix: none; watchdeck inbox resolve "+unknown+" ack\n") {
		t.Errorf("an unknown item's fix line:\n%s", out)
	}
}

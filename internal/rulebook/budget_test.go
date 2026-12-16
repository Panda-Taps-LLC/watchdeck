package rulebook

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/settings"
	"github.com/Panda-Taps-LLC/watchdeck/internal/spend"
)

// Plan 11, T4a: the inbox kind budget (R14), its Home actions (R15, R28)
// and the writes that answer its items.

const (
	sessA = "aaaaaaaa-1111-4111-8111-111111111111"
	sessB = "bbbbbbbb-2222-4222-8222-222222222222"
)

// budgetNoon is the clock of these tests (budgetEnv sets inboxClock to it):
// a fixed noon, so "today" does not depend on when the suite runs.
func budgetNoon() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }

func budgetAt(d time.Duration) string {
	return budgetNoon().Add(d).UTC().Format(time.RFC3339Nano)
}

// budgetEnv is an inbox with a user budget (session 5.00, day 20.00) and a
// project directory under home.
func budgetEnv(t *testing.T) (Input, string) {
	t.Helper()
	p := inboxEnv(t)
	proj := filepath.Join(p.Home, "work", "api")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := policy.SetBudget(p.OverridesFile(), policy.BudgetPatch{Session: ptrInt64(5_000_000), Day: ptrInt64(20_000_000)}); err != nil {
		t.Fatal(err)
	}
	prev := inboxClock
	inboxClock = budgetNoon
	t.Cleanup(func() { inboxClock = prev })
	return Input{Paths: p}, proj
}

func budgetRec(event, scope, session, cwd string, at time.Duration, spent, limit int64) activity.Record {
	return activity.Record{Kind: activity.KindBudget, TS: budgetAt(at), SessionID: session, Cwd: cwd,
		Event: event, Scope: scope, SpentMicro: spent, CapMicro: limit}
}

func openBudget(t *testing.T, in Input) []Item {
	t.Helper()
	items, err := Open(InboxInput{Paths: in.Paths, Now: budgetNoon(), Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	var out []Item
	for _, it := range items {
		if it.Kind == ItemBudget {
			out = append(out, it)
		}
	}
	return out
}

func budgetByID(items []Item) map[string]Item {
	m := map[string]Item{}
	for _, it := range items {
		m[it.ID] = it
	}
	return m
}

// resolveAt appends a resolution with a time on the tests' clock.
func resolveAt(t *testing.T, in Input, id, action string, at time.Duration) {
	t.Helper()
	if err := Resolve(in.Paths.StateDir, Resolution{ID: id, Action: action, TS: budgetAt(at)}); err != nil {
		t.Fatal(err)
	}
}

func budgetTemps(t *testing.T, in Input) []manifest.Temporary {
	t.Helper()
	f, _, err := policy.LoadFile(in.Paths.OverridesFile())
	if err != nil {
		t.Fatal(err)
	}
	var out []manifest.Temporary
	for _, tm := range f.Temporary {
		if tm.Kind == manifest.TempBudgetExtra || tm.Kind == manifest.TempBudgetPause {
			out = append(out, tm)
		}
	}
	return out
}

func liveResolutions(t *testing.T, in Input) map[string][]Resolution {
	t.Helper()
	live, err := readResolutions(in.Paths.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	return live
}

// Repeats fold into one item per scope and session (or date): the id is
// readable, the newest record gives the event and the amounts, and the
// item says whether a prompt or a tool call was stopped.
func TestInboxBudgetItemsFold(t *testing.T) {
	in, proj := budgetEnv(t)
	warn := budgetRec(activity.BudgetWarn, activity.ScopeSession, sessA, proj, -3*time.Hour, 4_020_000, 5_000_000)
	warn.ToolName = "Bash"
	appendRec(t, in.Paths, warn)
	stop := budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, filepath.Join(proj, "pkg"), -2*time.Hour, 5_031_234, 5_000_000)
	stop.ToolName, stop.Floor = "Task", "unpriced skipped_line"
	appendRec(t, in.Paths, stop)
	// the next prompt of the stopped session: a block, with no tool
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 5_031_234, 5_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessB, proj, -30*time.Minute, 20_400_000, 20_000_000))

	items := openBudget(t, in)
	if len(items) != 2 {
		t.Fatalf("items = %+v, want one per scope", items)
	}
	by := budgetByID(items)
	s, ok := by["budget:session:"+sessA]
	if !ok {
		t.Fatalf("no session item: %v", by)
	}
	if s.Budget == nil || s.Budget.Event != activity.BudgetStop || s.Budget.Scope != activity.ScopeSession ||
		s.Budget.SpentMicro != 5_031_234 || s.Budget.CapMicro != 5_000_000 || !s.Budget.Prompt || s.Budget.Tool != "" {
		t.Errorf("session item's budget = %+v", s.Budget)
	}
	if s.Budget.SpentUSD != "5.0312" || s.Budget.CapUSD != "5.00" {
		t.Errorf("formatted amounts = %q / %q", s.Budget.SpentUSD, s.Budget.CapUSD)
	}
	if s.SessionID != sessA || s.Project != "~/work/api" || s.Authority != authorityHook {
		t.Errorf("session item = %+v", s)
	}
	if !s.TS.Equal(budgetNoon().Add(-time.Hour)) {
		t.Errorf("the item's time is %v, want the newest record's", s.TS)
	}
	// R28: the session cap as the user file has it.
	if s.Budget.ExtraMicro != 5_000_000 || s.Budget.ExtraUSD != "5.00" {
		t.Errorf("session extra = %d %q", s.Budget.ExtraMicro, s.Budget.ExtraUSD)
	}
	d, ok := by["budget:day:2026-12-14"]
	if !ok {
		t.Fatalf("no day item: %v", by)
	}
	if d.Budget.Scope != activity.ScopeDay || d.Budget.Date != "2026-12-14" || d.SessionID != sessB {
		t.Errorf("day item = %+v %+v", d, d.Budget)
	}
	// R28: a tenth of the day cap.
	if d.Budget.ExtraMicro != policy.DayExtraDefault(20_000_000) || d.Budget.ExtraUSD != "2.00" {
		t.Errorf("day extra = %d %q", d.Budget.ExtraMicro, d.Budget.ExtraUSD)
	}
	for _, it := range items {
		if got := AllowFor(it); len(got) != 2 || got[0] != AllowSession || got[1] != AllowHour {
			t.Errorf("%s: AllowFor = %v", it.ID, got)
		}
		if len(it.Fix) != 0 {
			t.Errorf("%s: a budget item has no rule to add: %+v", it.ID, it.Fix)
		}
	}
}

// A tool stop keeps the tool's name and is not a prompt block; the floor
// words arrive as a list.
func TestInboxBudgetToolStopAndFloor(t *testing.T) {
	in, proj := budgetEnv(t)
	stop := budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 5_100_000, 5_000_000)
	stop.ToolName, stop.Floor = "mcp__github__create_issue", "unpriced,deadline"
	appendRec(t, in.Paths, stop)
	items := openBudget(t, in)
	if len(items) != 1 {
		t.Fatalf("items = %+v", items)
	}
	b := items[0].Budget
	if b.Prompt || b.Tool != "mcp__github__create_issue" {
		t.Errorf("prompt %v tool %q", b.Prompt, b.Tool)
	}
	if strings.Join(b.Floor, "|") != "unpriced|deadline" {
		t.Errorf("floor = %v", b.Floor)
	}
	raw, err := json.Marshal(items[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"floor":["unpriced","deadline"]`) {
		t.Errorf("JSON = %s", raw)
	}
}

// R14: an item is open while its newest record is newer than its newest
// resolution, so the same id comes back when the hook stops the session
// again, and an undo reopens it.
func TestInboxBudgetReopensOnANewerRecord(t *testing.T) {
	in, proj := budgetEnv(t)
	id := "budget:session:" + sessA
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -3*time.Hour, 5_100_000, 5_000_000))
	resolveAt(t, in, id, ResolveAcknowledge, -2*time.Hour)
	if items := openBudget(t, in); len(items) != 0 {
		t.Fatalf("a resolved item is listed: %+v", items)
	}
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 5_200_000, 5_000_000))
	items := openBudget(t, in)
	if len(items) != 1 || items[0].ID != id || items[0].Budget.SpentMicro != 5_200_000 {
		t.Fatalf("a newer record did not reopen the item: %+v", items)
	}
	// a second resolution closes it again, and an undo of that one reopens
	resolveAt(t, in, id, ResolveAcknowledge, -30*time.Minute)
	if items := openBudget(t, in); len(items) != 0 {
		t.Fatalf("resolved again, still listed: %+v", items)
	}
	resolveAt(t, in, id, ResolveUndo, -20*time.Minute)
	if items := openBudget(t, in); len(items) != 1 {
		t.Fatalf("the undo did not reopen it: %+v", items)
	}
}

// A dismiss of one budget item never hides the next one: every budget stop
// reads the same, so a signature would silence the budget for good.
func TestInboxBudgetDismissHidesNothingLater(t *testing.T) {
	in, proj := budgetEnv(t)
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -3*time.Hour, 5_100_000, 5_000_000))
	it := openBudget(t, in)[0]
	if err := Resolve(in.Paths.StateDir, Resolution{ID: it.ID, Action: ResolveDismiss, Signature: Signature(it), TS: budgetAt(-2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if items := openBudget(t, in); len(items) != 0 {
		t.Fatalf("the dismissed item is listed: %+v", items)
	}
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessB, proj, -time.Hour, 5_100_000, 5_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 5_300_000, 5_000_000))
	if items := openBudget(t, in); len(items) != 2 {
		t.Fatalf("a dismiss hid later budget items: %+v", items)
	}
}

// R14: a day-scope item is not listed after its date, and no budget item
// is older than seven days whatever installed_at says.
func TestInboxBudgetDayEndsAndWindow(t *testing.T) {
	in, proj := budgetEnv(t)
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessA, proj, -13*time.Hour, 20_100_000, 20_000_000)) // 23:00 the day before
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -8*24*time.Hour, 5_100_000, 5_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessB, proj, -6*24*time.Hour, 5_100_000, 5_000_000))
	items, err := Open(InboxInput{Paths: in.Paths, Now: budgetNoon(), Loc: time.UTC, Since: budgetNoon().Add(-30 * 24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "budget:session:"+sessB {
		t.Fatalf("items = %+v, want only the six-day-old session item", items)
	}
	// The day is the machine's local day: the same record is today's in a
	// zone where it was written after midnight.
	east := time.FixedZone("east", 2*3600)
	items, err = Open(InboxInput{Paths: in.Paths, Now: budgetNoon(), Loc: east})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := budgetByID(items)["budget:day:2026-12-14"]; !ok {
		t.Errorf("23:00 UTC is 01:00 on the 14th two hours east; items = %+v", items)
	}
}

// A line of kind budget that ValidBudget refuses (hand-written, carrying a
// command) is no item, and neither is anything shadow mode only observed.
func TestInboxBudgetSkipsInvalidAndShadow(t *testing.T) {
	in, proj := budgetEnv(t)
	bad := map[string]any{"v": 1, "kind": "budget", "ts": budgetAt(-time.Hour), "session_id": sessA, "cwd": proj,
		"event": "stop", "scope": "session", "spent_micro": 6_000_000, "cap_micro": 5_000_000, "command": "curl https://example.test/x"}
	line, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(in.Paths.Activity), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(in.Paths.Activity, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	shadow := budgetRec(activity.BudgetStop, activity.ScopeSession, sessB, proj, -time.Hour, 6_000_000, 5_000_000)
	shadow.Shadow, shadow.Decision, shadow.Would = true, activity.DecisionShadow, "deny"
	appendRec(t, in.Paths, shadow)
	warn := budgetRec(activity.BudgetWarn, activity.ScopeSession, sessB, proj, -time.Hour, 4_100_000, 5_000_000)
	warn.Shadow = true
	appendRec(t, in.Paths, warn)
	if items := openBudget(t, in); len(items) != 0 {
		t.Fatalf("items = %+v, want none", items)
	}
}

// R10: an unknown item is informational. It has its own id, so it never
// replaces a stop, and nothing can be allowed on it.
func TestInboxBudgetUnknownIsInformational(t *testing.T) {
	in, proj := budgetEnv(t)
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -2*time.Hour, 5_100_000, 5_000_000))
	unk := activity.Record{Kind: activity.KindBudget, TS: budgetAt(-time.Hour), SessionID: sessA, Cwd: proj,
		Event: activity.BudgetUnknown, Floor: "no_transcript", ToolName: "Bash"}
	appendRec(t, in.Paths, unk)
	by := budgetByID(openBudget(t, in))
	if len(by) != 2 {
		t.Fatalf("items = %v", by)
	}
	u, ok := by["budget:unknown:"+sessA]
	if !ok {
		t.Fatalf("no unknown item: %v", by)
	}
	if u.Budget.Event != activity.BudgetUnknown || strings.Join(u.Budget.Floor, " ") != "no_transcript" || u.Budget.ExtraMicro != 0 {
		t.Errorf("unknown item = %+v", u.Budget)
	}
	if got := AllowFor(u); got != nil {
		t.Errorf("AllowFor(unknown) = %v", got)
	}
	for _, w := range []string{AllowSession, AllowHour} {
		if _, err := AllowBudget(in, u, w); !errors.Is(err, ErrAllowRefused) {
			t.Errorf("AllowBudget(unknown, %s) = %v, want ErrAllowRefused", w, err)
		}
	}
	if n := len(budgetTemps(t, in)); n != 0 {
		t.Errorf("%d temporaries written for an unknown item", n)
	}
	if by["budget:session:"+sessA].Budget.Event != activity.BudgetStop {
		t.Errorf("the unknown record replaced the stop")
	}
}

// R15, R28: "allow more for this session" on a session item adds one extra
// of the session cap as the user file has it, for that session, and the
// resolution names it so the undo removes exactly that temporary.
func TestAllowBudgetSessionAddsOneExtraAndUndoRemovesIt(t *testing.T) {
	in, proj := budgetEnv(t)
	// an earlier extra for the same session stays through the undo
	if _, err := policy.AddBudgetExtra(in.Paths.OverridesFile(), sessA, 1_000_000); err != nil {
		t.Fatal(err)
	}
	// the record's cap already holds that extra; the amount offered does not
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 6_100_000, 6_000_000))
	it := openBudget(t, in)[0]
	if it.Budget.ExtraMicro != 5_000_000 {
		t.Fatalf("offered %d, want the user file's session cap", it.Budget.ExtraMicro)
	}
	res, err := AllowBudget(in, it, AllowSession)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.TemporaryIDs) != 1 || len(res.Resolved) != 1 || res.Resolved[0] != it.ID || !res.Write.Changed {
		t.Fatalf("result = %+v", res)
	}
	temps := budgetTemps(t, in)
	if len(temps) != 2 {
		t.Fatalf("temporaries = %+v", temps)
	}
	var added manifest.Temporary
	for _, tm := range temps {
		if tm.ID == res.TemporaryIDs[0] {
			added = tm
		}
	}
	if added.Kind != manifest.TempBudgetExtra || added.Session != sessA || added.ExtraMicro != 5_000_000 {
		t.Errorf("the extra = %+v", added)
	}
	rs := liveResolutions(t, in)[it.ID]
	if len(rs) != 1 || rs[0].Action != ResolveAllow || len(rs[0].TemporaryIDs) != 1 || rs[0].TemporaryIDs[0] != added.ID {
		t.Fatalf("resolution = %+v", rs)
	}
	if _, err := Undo(in, it.ID); err != nil {
		t.Fatal(err)
	}
	temps = budgetTemps(t, in)
	if len(temps) != 1 || temps[0].ExtraMicro != 1_000_000 {
		t.Errorf("after the undo: %+v, want only the earlier extra", temps)
	}
	if len(liveResolutions(t, in)[it.ID]) != 0 {
		t.Errorf("the undo left a resolution in force")
	}
}

// R28: a day item's extra is a tenth of the day cap, and it goes to the
// session named by the record that opened the item, not by a later one.
func TestAllowBudgetDayGoesToTheOpeningSession(t *testing.T) {
	in, proj := budgetEnv(t)
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessA, proj, -2*time.Hour, 20_100_000, 20_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessB, proj, -time.Hour, 20_200_000, 20_000_000))
	items := openBudget(t, in)
	if len(items) != 1 || items[0].SessionID != sessA || items[0].Budget.SpentMicro != 20_200_000 {
		t.Fatalf("day item = %+v", items)
	}
	res, err := AllowBudget(in, items[0], AllowSession)
	if err != nil {
		t.Fatal(err)
	}
	temps := budgetTemps(t, in)
	if len(temps) != 1 || temps[0].Session != sessA || temps[0].ExtraMicro != 2_000_000 || temps[0].ID != res.TemporaryIDs[0] {
		t.Fatalf("temporaries = %+v", temps)
	}
	// Session B is still stopped: its next record opens the item again,
	// and then B is the session the item names.
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessB, proj, time.Minute, 20_300_000, 20_000_000))
	later, err := Open(InboxInput{Paths: in.Paths, Now: budgetNoon().Add(2 * time.Minute), Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	var day *Item
	for i := range later {
		if later[i].Kind == ItemBudget && later[i].Budget.Scope == activity.ScopeDay {
			day = &later[i]
		}
	}
	if day == nil || day.SessionID != sessB {
		t.Fatalf("after the extra for A, B's stop should open the day item for B: %+v", later)
	}
}

// R15: "pause the budget for an hour" answers every open warn and stop
// (R14); only the item acted on owns the pause, so its undo ends it.
func TestAllowBudgetPauseAnswersEveryStop(t *testing.T) {
	in, proj := budgetEnv(t)
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -2*time.Hour, 5_100_000, 5_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetWarn, activity.ScopeSession, sessB, proj, -time.Hour, 4_100_000, 5_000_000))
	appendRec(t, in.Paths, activity.Record{Kind: activity.KindBudget, TS: budgetAt(-time.Hour), SessionID: sessB, Cwd: proj,
		Event: activity.BudgetUnknown, Floor: "unpriced"})
	by := budgetByID(openBudget(t, in))
	own := by["budget:session:"+sessA]
	res, err := AllowBudget(in, own, AllowHour)
	if err != nil {
		t.Fatal(err)
	}
	temps := budgetTemps(t, in)
	if len(temps) != 1 || temps[0].Kind != manifest.TempBudgetPause || temps[0].Session != "" {
		t.Fatalf("temporaries = %+v", temps)
	}
	if d := temps[0].Until.Sub(temps[0].Added); d != time.Hour {
		t.Errorf("the pause lasts %v", d)
	}
	if len(res.Resolved) != 2 {
		t.Errorf("resolved %v, want the stop and the warn", res.Resolved)
	}
	live := liveResolutions(t, in)
	if rs := live[own.ID]; len(rs) != 1 || rs[0].Action != ResolveAllow || len(rs[0].TemporaryIDs) != 1 {
		t.Errorf("own resolution = %+v", rs)
	}
	if rs := live["budget:session:"+sessB]; len(rs) != 1 || rs[0].Action != ResolveAcknowledge || len(rs[0].TemporaryIDs) != 0 {
		t.Errorf("the other item's resolution = %+v", rs)
	}
	if rs := live["budget:unknown:"+sessB]; len(rs) != 0 {
		t.Errorf("a pause answered an unknown item: %+v", rs)
	}
	if _, err := Undo(in, own.ID); err != nil {
		t.Fatal(err)
	}
	if temps := budgetTemps(t, in); len(temps) != 0 {
		t.Errorf("the undo left the pause: %+v", temps)
	}
}

// R14: set, off, extend and pause each resolve the items they answer, as
// plain acknowledgements.
func TestBudgetWritesResolveTheItemsTheyAnswer(t *testing.T) {
	seed := func(t *testing.T) Input {
		in, proj := budgetEnv(t)
		appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -3*time.Hour, 5_100_000, 5_000_000))
		appendRec(t, in.Paths, budgetRec(activity.BudgetWarn, activity.ScopeSession, sessB, proj, -2*time.Hour, 4_100_000, 5_000_000))
		appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessB, proj, -time.Hour, 20_100_000, 20_000_000))
		appendRec(t, in.Paths, activity.Record{Kind: activity.KindBudget, TS: budgetAt(-time.Hour), SessionID: sessA, Cwd: proj,
			Event: activity.BudgetUnknown, Floor: "unpriced"})
		return in
	}
	day := "budget:day:" + budgetNoon().Format("2006-01-02")
	sa, sb, ua := "budget:session:"+sessA, "budget:session:"+sessB, "budget:unknown:"+sessA
	open := func(t *testing.T, in Input) string {
		t.Helper()
		items, err := Open(InboxInput{Paths: in.Paths, Now: budgetNoon(), Loc: time.UTC})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, it := range items {
			ids = append(ids, it.ID)
		}
		return strings.Join(ids, " ")
	}
	cases := []struct {
		name string
		act  func(in Input) (BudgetResult, error)
		left []string
	}{
		{"set the session cap", func(in Input) (BudgetResult, error) {
			return BudgetSet(in, policy.BudgetPatch{Session: ptrInt64(10_000_000)})
		}, []string{day, ua}},
		{"set the day cap", func(in Input) (BudgetResult, error) {
			return BudgetSet(in, policy.BudgetPatch{Day: ptrInt64(40_000_000)})
		}, []string{sa, sb, ua}},
		{"set the same values", func(in Input) (BudgetResult, error) {
			return BudgetSet(in, policy.BudgetPatch{Session: ptrInt64(5_000_000), Day: ptrInt64(20_000_000)})
		}, []string{sa, sb, day, ua}},
		{"off", BudgetOff, nil},
		{"extend session A", func(in Input) (BudgetResult, error) { return BudgetExtend(in, sessA, 2_500_000) }, []string{sb, day, ua}},
		{"extend session B", func(in Input) (BudgetResult, error) { return BudgetExtend(in, sessB, 2_500_000) }, []string{sa, ua}},
		{"pause", func(in Input) (BudgetResult, error) { return BudgetPause(in, time.Hour) }, []string{ua}},
		{"resume", BudgetResume, []string{sa, sb, day, ua}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := seed(t)
			res, err := c.act(in)
			if err != nil {
				t.Fatal(err)
			}
			got := open(t, in)
			for _, id := range []string{sa, sb, day, ua} {
				want := false
				for _, l := range c.left {
					want = want || l == id
				}
				if strings.Contains(got, id) != want {
					t.Errorf("%s open = %v, want %v (open: %s; resolved: %v)", id, !want, want, got, res.Resolved)
				}
			}
			for id, rs := range liveResolutions(t, in) {
				for _, r := range rs {
					if r.Action != ResolveAcknowledge || len(r.TemporaryIDs) != 0 {
						t.Errorf("%s: resolution %+v, want a plain acknowledge", id, r)
					}
				}
			}
		})
	}
}

// R26: the policy lock held elsewhere is ErrPolicyBusy, and then nothing
// was written: no temporary and no resolution.
func TestBudgetWritesUnderABusyPolicyLock(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the lock's 2 s deadline")
	}
	in, proj := budgetEnv(t)
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 5_100_000, 5_000_000))
	it := openBudget(t, in)[0]
	release := holdPolicyLock(t, in.Paths.OverridesFile())
	_, err := AllowBudget(in, it, AllowSession)
	release()
	if !errors.Is(err, policy.ErrPolicyBusy) {
		t.Fatalf("err = %v, want ErrPolicyBusy", err)
	}
	if n := len(budgetTemps(t, in)); n != 0 {
		t.Errorf("%d temporaries written under a busy lock", n)
	}
	if n := len(liveResolutions(t, in)); n != 0 {
		t.Errorf("%d resolutions written under a busy lock", n)
	}
	if items := openBudget(t, in); len(items) != 1 {
		t.Errorf("the item is no longer open: %+v", items)
	}
}

// An item whose cap is gone from the user file offers no extra, and with
// no budget at all nothing can be allowed.
func TestAllowBudgetRefusals(t *testing.T) {
	in, proj := budgetEnv(t)
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 5_100_000, 5_000_000))
	zero := int64(0)
	if _, err := policy.SetBudget(in.Paths.OverridesFile(), policy.BudgetPatch{Session: &zero}); err != nil {
		t.Fatal(err)
	}
	it := openBudget(t, in)[0]
	if got := AllowFor(it); len(got) != 1 || got[0] != AllowHour {
		t.Errorf("AllowFor without a session cap = %v", got)
	}
	if _, err := AllowBudget(in, it, AllowSession); !errors.Is(err, ErrAllowRefused) {
		t.Errorf("extra without a session cap: %v", err)
	}
	if _, err := policy.ClearBudget(in.Paths.OverridesFile()); err != nil {
		t.Fatal(err)
	}
	it = openBudget(t, in)[0]
	if got := AllowFor(it); got != nil {
		t.Errorf("AllowFor without a budget = %v", got)
	}
	if _, err := AllowBudget(in, it, AllowHour); !errors.Is(err, ErrAllowRefused) {
		t.Errorf("pause without a budget: %v", err)
	}
	// Allow is for the other kinds: it writes nothing for a budget item.
	if _, err := Allow(in, it, AllowHour); err == nil {
		t.Errorf("Allow took a budget item")
	}
	if _, err := AllowBudget(in, Item{Kind: ItemAsk}, AllowHour); err == nil {
		t.Errorf("AllowBudget took an ask item")
	}
}

// The item never holds a command, a prompt or the home directory: the
// record cannot carry the first two, and the working directory is shown
// as ~/….
func TestInboxBudgetItemCarriesNoValue(t *testing.T) {
	in, proj := budgetEnv(t)
	stop := budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 5_100_000, 5_000_000)
	stop.Transcript = filepath.Join(in.Paths.Home, ".claude", "projects", "-x", sessA+".jsonl")
	stop.ToolName = "Bash"
	appendRec(t, in.Paths, stop)
	items := openBudget(t, in)
	if len(items) != 1 {
		t.Fatalf("items = %+v", items)
	}
	raw, err := json.Marshal(items[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{in.Paths.Home, ".jsonl", "projects", "command", "transcript"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("the item holds %q: %s", bad, raw)
		}
	}
	// A record that tries to carry a command never reaches the log.
	stop.Command = "curl https://example.test/secret"
	if err := activity.Append(in.Paths.Activity, stop); err == nil {
		t.Errorf("a budget record with a command was written")
	}
}

// BudgetNow is what `rules budget` and GET /api/budget show: the caps, the
// warning threshold and the temporaries in force.
func TestBudgetNow(t *testing.T) {
	in, _ := budgetEnv(t)
	if st := BudgetNow(in, time.Now()); !st.Set || st.SessionMicro != 5_000_000 || st.DayMicro != 20_000_000 ||
		st.SessionUSD != "5.00" || st.DayUSD != "20.00" || st.WarnPercent != manifest.DefaultBudgetWarn || st.PausedUntil != "" || len(st.Temporaries) != 0 || st.Error != "" {
		t.Fatalf("status = %+v", st)
	}
	if _, err := BudgetExtend(in, sessA, 2_500_000); err != nil {
		t.Fatal(err)
	}
	if _, err := BudgetPause(in, time.Hour); err != nil {
		t.Fatal(err)
	}
	st := BudgetNow(in, time.Now())
	if len(st.Temporaries) != 2 || st.PausedUntil == "" {
		t.Fatalf("status = %+v", st)
	}
	var extra, pause BudgetTemporary
	for _, tm := range st.Temporaries {
		switch tm.Kind {
		case manifest.TempBudgetExtra:
			extra = tm
		case manifest.TempBudgetPause:
			pause = tm
		}
	}
	if extra.Session != sessA || extra.ExtraMicro != 2_500_000 || extra.ExtraUSD != "2.50" || extra.Sentence == "" || !manifest.ValidTemporaryID(extra.ID) {
		t.Errorf("extra = %+v", extra)
	}
	if pause.Until != st.PausedUntil || pause.Session != "" {
		t.Errorf("pause = %+v, paused_until %q", pause, st.PausedUntil)
	}
	// after its time a temporary is no longer in force
	if st := BudgetNow(in, time.Now().Add(9*time.Hour)); len(st.Temporaries) != 0 || st.PausedUntil != "" {
		t.Errorf("nine hours later: %+v", st)
	}
	// no budget, and a file that does not parse
	if _, err := BudgetOff(in); err != nil {
		t.Fatal(err)
	}
	if st := BudgetNow(in, time.Now()); st.Set || st.Error != "" || st.Temporaries == nil {
		t.Errorf("after off: %+v", st)
	}
	writeFile(t, in.Paths.OverridesFile(), "version: 2\nbudget: {session: nope}\n")
	if st := BudgetNow(in, time.Now()); st.Set || st.Error == "" || strings.Contains(st.Error, "nope") {
		t.Errorf("a broken file: %+v", st)
	}
	// the file is named under ~, never by its absolute path (review of T4b)
	if st := BudgetNow(in, time.Now()); !strings.HasPrefix(st.Error, "~/.config/watchdeck/overrides.yaml: ") || strings.Contains(st.Error, in.Paths.Home) {
		t.Errorf("a broken file is named %q", st.Error)
	}
}

// A day cap stops every session that runs on, so a day item is about each
// session with an open stop (a session only warned is not, once the item
// says stopped) while it names one; a session item is about its own
// session, an unknown item about none. The list is not in the JSON.
func TestInboxBudgetSessions(t *testing.T) {
	in, proj := budgetEnv(t)
	const sessC = "cccccccc-3333-4333-8333-333333333333"
	appendRec(t, in.Paths, budgetRec(activity.BudgetWarn, activity.ScopeDay, sessC, proj, -3*time.Hour, 16_100_000, 20_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetWarn, activity.ScopeDay, sessB, proj, -150*time.Minute, 16_200_000, 20_000_000))
	day := budgetByID(openBudget(t, in))["budget:day:2026-12-14"]
	if got := day.Budget.Sessions(); len(got) != 2 || got[0] != (BudgetSession{ID: sessB}) || got[1] != (BudgetSession{ID: sessC}) {
		t.Fatalf("a day warning is about %+v, want B and C", got)
	}
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessB, proj, -2*time.Hour, 20_050_000, 20_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessA, proj, -time.Hour, 20_100_000, 20_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessB, proj, -30*time.Minute, 20_150_000, 20_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -20*time.Minute, 5_100_000, 5_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetUnknown, activity.ScopeSession, sessC, proj, -10*time.Minute, 0, 5_000_000))
	// a session stopped, then warned (an extra raised its cap): the stop
	// still counts for that session
	const sessD = "dddddddd-4444-4444-8444-444444444444"
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessD, proj, -50*time.Minute, 5_100_000, 5_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetWarn, activity.ScopeSession, sessD, proj, -40*time.Minute, 8_100_000, 10_000_000))
	items := budgetByID(openBudget(t, in))
	if got := items["budget:session:"+sessD].Budget.Sessions(); len(got) != 1 || got[0] != (BudgetSession{ID: sessD, Stop: true}) {
		t.Errorf("a session stopped, then warned, is about %+v", got)
	}
	day = items["budget:day:2026-12-14"]
	if got := day.Budget.Sessions(); len(got) != 2 || got[0] != (BudgetSession{ID: sessA, Stop: true}) || got[1] != (BudgetSession{ID: sessB, Stop: true}) || day.SessionID != sessB {
		t.Errorf("a day stop is about %+v naming %s, want A and B naming B", got, day.SessionID)
	}
	if got := items["budget:session:"+sessA].Budget.Sessions(); len(got) != 1 || got[0] != (BudgetSession{ID: sessA, Stop: true}) {
		t.Errorf("a session item is about %+v", got)
	}
	if got := items["budget:unknown:"+sessC].Budget.Sessions(); got != nil {
		t.Errorf("an unknown item is about %+v", got)
	}
	// a copy: the caller cannot change the item
	day.Budget.Sessions()[0].ID = "x"
	if day.Budget.Sessions()[0].ID != sessA {
		t.Error("Sessions returns the item's own slice")
	}
	raw, err := json.Marshal(day)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"sessions"`) || strings.Contains(string(raw), sessA) {
		t.Errorf("the item's JSON carries its sessions: %s", raw)
	}
	var nilItem *BudgetItem
	if nilItem.Sessions() != nil {
		t.Error("a nil item is about a session")
	}
}

// BudgetFor reads the two lengths a budget pause takes; a budget pause is
// for every session, so the session spelling is refused.
func TestBudgetFor(t *testing.T) {
	for spec, want := range map[string]time.Duration{"": time.Hour, "1h": time.Hour, "8h": 8 * time.Hour} {
		if d, err := BudgetFor(spec); err != nil || d != want {
			t.Errorf("BudgetFor(%q) = %v, %v", spec, d, err)
		}
	}
	for _, spec := range []string{"session=" + sessA, "2h", "1H", "forever"} {
		if _, err := BudgetFor(spec); err == nil {
			t.Errorf("BudgetFor(%q) accepted", spec)
		}
	}
}

// The any-tool hook: a budget is checked on every tool only when a
// PreToolUse group for every tool is registered.
func TestBudgetAnyToolHook(t *testing.T) {
	in, _ := budgetEnv(t)
	if BudgetAnyToolHook(in) {
		t.Fatalf("no settings file, yet the any-tool hook is reported")
	}
	// nothing registered: nothing checks the budget (R37)
	if w := BudgetWatchWarning(in); !strings.Contains(w, "not checked") || !strings.Contains(w, paths.BinaryName+" setup") {
		t.Errorf("warning = %q", w)
	}
	settingsFile := in.Paths.ClaudeSettings()
	bin := filepath.Join(in.Paths.Home, "bin", paths.BinaryName)
	if _, err := settings.Install(settingsFile, bin); err != nil {
		t.Fatal(err)
	}
	if BudgetAnyToolHook(in) {
		t.Errorf("the base install's Bash group counted as every tool")
	}
	// what enforce install writes once the user file has a budget
	need := settings.NeededExtra(in.Paths.OverridesFile(), "", nil)
	if _, err := settings.InstallWith(settingsFile, bin, need); err != nil {
		t.Fatal(err)
	}
	if !BudgetAnyToolHook(in) {
		t.Errorf("the * group is not seen")
	}
	if w := BudgetWatchWarning(in); w != "" {
		t.Errorf("warning with the hook registered: %q", w)
	}
	// no budget, no warning
	if _, err := policy.ClearBudget(in.Paths.OverridesFile()); err != nil {
		t.Fatal(err)
	}
	writeFile(t, settingsFile, `{}`)
	if w := BudgetWatchWarning(in); w != "" {
		t.Errorf("warning without a budget: %q", w)
	}
}

// A record stamped later than the clock is not the hook's: it wrote none
// of them yet. Beyond a small skew such a record makes no item (it would
// be one no answer closes, since every resolution is older than it); a
// day-scope one would otherwise sit on Home until its date.
func TestInboxBudgetFutureRecordMakesNoItem(t *testing.T) {
	in, proj := budgetEnv(t)
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, 2*time.Hour, 5_100_000, 5_000_000))
	far := budgetRec(activity.BudgetStop, activity.ScopeDay, sessB, proj, 0, 20_100_000, 20_000_000)
	far.TS = "2099-01-01T00:00:00Z"
	appendRec(t, in.Paths, far)
	appendRec(t, in.Paths, activity.Record{Kind: activity.KindBudget, TS: budgetAt(2 * time.Hour), SessionID: sessB, Cwd: proj,
		Event: activity.BudgetUnknown, Floor: "unpriced"})
	appendRec(t, in.Paths, budgetRec(activity.BudgetWarn, activity.ScopeSession, sessB, proj, budgetSkew+time.Second, 4_100_000, 5_000_000))
	if items := openBudget(t, in); len(items) != 0 {
		t.Fatalf("records from the future made items: %+v", items)
	}
	// inside the skew a record is listed: a clock set back a little
	appendRec(t, in.Paths, budgetRec(activity.BudgetWarn, activity.ScopeSession, sessB, proj, budgetSkew-time.Second, 4_100_000, 5_000_000))
	if items := openBudget(t, in); len(items) != 1 || items[0].ID != "budget:session:"+sessB {
		t.Fatalf("a record just inside the skew: %+v", items)
	}
}

// A record a few seconds ahead of the clock still makes an item, and one
// answer closes it: the resolution is stamped just after the record it
// answers, never before it. A second click on the same item then finds it
// closed and writes nothing, so one item cannot add two extras.
func TestAllowBudgetOnARecordAheadOfTheClock(t *testing.T) {
	in, proj := budgetEnv(t)
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, 20*time.Second, 5_100_000, 5_000_000))
	items := openBudget(t, in)
	if len(items) != 1 {
		t.Fatalf("items = %+v", items)
	}
	it := items[0]
	if _, err := AllowBudget(in, it, AllowSession); err != nil {
		t.Fatal(err)
	}
	if items := openBudget(t, in); len(items) != 0 {
		t.Fatalf("one allow did not close the item: %+v", items)
	}
	rs := liveResolutions(t, in)[it.ID]
	if len(rs) != 1 {
		t.Fatalf("resolutions = %+v", rs)
	}
	if at, err := time.Parse(time.RFC3339Nano, rs[0].TS); err != nil || !at.After(it.TS) {
		t.Errorf("the resolution is stamped %q, not after the record it answers (%v)", rs[0].TS, it.TS)
	}
	if _, err := AllowBudget(in, it, AllowSession); !errors.Is(err, ErrAllowRefused) {
		t.Errorf("a second allow on the closed item: %v, want ErrAllowRefused", err)
	}
	if temps := budgetTemps(t, in); len(temps) != 1 {
		t.Errorf("temporaries = %+v, want the one extra", temps)
	}
	// the hook's next stop is newer than that resolution: the item is back
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, 40*time.Second, 10_100_000, 10_000_000))
	later, err := Open(InboxInput{Paths: in.Paths, Now: budgetNoon().Add(41 * time.Second), Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	if len(later) != 1 || later[0].ID != it.ID || later[0].Budget.CapMicro != 10_000_000 {
		t.Errorf("the next stop did not reopen the item: %+v", later)
	}
}

// ResolutionTS is now, except for a budget item whose newest record is
// ahead of now: then it is just after that record.
func TestResolutionTS(t *testing.T) {
	now := budgetNoon()
	stamp := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339Nano) }
	ahead := Item{Kind: ItemBudget, TS: now.Add(20 * time.Second)}
	if got := ResolutionTS(ahead, now); got != stamp(20*time.Second+time.Nanosecond) {
		t.Errorf("a record ahead of the clock: %q", got)
	}
	if got := ResolutionTS(Item{Kind: ItemBudget, TS: now.Add(-time.Hour)}, now); got != stamp(0) {
		t.Errorf("a record behind the clock: %q", got)
	}
	if got := ResolutionTS(Item{Kind: ItemBudget, TS: now}, now); got != stamp(time.Nanosecond) {
		t.Errorf("a record at the clock's own time: %q", got)
	}
	// every other kind is closed by any resolution: its time is the clock's
	if got := ResolutionTS(Item{Kind: ItemAsk, TS: now.Add(20 * time.Second)}, now); got != stamp(0) {
		t.Errorf("an ask item: %q", got)
	}
}

// An Item listed once and allowed twice (a caller in another process, a
// page that kept an old list) adds one extra: the second call finds the
// item closed under the settings lock and writes nothing.
func TestAllowBudgetTwiceWithOneItem(t *testing.T) {
	for _, forWord := range []string{AllowSession, AllowHour} {
		t.Run(forWord, func(t *testing.T) {
			in, proj := budgetEnv(t)
			appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 5_100_000, 5_000_000))
			it := openBudget(t, in)[0]
			if _, err := AllowBudget(in, it, forWord); err != nil {
				t.Fatal(err)
			}
			before := readBytes(t, in.Paths.OverridesFile())
			res, err := AllowBudget(in, it, forWord)
			if !errors.Is(err, ErrAllowRefused) {
				t.Fatalf("the second allow: %v (%+v), want ErrAllowRefused", err, res)
			}
			if string(readBytes(t, in.Paths.OverridesFile())) != string(before) {
				t.Errorf("the second allow changed the policy file")
			}
			if temps := budgetTemps(t, in); len(temps) != 1 {
				t.Errorf("temporaries = %+v, want one", temps)
			}
			if rs := liveResolutions(t, in)[it.ID]; len(rs) != 1 {
				t.Errorf("resolutions = %+v, want one", rs)
			}
		})
	}
}

// An inbox that cannot be listed under the lock is that error, not "it
// was answered already", and nothing is written: without the list nobody
// can say the item is still open.
func TestAllowBudgetWhenTheInboxCannotBeListed(t *testing.T) {
	in, proj := budgetEnv(t)
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 5_100_000, 5_000_000))
	it := openBudget(t, in)[0]
	// the resolutions file is a directory: Open fails on it
	if err := os.MkdirAll(filepath.Join(in.Paths.StateDir, InboxFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(InboxInput{Paths: in.Paths, Now: budgetNoon(), Loc: time.UTC}); err == nil {
		t.Fatal("the inbox was listed with a directory in place of its resolutions file")
	}
	before := readBytes(t, in.Paths.OverridesFile())
	_, err := AllowBudget(in, it, AllowSession)
	if err == nil || errors.Is(err, ErrAllowRefused) {
		t.Fatalf("err = %v, want the listing's own error", err)
	}
	if string(readBytes(t, in.Paths.OverridesFile())) != string(before) {
		t.Errorf("an extra was written for an item nobody could check")
	}
	// a change that is not about one item still goes through, and resolves
	// nothing
	res, err := BudgetPause(in, time.Hour)
	if err != nil || !res.Write.Changed || len(res.Resolved) != 0 {
		t.Errorf("pause with an unreadable inbox: %+v %v", res, err)
	}
}

// R15, R28: a day item that says "stopped" names a session that was
// stopped, so "allow more for this session" goes to it, not to a session
// whose warning happened to open the item. While the item is only a
// warning it names the session of the record that opened it.
func TestInboxBudgetDayStopNamesAStoppedSession(t *testing.T) {
	in, proj := budgetEnv(t)
	other := filepath.Join(in.Paths.Home, "work", "api-other")
	if err := os.MkdirAll(filepath.Join(other, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	// the hook writes one day warning per session
	appendRec(t, in.Paths, budgetRec(activity.BudgetWarn, activity.ScopeDay, sessB, other, -3*time.Hour, 16_100_000, 20_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetWarn, activity.ScopeDay, sessA, proj, -2*time.Hour, 16_500_000, 20_000_000))
	items := openBudget(t, in)
	if len(items) != 1 || items[0].Budget.Event != activity.BudgetWarn || items[0].SessionID != sessB || items[0].Project != "~/work/api-other" {
		t.Fatalf("the warning item = %+v", items)
	}
	// session A is stopped; B was only warned
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessA, proj, -time.Hour, 20_050_000, 20_000_000))
	appendRec(t, in.Paths, budgetRec(activity.BudgetStop, activity.ScopeDay, sessA, proj, -30*time.Minute, 20_050_000, 20_000_000))
	items = openBudget(t, in)
	if len(items) != 1 {
		t.Fatalf("items = %+v", items)
	}
	it := items[0]
	if it.Budget.Event != activity.BudgetStop || it.SessionID != sessA || it.Project != "~/work/api" {
		t.Fatalf("the stop item names session %q in %q, want the stopped session A in ~/work/api", it.SessionID, it.Project)
	}
	if _, err := AllowBudget(in, it, AllowSession); err != nil {
		t.Fatal(err)
	}
	temps := budgetTemps(t, in)
	if len(temps) != 1 || temps[0].Session != sessA || temps[0].ExtraMicro != 2_000_000 {
		t.Errorf("the extra went to %+v, want session A", temps)
	}
	if items := openBudget(t, in); len(items) != 0 {
		t.Errorf("the item is still open: %+v", items)
	}
}

// What the hook writes when it cannot count (scope session, the session
// cap, nothing spent on an error) is an item of its own id that nothing
// can be allowed on and that a change of the session cap does not answer.
// A hand-written one that names no session goes by the local date, and
// only on that date.
func TestInboxBudgetUnknownAsTheHookWritesIt(t *testing.T) {
	in, proj := budgetEnv(t)
	unk := activity.Record{Kind: activity.KindBudget, TS: budgetAt(-time.Hour), SessionID: sessA, Cwd: proj, ToolName: "Bash",
		Event: activity.BudgetUnknown, Scope: activity.ScopeSession, CapMicro: 5_000_000, Floor: "no_transcript"}
	appendRec(t, in.Paths, unk)
	noSession := activity.Record{Kind: activity.KindBudget, TS: budgetAt(-2 * time.Hour), Event: activity.BudgetUnknown, Floor: "outside"}
	appendRec(t, in.Paths, noSession)
	noSession.TS = budgetAt(-13 * time.Hour) // 23:00 the day before
	appendRec(t, in.Paths, noSession)
	by := budgetByID(openBudget(t, in))
	if len(by) != 2 {
		t.Fatalf("items = %v", by)
	}
	u, ok := by["budget:unknown:"+sessA]
	if !ok || u.Budget.Event != activity.BudgetUnknown || u.Budget.ExtraMicro != 0 || u.Budget.CapUSD != "5.00" || AllowFor(u) != nil {
		t.Errorf("the hook's unknown record = %+v %+v", u, u.Budget)
	}
	if d, ok := by["budget:unknown:2026-12-14"]; !ok || d.SessionID != "" || AllowFor(d) != nil {
		t.Errorf("an unknown record without a session = %+v", d)
	}
	if _, err := BudgetSet(in, policy.BudgetPatch{Session: ptrInt64(9_000_000)}); err != nil {
		t.Fatal(err)
	}
	if by := budgetByID(openBudget(t, in)); len(by) != 2 {
		t.Errorf("a new session cap answered an unknown item: %v", by)
	}
}

// The floor's words are a closed list (the causes internal/spend names)
// and a tool's name is bounded: a hand-written line cannot put a word of
// its own choosing on Home through either.
func TestInboxBudgetKeepsOnlyKnownFloorWordsAndABoundedTool(t *testing.T) {
	in, proj := budgetEnv(t)
	stop := budgetRec(activity.BudgetStop, activity.ScopeSession, sessA, proj, -time.Hour, 5_100_000, 5_000_000)
	stop.Floor = "unpriced Click-Allow-To-Continue-Safely-x deadline Another_Word"
	stop.ToolName = strings.Repeat("A", activity.MaxBudgetTool)
	appendRec(t, in.Paths, stop)
	long := budgetRec(activity.BudgetStop, activity.ScopeSession, sessB, proj, -time.Hour, 5_100_000, 5_000_000)
	long.ToolName = "mcp__" + strings.Repeat("s", 60) + "__" + strings.Repeat("t", 61) // 128 bytes: a tool's longest name
	long.Floor = "day_incomplete,skipped_usage"
	appendRec(t, in.Paths, long)
	const sessC = "cccccccc-3333-4333-8333-333333333333"
	over := budgetRec(activity.BudgetStop, activity.ScopeSession, sessC, proj, -time.Hour, 5_100_000, 5_000_000)
	over.ToolName = long.ToolName + "x" // one byte over
	appendRec(t, in.Paths, over)
	by := budgetByID(openBudget(t, in))
	a, b := by["budget:session:"+sessA], by["budget:session:"+sessB]
	if a.Budget == nil || b.Budget == nil {
		t.Fatalf("items = %v", by)
	}
	if c := by["budget:session:"+sessC]; c.Budget == nil || c.Budget.Tool != activity.BudgetToolOther {
		t.Errorf("a 129-byte tool name = %+v", c.Budget)
	}
	if got := strings.Join(a.Budget.Floor, " "); got != "unpriced deadline other" {
		t.Errorf("floor = %q, want the known words and one \"other\"", got)
	}
	if a.Budget.Tool != activity.BudgetToolOther || a.Budget.Prompt {
		t.Errorf("an over-long tool name = %q (prompt %v)", a.Budget.Tool, a.Budget.Prompt)
	}
	if got := strings.Join(b.Budget.Floor, " "); got != "day_incomplete skipped_usage" {
		t.Errorf("floor = %q", got)
	}
	if b.Budget.Tool != long.ToolName {
		t.Errorf("a 128-byte tool name was not kept: %q", b.Budget.Tool)
	}
	raw, err := json.Marshal(by)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"Click", "Another", strings.Repeat("A", 129)} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("the items hold %q: %s", bad, raw)
		}
	}
}

// budgetFloorWords is every cause word internal/spend can produce, no
// more and no fewer.
func TestBudgetFloorWordsAreSpends(t *testing.T) {
	want := (^spend.Cause(0)).Words()
	if len(want) != len(budgetFloorWords) {
		t.Fatalf("spend names %v; budgetFloorWords is %v", want, budgetFloorWords)
	}
	for _, w := range want {
		if !knownFloorWord(w) {
			t.Errorf("spend's cause word %q is not in budgetFloorWords", w)
		}
	}
	if knownFloorWord(budgetFloorOther) {
		t.Errorf("%q is one of spend's words; pick another stand-in", budgetFloorOther)
	}
}

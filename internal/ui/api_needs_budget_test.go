package ui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
)

// Plan 11, T4a: budget items on GET /api/needs and their actions on
// POST /api/needs/{id} (R14, R15, R28).

type budgetNeedsView struct {
	Items []struct {
		ID        string               `json:"id"`
		Kind      rulebook.ItemKind    `json:"kind"`
		SessionID string               `json:"session_id"`
		Project   string               `json:"project"`
		Budget    *rulebook.BudgetItem `json:"budget"`
		Pausable  bool                 `json:"pausable"`
		AllowFor  []string             `json:"allow_for"`
		Actions   []string             `json:"actions"`
		Fixes     []struct {
			Index int `json:"index"`
		} `json:"fixes"`
	} `json:"items"`
	Nonce string `json:"nonce"`
}

func getBudgetNeeds(t *testing.T, ts *testServer) (budgetNeedsView, string) {
	t.Helper()
	resp, b := ts.do(t, req{Path: "/api/needs", Token: ts.s.Token()})
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/needs = %d %s", resp.StatusCode, b)
	}
	var v budgetNeedsView
	decode(t, b, &v)
	return v, string(b)
}

func budgetTemporaries(t *testing.T, o Options) []rulebook.BudgetTemporary {
	t.Helper()
	return rulebook.BudgetNow(rulebook.Input{Paths: o.Paths}, time.Now()).Temporaries
}

// The needs route lists a budget item with its numbers and its actions:
// allow (an extra for the session, or a pause) and not now for a warn or a
// stop; not now alone when the spend could not be counted.
func TestNeedsBudgetItemShape(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	stop := budgetStop(o, activity.ScopeSession, budgetSessA, 3*time.Minute, 5_031_234, 5_000_000)
	stop.ToolName, stop.Floor = "Task", "unpriced"
	appendRec(t, o.Paths.Activity, stop)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeDay, budgetSessB, 2*time.Minute, 20_100_000, 20_000_000))
	appendRec(t, o.Paths.Activity, activity.Record{Kind: activity.KindBudget, SessionID: budgetSessB, Cwd: o.Cwd,
		Event: activity.BudgetUnknown, Floor: "no_transcript", ToolName: "Bash"})
	// an ordinary denial keeps the actions it has always had
	curlDenial(t, o, "t1")
	ts := startServer(t, o)
	v, raw := getBudgetNeeds(t, ts)
	if len(v.Items) != 4 {
		t.Fatalf("needs = %s", raw)
	}
	seen := 0
	for _, it := range v.Items {
		switch it.ID {
		case "budget:session:" + budgetSessA:
			seen++
			b := it.Budget
			if it.Kind != rulebook.ItemBudget || b == nil || b.Event != "stop" || b.Scope != "session" || b.SpentMicro != 5_031_234 || b.CapMicro != 5_000_000 ||
				b.SpentUSD != "5.0312" || b.CapUSD != "5.00" || b.Prompt || b.Tool != "Task" || len(b.Floor) != 1 || b.Floor[0] != "unpriced" {
				t.Errorf("session item = %+v %+v", it, b)
			}
			if b.ExtraMicro != 5_000_000 || b.ExtraUSD != "5.00" {
				t.Errorf("session extra = %d %q, want the session cap", b.ExtraMicro, b.ExtraUSD)
			}
			if it.SessionID != budgetSessA || it.Project != "~/proj" {
				t.Errorf("session %q project %q", it.SessionID, it.Project)
			}
			if !it.Pausable || strings.Join(it.AllowFor, ",") != "session,1h" || strings.Join(it.Actions, ",") != "allow,acknowledge" || len(it.Fixes) != 0 {
				t.Errorf("session item's actions = %+v", it)
			}
		case "budget:day:" + time.Now().Format("2006-01-02"):
			seen++
			if it.Budget.Scope != "day" || it.Budget.Date != time.Now().Format("2006-01-02") || it.Budget.ExtraMicro != 2_000_000 || it.Budget.ExtraUSD != "2.00" || !it.Budget.Prompt {
				t.Errorf("day item = %+v", it.Budget)
			}
			if it.SessionID != budgetSessB || strings.Join(it.Actions, ",") != "allow,acknowledge" {
				t.Errorf("day item = %+v", it)
			}
		case "budget:unknown:" + budgetSessB:
			seen++
			if it.Budget.Event != "unknown" || it.Pausable || len(it.AllowFor) != 0 || strings.Join(it.Actions, ",") != "acknowledge" {
				t.Errorf("unknown item = %+v %+v", it, it.Budget)
			}
		default:
			if it.Kind != rulebook.ItemDenial || strings.Join(it.Actions, ",") != "add_rule,acknowledge,dismiss" || it.Budget != nil {
				t.Errorf("the denial = %+v", it)
			}
		}
	}
	if seen != 3 {
		t.Errorf("budget items seen: %d of 3: %s", seen, raw)
	}
	if strings.Contains(raw, `"floor":null`) || strings.Contains(raw, `"actions":null`) {
		t.Errorf("a null list: %s", raw)
	}
}

// R15, R28: "allow more for this session" adds one extra of the session
// cap for the item's session and closes the item; the undo removes exactly
// that temporary and reopens it. The page sends no amount.
func TestNeedsBudgetAllowSessionAndUndo(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	if _, err := policy.AddBudgetExtra(o.Paths.OverridesFile(), budgetSessB, 1_000_000); err != nil {
		t.Fatal(err)
	}
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessA, time.Minute, 5_100_000, 5_000_000))
	ts := startServer(t, o)
	v, _ := getBudgetNeeds(t, ts)
	id := "budget:session:" + budgetSessA
	// an amount from the page is an unknown field
	code, w, body := postNeed(t, ts, id, `{"nonce":"`+v.Nonce+`","action":"allow","for":"session","amount":"500"}`)
	if code != 400 {
		t.Fatalf("an amount in the body = %d %s, want 400", code, body)
	}
	code, w, body = postNeed(t, ts, id, `{"nonce":"`+v.Nonce+`","action":"allow","for":"session"}`)
	if code != 200 || w.Action != "allow" || len(w.Written) != 1 || w.Nonce == "" {
		t.Fatalf("allow = %d %s", code, body)
	}
	if strings.Contains(string(body), o.Paths.Home) {
		t.Errorf("the answer holds the home directory: %s", body)
	}
	temps := budgetTemporaries(t, o)
	if len(temps) != 2 {
		t.Fatalf("temporaries = %+v", temps)
	}
	var added rulebook.BudgetTemporary
	for _, tm := range temps {
		if tm.Session == budgetSessA {
			added = tm
		}
	}
	if added.Kind != manifest.TempBudgetExtra || added.ExtraMicro != 5_000_000 || !strings.Contains(string(body), added.ID) {
		t.Errorf("the extra = %+v; answer %s", added, body)
	}
	if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 0 {
		t.Errorf("the item is still open: %s", raw)
	}
	code, w, body = postNeed(t, ts, id, `{"nonce":"`+w.Nonce+`","action":"undo"}`)
	if code != 200 {
		t.Fatalf("undo = %d %s", code, body)
	}
	temps = budgetTemporaries(t, o)
	if len(temps) != 1 || temps[0].Session != budgetSessB {
		t.Errorf("after the undo: %+v, want only the other session's extra", temps)
	}
	if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 1 || v.Items[0].ID != id {
		t.Errorf("the undo did not reopen the item: %s", raw)
	}
}

// R28: a day item's extra is a tenth of the day cap and goes to the
// session of the record that opened the item.
func TestNeedsBudgetAllowDayItem(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeDay, budgetSessA, 2*time.Second, 20_100_000, 20_000_000))
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeDay, budgetSessB, time.Second, 20_200_000, 20_000_000))
	ts := startServer(t, o)
	v, raw := getBudgetNeeds(t, ts)
	if len(v.Items) != 1 || v.Items[0].SessionID != budgetSessA {
		t.Fatalf("needs = %s", raw)
	}
	code, _, body := postNeed(t, ts, v.Items[0].ID, `{"nonce":"`+v.Nonce+`","action":"allow","for":"session"}`)
	if code != 200 {
		t.Fatalf("allow = %d %s", code, body)
	}
	temps := budgetTemporaries(t, o)
	if len(temps) != 1 || temps[0].Session != budgetSessA || temps[0].ExtraMicro != 2_000_000 {
		t.Errorf("temporaries = %+v", temps)
	}
}

// R15: "pause the budget for an hour" from an item; its undo ends the
// pause. "Not now" closes the item without writing the policy file, and
// the hook's next stop opens it again.
func TestNeedsBudgetPauseAndNotNow(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessA, 2*time.Minute, 5_100_000, 5_000_000))
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessB, time.Minute, 5_200_000, 5_000_000))
	ts := startServer(t, o)
	v, _ := getBudgetNeeds(t, ts)
	a, b2 := "budget:session:"+budgetSessA, "budget:session:"+budgetSessB
	before := readFile(t, o.Paths.OverridesFile())
	code, w, body := postNeed(t, ts, b2, `{"nonce":"`+v.Nonce+`","action":"acknowledge"}`)
	if code != 200 || len(w.Written) != 0 {
		t.Fatalf("not now = %d %s", code, body)
	}
	if readFile(t, o.Paths.OverridesFile()) != before {
		t.Errorf("not now changed the policy file")
	}
	if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 1 || v.Items[0].ID != a {
		t.Fatalf("after not now: %s", raw)
	}
	code, w, body = postNeed(t, ts, a, `{"nonce":"`+w.Nonce+`","action":"allow","for":"1h"}`)
	if code != 200 {
		t.Fatalf("pause = %d %s", code, body)
	}
	temps := budgetTemporaries(t, o)
	if len(temps) != 1 || temps[0].Kind != manifest.TempBudgetPause || temps[0].Session != "" {
		t.Fatalf("temporaries = %+v", temps)
	}
	if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 0 {
		t.Errorf("after the pause: %s", raw)
	}
	code, w, body = postNeed(t, ts, a, `{"nonce":"`+w.Nonce+`","action":"undo"}`)
	if code != 200 {
		t.Fatalf("undo = %d %s", code, body)
	}
	if temps := budgetTemporaries(t, o); len(temps) != 0 {
		t.Errorf("the undo left the pause: %+v", temps)
	}
	// B answered "not now"; its session is stopped again: the id is back
	time.Sleep(5 * time.Millisecond)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessB, 0, 5_300_000, 5_000_000))
	v, raw := getBudgetNeeds(t, ts)
	ids := ""
	for _, it := range v.Items {
		ids += it.ID + " "
	}
	if !strings.Contains(ids, a) || !strings.Contains(ids, b2) {
		t.Errorf("want both items open again: %s", raw)
	}
}

// What a budget item does not take: a dismiss, a rule, an allow on an item
// that only says the spend could not be counted, an extra when the cap is
// gone from the file. Nothing is written for any of them.
func TestNeedsBudgetRefusals(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessA, time.Minute, 5_100_000, 5_000_000))
	appendRec(t, o.Paths.Activity, activity.Record{Kind: activity.KindBudget, SessionID: budgetSessA, Cwd: o.Cwd,
		Event: activity.BudgetUnknown, Floor: "unreadable"})
	ts := startServer(t, o)
	v, _ := getBudgetNeeds(t, ts)
	stop, unknown := "budget:session:"+budgetSessA, "budget:unknown:"+budgetSessA
	before := readFile(t, o.Paths.OverridesFile())
	n := v.Nonce
	step := func(id, body string, want int) {
		t.Helper()
		code, w, raw := postNeed(t, ts, id, `{"nonce":"`+n+`",`+body+`}`)
		if code != want || w.Nonce == "" || w.Error == "" {
			t.Errorf("%s %s = %d %s, want %d with a fresh nonce", id, body, code, raw, want)
		}
		n = w.Nonce
	}
	step(stop, `"action":"dismiss"`, 400)
	step(stop, `"action":"add_rule"`, 400)
	step(unknown, `"action":"dismiss"`, 400)
	step(unknown, `"action":"allow","for":"1h"`, 409)
	step(unknown, `"action":"allow","for":"session"`, 409)
	if readFile(t, o.Paths.OverridesFile()) != before {
		t.Fatalf("a refused action changed the policy file")
	}
	if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 2 {
		t.Fatalf("a refused action closed an item: %s", raw)
	}
	// the session cap is removed: no extra to offer, the pause remains
	zero := int64(0)
	if _, err := policy.SetBudget(o.Paths.OverridesFile(), policy.BudgetPatch{Session: &zero}); err != nil {
		t.Fatal(err)
	}
	v, raw := getBudgetNeeds(t, ts)
	for _, it := range v.Items {
		if it.ID == stop && (strings.Join(it.AllowFor, ",") != "1h" || it.Budget.ExtraMicro != 0 || it.Budget.ExtraUSD != "") {
			t.Errorf("without a session cap: %s", raw)
		}
	}
	n = v.Nonce
	step(stop, `"action":"allow","for":"session"`, 409)
	// no budget at all: nothing to allow, not now is what is left
	if _, err := policy.ClearBudget(o.Paths.OverridesFile()); err != nil {
		t.Fatal(err)
	}
	v, raw = getBudgetNeeds(t, ts)
	for _, it := range v.Items {
		if it.Pausable || strings.Join(it.Actions, ",") != "acknowledge" {
			t.Errorf("without a budget: %s", raw)
		}
	}
	n = v.Nonce
	step(stop, `"action":"allow","for":"1h"`, 409)
	if temps := budgetTemporaries(t, o); len(temps) != 0 {
		t.Errorf("temporaries = %+v", temps)
	}
	// the unknown item's one action
	code, _, body := postNeed(t, ts, unknown, `{"nonce":"`+n+`","action":"acknowledge"}`)
	if code != 200 {
		t.Errorf("not now on the unknown item = %d %s", code, body)
	}
}

// TestNeedsBudgetItemCarriesNoValue (the leak tests' rule, for this kind):
// a budget item reaches /api/needs with numbers and fixed words only. The
// record's transcript path and working directory, and a marker a record
// could never carry, are nowhere in the answer.
func TestNeedsBudgetItemCarriesNoValue(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	stop := budgetStop(o, activity.ScopeSession, budgetSessA, time.Minute, 5_100_000, 5_000_000)
	stop.Transcript = filepath.Join(o.Paths.Home, ".claude", "projects", "-Users-you-proj", budgetSessA+".jsonl")
	stop.Cwd = filepath.Join(o.Cwd, "deep", "inside")
	stop.ToolName = "Bash"
	appendRec(t, o.Paths.Activity, stop)
	// A record with a command, a reason or a target is refused at the
	// log, so none can reach the inbox.
	for _, mut := range []func(*activity.Record){
		func(r *activity.Record) { r.Command = "curl https://example.test/" + fakeToken },
		func(r *activity.Record) { r.Reason = "sends " + fakeToken },
		func(r *activity.Record) { r.Target = "~/private/" + fakeToken },
		func(r *activity.Record) { r.ToolName = "Bash(curl " + fakeToken + ")" },
		func(r *activity.Record) { r.Floor = "see /Users/you/" + fakeToken },
	} {
		bad := stop
		mut(&bad)
		if err := activity.Append(o.Paths.Activity, bad); err == nil {
			t.Fatalf("a budget record with a value was written: %+v", bad)
		}
	}
	ts := startServer(t, o)
	v, raw := getBudgetNeeds(t, ts)
	if len(v.Items) != 1 || v.Items[0].Project != "~/proj/deep/inside" && v.Items[0].Project != "~/proj" {
		t.Fatalf("needs = %s", raw)
	}
	for _, bad := range []string{fakeToken, o.Paths.Home, ".jsonl", "projects", "transcript", "curl", "command"} {
		if strings.Contains(raw, bad) {
			t.Errorf("/api/needs holds %q: %s", bad, raw)
		}
	}
	// the budget routes' answers are numbers, ids and fixed words too
	g, graw := getBudget(t, ts)
	code, _, body := postBudget(t, ts, "/api/budget/extend", `{"nonce":"`+g.Nonce+`","session":"`+budgetSessA+`","amount":"1"}`)
	if code != 200 {
		t.Fatalf("extend = %d %s", code, body)
	}
	for _, bad := range []string{fakeToken, o.Paths.Home, ".jsonl", "transcript", "curl"} {
		if strings.Contains(graw, bad) || strings.Contains(string(body), bad) {
			t.Errorf("a budget route's answer holds %q:\n%s\n%s", bad, graw, body)
		}
	}
}

// A record stamped later than the clock is not the hook's. Far ahead, it
// makes no item, so nothing can be allowed on it over and over; a few
// seconds ahead (a clock set back), one answer closes it and one allow
// adds one extra.
func TestNeedsBudgetRecordAheadOfTheClock(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessB, -2*time.Hour, 5_100_000, 5_000_000))
	far := budgetStop(o, activity.ScopeDay, budgetSessB, 0, 20_100_000, 20_000_000)
	far.TS = "2099-01-01T12:00:00Z"
	appendRec(t, o.Paths.Activity, far)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessA, -20*time.Second, 5_100_000, 5_000_000))
	ts := startServer(t, o)
	near, gone := "budget:session:"+budgetSessA, "budget:session:"+budgetSessB
	v, raw := getBudgetNeeds(t, ts)
	if len(v.Items) != 1 || v.Items[0].ID != near {
		t.Fatalf("needs = %s, want only the record twenty seconds ahead", raw)
	}
	n := v.Nonce
	for _, body := range []string{`"action":"acknowledge"`, `"action":"allow","for":"session"`, `"action":"allow","for":"1h"`} {
		code, w, b := postNeed(t, ts, gone, `{"nonce":"`+n+`",`+body+`}`)
		if code != 404 || w.Nonce == "" {
			t.Errorf("%s on a record from the future = %d %s, want 404", body, code, b)
		}
		n = w.Nonce
	}
	if temps := budgetTemporaries(t, o); len(temps) != 0 {
		t.Fatalf("a record from the future wrote %+v", temps)
	}
	// one "Not now" closes the near one
	code, w, b := postNeed(t, ts, near, `{"nonce":"`+n+`","action":"acknowledge"}`)
	if code != 200 {
		t.Fatalf("not now = %d %s", code, b)
	}
	if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 0 {
		t.Fatalf("not now did not close an item twenty seconds ahead: %s", raw)
	}
	// reopened by an undo, one allow adds one extra and closes it; a second
	// click finds nothing to act on
	if code, w, b = postNeed(t, ts, near, `{"nonce":"`+w.Nonce+`","action":"undo"}`); code != 200 {
		t.Fatalf("undo = %d %s", code, b)
	}
	if code, w, b = postNeed(t, ts, near, `{"nonce":"`+w.Nonce+`","action":"allow","for":"session"}`); code != 200 {
		t.Fatalf("allow = %d %s", code, b)
	}
	if code, w, b = postNeed(t, ts, near, `{"nonce":"`+w.Nonce+`","action":"allow","for":"session"}`); code != 404 {
		t.Errorf("a second allow = %d %s, want 404", code, b)
	}
	if temps := budgetTemporaries(t, o); len(temps) != 1 || temps[0].Session != budgetSessA {
		t.Errorf("temporaries = %+v, want one extra", temps)
	}
	if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 0 {
		t.Errorf("the item is still open after the allow: %s", raw)
	}
}

// R15, R28: the hook writes one day warning per session. When one
// session's warning opened the day item and another session was then
// stopped, "allow more for this session" goes to the stopped session.
func TestNeedsBudgetDayStopAfterAnotherSessionsWarn(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	warn := budgetStop(o, activity.ScopeDay, budgetSessB, 3*time.Second, 16_100_000, 20_000_000)
	warn.Event, warn.ToolName, warn.Cwd = activity.BudgetWarn, "Bash", filepath.Join(o.Paths.Home, "elsewhere")
	appendRec(t, o.Paths.Activity, warn)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeDay, budgetSessA, 2*time.Second, 20_050_000, 20_000_000))
	ts := startServer(t, o)
	v, raw := getBudgetNeeds(t, ts)
	if len(v.Items) != 1 || v.Items[0].Budget == nil || v.Items[0].Budget.Event != "stop" {
		t.Fatalf("needs = %s", raw)
	}
	if v.Items[0].SessionID != budgetSessA || v.Items[0].Project != "~/proj" {
		t.Fatalf("the stop item names session %q in %q, want the stopped session", v.Items[0].SessionID, v.Items[0].Project)
	}
	code, _, body := postNeed(t, ts, v.Items[0].ID, `{"nonce":"`+v.Nonce+`","action":"allow","for":"session"}`)
	if code != 200 {
		t.Fatalf("allow = %d %s", code, body)
	}
	if temps := budgetTemporaries(t, o); len(temps) != 1 || temps[0].Session != budgetSessA || temps[0].ExtraMicro != 2_000_000 {
		t.Errorf("temporaries = %+v, want the extra for the stopped session", temps)
	}
}

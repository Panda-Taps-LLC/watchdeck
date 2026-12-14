package ui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/notify"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
)

// Plan 11, R19: the budget's notifications are fixed sentences with the
// project's last path element at most. No amount, no session id.

func TestNotifyBodyBudgetSentences(t *testing.T) {
	item := func(event, scope, project string) rulebook.Item {
		return rulebook.Item{Kind: rulebook.ItemBudget, Project: project, SessionID: budgetSessA,
			Budget: &rulebook.BudgetItem{Event: event, Scope: scope, SpentMicro: 4_100_000, CapMicro: 5_000_000, SpentUSD: "4.10", CapUSD: "5.00"}}
	}
	esc := string(rune(0x1b))
	cases := []struct {
		it   rulebook.Item
		want string
	}{
		{item("warn", "session", "~/work/api"), "A session in api has used most of its budget."},
		{item("warn", "session", ""), "A session has used most of its budget."},
		{item("warn", "session", "~"), "A session has used most of its budget."},
		{item("stop", "session", "/Users/you/proj/"), "A session in proj reached its budget and was stopped."},
		{item("stop", "session", ""), "A session reached its budget and was stopped."},
		{item("stop", "session", "/x/evil\n"+esc+"[31mname"), "A session in evil [31mname reached its budget and was stopped."},
		{item("stop", "day", "~/work/api"), "Today's budget was reached; sessions are stopped."},
		{item("stop", "day", ""), "Today's budget was reached; sessions are stopped."},
		{item("warn", "day", "~/work/api"), "Most of today's budget is used."},
	}
	for _, c := range cases {
		got := notifyBody(c.it)
		if got != c.want {
			t.Errorf("%s %s in %q: %q, want %q", c.it.Budget.Event, c.it.Budget.Scope, c.it.Project, got, c.want)
		}
		for _, bad := range []string{"4.10", "5.00", "4100000", "5000000", "$", budgetSessA} {
			if strings.Contains(got, bad) {
				t.Errorf("%q holds %q", got, bad)
			}
		}
	}
	// an item without its numbers (never built by the inbox) still gets a
	// fixed sentence
	if got := notifyBody(rulebook.Item{Kind: rulebook.ItemBudget, Project: "~/work/api"}); got != "Something needs you in api." {
		t.Errorf("a budget item without its block: %q", got)
	}
}

// A warn is announced once, the stop that follows it once more, a stop
// repeated at the same cap not again, a stop at a raised cap once more;
// an item that only says the spend could not be counted is never
// announced.
func TestNotifyOnceBudget(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	f := &fakeNotifier{}
	o.Notify = &notify.Watcher{N: f, Path: filepath.Join(o.Paths.StateDir, "notified.json"), MinGap: time.Nanosecond}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rec := func(event, scope, session string, spent, limit int64) {
		t.Helper()
		r := activity.Record{Kind: activity.KindBudget, SessionID: session, Cwd: o.Cwd, Event: event}
		if event != activity.BudgetUnknown {
			r.Scope, r.SpentMicro, r.CapMicro = scope, spent, limit
		} else {
			r.Floor = "no_transcript"
		}
		appendRec(t, o.Paths.Activity, r)
		time.Sleep(2 * time.Millisecond) // each record a later time than the last
		s.NotifyOnce(ctx)
		s.NotifyOnce(ctx)
	}
	last := func(n int) string {
		t.Helper()
		got := f.sent()
		if len(got) != n {
			t.Fatalf("sent %d notifications, want %d: %v", len(got), n, got)
		}
		if n == 0 {
			return ""
		}
		if got[n-1][0] != "watchdeck" {
			t.Errorf("title %q", got[n-1][0])
		}
		return got[n-1][1]
	}
	s.NotifyOnce(ctx) // the first look is silent
	last(0)

	rec(activity.BudgetUnknown, "", budgetSessA, 0, 0)
	last(0)
	rec(activity.BudgetWarn, activity.ScopeSession, budgetSessA, 4_100_000, 5_000_000)
	if got := last(1); got != "A session in proj has used most of its budget." {
		t.Errorf("warn: %q", got)
	}
	rec(activity.BudgetStop, activity.ScopeSession, budgetSessA, 5_100_000, 5_000_000)
	if got := last(2); got != "A session in proj reached its budget and was stopped." {
		t.Errorf("stop: %q", got)
	}
	rec(activity.BudgetStop, activity.ScopeSession, budgetSessA, 5_200_000, 5_000_000)
	last(2)
	rec(activity.BudgetStop, activity.ScopeSession, budgetSessA, 10_100_000, 10_000_000)
	if got := last(3); got != "A session in proj reached its budget and was stopped." {
		t.Errorf("stop at a raised cap: %q", got)
	}
	rec(activity.BudgetStop, activity.ScopeDay, budgetSessB, 20_100_000, 20_000_000)
	if got := last(4); got != "Today's budget was reached; sessions are stopped." {
		t.Errorf("day stop: %q", got)
	}
	for _, n := range f.sent() {
		for _, bad := range []string{budgetSessA, budgetSessB, "5.", "4.1", "10.", "20.", "000", "$", o.Paths.Home, "transcript"} {
			if strings.Contains(n[0]+n[1], bad) {
				t.Errorf("the notification %q holds %q", n[1], bad)
			}
		}
	}
	// "Not now" and a stop again at the same cap: said once already
	if err := rulebook.Resolve(o.Paths.StateDir, rulebook.Resolution{ID: "budget:session:" + budgetSessA, Action: rulebook.ResolveAcknowledge, TS: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	s.NotifyOnce(ctx)
	time.Sleep(5 * time.Millisecond)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessA, 0, 10_200_000, 10_000_000))
	if items, err := s.inboxItems(rulebook.Input{Paths: o.Paths}); err != nil || len(items) != 3 {
		t.Fatalf("want the session item open again beside the day item and the unknown one: %+v %v", items, err)
	}
	s.NotifyOnce(ctx)
	last(4)
}

// What shadow mode only observed is never announced, nor is a record from
// the future; and the day's warning, which the hook writes once per
// session, is said once for the day.
func TestNotifyOnceBudgetSilentCases(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	f := &fakeNotifier{}
	o.Notify = &notify.Watcher{N: f, Path: filepath.Join(o.Paths.StateDir, "notified.json"), MinGap: time.Nanosecond}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	offer := func(r activity.Record) int {
		t.Helper()
		appendRec(t, o.Paths.Activity, r)
		time.Sleep(2 * time.Millisecond)
		s.NotifyOnce(ctx)
		s.NotifyOnce(ctx)
		return len(f.sent())
	}
	s.NotifyOnce(ctx) // the first look is silent
	shadow := budgetStop(o, activity.ScopeSession, budgetSessA, 0, 6_000_000, 5_000_000)
	shadow.Shadow, shadow.Decision, shadow.Would = true, activity.DecisionShadow, "deny"
	if n := offer(shadow); n != 0 {
		t.Fatalf("a stop shadow mode only observed was announced: %v", f.sent())
	}
	shadowWarn := budgetStop(o, activity.ScopeSession, budgetSessA, 0, 4_100_000, 5_000_000)
	shadowWarn.Event, shadowWarn.Shadow = activity.BudgetWarn, true
	if n := offer(shadowWarn); n != 0 {
		t.Fatalf("a warning shadow mode only observed was announced: %v", f.sent())
	}
	if n := offer(budgetStop(o, activity.ScopeSession, budgetSessB, -2*time.Hour, 5_100_000, 5_000_000)); n != 0 {
		t.Fatalf("a record from the future was announced: %v", f.sent())
	}
	dayWarn := func(session string) activity.Record {
		r := budgetStop(o, activity.ScopeDay, session, 0, 16_100_000, 20_000_000)
		r.Event, r.ToolName = activity.BudgetWarn, "Bash"
		return r
	}
	if n := offer(dayWarn(budgetSessA)); n != 1 || f.sent()[0][1] != "Most of today's budget is used." {
		t.Fatalf("the day's warning: %v", f.sent())
	}
	if n := offer(dayWarn(budgetSessB)); n != 1 {
		t.Errorf("a second session's warning about the same day was announced again: %v", f.sent())
	}
}

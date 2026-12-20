package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/notify"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
)

// groupView is GET /api/needs as the grouping reads it.
type groupView struct {
	Items []groupItem `json:"items"`
	Count int         `json:"count"`
	Nonce string      `json:"nonce"`
}

type groupItem struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	What      string `json:"what"`
	SessionID string `json:"session_id"`
	ToolUseID string `json:"tool_use_id"`
	Signature string `json:"signature"`
	Under     string `json:"under"`
	Group     *struct {
		IDs      []string `json:"ids"`
		Projects []string `json:"projects"`
	} `json:"group"`
}

// groupAck is a group acknowledge's answer.
type groupAck struct {
	Closed    int      `json:"closed"`
	ClosedIDs []string `json:"closed_ids"`
	Nonce     string   `json:"nonce"`
	Error     string   `json:"error"`
}

func listGroups(t *testing.T, ts *testServer) groupView {
	t.Helper()
	resp, b := ts.do(t, req{Path: "/api/needs", Token: ts.s.Token()})
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/needs = %d %s", resp.StatusCode, b)
	}
	var v groupView
	decode(t, b, &v)
	return v
}

// use is the item with that tool use id (a leak's: its session).
func (v groupView) use(t *testing.T, k string) groupItem {
	t.Helper()
	for _, it := range v.Items {
		if it.ToolUseID == k || (it.Kind == string(rulebook.KindLeak) && it.SessionID == k) {
			return it
		}
	}
	t.Fatalf("no item %s in %+v", k, v.Items)
	return groupItem{}
}

// uses is each listed item's tool use id, in order.
func (v groupView) uses() []string {
	var out []string
	for _, it := range v.Items {
		out = append(out, it.ToolUseID)
	}
	return out
}

func postGroup(t *testing.T, ts *testServer, id, nonce string, ids []string) (int, groupAck, []byte) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"nonce": nonce, "action": "acknowledge", "ids": ids})
	if err != nil {
		t.Fatal(err)
	}
	resp, body := ts.do(t, req{Method: "POST", Path: "/api/needs/" + id, Body: string(b), Origin: "auto", Token: ts.s.Token(), Header: jsonCT()})
	var a groupAck
	decode(t, body, &a)
	return resp.StatusCode, a, body
}

// curlAt appends an auto-mode denial of curl made in dir (under the
// fixture home), stamped ago before now; every one has the same signature.
func curlAt(t *testing.T, o Options, session, toolUse, dir string, ago time.Duration) {
	t.Helper()
	appendRec(t, o.Paths.Activity, activity.Record{Kind: activity.KindDenied, TS: time.Now().Add(-ago).UTC().Format(time.RFC3339Nano),
		SessionID: session, ToolUseID: toolUse, ToolName: "Bash", Argv0: "curl", Reason: "auto mode classifier: sends data out",
		Cwd: filepath.Join(o.Paths.Home, dir)})
}

// TestNeedsGroupAcknowledge: GET /api/needs groups like items on the
// server (rulebook.GroupLike): the newest carries group (its ids newest
// first, the projects they came from) and the others name it in under; an
// item alone has neither. An acknowledge with the ids the row showed
// closes those and answers how many and which; a like item listed later is
// a row again; one undo reopens them; an acknowledge without ids closes
// one.
func TestNeedsGroupAcknowledge(t *testing.T) {
	o := fixtureOptions(t)
	curlAt(t, o, "s1", "t1", "a", 3*time.Hour)
	curlAt(t, o, "s2", "t2", "b", 2*time.Hour)
	curlAt(t, o, "s3", "t3", "a", time.Hour)
	appendRec(t, o.Paths.Activity, activity.Record{Kind: activity.KindDenied, TS: time.Now().Add(-90 * time.Minute).UTC().Format(time.RFC3339Nano),
		SessionID: "s1", ToolUseID: "t9", ToolName: "Bash", Argv0: "wget", Reason: "auto mode classifier: sends data out", Cwd: o.Cwd})
	ts := startServer(t, o)
	v := listGroups(t, ts)
	if !reflect.DeepEqual(v.uses(), []string{"t3", "t9", "t2", "t1"}) || v.Count != 4 {
		t.Fatalf("listed %v, count %d", v.uses(), v.Count)
	}
	head, t2, t1, wget := v.use(t, "t3"), v.use(t, "t2"), v.use(t, "t1"), v.use(t, "t9")
	if head.Group == nil || !reflect.DeepEqual(head.Group.IDs, []string{head.ID, t2.ID, t1.ID}) || !reflect.DeepEqual(head.Group.Projects, []string{"~/a", "~/b"}) || head.Under != "" {
		t.Fatalf("the row's head = %+v", head)
	}
	if t2.Under != head.ID || t1.Under != head.ID || t2.Group != nil || t1.Group != nil {
		t.Fatalf("members = %+v %+v", t2, t1)
	}
	if wget.Group != nil || wget.Under != "" || len(wget.Signature) != 16 || len(head.Signature) != 16 || wget.Signature == head.Signature || t1.Signature != head.Signature {
		t.Fatalf("signatures: head %q, member %q, wget %+v", head.Signature, t1.Signature, wget)
	}

	code, a, b := postGroup(t, ts, head.ID, v.Nonce, head.Group.IDs)
	if code != 200 || a.Closed != 3 || !reflect.DeepEqual(a.ClosedIDs, head.Group.IDs) {
		t.Fatalf("group acknowledge = %d %s", code, b)
	}
	if v = listGroups(t, ts); !reflect.DeepEqual(v.uses(), []string{"t9"}) {
		t.Fatalf("after the group acknowledge: %v", v.uses())
	}
	curlAt(t, o, "s4", "t4", "a", 0)
	if v = listGroups(t, ts); !reflect.DeepEqual(v.uses(), []string{"t4", "t9"}) || v.use(t, "t4").Group != nil {
		t.Fatalf("a later like item: %+v", v.Items)
	}
	code, _, b = postNeed(t, ts, head.ID, `{"nonce":"`+v.Nonce+`","action":"undo"}`)
	if code != 200 {
		t.Fatalf("undo = %d %s", code, b)
	}
	v = listGroups(t, ts)
	if g := v.use(t, "t4").Group; len(v.Items) != 5 || g == nil || len(g.IDs) != 4 {
		t.Fatalf("after undo: %+v", v.Items)
	}
	code, _, b = postNeed(t, ts, t1.ID, `{"nonce":"`+v.Nonce+`","action":"acknowledge"}`)
	if code != 200 {
		t.Fatalf("acknowledge = %d %s", code, b)
	}
	if v = listGroups(t, ts); len(v.Items) != 4 {
		t.Fatalf("a plain acknowledge left %d items, want 4", len(v.Items))
	}
}

// TestNeedsGroupAckBetweenGetAndPost: like items that arrive after the
// page listed the row, newer or older than it, are not closed by its
// acknowledge: the POST closes the ids the page sent, nothing more.
func TestNeedsGroupAckBetweenGetAndPost(t *testing.T) {
	o := fixtureOptions(t)
	curlAt(t, o, "s1", "t1", "a", 2*time.Hour)
	curlAt(t, o, "s2", "t2", "a", time.Hour)
	ts := startServer(t, o)
	v := listGroups(t, ts)
	head := v.use(t, "t2")
	if head.Group == nil || len(head.Group.IDs) != 2 {
		t.Fatalf("listed %+v", v.Items)
	}
	// Two arrive after the page was drawn, and one is listed now with a
	// time before both (written late).
	curlAt(t, o, "s3", "t3", "a", 30*time.Minute)
	curlAt(t, o, "s4", "t4", "b", 0)
	curlAt(t, o, "s0", "t0", "c", 5*time.Hour)
	code, a, b := postGroup(t, ts, head.ID, v.Nonce, head.Group.IDs)
	if code != 200 || a.Closed != 2 || !reflect.DeepEqual(a.ClosedIDs, head.Group.IDs) {
		t.Fatalf("group acknowledge = %d %s, want the two the page showed", code, b)
	}
	v = listGroups(t, ts)
	if !reflect.DeepEqual(v.uses(), []string{"t4", "t3", "t0"}) {
		t.Fatalf("after the acknowledge: %v, want t4 t3 t0", v.uses())
	}
	if g := v.use(t, "t4").Group; g == nil || len(g.IDs) != 3 {
		t.Fatalf("the three left are not one row: %+v", v.Items)
	}
}

// TestNeedsGroupRefusals: ids are for acknowledge only, at most
// rulebook.MaxGroup of them, and they must include the row's own id: each
// a 400 before the confirmation token is spent. A leak takes no ids (a
// 400 with a fresh token).
func TestNeedsGroupRefusals(t *testing.T) {
	o := fixtureOptions(t)
	curlAt(t, o, "s1", "t1", "a", 2*time.Hour)
	curlAt(t, o, "s2", "t2", "a", time.Hour)
	ts := startServer(t, o)
	v := listGroups(t, ts)
	head, t1 := v.use(t, "t2"), v.use(t, "t1")
	code, w, b := postNeed(t, ts, head.ID, `{"nonce":"`+v.Nonce+`","action":"dismiss","ids":["`+head.ID+`"]}`)
	if code != 400 || !strings.Contains(w.Error, "ids is for acknowledge only") {
		t.Fatalf("dismiss with ids = %d %s", code, b)
	}
	big := []string{head.ID}
	for i := 0; len(big) <= rulebook.MaxGroup; i++ {
		big = append(big, fmt.Sprintf("%016x", i))
	}
	code, a, b := postGroup(t, ts, head.ID, v.Nonce, big)
	if code != 400 || !strings.Contains(a.Error, "at most 500") {
		t.Fatalf("%d ids = %d %s", len(big), code, b)
	}
	code, a, b = postGroup(t, ts, head.ID, v.Nonce, []string{t1.ID})
	if code != 400 || !strings.Contains(a.Error, "must include") {
		t.Fatalf("ids without the row's id = %d %s", code, b)
	}
	// None of those spent the token.
	code, a, b = postGroup(t, ts, head.ID, v.Nonce, head.Group.IDs)
	if code != 200 || a.Closed != 2 {
		t.Fatalf("the token was spent by a refusal: %d %s", code, b)
	}

	lo := leakOptions(t)
	ts = startServer(t, lo)
	v = listGroups(t, ts)
	leak := v.Items[0]
	code, a, b = postGroup(t, ts, leak.ID, v.Nonce, []string{leak.ID})
	if code != 400 || !strings.Contains(a.Error, "a leak is acknowledged alone") || a.Nonce == "" {
		t.Fatalf("ids on a leak = %d %s", code, b)
	}

	// A budget item: the same 400 with a fresh token, and nothing is
	// written, so the item is still listed after it.
	bo := fixtureOptions(t)
	setBudgetFile(t, bo)
	appendRec(t, bo.Paths.Activity, budgetStop(bo, activity.ScopeSession, budgetSessA, time.Minute, 5_100_000, 5_000_000))
	ts = startServer(t, bo)
	v = listGroups(t, ts)
	budget := "budget:session:" + budgetSessA
	code, a, b = postGroup(t, ts, budget, v.Nonce, []string{budget})
	if code != 400 || !strings.Contains(a.Error, "a budget item is acknowledged alone") || a.Nonce == "" {
		t.Fatalf("ids on a budget item = %d %s", code, b)
	}
	listed := false
	for _, it := range listGroups(t, ts).Items {
		listed = listed || it.ID == budget
	}
	if !listed {
		t.Fatalf("the budget item was closed by a refused group acknowledge")
	}
}

// TestNeedsLeaksNeverGrouped: leaks of the same kind of secret from the
// same tool and target in two sessions are two rows (no signature, group
// or under), and a leak that a later pass finds with a time before an
// acknowledged one is listed, after a group acknowledge of like denials
// too.
func TestNeedsLeaksNeverGrouped(t *testing.T) {
	o := fixtureOptions(t)
	leak := func(session string, ago time.Duration) rulebook.Leak {
		return rulebook.Leak{SessionID: session, Ref: "toolu_" + session, Tool: "Read", Target: "~/proj/.env", Where: "result",
			Pattern: "slack-token", Label: "Slack token", Project: "~/proj", TS: time.Now().Add(-ago)}
	}
	var mu sync.Mutex
	leaks := []rulebook.Leak{leak("L1", 2*time.Hour), leak("L2", time.Hour)}
	o.Leaks = func(time.Time) []rulebook.Leak {
		mu.Lock()
		defer mu.Unlock()
		return append([]rulebook.Leak(nil), leaks...)
	}
	curlAt(t, o, "s8", "t8", "a", 30*time.Minute)
	curlAt(t, o, "s9", "t9", "a", 20*time.Minute)
	ts := startServer(t, o)
	v := listGroups(t, ts)
	l1, l2, head := v.use(t, "L1"), v.use(t, "L2"), v.use(t, "t9")
	for _, l := range []groupItem{l1, l2} {
		if l.Signature != "" || l.Group != nil || l.Under != "" {
			t.Fatalf("a leak carries grouping: %+v", l)
		}
	}
	if head.Group == nil || len(head.Group.IDs) != 2 {
		t.Fatalf("the denials are not one row: %+v", v.Items)
	}
	code, _, b := postNeed(t, ts, l2.ID, `{"nonce":"`+v.Nonce+`","action":"acknowledge"}`)
	if code != 200 {
		t.Fatalf("acknowledge of a leak = %d %s", code, b)
	}
	v = listGroups(t, ts)
	if code, _, b = postGroup(t, ts, head.ID, v.Nonce, head.Group.IDs); code != 200 {
		t.Fatalf("group acknowledge = %d %s", code, b)
	}
	mu.Lock()
	leaks = append(leaks, leak("L0", 3*time.Hour)) // found late, stamped early
	mu.Unlock()
	v = listGroups(t, ts)
	var got []string
	for _, it := range v.Items {
		got = append(got, it.SessionID)
	}
	if !reflect.DeepEqual(got, []string{"L1", "L0"}) {
		t.Fatalf("listed %v, want L1 L0", got)
	}
}

// TestNotifyLateLikeItemAfterGroupAcknowledge: an item like the ones a
// group acknowledge closed, listed only after it with a time before them,
// is announced: the acknowledge closed what the person saw, not a time.
func TestNotifyLateLikeItemAfterGroupAcknowledge(t *testing.T) {
	o := fixtureOptions(t)
	f := &fakeNotifier{}
	o.Notify = &notify.Watcher{N: f, Path: filepath.Join(o.Paths.StateDir, "notified.json")}
	curlAt(t, o, "s1", "t1", "a", 2*time.Hour)
	curlAt(t, o, "s2", "t2", "a", time.Hour)
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.NotifyOnce(ctx) // the first look is silent
	open, err := s.inboxItems(rulebook.Input{Paths: o.Paths})
	if err != nil || len(open) != 2 {
		t.Fatalf("open = %d, %v", len(open), err)
	}
	r, _, err := rulebook.AcknowledgeLike(open, open[0], []string{open[0].ID, open[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := rulebook.Resolve(o.Paths.StateDir, r); err != nil {
		t.Fatal(err)
	}
	curlAt(t, o, "s0", "t0", "a", 3*time.Hour)
	s.NotifyOnce(ctx)
	if got := f.sent(); len(got) != 1 {
		t.Fatalf("sent %v, want one notification for the late item", got)
	}
}

package rulebook

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
)

// curlAt appends an auto-mode denial of curl stamped ago before now, made
// from cwd. Every one of them has the same signature.
func curlAt(t *testing.T, p paths.Paths, session, toolUse string, ago time.Duration, cwd string) {
	t.Helper()
	appendRec(t, p, activity.Record{Kind: activity.KindDenied, TS: ts(ago), SessionID: session, ToolUseID: toolUse,
		Cwd: cwd, ToolName: "Bash", Argv0: "curl", Reason: "auto mode blocked a network download"})
}

// wgetAt is curlAt for wget: another signature.
func wgetAt(t *testing.T, p paths.Paths, session, toolUse string, ago time.Duration) {
	t.Helper()
	appendRec(t, p, activity.Record{Kind: activity.KindDenied, TS: ts(ago), SessionID: session, ToolUseID: toolUse,
		ToolName: "Bash", Argv0: "wget", Reason: "auto mode blocked a network download"})
}

func openOf(t *testing.T, in InboxInput) []Item {
	t.Helper()
	items, err := Open(in)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// byUse maps each item's tool use id (a leak's: its session) to the item.
func byUse(items []Item) map[string]Item {
	m := map[string]Item{}
	for _, it := range items {
		k := it.ToolUseID
		if it.Kind == KindLeak {
			k = it.SessionID
		}
		m[k] = it
	}
	return m
}

// uses is the tool use id of each item, in the order listed.
func uses(items []Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.ToolUseID)
	}
	return out
}

// lastLine is the last line of the resolutions file.
func lastLine(t *testing.T, p paths.Paths) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(p.StateDir, InboxFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return lines[len(lines)-1]
}

// TestInboxAcknowledgeLike: a group acknowledge closes exactly the ids the
// page showed, in any project, with one line that carries the signature and
// the ids and no time cut; another signature is untouched; a like item
// that is listed later is listed again whatever its time (one stamped
// before the others, like a leak found on a later pass, included); and one
// Undo of the row's id reopens exactly the ids it closed.
func TestInboxAcknowledgeLike(t *testing.T) {
	p := inboxEnv(t)
	curlAt(t, p, "s1", "t1", 3*time.Hour, filepath.Join(p.Home, "a"))
	curlAt(t, p, "s2", "t2", 2*time.Hour, filepath.Join(p.Home, "b"))
	curlAt(t, p, "s3", "t3", time.Hour, filepath.Join(p.Home, "a"))
	wgetAt(t, p, "s1", "t4", 90*time.Minute)
	in := InboxInput{Paths: p}
	open := openOf(t, in)
	if len(open) != 4 {
		t.Fatalf("open = %v", uses(open))
	}
	u := byUse(open)
	head := u["t3"]
	shown := []string{head.ID, u["t2"].ID, u["t1"].ID} // newest first, as drawn
	r, closed, err := AcknowledgeLike(open, head, shown)
	if err != nil || !reflect.DeepEqual(closed, shown) {
		t.Fatalf("AcknowledgeLike = %+v, %v, %v", r, closed, err)
	}
	if r.ID != head.ID || r.Action != ResolveAcknowledge || r.Signature != Signature(head) || !reflect.DeepEqual(r.IDs, shown) || r.Through != "" {
		t.Fatalf("resolution = %+v", r)
	}
	if err := Resolve(p.StateDir, r); err != nil {
		t.Fatal(err)
	}
	if line := lastLine(t, p); !strings.Contains(line, `"ids":["`+head.ID) || strings.Contains(line, "through") {
		t.Fatalf("the line on disk = %s", line)
	}
	if left := openOf(t, in); len(left) != 1 || left[0].ToolUseID != "t4" {
		t.Fatalf("after the group acknowledge: %v", uses(left))
	}
	// The same thing again, later; and one listed only now with a time
	// before all three (a record written late, or a leak a later pass
	// found): both are listed, since nobody saw them.
	curlAt(t, p, "s4", "t5", 0, filepath.Join(p.Home, "a"))
	curlAt(t, p, "s5", "t0", 4*time.Hour, filepath.Join(p.Home, "c"))
	if again := uses(openOf(t, in)); !reflect.DeepEqual(again, []string{"t5", "t4", "t0"}) {
		t.Fatalf("like items listed after the acknowledge = %v, want t5 t4 t0", again)
	}
	// One undo of the row's id reopens the three it closed.
	if _, err := Undo(Input{Paths: p}, head.ID); err != nil {
		t.Fatal(err)
	}
	if back := uses(openOf(t, in)); !reflect.DeepEqual(back, []string{"t5", "t3", "t4", "t2", "t1", "t0"}) {
		t.Fatalf("after undo: %v", back)
	}
	// A plain acknowledge is as narrow as it always was, even when the
	// line carries a signature.
	if err := Resolve(p.StateDir, Resolution{ID: u["t1"].ID, Action: ResolveAcknowledge, Signature: Signature(head)}); err != nil {
		t.Fatal(err)
	}
	if one := openOf(t, in); len(one) != 5 {
		t.Fatalf("a plain acknowledge closed %d items, want 1", 6-len(one))
	}
}

// TestAcknowledgeLikeTakesOnlyShownOpenLikeIDs: the ids a page sends are
// closed only when they are open now and of the row's signature: one
// another tab closed meanwhile, one of another signature, an unknown id and
// a repeat are left out, and the row's own id comes first. An item closed
// alone before the group stays its own: undoing it reopens it (the group
// did not take it over). The row's id must be among the ids; more than
// MaxGroup ids, a budget item and a leak are refused.
func TestAcknowledgeLikeTakesOnlyShownOpenLikeIDs(t *testing.T) {
	p := inboxEnv(t)
	curlAt(t, p, "s1", "t1", 3*time.Hour, "")
	curlAt(t, p, "s2", "t2", 2*time.Hour, "")
	curlAt(t, p, "s3", "t3", time.Hour, "")
	wgetAt(t, p, "s1", "t4", 90*time.Minute)
	in := InboxInput{Paths: p}
	all := byUse(openOf(t, in))
	// t1 is acknowledged alone (another tab), after the page listed it.
	if err := Resolve(p.StateDir, Resolution{ID: all["t1"].ID, Action: ResolveAcknowledge}); err != nil {
		t.Fatal(err)
	}
	open := openOf(t, in)
	head := all["t3"]
	sent := []string{all["t2"].ID, head.ID, all["t1"].ID, all["t4"].ID, "ffffffffffffffff", all["t2"].ID}
	r, closed, err := AcknowledgeLike(open, head, sent)
	want := []string{head.ID, all["t2"].ID}
	if err != nil || !reflect.DeepEqual(closed, want) || !reflect.DeepEqual(r.IDs, want) {
		t.Fatalf("AcknowledgeLike = %v, %v; want %v", closed, err, want)
	}
	if err := Resolve(p.StateDir, r); err != nil {
		t.Fatal(err)
	}
	if left := uses(openOf(t, in)); !reflect.DeepEqual(left, []string{"t4"}) {
		t.Fatalf("after the group: %v", left)
	}
	if _, err := Undo(Input{Paths: p}, all["t1"].ID); err != nil {
		t.Fatal(err)
	}
	if left := uses(openOf(t, in)); !reflect.DeepEqual(left, []string{"t4", "t1"}) {
		t.Fatalf("an item acknowledged alone before the group did not come back on its undo: %v", left)
	}

	open = openOf(t, in)
	if _, _, err := AcknowledgeLike(open, all["t1"], []string{all["t2"].ID}); err == nil || !strings.Contains(err.Error(), "must include") {
		t.Errorf("ids without the row's own id: %v", err)
	}
	big := []string{all["t1"].ID}
	for i := 0; len(big) <= MaxGroup; i++ {
		big = append(big, fmt.Sprintf("%016x", i))
	}
	if _, _, err := AcknowledgeLike(open, all["t1"], big); err == nil || !strings.Contains(err.Error(), "at most 500") {
		t.Errorf("%d ids: %v", len(big), err)
	}
	if _, _, err := AcknowledgeLike(open, Item{ID: "budget:session:x", Kind: ItemBudget}, []string{"budget:session:x"}); err == nil {
		t.Error("a budget item was grouped")
	}
	if _, _, err := AcknowledgeLike(open, Item{ID: "0123456789abcdef", Kind: KindLeak}, []string{"0123456789abcdef"}); err == nil {
		t.Error("a leak was grouped")
	}
}

// TestInboxThroughLineStillRead: a line written the 2026-12-18 way (an
// acknowledge with a signature and through, no ids) keeps hiding the items
// of that signature stamped no later than through, so nothing already
// acknowledged with it reappears. Newer ones are listed. No line is
// written this way any more.
func TestInboxThroughLineStillRead(t *testing.T) {
	p := inboxEnv(t)
	curlAt(t, p, "s1", "t1", 3*time.Hour, "")
	curlAt(t, p, "s2", "t2", 2*time.Hour, "")
	curlAt(t, p, "s3", "t3", time.Hour, "")
	in := InboxInput{Paths: p}
	u := byUse(openOf(t, in))
	line, err := json.Marshal(map[string]any{"v": 1, "id": u["t2"].ID, "action": "acknowledge", "ts": ts(0),
		"signature": Signature(u["t2"]), "through": u["t2"].TS.Format(time.RFC3339Nano)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.StateDir, InboxFile), append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if left := uses(openOf(t, in)); !reflect.DeepEqual(left, []string{"t3"}) {
		t.Fatalf("an old through line: %v listed, want t3", left)
	}
}

// v030Resolution is a resolutions line as v0.3.0 decodes it: the fields
// that release knew, nothing else.
type v030Resolution struct {
	V            int      `json:"v"`
	ID           string   `json:"id"`
	Action       string   `json:"action"`
	TS           string   `json:"ts"`
	RuleID       string   `json:"rule_id,omitempty"`
	RuleIDs      []string `json:"rule_ids,omitempty"`
	Signature    string   `json:"signature,omitempty"`
	IntentID     string   `json:"intent_id,omitempty"`
	TemporaryIDs []string `json:"temporary_ids,omitempty"`
	Project      string   `json:"project,omitempty"`
}

// TestInboxGroupLineOlderBinary: a binary that predates group lines reads
// one as an acknowledge of the row's id alone. v0.3.0 hides an item when a
// resolution of its id is in force or a dismiss carries its signature;
// under that rule the group line closes the row's id and nothing else, so
// an older binary shows more items, never fewer.
func TestInboxGroupLineOlderBinary(t *testing.T) {
	p := inboxEnv(t)
	curlAt(t, p, "s1", "t1", 3*time.Hour, "")
	curlAt(t, p, "s2", "t2", 2*time.Hour, "")
	curlAt(t, p, "s3", "t3", time.Hour, "")
	in := InboxInput{Paths: p}
	open := openOf(t, in)
	u := byUse(open)
	r, _, err := AcknowledgeLike(open, u["t3"], []string{u["t3"].ID, u["t2"].ID, u["t1"].ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := Resolve(p.StateDir, r); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(p.StateDir, InboxFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	resolved, dismissed := map[string]bool{}, map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var old v030Resolution
		if err := json.Unmarshal(sc.Bytes(), &old); err != nil {
			t.Fatal(err)
		}
		resolved[old.ID] = true
		if old.Action == ResolveDismiss && old.Signature != "" {
			dismissed[old.Signature] = true
		}
	}
	var shown []string
	for _, it := range open {
		if !resolved[it.ID] && !dismissed[Signature(it)] {
			shown = append(shown, it.ToolUseID)
		}
	}
	if !reflect.DeepEqual(shown, []string{"t2", "t1"}) {
		t.Fatalf("v0.3.0 would list %v after a group acknowledge, want t2 t1 (the row's own id closed, no other)", shown)
	}
	// This binary closes all three.
	if left := openOf(t, in); len(left) != 0 {
		t.Fatalf("this binary lists %v", uses(left))
	}
}

// TestInboxLeaksAreNeverGrouped: two leaks of one kind of secret from the
// same tool and target in different sessions are separate rows (GroupLike)
// and cannot be acknowledged as a group. After an acknowledge of one, and
// a group acknowledge of like denials, a leak that a later pass finds with
// a time before the acknowledged one is listed.
func TestInboxLeaksAreNeverGrouped(t *testing.T) {
	p := inboxEnv(t)
	leak := func(session string, ago time.Duration) Leak {
		return Leak{SessionID: session, Ref: "toolu_" + session, Tool: "Read", Target: "~/proj/.env", Where: "result",
			Pattern: "slack-token", Label: "Slack token", Project: "~/proj", TS: time.Now().Add(-ago)}
	}
	curlAt(t, p, "s8", "t8", 30*time.Minute, "")
	curlAt(t, p, "s9", "t9", 20*time.Minute, "")
	in := InboxInput{Paths: p, Leaks: []Leak{leak("L1", 2*time.Hour), leak("L2", time.Hour)}}
	open := openOf(t, in)
	u := byUse(open)
	if len(open) != 4 || Signature(u["L1"]) != Signature(u["L2"]) {
		t.Fatalf("open = %+v", open)
	}
	for _, row := range GroupLike(open) {
		if open[row[0]].Kind == KindLeak && len(row) != 1 {
			t.Fatalf("leaks grouped: %v", row)
		}
	}
	if _, _, err := AcknowledgeLike(open, u["L2"], []string{u["L2"].ID, u["L1"].ID}); err == nil {
		t.Fatal("a group acknowledge of leaks was accepted")
	}
	if err := Resolve(p.StateDir, Resolution{ID: u["L2"].ID, Action: ResolveAcknowledge}); err != nil {
		t.Fatal(err)
	}
	r, _, err := AcknowledgeLike(open, u["t9"], []string{u["t9"].ID, u["t8"].ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := Resolve(p.StateDir, r); err != nil {
		t.Fatal(err)
	}
	in.Leaks = append(in.Leaks, leak("L0", 3*time.Hour)) // found late, stamped early
	left := openOf(t, in)
	var got []string
	for _, it := range left {
		got = append(got, it.SessionID)
	}
	if !reflect.DeepEqual(got, []string{"L1", "L0"}) {
		t.Fatalf("listed after the acknowledges: %v, want L1 L0", got)
	}
}

// TestGroupLike: items (newest first) that share a signature are one row,
// placed where its newest item is, in the list's order; a budget item and
// a leak are always rows of their own; a row holds at most MaxGroup items,
// and the next like item starts another.
func TestGroupLike(t *testing.T) {
	mk := func(id string, kind ItemKind, w string) Item {
		return Item{ID: id, Kind: kind, What: w, Why: "because"}
	}
	items := []Item{
		mk("a1", ItemDenial, "Bash · curl"),
		mk("b1", ItemDenial, "Bash · wget"),
		mk("a2", ItemDenial, "Bash · curl"),
		mk("l1", KindLeak, "Read · ~/p/.env"),
		mk("l2", KindLeak, "Read · ~/p/.env"),
		mk("g1", ItemBudget, "budget"),
		mk("g2", ItemBudget, "budget"),
		mk("c1", ItemAsk, "Bash · curl"), // another kind: another signature
		mk("a3", ItemDenial, "Bash · curl"),
	}
	want := [][]int{{0, 2, 8}, {1}, {3}, {4}, {5}, {6}, {7}}
	if got := GroupLike(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("GroupLike = %v, want %v", got, want)
	}
	if got := GroupLike(nil); len(got) != 0 {
		t.Fatalf("GroupLike(nil) = %v", got)
	}
	many := make([]Item, MaxGroup+2)
	for i := range many {
		many[i] = mk(fmt.Sprintf("x%d", i), ItemDenial, "Bash · curl")
	}
	rows := GroupLike(many)
	if len(rows) != 2 || len(rows[0]) != MaxGroup || len(rows[1]) != 2 || rows[1][0] != MaxGroup {
		t.Fatalf("%d like items: rows of %d and %d", len(many), len(rows[0]), len(rows[len(rows)-1]))
	}
}

// TestGroupLikeAfterRemoval: when items leave the list, the server's next
// grouping of what is left is each earlier row without them, led and
// placed by its newest item still listed, the rest unchanged. The
// dashboard draws exactly that at once after an answer (withoutNeeds in
// static/needrows.js), before it fetches the list again. Below MaxGroup:
// a row cut at the cap can join its overflow once items leave, which the
// page shows only after the fetch.
func TestGroupLikeAfterRemoval(t *testing.T) {
	kinds := []struct {
		kind ItemKind
		what string
	}{{ItemDenial, "Bash · curl"}, {ItemDenial, "Bash · wget"}, {ItemAsk, "Bash · curl"}, {KindLeak, "Read · ~/p/.env"}, {ItemSandboxRefusal, "Bash · python3"}}
	items := make([]Item, 40)
	for i := range items {
		k := kinds[(i*7+i/3)%len(kinds)]
		items[i] = Item{ID: fmt.Sprintf("i%02d", i), Kind: k.kind, What: k.what, Why: "because"}
	}
	before := GroupLike(items)
	big := 0
	for _, row := range before {
		big = max(big, len(row))
	}
	if big < 5 || len(before) < 5 {
		t.Fatalf("the test list groups too little to show anything: %v", before)
	}
	// Every single removal, then pseudo-random sets of removals.
	var sets [][]bool
	for i := range items {
		gone := make([]bool, len(items))
		gone[i] = true
		sets = append(sets, gone)
	}
	seed := uint32(7)
	for n := 0; n < 200; n++ {
		gone := make([]bool, len(items))
		for i := range gone {
			seed = seed*1664525 + 1013904223
			gone[i] = seed>>28 < 5
		}
		sets = append(sets, gone)
	}
	for _, gone := range sets {
		var rest []Item
		at := map[string]int{} // id → index in rest
		for i, it := range items {
			if !gone[i] {
				at[it.ID] = len(rest)
				rest = append(rest, it)
			}
		}
		// The earlier rows without the items that left, as indexes into
		// rest, ordered by their newest item still listed.
		var want [][]int
		for _, row := range before {
			var left []int
			for _, i := range row {
				if !gone[i] {
					left = append(left, at[items[i].ID])
				}
			}
			if len(left) > 0 {
				want = append(want, left)
			}
		}
		sortRows(want)
		got := GroupLike(rest)
		if len(rest) == 0 && len(got) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("after removing %v: GroupLike = %v, the earlier rows less those = %v", goneIDs(items, gone), got, want)
		}
	}
}

// sortRows orders rows by their first index (the row's newest item).
func sortRows(rows [][]int) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j][0] < rows[j-1][0]; j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}

func goneIDs(items []Item, gone []bool) []string {
	var out []string
	for i, g := range gone {
		if g {
			out = append(out, items[i].ID)
		}
	}
	return out
}

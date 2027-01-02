package spend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/ostest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

// TestFoldMessageSplitAcrossReads: a message whose rows arrive over three
// reads is counted once, each later row adding only what grew, and the
// result is the one a single read of the whole file gives.
func TestFoldMessageSplitAcrossReads(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	rows := []use{{in: 5, out: 10, read: 100}, {in: 5, out: 40, read: 100}, {in: 5, out: 90, read: 100, write: 20}}
	var fig Figure
	for i, u := range rows {
		c.put(t, path, asst(noon, "msg_1", modelA, u))
		fig = e.fold(t, path)
		if len(fig.Rows) != 1 || fig.Rows[0].Messages != 1 || fig.Rows[0].Output != u.out {
			t.Fatalf("after row %d: %+v", i+1, fig.Rows)
		}
		if want := cost(t, modelA, u); fig.Session != want || fig.Day != want {
			t.Fatalf("after row %d: session %d day %d, want %d", i+1, fig.Session, fig.Day, want)
		}
	}
	// half a row is not read; the whole row then is
	next := asst(noon, "msg_2", modelA, use{in: 1, out: 7})
	c.put(t, path, next[:len(next)/2])
	if half := e.fold(t, path); half.Session != fig.Session || half.Rows[0].Messages != 1 {
		t.Fatalf("half a row was counted: %+v", half)
	}
	c.put(t, path, next[len(next)/2:])
	fig = e.fold(t, path)
	cold := e.cold(t, path)
	if fig.Rows[0].Messages != 2 || !sameRows(fig.Rows, cold.Rows) || fig.Session != cold.Session || fig.Day != cold.Day {
		t.Errorf("warm %+v\ncold %+v", fig, cold)
	}
	if want := cost(t, modelA, rows[2]) + cost(t, modelA, use{in: 1, out: 7}); fig.Day != want {
		t.Errorf("day %d, want %d", fig.Day, want)
	}
}

// TestFoldNothingNewWritesNothing: a fold that finds nothing new leaves
// every file of the spend dir as it was.
func TestFoldNothingNewWritesNothing(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	c.put(t, path, asst(noon, "msg_1", modelA, use{in: 5, out: 10}))
	first := e.fold(t, path)
	type stamp struct {
		size int64
		mod  time.Time
	}
	snap := func() map[string]stamp {
		out := map[string]stamp{}
		for _, name := range e.spendFiles(t) {
			st, err := os.Stat(filepath.Join(Dir(e.state), name))
			if err != nil {
				t.Fatal(err)
			}
			out[name] = stamp{st.Size(), st.ModTime()}
		}
		return out
	}
	before := snap()
	if len(before) != 2 {
		t.Fatalf("spend files %v, want a state and a ledger", before)
	}
	time.Sleep(10 * time.Millisecond)
	n := countCold(func() {
		if again := e.fold(t, path, at(noon.Add(time.Minute))); again.Session != first.Session || again.Day != first.Day {
			t.Errorf("second fold %+v, first %+v", again, first)
		}
	})
	if n != 0 {
		t.Errorf("%d recounts for an unchanged session", n)
	}
	after := snap()
	for name, s := range before {
		if after[name] != s {
			t.Errorf("%s changed: %+v -> %+v", name, s, after[name])
		}
	}
	if len(after) != len(before) {
		t.Errorf("files %v -> %v", before, after)
	}
}

// TestFoldSubagentFiles: subagent files are counted with the main file,
// each with its own message being counted, new ones as they appear.
func TestFoldSubagentFiles(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	a1, a2 := e.agent("-p", "s-1", "a1"), e.agent("-p", "s-1", "a2")
	c.put(t, path, asst(noon, "msg_m1", modelA, use{in: 1, out: 10}))
	c.put(t, a1, asst(noon, "msg_a1", modelA, use{in: 2, out: 20}))
	fig := e.fold(t, path)
	if fig.Rows[0].Messages != 2 || fig.Rows[0].Output != 30 {
		t.Fatalf("main and one subagent: %+v", fig.Rows)
	}
	// the same message goes on in the subagent file while the main file
	// starts another; a second subagent file appears
	c.put(t, a1, asst(noon, "msg_a1", modelA, use{in: 2, out: 50}))
	c.put(t, path, asst(noon, "msg_m2", modelA, use{in: 1, out: 5}))
	c.put(t, a2, asst(noon, "msg_a2", "claude-sonnet-5", use{in: 3, out: 7}))
	fig = e.fold(t, path)
	cold := e.cold(t, path)
	if !sameRows(fig.Rows, cold.Rows) || fig.Session != cold.Session || fig.Day != cold.Day {
		t.Fatalf("warm %+v\ncold %+v", fig, cold)
	}
	byModel := map[string]tally.ModelUsage{}
	for _, r := range fig.Rows {
		byModel[r.Model] = r
	}
	if r := byModel[modelA]; r.Messages != 3 || r.Output != 65 || r.Input != 4 {
		t.Errorf("%s row %+v", modelA, r)
	}
	if r := byModel["claude-sonnet-5"]; r.Messages != 1 || r.Output != 7 {
		t.Errorf("second model row %+v", r)
	}
	got := indexEntries(t, e.projects)["s-1"]
	if !sameRows(fig.Rows, got.Usage) {
		t.Errorf("index %+v, spend %+v", sorted(got.Usage), sorted(fig.Rows))
	}
}

// TestFoldSubagentFileFailsContributesNothing: a subagent file that cannot
// be opened adds nothing, the figure says it is a floor, what the file had
// given before stays, and it is read once it can be.
func TestFoldSubagentFileFailsContributesNothing(t *testing.T) {
	if ostest.NoModes() {
		t.Skip("root reads a file of mode 000")
	}
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	a1 := e.agent("-p", "s-1", "a1")
	c.put(t, path, asst(noon, "msg_m1", modelA, use{in: 1, out: 10}))
	c.put(t, a1, asst(noon, "msg_a1", modelA, use{in: 2, out: 20}))
	if err := os.Chmod(a1, 0); err != nil {
		t.Fatal(err)
	}
	// The day's first fold sweeps (the ledger records no sweep yet), and the
	// sweep is recorded as incomplete: the day lacks the file too (R47 (1)).
	fig := e.fold(t, path)
	if fig.Rows[0].Messages != 1 || fig.Rows[0].Output != 10 || fig.SessionFloor != Unreadable || fig.Floor != Unreadable|DayIncomplete {
		t.Fatalf("unreadable from the start: %+v", fig)
	}
	if want := cost(t, modelA, use{in: 1, out: 10}); fig.Day != want {
		t.Errorf("day %d, want the main file's %d", fig.Day, want)
	}
	if err := os.Chmod(a1, 0o600); err != nil {
		t.Fatal(err)
	}
	// a prompt's call: its sweep is whole again
	fig = e.fold(t, path, withSweep)
	if fig.Rows[0].Messages != 2 || fig.Rows[0].Output != 30 || fig.Floor != 0 {
		t.Fatalf("readable again: %+v", fig)
	}
	// it grows and turns unreadable: what it gave before stays counted
	c.put(t, a1, asst(noon, "msg_a2", modelA, use{in: 2, out: 400}))
	if err := os.Chmod(a1, 0); err != nil {
		t.Fatal(err)
	}
	fig = e.fold(t, path)
	if fig.Rows[0].Messages != 2 || fig.Rows[0].Output != 30 || fig.Floor != Unreadable {
		t.Fatalf("unreadable after growth: %+v", fig)
	}
	if err := os.Chmod(a1, 0o600); err != nil {
		t.Fatal(err)
	}
	fig = e.fold(t, path)
	cold := e.cold(t, path)
	if fig.Rows[0].Messages != 3 || fig.Rows[0].Output != 430 || fig.Floor != 0 || !sameRows(fig.Rows, cold.Rows) || fig.Day != cold.Day {
		t.Fatalf("at the end: warm %+v cold %+v", fig, cold)
	}
}

// TestFoldCountsCompactionCall: the model call a compaction makes is in no
// assistant row; it is counted from the session's model-calls record, once
// per request id, resumed across reads with its pairing state.
func TestFoldCountsCompactionCall(t *testing.T) {
	// the capture: the fork with its record equals Claude Code's figure,
	// and without the record it is short by exactly the call
	e := newEnv(t)
	e.copyFixture(t, "b1-fork-compact", b1Night.Add(-time.Hour))
	fork := e.session(b1Dir, b1Fork)
	with := e.fold(t, fork, at(b1Night))
	want := tally.ModelUsage{Model: "claude-haiku-5-5", Input: 5014, Output: 2033, CacheRead: 146518, CacheWrite5m: 294, CacheWrite1h: 27892, Messages: 7}
	if len(with.Rows) != 1 || with.Rows[0] != want || with.Session != 8598 || with.Floor != 0 {
		t.Fatalf("fork with its record: %+v", with)
	}
	e2 := newEnv(t)
	e2.copyFixture(t, "b1-fork-compact", b1Night.Add(-time.Hour))
	if err := os.RemoveAll(filepath.Join(e2.projects, b1Dir, b1Fork)); err != nil {
		t.Fatal(err)
	}
	without := e2.fold(t, e2.session(b1Dir, b1Fork), at(b1Night))
	if r := without.Rows[0]; r.Input != 12 || r.Output != 514 || r.CacheRead != 120912 || r.CacheWrite1h != 27892 || r.CacheWrite5m != 0 || r.Messages != 6 {
		t.Fatalf("fork without its record: %+v", without.Rows)
	}

	// a record that arrives row by row: the came row is read in a later
	// fold than its sent row, and a second call follows
	e3 := newEnv(t)
	c := newClock()
	path := e3.session("-p", "s-1")
	rec := e3.calls("-p", "s-1")
	c.put(t, path, asst(noon, "msg_1", modelA, use{in: 1, out: 10}))
	one := call(noon, "1", modelA, "req_1", use{in: 100, out: 30})
	lines := strings.SplitAfter(one, "\n")
	c.put(t, rec, lines[0])
	if fig := e3.fold(t, path); fig.Rows[0].Messages != 1 {
		t.Fatalf("a sent row alone was counted: %+v", fig.Rows)
	}
	c.put(t, rec, lines[1])
	e3.fold(t, path)
	c.put(t, rec, lines[2])
	fig := e3.fold(t, path)
	if fig.Rows[0].Messages != 2 || fig.Rows[0].Input != 101 || fig.Rows[0].Output != 40 || fig.Floor != 0 {
		t.Fatalf("after the came row: %+v", fig)
	}
	if want := cost(t, modelA, use{in: 1, out: 10}) + cost(t, modelA, use{in: 100, out: 30}); fig.Day != want {
		t.Errorf("day %d, want %d: the call is a message of today", fig.Day, want)
	}
	c.put(t, rec, call(noon, "2", "claude-sonnet-5", "req_2", use{in: 7, out: 3}))
	fig = e3.fold(t, path)
	cold := e3.cold(t, path)
	if len(fig.Rows) != 2 || !sameRows(fig.Rows, cold.Rows) || fig.Day != cold.Day || fig.Session != cold.Session {
		t.Fatalf("warm %+v\ncold %+v", fig, cold)
	}
	if got := indexEntries(t, e3.projects)["s-1"]; !sameRows(fig.Rows, got.Usage) {
		t.Errorf("index %+v, spend %+v", sorted(got.Usage), sorted(fig.Rows))
	}
	// a came row whose model cannot be found is a floor, as in the index
	c.put(t, rec, jsonLine(map[string]any{"type": "attachment", "uuid": "came-x", "parentUuid": "nowhere", "attachment": map[string]any{"type": "model_call", "came": map[string]any{"requestId": "req_x", "usage": use{in: 9}.block()}}}))
	if fig := e3.fold(t, path); fig.Floor != SkippedUsage || fig.Session != cold.Session {
		t.Errorf("a call without a model: %+v", fig)
	}
}

// TestDeletedStateRecountsSameFigure: deleting a session's state costs one
// recount and changes no figure.
func TestDeletedStateRecountsSameFigure(t *testing.T) {
	e := newEnv(t)
	e.copyFixture(t, "b1-fork-compact", b1Night.Add(-time.Hour))
	fork := e.session(b1Dir, b1Fork)
	first := e.fold(t, fork, at(b1Night))
	if n := e.states(t); n != 2 {
		t.Fatalf("%d session states, want 2: the first fold of the day sweeps the parent too", n)
	}
	if err := os.Remove(e.stateFile(t, fork)); err != nil {
		t.Fatal(err)
	}
	var again Figure
	if n := countCold(func() { again = e.fold(t, fork, at(b1Night)) }); n != 1 {
		t.Errorf("%d recounts after the state was deleted, want 1", n)
	}
	if again.Session != first.Session || again.Day != first.Day || !sameRows(again.Rows, first.Rows) || again.Floor != first.Floor {
		t.Errorf("after the delete %+v, before %+v", again, first)
	}
	if n := countCold(func() { e.fold(t, fork, at(b1Night)) }); n != 0 {
		t.Errorf("%d recounts on the next call, want 0: the state was written again", n)
	}
}

// TestCorruptStateRecounts: a state file that is not what Fold wrote
// (garbage, another version, another path, numbers out of range, a file
// list that cannot be) is not used; the session is counted again and the
// figure is the true one.
func TestCorruptStateRecounts(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	c.put(t, path, asst(noon, "msg_1", modelA, use{in: 5, out: 10})+asst(noon, "msg_2", modelA, use{in: 5, out: 20}))
	want := e.fold(t, path)
	sp := e.stateFile(t, path)
	good, err := os.ReadFile(sp)
	if err != nil {
		t.Fatal(err)
	}
	huge := `"output":900000000`
	if !strings.Contains(string(good), `"output":30`) {
		t.Fatalf("state does not hold the rows as expected: %s", good)
	}
	cases := map[string]string{
		"garbage":         "\x00\xff not json",
		"empty":           "",
		"truncated":       string(good[:len(good)/2]),
		"another version": strings.Replace(string(good), `"v":1`, `"v":2`, 1),
		"another path":    strings.Replace(string(good), `"path":"`, `"path":"/elsewhere`, 1),
		"negative offset": strings.Replace(string(good), `"offset":`, `"offset":-`, 1),
		"negative tokens": strings.Replace(string(good), `"output":30`, `"output":-30`, 1),
		"no files":        strings.Replace(string(good), `"kind":"main"`, `"kind":"agent"`, 1),
		"unknown kind":    strings.Replace(string(good), `"kind":"main"`, `"kind":"other"`, 1),
		"too many rows":   strings.Replace(string(good), `"rows":[`, `"rows":[`+strings.Repeat(`{"model":"m","input":0,"output":0,"cache_read":0,"cache_write_5m":0,"cache_write_1h":0,"messages":0},`, tally.MaxRows), 1),
		"offset past end": strings.Replace(string(good), `"offset":`, `"offset":9`, 1),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if content == string(good) {
				t.Fatal("the case changes nothing")
			}
			if err := os.WriteFile(sp, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			var got Figure
			if n := countCold(func() { got = e.fold(t, path) }); n != 1 {
				t.Errorf("%d recounts, want 1", n)
			}
			if got.Session != want.Session || got.Day != want.Day || !sameRows(got.Rows, want.Rows) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
	// A state that parses and continues its file is believed: the state is
	// a cache next to the transcript, not a record that is checked against
	// it on every call.
	if err := os.WriteFile(sp, []byte(strings.Replace(string(good), `"output":30`, huge, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := e.fold(t, path); got.Rows[0].Output != 900000000 {
		t.Errorf("an edited state was not used as it stands: %+v", got.Rows)
	}
	// not a regular file: a directory or a symlink where the state goes
	if err := os.Remove(sp); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(e.root, "elsewhere.json"), sp); err != nil {
		t.Fatal(err)
	}
	if got := e.fold(t, path); got.Session != want.Session {
		t.Errorf("with a symlink at the state's name: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(e.root, "elsewhere.json")); !os.IsNotExist(err) {
		t.Errorf("the state was written through a symlink: %v", err)
	}
}

// TestRewrittenTailRecounts: a transcript replaced by another one that is
// longer and newer does not continue the old count: the bytes before the
// offset are not the ones that were read, so the session is counted again.
func TestRewrittenTailRecounts(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	c.put(t, path, asst(noon, "msg_1", modelA, use{in: 5, out: 1000})+asst(noon, "msg_2", modelA, use{in: 5, out: 2000}))
	if fig := e.fold(t, path); fig.Rows[0].Output != 3000 {
		t.Fatalf("before: %+v", fig.Rows)
	}
	other := asst(noon, "msg_9", modelA, use{in: 7, out: 11}) + asst(noon, "msg_8", modelA, use{in: 7, out: 13}) + asst(noon, "msg_7", modelA, use{in: 7, out: 17})
	c.replace(t, path, other)
	var got Figure
	if n := countCold(func() { got = e.fold(t, path) }); n != 1 {
		t.Errorf("%d recounts, want 1", n)
	}
	cold := e.cold(t, path)
	if got.Rows[0].Output != 41 || got.Rows[0].Messages != 3 || got.Session != cold.Session {
		t.Errorf("after the rewrite %+v, a fresh count gives %+v", got, cold)
	}
	// a shorter file and one whose time went back are counted again too
	c.replace(t, path, asst(noon, "msg_9", modelA, use{in: 7, out: 11}))
	if n := countCold(func() { got = e.fold(t, path) }); n != 1 || got.Rows[0].Output != 11 {
		t.Errorf("shorter: %d recounts, %+v", n, got.Rows)
	}
	old := noon.Add(-48 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if n := countCold(func() { got = e.fold(t, path) }); n != 1 || got.Rows[0].Output != 11 {
		t.Errorf("time went back: %d recounts, %+v", n, got.Rows)
	}
	// a subagent file that vanished takes its tokens with it
	a1 := e.agent("-p", "s-1", "a1")
	c.put(t, a1, asst(noon, "msg_a1", modelA, use{in: 2, out: 500}))
	c.stamp(t, path)
	if got = e.fold(t, path); got.Rows[0].Output != 511 {
		t.Fatalf("with a subagent file: %+v", got.Rows)
	}
	if err := os.Remove(a1); err != nil {
		t.Fatal(err)
	}
	if n := countCold(func() { got = e.fold(t, path) }); n != 1 || got.Rows[0].Output != 11 {
		t.Errorf("subagent file vanished: %d recounts, %+v", n, got.Rows)
	}
}

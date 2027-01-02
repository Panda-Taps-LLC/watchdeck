package spend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/ostest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

// messageTimes maps each message id of a transcript file to the timestamps
// of its assistant rows, in file order.
func messageTimes(t testing.TB, path string) map[string][]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, line := range bytes.Split(b, []byte("\n")) {
		var row struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Message   struct {
				ID    string          `json:"id"`
				Usage json.RawMessage `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &row) == nil && row.Type == "assistant" && row.Message.ID != "" {
			out[row.Message.ID] = append(out[row.Message.ID], row.Timestamp+" "+string(row.Message.Usage))
		}
	}
	return out
}

// TestDayCountsForkedMessagesOnce: a fork holds its parent's messages
// under the same message ids, so the day figure over the parent and the
// fork is the fork's alone, whichever is folded first. The capture also
// shows what makes a fork of an old session safe: the copied rows keep the
// parent's timestamps (and usage).
func TestDayCountsForkedMessagesOnce(t *testing.T) {
	src := fixtureProjects(t, "b1-fork-compact")
	parentTimes := messageTimes(t, filepath.Join(src, b1Dir, b1Parent+".jsonl"))
	forkTimes := messageTimes(t, filepath.Join(src, b1Dir, b1Fork+".jsonl"))
	if len(parentTimes) != 2 || len(forkTimes) != 6 {
		t.Fatalf("the fixture has %d parent and %d fork messages, want 2 and 6", len(parentTimes), len(forkTimes))
	}
	for id, rows := range parentTimes {
		if got := forkTimes[id]; len(got) != len(rows) || strings.Join(got, "|") != strings.Join(rows, "|") {
			t.Errorf("message %s: the fork's copy has %v, the parent %v: timestamps and usage must be the parent's", id, got, rows)
		}
	}

	mt := b1Night.Add(-time.Hour)
	alone := newEnv(t)
	alone.copyFixture(t, "b1-fork-compact", mt)
	if err := os.Remove(alone.session(b1Dir, b1Parent)); err != nil {
		t.Fatal(err)
	}
	forkOnly := alone.fold(t, alone.session(b1Dir, b1Fork), at(b1Night))
	if forkOnly.Day == 0 || forkOnly.Date != "2026-12-13" || forkOnly.Floor != 0 {
		t.Fatalf("the fork alone: %+v", forkOnly)
	}
	// The day figure adds messages rounded one by one to a micro-dollar,
	// the session figure rounds their sum once: seven messages are within
	// half a micro-dollar each.
	if diff := forkOnly.Day - forkOnly.Session; diff < -4 || diff > 4 {
		t.Errorf("the fork alone: day %d, session %d", forkOnly.Day, forkOnly.Session)
	}
	if forkOnly.Session != 8598 {
		t.Errorf("fork session %d, want 8598", forkOnly.Session)
	}

	for _, order := range [][]string{{b1Parent, b1Fork}, {b1Fork, b1Parent}} {
		e := newEnv(t)
		e.copyFixture(t, "b1-fork-compact", mt)
		var day Micro
		for i, id := range order {
			fig := e.fold(t, e.session(b1Dir, id), at(b1Night), func(o *Options) { o.Sweep = false })
			day = fig.Day
			if i == 0 && fig.Day != forkOnly.Day {
				// the first fold of a day sweeps, so the other session is in
				t.Errorf("order %v: after the first fold the day is %d, want %d", order, fig.Day, forkOnly.Day)
			}
		}
		if day != forkOnly.Day {
			t.Errorf("order %v: the day over parent and fork is %d, the fork alone %d", order, day, forkOnly.Day)
		}
		today, err := Today(e.opts(at(b1Night)))
		if err != nil || today.Day != forkOnly.Day || today.Date != "2026-12-13" || today.Floor != 0 {
			t.Errorf("order %v: Today %+v err %v, want day %d", order, today, err, forkOnly.Day)
		}
	}

	// the parent alone is its own two messages
	p := newEnv(t)
	p.copyFixture(t, "b1-fork-compact", mt)
	if err := os.Remove(p.session(b1Dir, b1Fork)); err != nil {
		t.Fatal(err)
	}
	parent := p.fold(t, p.session(b1Dir, b1Parent), at(b1Night))
	if parent.Session != 2777 || parent.Day >= forkOnly.Day || parent.Day < 2776 || parent.Day > 2778 {
		t.Errorf("the parent alone: %+v", parent)
	}
}

// TestLedgerTakesMaxPerMessage: a message that grows gets a line each
// time, and the ledger counts its largest; a smaller line written later
// (another process that had read less) changes nothing.
func TestLedgerTakesMaxPerMessage(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	small, big := use{in: 5, out: 1000}, use{in: 5, out: 50000}
	c.put(t, path, asst(noon, "msg_1", modelA, small))
	if fig := e.fold(t, path); fig.Day != cost(t, modelA, small) {
		t.Fatalf("first row: day %d", fig.Day)
	}
	c.put(t, path, asst(noon, "msg_1", modelA, big))
	want := cost(t, modelA, big)
	if fig := e.fold(t, path); fig.Day != want {
		t.Fatalf("grown: day %d, want %d", fig.Day, want)
	}
	b, err := os.ReadFile(e.ledgerPath(noon))
	if err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("%016x", idHash("msg_1", modelA))
	if n := strings.Count(string(b), key); n != 2 {
		t.Fatalf("the ledger has %d lines for the message, want 2:\n%s", n, b)
	}
	if !strings.Contains(string(b), fmt.Sprintf("%s %d\n", key, want)) {
		t.Fatalf("the ledger lacks the message's line:\n%s", b)
	}
	// a stale line arrives late
	f, err := os.OpenFile(e.ledgerPath(noon), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, "%s %d\n", key, cost(t, modelA, small))
	f.Close()
	if fig := e.fold(t, path); fig.Day != want {
		t.Errorf("after a stale line: day %d, want %d", fig.Day, want)
	}
	// a fold that re-reads the session gives nothing a second time
	if err := os.Remove(e.stateFile(t, path)); err != nil {
		t.Fatal(err)
	}
	if fig := e.fold(t, path); fig.Day != want {
		t.Errorf("after a recount: day %d, want %d", fig.Day, want)
	}
	after, err := os.ReadFile(e.ledgerPath(noon))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(after), key); n != 3 {
		t.Errorf("a recount appended lines the ledger already had (%d for the message):\n%s", n, after)
	}
}

// TestDayTwoSessionsConcurrentAppends: many processes folding different
// sessions (and the same one) at once, each appending to the one ledger,
// lose nothing and tear nothing: the day is the sum of every message.
func TestDayTwoSessionsConcurrentAppends(t *testing.T) {
	e := newEnv(t)
	const sessions, rounds = 6, 25
	clocks := make([]*clock, sessions)
	for i := range clocks {
		clocks[i] = newClock()
	}
	u := use{in: 3, out: 40, read: 500}
	var wg sync.WaitGroup
	for s := 0; s < sessions; s++ {
		for w := 0; w < 2; w++ { // two folders per session; one of them writes
			wg.Add(1)
			go func(s, w int) {
				defer wg.Done()
				path := e.session("-p", fmt.Sprintf("s-%d", s))
				for i := 0; i < rounds; i++ {
					if w == 0 {
						clocks[s].put(t, path, asst(noon, fmt.Sprintf("msg_%d_%d", s, i), modelA, u))
					}
					if _, err := Fold(e.opts(), path); err != nil && w == 0 {
						t.Errorf("fold: %v", err)
					}
				}
			}(s, w)
		}
	}
	wg.Wait()
	want := Micro(sessions*rounds) * cost(t, modelA, u)
	for s := 0; s < sessions; s++ {
		fig := e.fold(t, e.session("-p", fmt.Sprintf("s-%d", s)))
		if fig.Session != tallyCost(t, modelA, u, rounds) || fig.Rows[0].Messages != rounds {
			t.Errorf("session %d: %+v", s, fig)
		}
		if s == sessions-1 && fig.Day != want {
			t.Errorf("day %d, want %d", fig.Day, want)
		}
	}
	today, err := Today(e.opts(withSweep))
	if err != nil || today.Day != want || today.Floor != 0 {
		t.Errorf("Today %+v err %v, want %d", today, err, want)
	}
	// every line of the ledger is whole
	b, err := os.ReadFile(e.ledgerPath(noon))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if !strings.HasPrefix(lines[0], "v1 2026-12-13+0000 ") {
		t.Errorf("header %q", lines[0])
	}
	ids := map[string]bool{}
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		switch {
		case line == "":
		case len(f) == 2 && f[0] == "swept":
		case len(f) == 2 && len(f[0]) == 16:
			ids[f[0]] = true
		default:
			t.Errorf("torn ledger line %q", line)
		}
	}
	if len(ids) != sessions*rounds {
		t.Errorf("the ledger names %d messages, want %d", len(ids), sessions*rounds)
	}
}

// tallyCost is the session figure for n messages of one usage: the sum
// priced once.
func tallyCost(t testing.TB, model string, u use, n int64) Micro {
	t.Helper()
	m, unpriced := tally.Cost([]tally.ModelUsage{{Model: model, Input: u.in * n, Output: u.out * n, CacheRead: u.read * n, CacheWrite5m: u.write * n, Messages: n}})
	if len(unpriced) > 0 {
		t.Fatalf("model %s has no list price", model)
	}
	return m
}

// TestSweepFoldsUnhookedSession: a session no hook call has folded (it ran
// before the budget was set, or it has no hooks) is in the day figure after
// a sweep; without one, a session that changed since the last sweep waits
// for the next.
func TestSweepFoldsUnhookedSession(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	mine, other := e.session("-p", "s-1"), e.session("-q", "s-2")
	u1, u2, u3 := use{in: 5, out: 100}, use{in: 5, out: 3000}, use{in: 5, out: 70000}
	c.put(t, mine, asst(noon, "msg_1", modelA, u1))
	c.put(t, other, asst(noon, "msg_2", modelA, u2))
	c.put(t, e.agent("-q", "s-2", "a1"), asst(noon, "msg_3", modelA, u2))
	// an old session is not looked at: its file did not change today
	old := e.session("-q", "s-old")
	c.put(t, old, asst(noon.Add(-48*time.Hour), "msg_old", modelA, u3))
	if err := os.Chtimes(old, noon.Add(-47*time.Hour), noon.Add(-47*time.Hour)); err != nil {
		t.Fatal(err)
	}

	// the first fold of the day finds a ledger with no sweep, and sweeps
	fig := e.fold(t, mine)
	want := cost(t, modelA, u1) + 2*cost(t, modelA, u2)
	if fig.Day != want || fig.Session != cost(t, modelA, u1) || fig.Floor != 0 {
		t.Fatalf("first fold: %+v, want day %d", fig, want)
	}
	if n := e.states(t); n != 2 {
		t.Errorf("%d session states, want 2 (the old session is not read)", n)
	}
	// the other session grows; a fold without a sweep does not see it
	c.put(t, other, asst(noon, "msg_4", modelA, u3))
	if fig := e.fold(t, mine); fig.Day != want {
		t.Errorf("without a sweep: day %d, want still %d", fig.Day, want)
	}
	if today, err := Today(e.opts()); err != nil || today.Day != want || today.Floor != 0 {
		t.Errorf("Today without a sweep: %+v err %v", today, err)
	}
	// with one it does, and a second sweep reads nothing
	want += cost(t, modelA, u3)
	if fig := e.fold(t, mine, withSweep); fig.Day != want || fig.Floor != 0 {
		t.Errorf("with a sweep: %+v, want day %d", fig, want)
	}
	n := countCold(func() {
		if today, err := Today(e.opts(withSweep)); err != nil || today.Day != want || today.Floor != 0 || today.Session != 0 || today.Rows != nil {
			t.Errorf("Today with a sweep: %+v err %v", today, err)
		}
	})
	if n != 0 {
		t.Errorf("a second sweep recounted %d sessions", n)
	}
	// Today alone, on a fresh state dir, builds the same figure
	fresh, err := Today(e.opts(withSweep, stateDir(filepath.Join(t.TempDir(), "state"))))
	if err != nil || fresh.Day != want || fresh.Floor != 0 {
		t.Errorf("Today on a fresh state dir: %+v err %v", fresh, err)
	}
	// and without a sweep it reads only, creating nothing
	empty := filepath.Join(t.TempDir(), "state")
	if fig, err := Today(e.opts(stateDir(empty))); err != nil || fig.Day != 0 || fig.Floor != DayIncomplete || fig.Date != "2026-12-13" {
		t.Errorf("Today without a ledger: %+v err %v", fig, err)
	}
	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Errorf("Today without a sweep created %s", empty)
	}
}

// sweptLines are the sweep lines of the ledger of the UTC day now falls
// in, in file order.
func (e env) sweptLines(t testing.TB, now time.Time) []string {
	t.Helper()
	b, err := os.ReadFile(e.ledgerPath(now))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, sweptWord+" ") {
			out = append(out, line)
		}
	}
	return out
}

// TestSweepUnreadableSessionMarksIncomplete (A1, the review of 2026-12-14):
// a sweep that cannot open a session's main file (another owner, mode 000)
// records "swept <t> incomplete", and every later figure is DayIncomplete,
// also from a fold or a Today that does not sweep, without sweeping again.
// The next sweep that reads every session records a whole sweep, and the
// figures are exact again. The ledger gets a sweep line only when its
// state changes.
func TestSweepUnreadableSessionMarksIncomplete(t *testing.T) {
	if ostest.NoModes() {
		t.Skip("root opens a file of mode 000")
	}
	e := newEnv(t)
	c := newClock()
	mine, other := e.session("-p", "s-1"), e.session("-q", "x-1")
	u1, u2 := use{in: 10, out: 10}, use{in: 10, out: 5000}
	c.put(t, mine, asst(noon, "msg_s1", modelA, u1))
	c.put(t, other, asst(noon, "msg_x1", modelA, u2))
	if err := os.Chmod(other, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(other, 0o600)

	part := cost(t, modelA, u1)
	if fig := e.fold(t, mine, withSweep); fig.Day != part || fig.Floor != DayIncomplete || fig.SessionFloor != 0 {
		t.Fatalf("a prompt's sweep: %+v, want day %d and day_incomplete", fig, part)
	}
	if got := e.sweptLines(t, noon); len(got) != 1 || !strings.HasSuffix(got[0], " incomplete") {
		t.Errorf("sweep lines %q, want one that says incomplete", got)
	}
	// a tool call: no sweep, and the day says it is incomplete
	n := countCold(func() {
		if fig := e.fold(t, mine); fig.Day != part || fig.Floor != DayIncomplete {
			t.Errorf("a fold without a sweep after it: %+v", fig)
		}
	})
	if n != 0 {
		t.Errorf("a fold without a sweep read %d sessions from their start; it must not sweep", n)
	}
	if fig, err := Today(e.opts()); err != nil || fig.Day != part || fig.Floor != DayIncomplete {
		t.Errorf("Today without a sweep: %+v err %v", fig, err)
	}
	// a second sweep that still cannot read it writes no new line
	if fig := e.fold(t, mine, withSweep); fig.Floor != DayIncomplete {
		t.Errorf("the second sweep: %+v", fig)
	}
	if got := e.sweptLines(t, noon); len(got) != 1 {
		t.Errorf("sweep lines %q after a second incomplete sweep, want still one", got)
	}

	// readable again: the next sweep covers it, and every figure is exact
	if err := os.Chmod(other, 0o600); err != nil {
		t.Fatal(err)
	}
	whole := part + cost(t, modelA, u2)
	if fig := e.fold(t, mine, withSweep); fig.Day != whole || fig.Floor != 0 {
		t.Errorf("the sweep that reads it: %+v, want day %d", fig, whole)
	}
	if got := e.sweptLines(t, noon); len(got) != 2 || strings.HasSuffix(got[1], " incomplete") {
		t.Errorf("sweep lines %q, want a whole sweep last", got)
	}
	if fig := e.fold(t, mine); fig.Day != whole || fig.Floor != 0 {
		t.Errorf("a fold without a sweep after a whole one: %+v", fig)
	}
	if fig, err := Today(e.opts()); err != nil || fig.Day != whole || fig.Floor != 0 {
		t.Errorf("Today without a sweep after a whole one: %+v err %v", fig, err)
	}
	// A session read to its end has nothing new to open: mode 000 alone
	// changes no figure. Once it has grown, a sweep that cannot read it
	// says so again.
	if err := os.Chmod(other, 0); err != nil {
		t.Fatal(err)
	}
	if fig := e.fold(t, mine, withSweep); fig.Day != whole || fig.Floor != 0 {
		t.Errorf("a sweep after mode 000 on a session read to its end: %+v", fig)
	}
	if err := os.Chmod(other, 0o600); err != nil {
		t.Fatal(err)
	}
	c.put(t, other, asst(noon, "msg_x2", modelA, u2))
	if err := os.Chmod(other, 0); err != nil {
		t.Fatal(err)
	}
	c.put(t, mine, asst(noon, "msg_s2", modelA, u1))
	whole += part
	if fig := e.fold(t, mine, withSweep); fig.Day != whole || fig.Floor != DayIncomplete {
		t.Errorf("a sweep that cannot read its new rows: %+v, want day %d and day_incomplete", fig, whole)
	}
	if fig := e.fold(t, mine); fig.Day != whole || fig.Floor != DayIncomplete {
		t.Errorf("a fold without a sweep after that: %+v", fig)
	}
	if got := e.sweptLines(t, noon); len(got) != 3 || !strings.HasSuffix(got[2], " incomplete") {
		t.Errorf("sweep lines %q, want an incomplete sweep last", got)
	}
}

// TestSweepFailedListingMarksIncomplete (A1): a sweep whose listing fails
// (a projects dir that can be searched but not read) could not read the
// sessions it should have, and is recorded as incomplete, so a fold that
// does not sweep says so too.
func TestSweepFailedListingMarksIncomplete(t *testing.T) {
	if ostest.NoModes() {
		t.Skip("root reads a dir of mode 0300")
	}
	e := newEnv(t)
	c := newClock()
	mine := e.session("-p", "s-1")
	u := use{in: 10, out: 10}
	c.put(t, mine, asst(noon, "msg_s1", modelA, u))
	if fig := e.fold(t, mine, withSweep); fig.Floor != 0 {
		t.Fatalf("a whole sweep: %+v", fig)
	}
	if err := os.Chmod(e.projects, 0o300); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(e.projects, 0o700)
	c.put(t, mine, asst(noon, "msg_s2", modelA, u))
	if fig := e.fold(t, mine, withSweep); fig.Day != 2*cost(t, modelA, u) || fig.Floor != DayIncomplete || fig.SessionFloor != 0 {
		t.Errorf("a sweep whose listing failed: %+v", fig)
	}
	if fig := e.fold(t, mine); fig.Floor != DayIncomplete {
		t.Errorf("a fold without a sweep after it: %+v", fig)
	}
	if err := os.Chmod(e.projects, 0o700); err != nil {
		t.Fatal(err)
	}
	if fig := e.fold(t, mine, withSweep); fig.Floor != 0 {
		t.Errorf("a sweep whose listing works again: %+v", fig)
	}
}

// TestSweepUnlistedProjectDirMarksIncomplete (R47 (2), the fix wave of
// 2026-12-14): a project dir the sweep cannot list (mode 000, as after a
// run under sudo) hides its sessions. The sweep reads every session it
// could list, and records itself as incomplete, so every figure says
// day_incomplete, also from a call that does not sweep, without sweeping
// again. Once the dir can be listed, the next prompt's sweep reads its
// sessions and records a whole sweep. (The listing used to skip such a dir
// in silence, and the sweep called itself whole.)
func TestSweepUnlistedProjectDirMarksIncomplete(t *testing.T) {
	if ostest.NoModes() {
		t.Skip("root lists a dir of mode 000")
	}
	e := newEnv(t)
	c := newClock()
	mine, other, hidden := e.session("-p", "s-1"), e.session("-q", "x-1"), e.session("-r", "h-1")
	u1, u2, u3 := use{in: 10, out: 10}, use{in: 10, out: 5000}, use{in: 10, out: 70000}
	c.put(t, mine, asst(noon, "msg_s1", modelA, u1))
	c.put(t, other, asst(noon, "msg_x1", modelA, u2))
	c.put(t, hidden, asst(noon, "msg_h1", modelA, u3))
	dir := filepath.Dir(hidden)
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)

	listed := cost(t, modelA, u1) + cost(t, modelA, u2)
	if fig := e.fold(t, mine, withSweep); fig.Day != listed || fig.Floor != DayIncomplete || fig.SessionFloor != 0 {
		t.Errorf("a prompt's sweep past a dir it cannot list: %+v, want day %d (every session it could list) and day_incomplete", fig, listed)
	}
	cut := fmt.Sprintf("swept %d incomplete", noon.Unix())
	if got := e.sweptLines(t, noon); len(got) != 1 || got[0] != cut {
		t.Errorf("sweep lines %q, want the one line %q", got, cut)
	}
	if n := countCold(func() {
		if fig := e.fold(t, mine); fig.Day != listed || fig.Floor != DayIncomplete {
			t.Errorf("a tool call after it: %+v", fig)
		}
	}); n != 0 {
		t.Errorf("a tool call after it read %d sessions from their start; it must not sweep", n)
	}
	if fig, err := Today(e.opts()); err != nil || fig.Day != listed || fig.Floor != DayIncomplete {
		t.Errorf("Today without a sweep: %+v err %v", fig, err)
	}

	// the dir can be listed again: the next prompt's sweep reads it
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	all := listed + cost(t, modelA, u3)
	if n := countCold(func() {
		if fig := e.fold(t, mine, withSweep); fig.Day != all || fig.Floor != 0 {
			t.Errorf("a prompt's sweep that can list every dir: %+v, want day %d", fig, all)
		}
	}); n != 1 {
		t.Errorf("that sweep read %d sessions from their start, want the 1 it could not list before", n)
	}
	if got := e.sweptLines(t, noon); len(got) != 2 || got[1] != fmt.Sprintf("swept %d", noon.Unix()) {
		t.Errorf("sweep lines %q, want a whole sweep last", got)
	}
	if fig := e.fold(t, mine); fig.Day != all || fig.Floor != 0 {
		t.Errorf("a tool call after the whole sweep: %+v", fig)
	}
}

// TestSweepUnreadableSubagentMarksIncomplete (R47 (1), the fix wave of
// 2026-12-14): a session the sweep folds whose subagent file cannot be
// opened (mode 000) gives the day its main file only. The sweep did not
// cover that file, so it is recorded as incomplete and every figure says
// day_incomplete, also from a call that does not sweep. Once the file can
// be read, the next prompt's sweep counts it and records a whole sweep.
// (The sweep used to drop the floor of every session it folded, and called
// itself whole.)
func TestSweepUnreadableSubagentMarksIncomplete(t *testing.T) {
	if ostest.NoModes() {
		t.Skip("root opens a file of mode 000")
	}
	e := newEnv(t)
	c := newClock()
	mine, other, agent := e.session("-p", "s-1"), e.session("-q", "x-1"), e.agent("-q", "x-1", "a1")
	u1, u2, u3 := use{in: 10, out: 10}, use{in: 10, out: 5000}, use{in: 10, out: 70000}
	c.put(t, mine, asst(noon, "msg_s1", modelA, u1))
	c.put(t, agent, asst(noon, "msg_a1", modelA, u3))
	c.put(t, other, asst(noon, "msg_x1", modelA, u2))
	if err := os.Chmod(agent, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(agent, 0o600)

	part := cost(t, modelA, u1) + cost(t, modelA, u2)
	if fig := e.fold(t, mine, withSweep); fig.Day != part || fig.Floor != DayIncomplete || fig.SessionFloor != 0 {
		t.Errorf("a prompt's sweep that cannot open another session's subagent file: %+v, want day %d and day_incomplete", fig, part)
	}
	if got := e.sweptLines(t, noon); len(got) != 1 || got[0] != fmt.Sprintf("swept %d incomplete", noon.Unix()) {
		t.Errorf("sweep lines %q, want one incomplete sweep", got)
	}
	if n := countCold(func() {
		if fig := e.fold(t, mine); fig.Day != part || fig.Floor != DayIncomplete {
			t.Errorf("a tool call after it: %+v", fig)
		}
	}); n != 0 {
		t.Errorf("a tool call after it read %d sessions from their start; it must not sweep", n)
	}
	if fig, err := Today(e.opts()); err != nil || fig.Day != part || fig.Floor != DayIncomplete {
		t.Errorf("Today without a sweep: %+v err %v", fig, err)
	}

	if err := os.Chmod(agent, 0o600); err != nil {
		t.Fatal(err)
	}
	all := part + cost(t, modelA, u3)
	if fig := e.fold(t, mine, withSweep); fig.Day != all || fig.Floor != 0 {
		t.Errorf("a prompt's sweep that can open it: %+v, want day %d", fig, all)
	}
	if got := e.sweptLines(t, noon); len(got) != 2 || got[1] != fmt.Sprintf("swept %d", noon.Unix()) {
		t.Errorf("sweep lines %q, want a whole sweep last", got)
	}
	if fig := e.fold(t, mine); fig.Day != all || fig.Floor != 0 {
		t.Errorf("a tool call after the whole sweep: %+v", fig)
	}
}

// TestFoldOwnUnreadableSubagentMarksSweepIncomplete (R47 (1)): the session
// a prompt's call folds is skipped by that call's sweep, but it is a session
// of the day all the same. When its own subagent file cannot be opened, the
// sweep is recorded as incomplete, and Today, which reads the ledger, says
// day_incomplete too.
func TestFoldOwnUnreadableSubagentMarksSweepIncomplete(t *testing.T) {
	if ostest.NoModes() {
		t.Skip("root opens a file of mode 000")
	}
	e := newEnv(t)
	c := newClock()
	mine, agent := e.session("-p", "s-1"), e.agent("-p", "s-1", "a1")
	u1, u3 := use{in: 10, out: 10}, use{in: 10, out: 70000}
	c.put(t, agent, asst(noon, "msg_a1", modelA, u3))
	c.put(t, mine, asst(noon, "msg_s1", modelA, u1))
	if err := os.Chmod(agent, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(agent, 0o600)

	own := cost(t, modelA, u1)
	if fig := e.fold(t, mine, withSweep); fig.Session != own || fig.Day != own || fig.SessionFloor != Unreadable || fig.Floor != Unreadable|DayIncomplete {
		t.Errorf("a prompt's call that cannot open its own subagent file: %+v", fig)
	}
	if got := e.sweptLines(t, noon); len(got) != 1 || got[0] != fmt.Sprintf("swept %d incomplete", noon.Unix()) {
		t.Errorf("sweep lines %q, want one incomplete sweep", got)
	}
	if fig, err := Today(e.opts()); err != nil || fig.Day != own || fig.Floor != DayIncomplete {
		t.Errorf("Today without a sweep: %+v err %v", fig, err)
	}

	if err := os.Chmod(agent, 0o600); err != nil {
		t.Fatal(err)
	}
	all := own + cost(t, modelA, u3)
	if fig := e.fold(t, mine, withSweep); fig.Session != all || fig.Day != all || fig.Floor != 0 {
		t.Errorf("a prompt's call that can open it: %+v, want %d", fig, all)
	}
	if got := e.sweptLines(t, noon); len(got) != 2 || got[1] != fmt.Sprintf("swept %d", noon.Unix()) {
		t.Errorf("sweep lines %q, want a whole sweep last", got)
	}
}

// TestSweepFailedAppendIsIncomplete (R47 (1)): a session the sweep folds
// whose messages the ledger could not take (the append failed: here the
// ledger is open read-only) is not in the day figure, so the sweep did not
// cover it. Its state names no ledger, so the next sweep gives its
// messages again, and is whole.
func TestSweepFailedAppendIsIncomplete(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	mine, other := e.session("-p", "s-1"), e.session("-q", "x-1")
	u1, u2 := use{in: 10, out: 10}, use{in: 10, out: 5000}
	c.put(t, mine, asst(noon, "msg_s1", modelA, u1))
	c.put(t, other, asst(noon, "msg_x1", modelA, u2))

	r := newRun(e.opts(withSweep))
	if r.dirOK = ensureDir(r.dir) == nil; !r.dirOK {
		t.Fatal("the spend dir cannot be made")
	}
	r.day = r.openDay(true)
	if r.day.f == nil {
		t.Fatal("no ledger")
	}
	ro, err := os.Open(e.ledgerPath(noon))
	if err != nil {
		t.Fatal(err)
	}
	r.day.f.Close()
	r.day.f = ro
	complete := r.sweep("", true)
	r.day.close()
	if complete {
		t.Errorf("a sweep whose appends failed called itself whole")
	}
	if b, err := os.ReadFile(e.ledgerPath(noon)); err != nil || strings.Count(string(b), "\n") != 1 {
		t.Errorf("the ledger took lines through a read-only handle: %q err %v", b, err)
	}

	all := cost(t, modelA, u1) + cost(t, modelA, u2)
	if fig := e.fold(t, mine, withSweep); fig.Day != all || fig.Floor != 0 {
		t.Errorf("the next prompt's sweep: %+v, want day %d", fig, all)
	}
	if got := e.sweptLines(t, noon); len(got) != 1 || got[0] != fmt.Sprintf("swept %d", noon.Unix()) {
		t.Errorf("sweep lines %q, want one whole sweep", got)
	}
}

// TestSweepVanishedSessionCountsAsRead (A1): a session whose main file is
// gone between the listing and its read (deleted) counts as read: the
// sweep is whole, so a deleted session does not make every later call
// sweep or every later figure a floor.
func TestSweepVanishedSessionCountsAsRead(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	mine, gone := e.session("-p", "s-1"), e.session("-q", "x-1")
	u := use{in: 10, out: 10}
	c.put(t, mine, asst(noon, "msg_s1", modelA, u))
	c.put(t, gone, asst(noon, "msg_x1", modelA, use{in: 10, out: 5000}))
	onListed = func() {
		if err := os.Remove(gone); err != nil {
			t.Error(err)
		}
	}
	defer func() { onListed = nil }()
	if fig := e.fold(t, mine, withSweep); fig.Day != cost(t, modelA, u) || fig.Floor != 0 {
		t.Errorf("a sweep whose session vanished: %+v", fig)
	}
	onListed = nil
	if got := e.sweptLines(t, noon); len(got) != 1 || strings.HasSuffix(got[0], " incomplete") {
		t.Errorf("sweep lines %q, want one whole sweep", got)
	}
	if fig := e.fold(t, mine); fig.Floor != 0 {
		t.Errorf("a fold without a sweep after it: %+v", fig)
	}
}

// TestDeletedLedgerRebuiltBySweep: a deleted ledger is made again with a
// new nonce, every session gives its messages again, and the day figure is
// what it was: after one fold of one session.
func TestDeletedLedgerRebuiltBySweep(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	var paths []string
	want := Micro(0)
	for i := 0; i < 4; i++ {
		p := e.session(fmt.Sprintf("-p%d", i), fmt.Sprintf("s-%d", i))
		u := use{in: 5, out: int64(1000 * (i + 1))}
		c.put(t, p, asst(noon, fmt.Sprintf("msg_%d", i), modelA, u))
		want += cost(t, modelA, u)
		paths = append(paths, p)
	}
	for _, p := range paths {
		e.fold(t, p)
	}
	before, err := os.ReadFile(e.ledgerPath(noon))
	if err != nil {
		t.Fatal(err)
	}
	if fig := e.fold(t, paths[0]); fig.Day != want {
		t.Fatalf("before: day %d, want %d", fig.Day, want)
	}
	if err := os.Remove(e.ledgerPath(noon)); err != nil {
		t.Fatal(err)
	}
	var fig Figure
	if n := countCold(func() { fig = e.fold(t, paths[2]) }); n != 4 {
		t.Errorf("%d sessions recounted, want all 4", n)
	}
	if fig.Day != want || fig.Floor != 0 {
		t.Errorf("after the delete: %+v, want day %d", fig, want)
	}
	after, err := os.ReadFile(e.ledgerPath(noon))
	if err != nil {
		t.Fatal(err)
	}
	if h1, h2 := strings.SplitN(string(before), "\n", 2)[0], strings.SplitN(string(after), "\n", 2)[0]; h1 == h2 {
		t.Errorf("the new ledger has the old nonce: %q", h2)
	}
	if n := countCold(func() { fig = e.fold(t, paths[1]) }); n != 0 || fig.Day != want {
		t.Errorf("the next fold: %d recounts, day %d", n, fig.Day)
	}

	// a ledger whose header is not one (garbage, another day's, empty) is
	// replaced the same way
	for name, content := range map[string]string{
		"garbage":     "\x00\x01 nothing\n0123456789abcdef 5\n",
		"empty":       "",
		"another day": "v1 2026-12-12+0000 0123456789abcdef\n0123456789abcdef 99999999\n",
		"no newline":  "v1 2026-12-13+0000 0123456789abcdef",
		"bad nonce":   "v1 2026-12-13+0000 XYZ\n",
	} {
		if err := os.WriteFile(e.ledgerPath(noon), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if fig := e.fold(t, paths[3]); fig.Day != want || fig.Floor != 0 {
			t.Errorf("%s ledger: %+v, want day %d", name, fig, want)
		}
		// what is there afterwards is a ledger with a header of its own
		b, err := os.ReadFile(e.ledgerPath(noon))
		if err != nil {
			t.Fatal(err)
		}
		head, _, _ := strings.Cut(string(b), "\n")
		f := strings.Fields(head)
		if len(f) != 3 || f[0] != "v1" || f[1] != "2026-12-13+0000" || len(f[2]) != 16 || strings.Trim(f[2], "0123456789abcdef") != "" || f[2] == "0123456789abcdef" {
			t.Errorf("%s ledger: the header afterwards is %q", name, head)
		}
	}
}

// TestDeletedSpendDirDoesNotResetDay: with the whole spend dir gone, the
// next fold counts its session again and sweeps the others, so neither
// figure drops; the same holds for Today.
func TestDeletedSpendDirDoesNotResetDay(t *testing.T) {
	e := newEnv(t)
	mt := b1Night.Add(-time.Hour)
	e.copyFixture(t, "b1-fork-compact", mt)
	c := newClock()
	c.t = mt
	extra := e.session("-q", "s-9")
	u := use{in: 5, out: 4000}
	c.put(t, extra, asst(b1Night.Add(-2*time.Hour), "msg_9", modelA, u))
	if err := os.Chtimes(extra, mt, mt); err != nil {
		t.Fatal(err)
	}
	fork := e.session(b1Dir, b1Fork)
	before := e.fold(t, fork, at(b1Night))
	if before.Day <= before.Session || before.Floor != 0 {
		t.Fatalf("before: %+v", before)
	}
	for i := 0; i < 2; i++ {
		if err := os.RemoveAll(Dir(e.state)); err != nil {
			t.Fatal(err)
		}
		var after Figure
		if i == 0 {
			after = e.fold(t, fork, at(b1Night), func(o *Options) { o.Sweep = false })
		} else {
			today, err := Today(e.opts(at(b1Night), withSweep))
			if err != nil {
				t.Fatal(err)
			}
			after = before
			after.Day, after.Floor = today.Day, today.Floor
		}
		if after.Day != before.Day || after.Session != before.Session || after.Floor != 0 {
			t.Errorf("round %d: after the delete %+v, before %+v", i, after, before)
		}
	}
	// the whole state dir gone, too
	if err := os.RemoveAll(e.state); err != nil {
		t.Fatal(err)
	}
	if after := e.fold(t, extra, at(b1Night)); after.Day != before.Day || after.Session != cost(t, modelA, u) {
		t.Errorf("after the state dir was deleted: %+v, want day %d", after, before.Day)
	}
}

// TestDayRolloverAdoptsWithoutRecount: at the first fold of a new day a
// session that was last read before midnight is continued, not counted
// again, and only what it wrote since is in the new day.
func TestDayRolloverAdoptsWithoutRecount(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	evening := time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)
	u1, u2, u3 := use{in: 5, out: 1000}, use{in: 5, out: 20000}, use{in: 5, out: 300}
	c.put(t, path, asst(evening.Add(-time.Minute), "msg_1", modelA, u1))
	if fig := e.fold(t, path, at(evening)); fig.Day != cost(t, modelA, u1) || fig.Date != "2026-12-13" {
		t.Fatalf("day one: %+v", fig)
	}
	// a row of the old day that no fold read before midnight, and one of
	// the new day
	c.put(t, path, asst(evening.Add(30*time.Minute), "msg_2", modelA, u2)+asst(evening.Add(90*time.Minute), "msg_3", modelA, u3))
	morning := evening.Add(2 * time.Hour)
	var fig Figure
	if n := countCold(func() { fig = e.fold(t, path, at(morning)) }); n != 0 {
		t.Errorf("%d recounts at the first fold of the new day, want 0", n)
	}
	if fig.Date != "2026-12-14" || fig.Day != cost(t, modelA, u3) || fig.Floor != 0 {
		t.Errorf("day two: %+v, want day %d", fig, cost(t, modelA, u3))
	}
	if want := tallyCost(t, modelA, use{in: 15, out: 21300}, 1); fig.Session != want {
		t.Errorf("session %d, want %d: the session figure does not start again at midnight", fig.Session, want)
	}
	// a fold with no state says the same for the new day
	if cold := e.cold(t, path, at(morning)); cold.Day != fig.Day || cold.Session != fig.Session {
		t.Errorf("cold %+v, warm %+v", cold, fig)
	}
	// and with nothing new to read the session is adopted all the same
	e2 := newEnv(t)
	p2 := e2.session("-p", "s-1")
	c.put(t, p2, asst(evening.Add(-time.Minute), "msg_1", modelA, u1))
	e2.fold(t, p2, at(evening))
	if n := countCold(func() { fig = e2.fold(t, p2, at(morning)) }); n != 0 || fig.Day != 0 || fig.Date != "2026-12-14" {
		t.Errorf("unchanged over midnight: %d recounts, %+v", n, fig)
	}
	if n := countCold(func() { fig = e2.fold(t, p2, at(morning.Add(time.Minute))) }); n != 0 || fig.Day != 0 {
		t.Errorf("the fold after: %d recounts, %+v", n, fig)
	}
	// yesterday's ledger still holds yesterday
	if y, err := Today(e.opts(at(evening))); err != nil || y.Day != cost(t, modelA, u1) {
		t.Errorf("yesterday's ledger: %+v err %v", y, err)
	}
}

// TestMessageStraddlingMidnightStaysInFirstDay: a message belongs to the
// day its first row was written in; what it grows by after midnight is not
// in the new day, read warm or cold.
func TestMessageStraddlingMidnightStaysInFirstDay(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	midnight := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	first, grown := use{in: 5, out: 1000}, use{in: 5, out: 90000}
	next := use{in: 5, out: 700}
	c.put(t, path, asst(midnight.Add(-time.Second), "msg_1", modelA, first))
	if fig := e.fold(t, path, at(midnight.Add(-time.Second))); fig.Day != cost(t, modelA, first) {
		t.Fatalf("before midnight: %+v", fig)
	}
	c.put(t, path, asst(midnight.Add(time.Second), "msg_1", modelA, grown))
	after := midnight.Add(time.Minute)
	warm := e.fold(t, path, at(after))
	if warm.Day != 0 || warm.Date != "2026-12-14" || warm.Session != cost(t, modelA, grown) {
		t.Errorf("after midnight: %+v, want day 0", warm)
	}
	if cold := e.cold(t, path, at(after)); cold.Day != 0 || cold.Session != warm.Session {
		t.Errorf("cold after midnight: %+v", cold)
	}
	c.put(t, path, asst(midnight.Add(2*time.Second), "msg_2", modelA, next))
	warm = e.fold(t, path, at(after))
	cold := e.cold(t, path, at(after))
	if want := cost(t, modelA, next); warm.Day != want || cold.Day != want {
		t.Errorf("the next message: warm day %d cold day %d, want %d", warm.Day, cold.Day, want)
	}
}

// TestMissingTimestampCountsToday: a message whose first row has no
// timestamp takes the time of the row before it; with none before it, it
// counts as today's.
func TestMissingTimestampCountsToday(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u1, u2, u3, u4 := use{in: 5, out: 100}, use{in: 5, out: 2000}, use{in: 5, out: 30000}, use{in: 5, out: 400000}
	yesterday := noon.Add(-24 * time.Hour)
	c.put(t, path,
		asst(time.Time{}, "msg_1", modelA, u1)+ // nothing before it: today
			asst(yesterday, "msg_2", modelA, u2)+ // yesterday
			asst(time.Time{}, "msg_3", modelA, u3)) // takes yesterday
	want := cost(t, modelA, u1)
	if fig := e.fold(t, path); fig.Day != want {
		t.Errorf("day %d, want %d (the first message alone)", fig.Day, want)
	}
	// the rule holds across reads: the row before was read by an earlier fold
	c.put(t, path, asst(time.Time{}, "msg_4", modelA, u4))
	warm := e.fold(t, path)
	cold := e.cold(t, path)
	if warm.Day != want || cold.Day != want {
		t.Errorf("after a later row without a time: warm %d cold %d, want %d", warm.Day, cold.Day, want)
	}
	// a timestamp that is not one is a missing one
	c.put(t, path, jsonLine(map[string]any{"type": "assistant", "timestamp": "half past nine", "message": map[string]any{"id": "msg_5", "model": modelA, "usage": use{in: 1, out: 1}.block()}})+
		asst(noon, "msg_6", modelA, u1))
	warm = e.fold(t, path)
	if want2 := want + cost(t, modelA, u1); warm.Day != want2 || e.cold(t, path).Day != want2 {
		t.Errorf("after a row with a bad time and one of today: day %d, want %d", warm.Day, want2)
	}
}

// TestZoneChangeRecounts: the day is the local day. When the zone changes,
// the ledger is another one and a session read today is counted again, so
// the figure is the new zone's day, not the old one's.
func TestZoneChangeRecounts(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u1, u2 := use{in: 5, out: 1000}, use{in: 5, out: 20000}
	t13, t15 := time.Date(2026, 12, 13, 13, 0, 0, 0, time.UTC), time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	c.put(t, path, asst(t13, "msg_1", modelA, u1)+asst(t15, "msg_2", modelA, u2))
	now := time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC)
	utc := e.fold(t, path, at(now))
	if utc.Date != "2026-12-13" || utc.Day != cost(t, modelA, u1)+cost(t, modelA, u2) {
		t.Fatalf("UTC: %+v", utc)
	}
	// ten hours east it is the 14th, and the day began at 14:00 UTC
	east := time.FixedZone("east", 10*3600)
	var fig Figure
	if n := countCold(func() { fig = e.fold(t, path, at(now.Add(time.Minute)), in(east)) }); n != 1 {
		t.Errorf("%d recounts after the zone changed, want 1", n)
	}
	if fig.Date != "2026-12-14" || fig.Day != cost(t, modelA, u2) || fig.Session != utc.Session {
		t.Errorf("east: %+v, want the day to hold the second message only", fig)
	}
	if n := countCold(func() { fig = e.fold(t, path, at(now.Add(2*time.Minute)), in(east)) }); n != 0 || fig.Day != cost(t, modelA, u2) {
		t.Errorf("east again: %d recounts, %+v", n, fig)
	}
	// nine hours west it is still the 13th, but another day: it began at
	// 09:00 UTC, and has its own ledger
	west := time.FixedZone("west", -9*3600)
	fig = e.fold(t, path, at(now.Add(3*time.Minute)), in(west))
	if fig.Date != "2026-12-13" || fig.Day != utc.Day {
		t.Errorf("west: %+v", fig)
	}
	var ledgers []string
	for _, name := range e.spendFiles(t) {
		if strings.HasPrefix(name, "day-") {
			ledgers = append(ledgers, name)
		}
	}
	if len(ledgers) != 3 {
		t.Errorf("ledgers %v, want one per zone's day", ledgers)
	}
	// the UTC ledger was not touched by the other zones' folds
	if back := e.fold(t, path, at(now.Add(4*time.Minute))); back.Day != utc.Day {
		t.Errorf("back in UTC: %+v", back)
	}
}

// TestFoldSessionFloorIsTheSessionsOwn: Figure.SessionFloor is why the
// session's own figure is a floor. What the day's ledger says about other
// sessions, and a sweep the deadline cut short, are in Floor alone: a
// fully counted session beside an unpriced one has no floor of its own.
func TestFoldSessionFloorIsTheSessionsOwn(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	u := use{in: 5, out: 100}
	priced, other := e.session("-p", "s-1"), e.session("-p", "s-2")
	c.put(t, priced, asst(noon, "msg_1", modelA, u))
	c.put(t, other, asst(noon, "msg_2", unpriced, u))
	if fig := e.fold(t, priced); fig.Floor != Unpriced || fig.SessionFloor != 0 {
		t.Errorf("a priced session beside an unpriced one: floor %q, its own %q", fig.Floor, fig.SessionFloor)
	}
	if fig := e.fold(t, other); fig.Floor != Unpriced || fig.SessionFloor != Unpriced {
		t.Errorf("the unpriced session: floor %q, its own %q", fig.Floor, fig.SessionFloor)
	}
	if fig := e.cold(t, other, noDay); fig.Floor != Unpriced || fig.SessionFloor != Unpriced {
		t.Errorf("without the day: floor %q, its own %q", fig.Floor, fig.SessionFloor)
	}
	// a line of its own that cannot be read is the session's, and the
	// day's too
	c.put(t, priced, `{"type":"assistant","message":{"usage":{"input_tokens":5}`+"\n")
	if fig := e.fold(t, priced); fig.SessionFloor != SkippedLine || fig.Floor != SkippedLine|Unpriced {
		t.Errorf("a broken line: floor %q, its own %q", fig.Floor, fig.SessionFloor)
	}
	// Today has no session
	if fig, err := Today(e.opts()); err != nil || fig.SessionFloor != 0 || fig.Floor != Unpriced {
		t.Errorf("Today: %+v, %v", fig, err)
	}

	// The deadline passes while the sweep reads other sessions: this
	// session was read to its end, so the cut is the day's alone.
	defer func(n int64) { deadlineEvery = n }(deadlineEvery)
	deadlineEvery = 4 << 10
	e2 := newEnv(t)
	small := e2.session("-p", "s-0")
	c.put(t, small, asst(noon, "msg_s", modelA, u))
	for i := 1; i < 5; i++ {
		var b strings.Builder
		for j := 0; j < 120; j++ {
			b.WriteString(asst(noon, fmt.Sprintf("msg_%d_%d", i, j), modelA, u))
		}
		c.put(t, e2.session("-p", fmt.Sprintf("s-%d", i)), b.String())
	}
	fig := e2.fold(t, small, func(o *Options) { o.Deadline = time.Now().Add(-time.Hour) })
	if fig.Floor&(Deadline|DayIncomplete) != Deadline|DayIncomplete || fig.SessionFloor != 0 || fig.Session != cost(t, modelA, u) {
		t.Errorf("a sweep cut short: floor %q, the session's own %q, figure %d", fig.Floor, fig.SessionFloor, fig.Session)
	}
	// and a cut inside the session's own files is the session's
	e3 := newEnv(t)
	long := e3.session("-p", "s-9")
	var b strings.Builder
	for j := 0; j < 240; j++ {
		b.WriteString(asst(noon, fmt.Sprintf("msg_l_%d", j), modelA, u))
	}
	c.put(t, long, b.String())
	fig = e3.fold(t, long, func(o *Options) { o.Deadline = time.Now().Add(-time.Hour) })
	if fig.SessionFloor&Deadline == 0 || fig.Floor&Deadline == 0 {
		t.Errorf("a cut inside the session: floor %q, its own %q", fig.Floor, fig.SessionFloor)
	}
}

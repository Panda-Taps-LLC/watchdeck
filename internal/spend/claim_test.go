package spend

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/ostest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// A session's state names the day's ledger only while that ledger holds
// every message of the day the state has counted (state.Day). These tests
// pin when the name is given up: after a fold that read rows and gave them
// to no ledger, to a ledger that could not be used, or to one the write
// failed on. In each case the next fold with a usable ledger counts the
// session again, and the day figure is the one a fold with no state gives.

// TestFoldWithoutDayGivesUpTheLedger: a fold without the day figure that
// reads rows gives them to no ledger, so the state stops naming one, and
// the next call that wants the day (a fold, or Today with a sweep) has
// them.
func TestFoldWithoutDayGivesUpTheLedger(t *testing.T) {
	u1, u2, u3 := use{in: 5, out: 1000}, use{in: 5, out: 20000}, use{in: 5, out: 300000}
	for _, next := range []string{"fold", "today"} {
		t.Run(next, func(t *testing.T) {
			e := newEnv(t)
			c := newClock()
			path := e.session("-p", "s-1")
			c.put(t, path, asst(noon, "msg_1", modelA, u1))
			if fig := e.fold(t, path); fig.Day != cost(t, modelA, u1) || fig.Floor != 0 {
				t.Fatalf("first fold: %+v", fig)
			}
			// a fold without the day figure that reads nothing new leaves
			// the state as it is: the ledger still has all of it
			before, err := os.ReadFile(e.stateFile(t, path))
			if err != nil {
				t.Fatal(err)
			}
			if fig := e.fold(t, path, noDay); fig.Day != 0 || fig.Date != "" || fig.Session != cost(t, modelA, u1) {
				t.Errorf("a fold without the day figure: %+v", fig)
			}
			if after, err := os.ReadFile(e.stateFile(t, path)); err != nil || !bytes.Equal(before, after) {
				t.Errorf("a fold without the day figure that read nothing rewrote the state (err %v)", err)
			}
			// one that reads rows, twice over
			c.put(t, path, asst(noon, "msg_2", modelA, u2))
			e.fold(t, path, noDay)
			c.put(t, path, asst(noon, "msg_3", modelA, u3))
			if fig := e.fold(t, path, noDay); fig.Day != 0 || fig.Floor != 0 {
				t.Errorf("a fold without the day figure after growth: %+v", fig)
			}
			want := e.cold(t, path)
			if sum := cost(t, modelA, u1) + cost(t, modelA, u2) + cost(t, modelA, u3); want.Day != sum {
				t.Fatalf("a fold with no state: day %d, want %d", want.Day, sum)
			}
			var got Figure
			n := countCold(func() {
				if next == "fold" {
					got = e.fold(t, path)
					return
				}
				var err error
				if got, err = Today(e.opts(withSweep)); err != nil {
					t.Fatal(err)
				}
			})
			if got.Day != want.Day || got.Floor != 0 {
				t.Errorf("the day after folds without it: %+v, want day %d", got, want.Day)
			}
			if n != 1 {
				t.Errorf("%d sessions counted from their start, want 1", n)
			}
			// and from then on the ledger has it: nothing is read again
			n = countCold(func() {
				if today, err := Today(e.opts(withSweep)); err != nil || today.Day != want.Day || today.Floor != 0 {
					t.Errorf("Today after that: %+v err %v", today, err)
				}
				if fig := e.fold(t, path); fig.Day != want.Day {
					t.Errorf("the fold after that: %+v", fig)
				}
			})
			if n != 0 {
				t.Errorf("%d more sessions counted from their start, want 0", n)
			}
		})
	}
}

// TestSweepCountsAgainAfterFoldsWithoutDay pins what Options.WantDay says
// about cost. A caller that folds a growing session without the day figure
// makes every sweep count that session again from its start; one that
// always asks for the day figure never does. The figures are the same
// either way.
func TestSweepCountsAgainAfterFoldsWithoutDay(t *testing.T) {
	const rounds = 5
	for _, tc := range []struct {
		name    string
		wantDay bool
		cold    int // sessions counted from their start, per round
	}{
		{"without the day figure", false, 1},
		{"with the day figure", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			c := newClock()
			path := e.session("-p", "s-1")
			c.put(t, path, asst(noon, "msg_0", modelA, use{in: 5, out: 100}))
			want := cost(t, modelA, use{in: 5, out: 100})
			if today, err := Today(e.opts(withSweep)); err != nil || today.Day != want {
				t.Fatalf("the first sweep: %+v err %v", today, err)
			}
			for i := 1; i <= rounds; i++ {
				u := use{in: 5, out: int64(1000 * i)}
				c.put(t, path, asst(noon, "msg_"+string(rune('0'+i)), modelA, u))
				want += cost(t, modelA, u)
				var today Figure
				n := countCold(func() {
					// the hook's call, then the dashboard's
					e.fold(t, path, func(o *Options) { o.WantDay = tc.wantDay })
					var err error
					if today, err = Today(e.opts(withSweep)); err != nil {
						t.Fatal(err)
					}
				})
				if today.Day != want || today.Floor != 0 {
					t.Errorf("round %d: Today %+v, want day %d", i, today, want)
				}
				if n != tc.cold {
					t.Errorf("round %d: %d sessions counted from their start, want %d", i, n, tc.cold)
				}
			}
		})
	}
}

// TestUnusableLedgerIsNotClaimed: while something else stands where the
// day's ledger was (a symlink, a FIFO), a fold gives its rows to nothing,
// says the day figure is incomplete, writes nothing through what stands
// there, and stops naming the ledger. When the ledger is back, the session
// is counted again and the day is whole.
func TestUnusableLedgerIsNotClaimed(t *testing.T) {
	u1, u2 := use{in: 5, out: 1000}, use{in: 5, out: 20000}
	for _, kind := range []string{"symlink", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			c := newClock()
			path := e.session("-p", "s-1")
			c.put(t, path, asst(noon, "msg_1", modelA, u1))
			if fig := e.fold(t, path); fig.Day != cost(t, modelA, u1) || fig.Floor != 0 {
				t.Fatalf("first fold: %+v", fig)
			}
			ledger := e.ledgerPath(noon)
			aside := filepath.Join(e.root, "aside.log")
			if err := os.Rename(ledger, aside); err != nil {
				t.Fatal(err)
			}
			was, err := os.ReadFile(aside)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "symlink":
				// to the ledger itself: followed, it would be a ledger of
				// this day and take the lines
				if err := os.Symlink(aside, ledger); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := ostest.Mkfifo(ledger); err != nil {
					t.Skipf("mkfifo: %v", err)
				}
			}
			c.put(t, path, asst(noon, "msg_2", modelA, u2))
			fig, err := foldWithin(t, e.opts(), path)
			if err != nil {
				t.Fatal(err)
			}
			if fig.Floor&DayIncomplete == 0 || fig.Session != cost(t, modelA, u1)+cost(t, modelA, u2) {
				t.Errorf("with a %s at the ledger's name: %+v, want the session whole and day_incomplete", kind, fig)
			}
			if now, err := os.ReadFile(aside); err != nil || !bytes.Equal(was, now) {
				t.Errorf("the ledger that was moved aside changed (err %v):\n%s", err, now)
			}
			if fi, err := os.Lstat(ledger); err != nil || fi.Mode().IsRegular() {
				t.Errorf("what stood at the ledger's name was replaced (err %v)", err)
			}
			// the ledger comes back, with the nonce the state named before
			if err := os.Remove(ledger); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(aside, ledger); err != nil {
				t.Fatal(err)
			}
			want := e.cold(t, path)
			var got Figure
			n := countCold(func() { got = e.fold(t, path) })
			if got.Day != want.Day || got.Day != cost(t, modelA, u1)+cost(t, modelA, u2) || got.Floor != 0 {
				t.Errorf("with the ledger back: %+v, want day %d", got, want.Day)
			}
			if n != 1 {
				t.Errorf("%d sessions counted from their start, want 1", n)
			}
		})
	}
}

// TestFailedAppendIsNotClaimed: when the write to the ledger fails, the
// fold says the day figure is incomplete and its state names no ledger, so
// the next fold gives the session's messages again.
func TestFailedAppendIsNotClaimed(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u1, u2 := use{in: 5, out: 1000}, use{in: 5, out: 20000}
	c.put(t, path, asst(noon, "msg_1", modelA, u1))
	if fig := e.fold(t, path); fig.Day != cost(t, modelA, u1) || fig.Floor != 0 {
		t.Fatalf("first fold: %+v", fig)
	}
	c.put(t, path, asst(noon, "msg_2", modelA, u2))

	// one fold whose ledger was read but cannot be written: the handle is
	// swapped for a read-only one
	sf, err := transcript.SessionFilesFor(e.projects, path)
	if err != nil {
		t.Fatal(err)
	}
	r := newRun(e.opts())
	r.dirOK = true
	r.day = r.openDay(true)
	if r.day.f == nil {
		t.Fatal("the ledger could not be opened")
	}
	claimed := r.day.ref()
	r.day.f.Close()
	if r.day.f, err = os.Open(e.ledgerPath(noon)); err != nil {
		t.Fatal(err)
	}
	st, floor, err := r.foldSession(&sf)
	r.day.close()
	if err != nil {
		t.Fatal(err)
	}
	if floor&DayIncomplete == 0 {
		t.Errorf("floor %q after a failed append, want day_incomplete", floor)
	}
	if st.Day == claimed || st.Day != (dayRef{}) {
		t.Errorf("the state names ledger %+v after a failed append", st.Day)
	}

	want := e.cold(t, path)
	var got Figure
	n := countCold(func() { got = e.fold(t, path) })
	if got.Day != want.Day || got.Day != cost(t, modelA, u1)+cost(t, modelA, u2) || got.Floor != 0 {
		t.Errorf("the next fold: %+v, want day %d", got, want.Day)
	}
	if n != 1 {
		t.Errorf("%d sessions counted from their start, want 1", n)
	}
}

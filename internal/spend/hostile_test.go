package spend

import (
	"errors"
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

// foldWithin runs Fold and fails the test if it blocks.
func foldWithin(t *testing.T, o Options, path string) (Figure, error) {
	t.Helper()
	type res struct {
		f   Figure
		err error
	}
	done := make(chan res, 1)
	go func() {
		f, err := Fold(o, path)
		done <- res{f, err}
	}()
	select {
	case r := <-done:
		return r.f, r.err
	case <-time.After(10 * time.Second):
		t.Fatalf("Fold(%q) blocked", path)
		return Figure{}, nil
	}
}

// TestFoldRefusesSymlinkFIFOAndOutsideProjects: a transcript path that is
// not a regular session file under the projects dir is refused with an
// error that says which, without blocking, and nothing is written for it:
// not even the spend dir.
func TestFoldRefusesSymlinkFIFOAndOutsideProjects(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	outside := filepath.Join(e.root, "outside")
	row := asst(noon, "msg_1", modelA, use{in: 5, out: 100})
	good := e.session("-p", "s-1")
	c.put(t, good, row)
	c.put(t, filepath.Join(outside, "s-2.jsonl"), row)
	c.put(t, filepath.Join(e.projects, "-p", "deep", "s-3.jsonl"), row)
	c.put(t, filepath.Join(e.projects, "top.jsonl"), row)
	c.put(t, filepath.Join(e.projects, "-p", "bad id.jsonl"), row)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Symlink(filepath.Join(outside, "s-2.jsonl"), e.session("-p", "s-4")))
	must(os.Symlink(outside, filepath.Join(e.projects, "-linked")))
	fifo := e.session("-p", "s-6")
	if err := ostest.Mkfifo(fifo); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	must(os.Mkdir(e.session("-p", "s-7"), 0o700))

	cases := []struct {
		name, path string
		want       error
		cause      Cause
	}{
		{"missing file", e.session("-p", "s-0"), ErrNoTranscript, NoTranscript},
		{"missing project dir", e.session("-nowhere", "s-1"), ErrNoTranscript, NoTranscript},
		{"outside the projects dir", filepath.Join(outside, "s-2.jsonl"), ErrOutside, Outside},
		{"symlink to outside", e.session("-p", "s-4"), ErrOutside, Outside},
		{"through a symlinked project dir", e.session("-linked", "s-2"), ErrOutside, Outside},
		{"below a project dir", filepath.Join(e.projects, "-p", "deep", "s-3.jsonl"), ErrOutside, Outside},
		{"directly in the projects dir", filepath.Join(e.projects, "top.jsonl"), ErrOutside, Outside},
		{"dot dot", filepath.Join(e.projects, "-p", "..", "..", "outside", "s-2.jsonl"), ErrOutside, Outside},
		{"another root", "/etc/passwd", ErrOutside, Outside},
		{"relative", "s-1.jsonl", ErrNoTranscript, NoTranscript},
		{"empty path", "", ErrOutside, Outside},
		{"id with a space", filepath.Join(e.projects, "-p", "bad id.jsonl"), ErrOutside, Outside},
		{"id with a NUL", e.session("-p", "s-1\x00"), ErrOutside, Outside},
		{"id with a newline", e.session("-p", "s-1\n"), ErrOutside, Outside},
		{"id of dots", e.session("-p", ".."), ErrOutside, Outside},
		{"long id", e.session("-p", strings.Repeat("a", 4096)), ErrOutside, Outside},
		{"long path", filepath.Join(e.projects, strings.Repeat("d/", 3000), "s-1.jsonl"), ErrNoTranscript, NoTranscript},
		{"not a transcript name", filepath.Join(e.projects, "-p", "s-1.txt"), ErrOutside, Outside},
		{"fifo", fifo, ErrUnreadable, Unreadable},
		{"directory", e.session("-p", "s-7"), ErrUnreadable, Unreadable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fig, err := foldWithin(t, e.opts(withSweep), tc.path)
			if !errors.Is(err, tc.want) {
				t.Errorf("error %v, want %v", err, tc.want)
			}
			if fig.Session != 0 || fig.Day != 0 || fig.Rows != nil || fig.Floor != tc.cause || CauseOf(err) != tc.cause {
				t.Errorf("figure %+v (cause of the error %q), want an empty one with floor %q", fig, CauseOf(err), tc.cause)
			}
			if err != nil && (strings.Contains(err.Error(), e.root) || strings.Contains(err.Error(), "s-")) {
				t.Errorf("the error names a path: %v", err)
			}
		})
	}
	if _, err := os.Lstat(e.state); !os.IsNotExist(err) {
		t.Errorf("a refused path left something in the state dir: %v", e.spendFiles(t))
	}
	if _, err := Fold(e.opts(func(o *Options) { o.ProjectsDir = "" }), good); !errors.Is(err, ErrOutside) {
		t.Errorf("no projects dir: %v", err)
	}
	if _, err := Fold(e.opts(func(o *Options) { o.ProjectsDir = outside }), good); !errors.Is(err, ErrOutside) {
		t.Errorf("another projects dir: %v", err)
	}

	// a second name for a session inside the projects dir is that session:
	// one state, keyed by the resolved file
	must(os.Symlink(good, e.session("-p", "s-5")))
	a, err := foldWithin(t, e.opts(), good)
	must(err)
	b, err := foldWithin(t, e.opts(), e.session("-p", "s-5"))
	must(err)
	if a.Session == 0 || a.Session != b.Session || a.Day != b.Day || e.states(t) != 1 {
		t.Errorf("two names for one session: %+v and %+v, %d states", a, b, e.states(t))
	}

	// subagent files: a symlink to outside and a FIFO are not read
	sub := filepath.Join(e.projects, "-p", "s-1", "subagents")
	must(os.MkdirAll(sub, 0o700))
	c.put(t, filepath.Join(outside, "agent-a1.jsonl"), asst(noon, "msg_out", modelA, use{in: 5, out: 999999}))
	must(os.Symlink(filepath.Join(outside, "agent-a1.jsonl"), filepath.Join(sub, "agent-a1.jsonl")))
	if err := ostest.Mkfifo(filepath.Join(sub, "agent-a2.jsonl")); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	must(os.Symlink(filepath.Join(outside), filepath.Join(sub, "model-calls")))
	c.put(t, filepath.Join(outside, "calls.jsonl.record"), call(noon, "1", modelA, "req_out", use{in: 5, out: 999999}))
	c.stamp(t, good)
	got, err := foldWithin(t, e.opts(), good)
	must(err)
	if got.Session != a.Session || got.Floor != 0 {
		t.Errorf("with planted subagent files: %+v, want the main file's %d", got, a.Session)
	}
}

// TestFoldSwappedFileIsNotFollowed: a file that is listed as a plain file
// and is a symlink or a FIFO by the time it is opened is not read (the
// open neither follows a link nor blocks).
func TestFoldSwappedFileIsNotFollowed(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	outside := filepath.Join(e.root, "outside.jsonl")
	c.put(t, outside, asst(noon, "msg_out", modelA, use{in: 5, out: 999999}))
	path := e.session("-p", "s-1")
	c.put(t, path, asst(noon, "msg_1", modelA, use{in: 5, out: 100}))
	for name, plant := range map[string]func(string) error{
		"symlink": func(p string) error { return os.Symlink(outside, p) },
		"fifo":    func(p string) error { return ostest.Mkfifo(p) },
	} {
		t.Run(name, func(t *testing.T) {
			planted := filepath.Join(e.root, "planted-"+name)
			if err := plant(planted); err != nil {
				t.Skipf("%s: %v", name, err)
			}
			done := make(chan error, 1)
			go func() {
				f, _, err := openRegular(planted)
				if err == nil {
					f.Close()
				}
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil {
					t.Errorf("a %s was opened as a transcript", name)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("opening a %s blocked", name)
			}
		})
	}
}

// TestFoldLongLineIsFloor: a line over 2 MiB is not read; the figure
// counts the rest and says it is a floor, the same read warm or cold.
func TestFoldLongLineIsFloor(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 5, out: 100}
	c.put(t, path, asst(noon, "msg_1", modelA, u))
	if fig := e.fold(t, path); fig.Floor != 0 {
		t.Fatalf("before: %+v", fig)
	}
	long := jsonLine(map[string]any{"type": "assistant", "timestamp": noon.Format(time.RFC3339), "pad": strings.Repeat("x", 2<<20),
		"message": map[string]any{"id": "msg_long", "model": modelA, "usage": use{in: 5, out: 5000}.block()}})
	c.put(t, path, long+asst(noon, "msg_2", modelA, u))
	warm := e.fold(t, path)
	cold := e.cold(t, path)
	want := 2 * cost(t, modelA, u)
	if warm.Floor != SkippedLine || cold.Floor != SkippedLine || warm.Rows[0].Messages != 2 || warm.Day != want || cold.Day != want || warm.Session != cold.Session {
		t.Errorf("warm %+v\ncold %+v\nwant two messages, day %d, floor %q", warm, cold, want, SkippedLine)
	}
	// the floor stays on later folds that read nothing of it
	c.put(t, path, asst(noon, "msg_3", modelA, u))
	if fig := e.fold(t, path); fig.Floor != SkippedLine || fig.Rows[0].Messages != 3 {
		t.Errorf("a later fold: %+v", fig)
	}
	// a line that names a usage block and is not JSON is a floor too; one
	// that does not name one is nobody's business
	e2 := newEnv(t)
	p2 := e2.session("-p", "s-1")
	c.put(t, p2, "{not json at all\n"+asst(noon, "msg_1", modelA, u))
	if fig := e2.fold(t, p2); fig.Floor != 0 || fig.Rows[0].Messages != 1 {
		t.Errorf("a broken line without usage: %+v", fig)
	}
	// nor are a person's rows, whatever they say or carry
	c.put(t, p2, prompt(noon, "hello")+prompt(noon, `how much "usage" so far?`)+
		jsonLine(map[string]any{"type": "user", "timestamp": noon.Format(time.RFC3339), "message": map[string]any{"id": "msg_u", "model": modelA, "usage": use{in: 5, out: 5000}.block()}}))
	if fig := e2.fold(t, p2); fig.Floor != 0 || fig.Rows[0].Messages != 1 || fig.Session != cost(t, modelA, u) {
		t.Errorf("rows of type user: %+v", fig)
	}
	c.put(t, p2, `{"type":"assistant","message":{"usage":{"input_tokens":5}`+"\n")
	if fig := e2.fold(t, p2); fig.Floor != SkippedLine || fig.Rows[0].Messages != 1 {
		t.Errorf("a broken line with usage: %+v", fig)
	}
	// a usage block that cannot be counted
	c.put(t, p2, jsonLine(map[string]any{"type": "assistant", "message": map[string]any{"id": "msg_x", "model": modelA, "usage": map[string]any{"input_tokens": -5}}}))
	if fig := e2.fold(t, p2); fig.Floor != SkippedLine|SkippedUsage || fig.Floor.String() != "skipped_line skipped_usage" {
		t.Errorf("a usage block out of range: %+v (%q)", fig, fig.Floor)
	}
}

// TestFoldDeadlineInsideAnOverLongLine (the review of 2026-12-14): the
// deadline is looked at while a line over the cap is drained, not only
// after it, so one huge line cannot hold a call past the hook's watchdog
// (a 48 GiB line took every call to the 3 s watchdog). The call returns
// with the deadline floor, and the next call goes on from the byte it
// reached inside the line, so the rows after it are counted in the end and
// the session's figure is the one an uncut read gives. (The first call is
// out of time before its sweep can list, and records the sweep as
// incomplete; no later call sweeps, so the day's figure stays a floor until
// a prompt's sweep with time left.)
func TestFoldDeadlineInsideAnOverLongLine(t *testing.T) {
	defer func(n int64) { deadlineEvery = n }(deadlineEvery)
	deadlineEvery = 64 << 10
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 5, out: 100}
	long := `{"type":"assistant","pad":"` + strings.Repeat("x", 7<<20) + `"}` + "\n"
	c.put(t, path, asst(noon, "msg_1", modelA, u)+long+asst(noon, "msg_2", modelA, u))
	whole := e.cold(t, path)
	if whole.Rows[0].Messages != 2 || whole.Floor != SkippedLine {
		t.Fatalf("the whole session: %+v", whole)
	}
	past := func(o *Options) { o.Deadline = time.Now().Add(-time.Hour) }
	calls := 0
	var fig Figure
	for {
		fig = e.fold(t, path, past)
		calls++
		if fig.SessionFloor&Deadline == 0 {
			break // the session's own read is done
		}
		if fig.Session > whole.Session || fig.Floor&Deadline == 0 {
			t.Fatalf("call %d: %+v (the whole is %+v)", calls, fig, whole)
		}
		if calls > 20 {
			t.Fatal("the read never finished")
		}
	}
	// Read through without a look at the clock, the line ends the first
	// call and the second reads the rest: two calls. Cut every 2 MiB or so
	// inside it, the line takes three calls of its own.
	if calls < 5 {
		t.Errorf("the read finished in %d calls; the deadline did not bite inside the line", calls)
	}
	if fig.Session != whole.Session || fig.Day != whole.Day || fig.SessionFloor != SkippedLine || fig.Floor != SkippedLine|DayIncomplete || !sameRows(fig.Rows, whole.Rows) {
		t.Errorf("after %d calls %+v, the whole is %+v", calls, fig, whole)
	}
	if got := e.sweptLines(t, noon); len(got) != 1 || !strings.HasSuffix(got[0], " incomplete") {
		t.Errorf("sweep lines %q, want the one incomplete sweep of the first call", got)
	}
	if fig := e.fold(t, path, withSweep); fig.Floor != SkippedLine || fig.Day != whole.Day || fig.Session != whole.Session {
		t.Errorf("a prompt's call with time left: %+v, the whole is %+v", fig, whole)
	}
}

// TestFoldDeadlineResumes: a deadline that passes during a long read ends
// it; what was read is kept, the figure is a floor, and the next calls go
// on from there until the figure is the whole one. The first call is out of
// time before its sweep can list and records the sweep as incomplete, so
// the day's figure is whole only after a prompt's sweep with time left.
func TestFoldDeadlineResumes(t *testing.T) {
	defer func(n int64) { deadlineEvery = n }(deadlineEvery)
	deadlineEvery = 4 << 10
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	a1 := e.agent("-p", "s-1", "a1")
	u := use{in: 5, out: 100}
	var main, sub strings.Builder
	for i := 0; i < 120; i++ {
		main.WriteString(asst(noon, fmt.Sprintf("msg_%d", i), modelA, u))
		sub.WriteString(asst(noon, fmt.Sprintf("msg_a%d", i), modelA, u))
	}
	c.put(t, path, main.String())
	c.put(t, a1, sub.String())
	whole := e.cold(t, path)
	if whole.Rows[0].Messages != 240 || whole.Floor != 0 {
		t.Fatalf("the whole session: %+v", whole)
	}
	past := func(o *Options) { o.Deadline = time.Now().Add(-time.Hour) }
	var last Figure
	calls := 0
	for {
		fig := e.fold(t, path, past)
		calls++
		if n := fig.Rows[0].Messages; n < last0(last) || (n == last0(last) && fig.SessionFloor&Deadline != 0) {
			t.Fatalf("call %d made no progress: %d messages after %d", calls, n, last0(last))
		}
		last = fig
		if fig.SessionFloor&Deadline == 0 {
			break
		}
		if fig.Day > whole.Day || fig.Session > whole.Session {
			t.Fatalf("call %d: a partial figure above the whole one: %+v", calls, fig)
		}
		if calls > 100 {
			t.Fatal("the read never finished")
		}
	}
	if calls < 4 {
		t.Errorf("the read finished in %d calls; the deadline did not bite", calls)
	}
	if last.Session != whole.Session || last.Day != whole.Day || !sameRows(last.Rows, whole.Rows) || last.SessionFloor != 0 || last.Floor != DayIncomplete {
		t.Errorf("after %d calls %+v, the whole is %+v", calls, last, whole)
	}
	if got := e.sweptLines(t, noon); len(got) != 1 || !strings.HasSuffix(got[0], " incomplete") {
		t.Errorf("sweep lines %q, want the one incomplete sweep of the first call", got)
	}
	if fig := e.fold(t, path, withSweep); fig.Floor != 0 || fig.Day != whole.Day || fig.Session != whole.Session {
		t.Errorf("a prompt's call with time left: %+v, the whole is %+v", fig, whole)
	}
	// a deadline that has not passed changes nothing
	if fig := e.cold(t, path, func(o *Options) { o.Deadline = time.Now().Add(time.Hour) }); fig.Floor != 0 || fig.Session != whole.Session {
		t.Errorf("with a deadline ahead: %+v", fig)
	}
	// the sweep stops at the deadline too, and says the day is incomplete:
	// the calls after the first do not sweep
	e2 := newEnv(t)
	for i := 0; i < 5; i++ {
		var b strings.Builder
		for j := 0; j < 120; j++ {
			b.WriteString(asst(noon, fmt.Sprintf("msg_%d_%d", i, j), modelA, u))
		}
		c.put(t, e2.session("-p", fmt.Sprintf("s-%d", i)), b.String())
	}
	s0 := e2.session("-p", "s-0")
	fig := e2.fold(t, s0, past)
	if fig.Floor&(Deadline|DayIncomplete) != Deadline|DayIncomplete {
		t.Fatalf("a sweep cut short: floor %q", fig.Floor)
	}
	for i := 0; i < 200 && fig.SessionFloor != 0; i++ {
		if fig = e2.fold(t, s0, past); fig.Floor != fig.SessionFloor|DayIncomplete {
			t.Fatalf("a call after a cut sweep: floor %q, its own %q", fig.Floor, fig.SessionFloor)
		}
	}
	if fig.SessionFloor != 0 {
		t.Fatalf("the session's own read never finished: %+v", fig)
	}
	// A deadline that passes inside another session's read cuts a prompt's
	// sweep there; the next prompt's sweep goes on from the byte it reached,
	// and reads the sessions the cut sweep did not reach from their start.
	const limit = 250 * time.Millisecond
	within := func(o *Options) { o.Deadline = time.Now().Add(limit) }
	onCold = func() { time.Sleep(limit + 50*time.Millisecond) }
	fig = e2.fold(t, s0, withSweep, within)
	onCold = nil
	if fig.Floor != Deadline|DayIncomplete || fig.SessionFloor != 0 {
		t.Errorf("a sweep cut inside a session's read: %+v", fig)
	}
	want := 5 * 120 * cost(t, modelA, u)
	if fig.Day <= 120*cost(t, modelA, u) || fig.Day >= 2*120*cost(t, modelA, u) {
		t.Errorf("a sweep cut inside its first session: day %d, want part of one session's on top of s-0's", fig.Day)
	}
	if n := countCold(func() {
		if fig = e2.fold(t, s0, withSweep, within); fig.Floor != 0 || fig.Day != want {
			t.Errorf("after the sweep finished: %+v, want day %d", fig, want)
		}
	}); n != 3 {
		t.Errorf("the next sweep read %d sessions from their start, want 3 (the cut one goes on)", n)
	}
}

// TestSweepDeadlineBetweenSessions (B4, the review of 2026-12-14): the
// sweep looks at the clock before each session, not only after every MiB
// read, so many small sessions, or many with no news, cannot hold a call
// past its deadline. What the sessions folded before the cut gave is kept:
// the next call reads only the others.
func TestSweepDeadlineBetweenSessions(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	mine := e.session("-p", "s-0")
	u := use{in: 5, out: 100}
	c.put(t, mine, asst(noon, "msg_s0", modelA, u))
	if fig := e.fold(t, mine); fig.Floor != 0 {
		t.Fatalf("the first fold: %+v", fig)
	}
	const n = 6
	for i := 1; i <= n; i++ {
		c.put(t, e.session("-q", fmt.Sprintf("s-%d", i)), asst(noon, fmt.Sprintf("msg_%d", i), modelA, u))
	}
	// The second session the sweep reads from its start takes the call past
	// its deadline; each read is far below the MiB after which a read looks
	// at the clock.
	const limit = 250 * time.Millisecond
	within := func(o *Options) { o.Deadline = time.Now().Add(limit) }
	cold := 0
	onCold = func() {
		if cold++; cold == 2 {
			time.Sleep(limit + 50*time.Millisecond)
		}
	}
	fig := e.fold(t, mine, withSweep, within)
	onCold = nil
	if cold != 2 || fig.Floor != Deadline|DayIncomplete || fig.SessionFloor != 0 || fig.Day != 3*cost(t, modelA, u) {
		t.Errorf("a sweep past its deadline: read %d sessions, %+v", cold, fig)
	}
	if got := e.sweptLines(t, noon); len(got) != 2 || !strings.HasSuffix(got[1], " incomplete") {
		t.Errorf("sweep lines %q, want the cut recorded as incomplete", got)
	}
	if got := countCold(func() {
		if fig := e.fold(t, mine, within); fig.Floor != DayIncomplete {
			t.Errorf("a tool call after the cut: %+v", fig)
		}
	}); got != 0 {
		t.Errorf("a tool call after the cut read %d sessions; it must not sweep", got)
	}
	// the next call goes on from there
	if got := countCold(func() {
		if fig := e.fold(t, mine, withSweep, within); fig.Floor != 0 || fig.Day != (n+1)*cost(t, modelA, u) {
			t.Errorf("the next sweep: %+v", fig)
		}
	}); got != n-2 {
		t.Errorf("the next sweep read %d sessions from their start, want the %d the cut one did not", got, n-2)
	}
	if got := e.sweptLines(t, noon); len(got) != 3 || strings.HasSuffix(got[2], " incomplete") {
		t.Errorf("sweep lines %q, want a whole sweep last", got)
	}
	// every session is up to date: a pass that reads nothing is cut too
	onListed = func() { time.Sleep(limit + 50*time.Millisecond) }
	defer func() { onListed = nil }()
	if fig := e.fold(t, mine, withSweep, within); fig.Floor != Deadline|DayIncomplete || fig.SessionFloor != 0 {
		t.Errorf("a pass with no news past its deadline: %+v", fig)
	}
	if got := e.sweptLines(t, noon); len(got) != 4 || !strings.HasSuffix(got[3], " incomplete") {
		t.Errorf("sweep lines %q, want the cut pass recorded as incomplete", got)
	}
}

// TestSweepDeadlineInListing (A4, the review of 2026-12-14): the sweep's
// listing looks at the clock before each project dir, so a projects dir of
// many sessions, none of today, cannot hold a call past its deadline. The
// figure carries Deadline and DayIncomplete, the session's own figure is
// whole, and the cut sweep is recorded as incomplete (one line, however
// many cuts follow), so a tool call after it does not sweep (R47).
func TestSweepDeadlineInListing(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	mine := e.session("-p", "s-0")
	u := use{in: 5, out: 100}
	c.put(t, mine, asst(noon, "msg_s0", modelA, u))
	old := noon.Add(-72 * time.Hour)
	for i := 0; i < 3; i++ {
		p := e.session(fmt.Sprintf("-old%d", i), fmt.Sprintf("o-%d", i))
		c.put(t, p, asst(old, fmt.Sprintf("msg_o%d", i), modelA, u))
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if fig := e.fold(t, mine); fig.Floor != 0 || fig.Day != cost(t, modelA, u) {
		t.Fatalf("the first fold: %+v", fig)
	}
	lines := e.sweptLines(t, noon)
	past := func(o *Options) { o.Deadline = time.Now().Add(-time.Hour) }
	if fig := e.fold(t, mine, withSweep, past); fig.Floor != Deadline|DayIncomplete || fig.SessionFloor != 0 || fig.Day != cost(t, modelA, u) {
		t.Errorf("a listing past its deadline: %+v", fig)
	}
	if fig, err := Today(e.opts(withSweep, past)); err != nil || fig.Floor != Deadline|DayIncomplete || fig.Day != cost(t, modelA, u) {
		t.Errorf("Today, a listing past its deadline: %+v err %v", fig, err)
	}
	cut := fmt.Sprintf("swept %d incomplete", noon.Unix())
	if got := e.sweptLines(t, noon); len(got) != len(lines)+1 || strings.Join(got[:len(lines)], "|") != strings.Join(lines, "|") || got[len(lines)] != cut {
		t.Errorf("sweep lines %q after cut sweeps, want %q and then %q", got, lines, cut)
	}
	if fig := e.fold(t, mine, past); fig.Floor != DayIncomplete || fig.Day != cost(t, modelA, u) {
		t.Errorf("a tool call after the cut, its deadline passed too: %+v (a sweep would have been cut and say deadline)", fig)
	}
	if fig := e.fold(t, mine, withSweep); fig.Floor != 0 {
		t.Errorf("a sweep with time left: %+v", fig)
	}
	if got := e.sweptLines(t, noon); len(got) != len(lines)+2 || strings.HasSuffix(got[len(got)-1], " incomplete") {
		t.Errorf("sweep lines %q, want a whole sweep last", got)
	}
}

// TestSweepCutListingMarksIncompleteOnce (R47, the fix wave of 2026-12-14):
// a projects dir whose listing alone takes longer than the deadline. The
// day's first tool call finds no sweep recorded and sweeps; its listing is
// cut, and the cut is recorded as "swept <t> incomplete". The tool calls
// after it do not sweep (the sweep is the prompt's work, R31), so only the
// first pays the deadline, and every figure says day_incomplete. A prompt's
// sweep with time left then reads every session, records "swept <t>", and
// the floor is gone. (A cut that recorded nothing made every later tool
// call sweep, and pay the whole deadline, for the rest of the day.)
func TestSweepCutListingMarksIncompleteOnce(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	mine := e.session("-p", "s-0")
	u := use{in: 5, out: 100}
	one := cost(t, modelA, u)
	c.put(t, mine, asst(noon, "msg_s0_1", modelA, u))
	const others = 8
	for i := 1; i <= others; i++ {
		c.put(t, e.session(fmt.Sprintf("-q%d", i), fmt.Sprintf("s-%d", i)), asst(noon, fmt.Sprintf("msg_%d", i), modelA, u))
	}
	// Each look the listing takes at the clock comes after a pause: the
	// nine project dirs take three times the deadline to list.
	const limit = 100 * time.Millisecond
	within := func(o *Options) { o.Deadline = time.Now().Add(limit) }
	asks := 0
	onListAsk = func() { asks++; time.Sleep(limit / 3) }
	defer func() { onListAsk = nil }()
	spent := Micro(0)
	for call := 1; call <= 8; call++ {
		if call > 1 {
			c.put(t, mine, asst(noon, fmt.Sprintf("msg_s0_%d", call), modelA, u)) // the model's next message
		}
		spent += one
		before := asks
		fig := e.fold(t, mine, within)
		want := DayIncomplete
		if call == 1 {
			want |= Deadline
		}
		if fig.Floor != want || fig.SessionFloor != 0 || fig.Day != spent {
			t.Errorf("tool call %d: %+v, want floor %q and day %d", call, fig, want, spent)
		}
		switch {
		case call == 1 && asks == before:
			t.Errorf("the first tool call did not sweep")
		case call > 1 && asks != before:
			t.Errorf("tool call %d swept (%d looks at the clock in a listing); after a cut only a prompt sweeps", call, asks-before)
		}
	}
	cut := fmt.Sprintf("swept %d incomplete", noon.Unix())
	if got := e.sweptLines(t, noon); len(got) != 1 || got[0] != cut {
		t.Errorf("sweep lines %q, want the one line %q", got, cut)
	}
	if fig, err := Today(e.opts()); err != nil || fig.Floor != DayIncomplete || fig.Day != spent {
		t.Errorf("Today without a sweep: %+v err %v", fig, err)
	}

	// a prompt's sweep with time left
	onListAsk = func() { asks++ }
	all := spent + others*one
	if fig := e.fold(t, mine, withSweep, func(o *Options) { o.Deadline = time.Now().Add(time.Minute) }); fig.Floor != 0 || fig.Day != all {
		t.Errorf("a prompt's sweep with time left: %+v, want day %d and no floor", fig, all)
	}
	whole := fmt.Sprintf("swept %d", noon.Unix())
	if got := e.sweptLines(t, noon); len(got) != 2 || got[0] != cut || got[1] != whole {
		t.Errorf("sweep lines %q, want %q then %q", got, cut, whole)
	}
	before := asks
	if fig := e.fold(t, mine, within); fig.Floor != 0 || fig.Day != all || asks != before {
		t.Errorf("a tool call after the whole sweep: %+v, %d looks at the clock in a listing", fig, asks-before)
	}
}

func last0(f Figure) int64 {
	if len(f.Rows) == 0 {
		return 0
	}
	return f.Rows[0].Messages
}

// TestLedgerTornLinesSkipped: lines of a ledger that are not whole lines
// of the format (torn, garbage, out of range) are skipped, a last line
// without its newline too, and the ledger goes on working.
func TestLedgerTornLinesSkipped(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 5, out: 1000}
	c.put(t, path, asst(noon, "msg_1", modelA, u))
	want := cost(t, modelA, u)
	if fig := e.fold(t, path); fig.Day != want {
		t.Fatalf("before: %+v", fig)
	}
	junk := strings.Join([]string{
		"0123456789abcde 5",                        // a short key
		"0123456789abcdef",                         // no amount
		"0123456789abcdef ",                        // an empty amount
		"0123456789abcdef -5",                      // a sign
		"0123456789abcdef 5.5",                     // not whole
		"0123456789abcdef 5 x",                     // a third field
		"0123456789abcdef 99999999999999999999",    // twenty digits
		"0123456789abcdef 9999999999999999999",     // nineteen: past an int64
		"0123456789abcdef 4611686018427387905",     // one over the largest amount
		"0123456789abcdef 9223372036854775807",     // over the largest amount
		"0123456789ABCDEF 777",                     // upper case
		"0123456789abcdeg 777",                     // not hex
		"0123456789abcdef\t777",                    // a tab
		"swept",                                    // no time
		"swept soon",                               // not a time
		"swept incomplete",                         // a mark with no time
		"swept 12 incomplete ",                     // a mark with a space after it
		"swept 12 incomplete x",                    // a word after the mark
		"swept 12 partly",                          // another word
		"v1 2026-12-13+0000 0123456789abcdef",      // a second header
		"\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00", // zeros
		strings.Repeat("9", 5000),                  // a long line
		"",
	}, "\n")
	f, err := os.OpenFile(e.ledgerPath(noon), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	// the junk, then a torn last line, as a write cut short leaves it: the
	// key of the next message and the first digit of its amount, no newline
	u2 := use{in: 5, out: 30000}
	torn := fmt.Sprintf("%016x %s", idHash("msg_2", modelA), fmt.Sprint(cost(t, modelA, u2))[:1])
	if _, err := f.WriteString(junk + "\n" + torn); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if fig := e.fold(t, path); fig.Day != want || fig.Floor != 0 {
		t.Errorf("with junk in the ledger: %+v, want day %d", fig, want)
	}
	if today, err := Today(e.opts()); err != nil || today.Day != want || today.Floor != 0 {
		t.Errorf("Today with junk in the ledger: %+v err %v", today, err)
	}
	// the next append starts on a new line, so the torn line costs only
	// itself: the new message is counted
	c.put(t, path, asst(noon, "msg_2", modelA, u2))
	want += cost(t, modelA, u2)
	if fig := e.fold(t, path); fig.Day != want {
		t.Errorf("after an append behind a torn line: day %d, want %d", fig.Day, want)
	}
	if fig := e.fold(t, path); fig.Day != want {
		t.Errorf("read back: day %d, want %d", fig.Day, want)
	}
	// a whole line for a message nobody folded is believed: the ledger is
	// the day's record
	f, err = os.OpenFile(e.ledgerPath(noon), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, "00000000000000aa 500\n00000000000000aa 200\n00000000000000bb 0 u\n")
	f.Close()
	fig := e.fold(t, path)
	if fig.Day != want+500 || fig.Floor != Unpriced {
		t.Errorf("with two whole lines added: %+v, want day %d and an unpriced floor", fig, want+500)
	}
}

// TestUnpricedModelIsFloorAndUnknownOnce: a model without a list price
// counts 0 and makes both figures floors, in the session that used it and,
// through the ledger, in every other session's day figure; and the mark a
// caller uses to say so once is won exactly once.
func TestUnpricedModelIsFloorAndUnknownOnce(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path, other := e.session("-p", "s-1"), e.session("-p", "s-2")
	u := use{in: 5, out: 1000}
	c.put(t, path, asst(noon, "msg_1", modelA, u)+asst(noon, "msg_2", unpriced, use{in: 50, out: 9000}))
	c.put(t, other, asst(noon, "msg_3", modelA, u))
	want := cost(t, modelA, u)
	fig := e.fold(t, path)
	if fig.Session != want || fig.Day != 2*want || fig.Floor != Unpriced || len(fig.Rows) != 2 {
		t.Errorf("the session with the model: %+v, want session %d day %d", fig, want, 2*want)
	}
	if v := Judge(fig, Caps{Session: want}); v.Event != EventStop {
		t.Errorf("a floor at the cap is not a stop: %+v", v)
	}
	if alone := e.fold(t, path, noDay); alone.Floor != Unpriced || alone.Session != want || alone.Day != 0 || alone.Date != "" {
		t.Errorf("the session with the model, no day figure: %+v", alone)
	}
	if cold := e.cold(t, path); cold.Floor != Unpriced || cold.Day != fig.Day || cold.Session != fig.Session {
		t.Errorf("cold: %+v", cold)
	}
	if fig := e.fold(t, other); fig.Session != want || fig.Day != 2*want || fig.Floor != Unpriced {
		t.Errorf("another session the same day: %+v", fig)
	}
	if fig := e.fold(t, other, noDay); fig.Floor != 0 {
		t.Errorf("another session, no day figure: floor %q", fig.Floor)
	}
	if _, unp := tally.Cost(fig.Rows); len(unp) != 1 || unp[0] != unpriced {
		t.Errorf("unpriced models %v", unp)
	}

	key := "unknown:" + filepath.Base(path)
	var wg sync.WaitGroup
	wins := make(chan bool, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			wins <- Mark(e.state, key)
		}()
	}
	wg.Wait()
	close(wins)
	n := 0
	for w := range wins {
		if w {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d of 32 callers won the mark, want 1", n)
	}
	if Mark(e.state, key) {
		t.Error("the mark was won a second time")
	}
	if !Mark(e.state, key+":day") {
		t.Error("another key was not won")
	}
}

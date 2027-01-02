package spend

import (
	"errors"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/ostest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

// TestJudge: a stop when the figure is at or over a cap, the session cap
// first; else a warning at or over the share of a cap, the session's
// first; else nothing.
func TestJudge(t *testing.T) {
	const usd = 1_000_000
	stop := func(scope string, spent, cap Micro) Verdict {
		return Verdict{Event: EventStop, Scope: scope, Spent: spent, Cap: cap}
	}
	warn := func(scope string, spent, cap Micro) Verdict {
		return Verdict{Event: EventWarn, Scope: scope, Spent: spent, Cap: cap}
	}
	cases := []struct {
		name string
		f    Figure
		c    Caps
		want Verdict
	}{
		{"no caps", Figure{Session: 9 * usd, Day: 9 * usd}, Caps{WarnPerMille: 800}, Verdict{}},
		{"under both", Figure{Session: 1 * usd, Day: 2 * usd}, Caps{Session: 5 * usd, Day: 20 * usd, WarnPerMille: 800}, Verdict{}},
		{"one micro under the session cap", Figure{Session: 5*usd - 1}, Caps{Session: 5 * usd}, Verdict{}},
		{"at the session cap", Figure{Session: 5 * usd}, Caps{Session: 5 * usd, WarnPerMille: 800}, stop(ScopeSession, 5*usd, 5*usd)},
		{"over the session cap", Figure{Session: 5*usd + 30_000}, Caps{Session: 5 * usd}, stop(ScopeSession, 5*usd+30_000, 5*usd)},
		{"at the day cap", Figure{Session: 1 * usd, Day: 20 * usd}, Caps{Session: 5 * usd, Day: 20 * usd, WarnPerMille: 800}, stop(ScopeDay, 20*usd, 20*usd)},
		{"over both: the session first", Figure{Session: 6 * usd, Day: 21 * usd}, Caps{Session: 5 * usd, Day: 20 * usd}, stop(ScopeSession, 6*usd, 5*usd)},
		{"day cap alone", Figure{Session: 99 * usd, Day: 20 * usd}, Caps{Day: 20 * usd}, stop(ScopeDay, 20*usd, 20*usd)},
		{"session cap alone, day figure huge", Figure{Session: 1 * usd, Day: 99 * usd}, Caps{Session: 5 * usd}, Verdict{}},
		{"a day stop beats a session warning", Figure{Session: 4*usd + 500_000, Day: 20 * usd}, Caps{Session: 5 * usd, Day: 20 * usd, WarnPerMille: 800}, stop(ScopeDay, 20*usd, 20*usd)},
		{"one micro under the warning", Figure{Session: 4*usd - 1}, Caps{Session: 5 * usd, WarnPerMille: 800}, Verdict{}},
		{"at the warning", Figure{Session: 4 * usd}, Caps{Session: 5 * usd, WarnPerMille: 800}, warn(ScopeSession, 4*usd, 5*usd)},
		{"day warning", Figure{Session: 1 * usd, Day: 16 * usd}, Caps{Session: 5 * usd, Day: 20 * usd, WarnPerMille: 800}, warn(ScopeDay, 16*usd, 20*usd)},
		{"both warnings: the session first", Figure{Session: 4 * usd, Day: 16 * usd}, Caps{Session: 5 * usd, Day: 20 * usd, WarnPerMille: 800}, warn(ScopeSession, 4*usd, 5*usd)},
		{"no warning share", Figure{Session: 5*usd - 1}, Caps{Session: 5 * usd}, Verdict{}},
		{"a share of 1000 is no warning", Figure{Session: 5*usd - 1}, Caps{Session: 5 * usd, WarnPerMille: 1000}, Verdict{}},
		{"a negative share is no warning", Figure{Session: 5*usd - 1}, Caps{Session: 5 * usd, WarnPerMille: -5}, Verdict{}},
		{"the share rounds up", Figure{Session: 1}, Caps{Session: 3, WarnPerMille: 500}, Verdict{}},
		{"the share rounded up is reached", Figure{Session: 2}, Caps{Session: 3, WarnPerMille: 500}, warn(ScopeSession, 2, 3)},
		{"a 1% warning on the smallest cap", Figure{Session: 1}, Caps{Session: 100, WarnPerMille: 10}, warn(ScopeSession, 1, 100)},
		{"zero spend never warns", Figure{}, Caps{Session: 100, Day: 100, WarnPerMille: 1}, Verdict{}},
		{"a negative cap is no cap", Figure{Session: 5}, Caps{Session: -1, Day: -1, WarnPerMille: 800}, Verdict{}},
		{"a floor is judged as it stands", Figure{Session: 5 * usd, Floor: Unpriced | Deadline}, Caps{Session: 5 * usd}, stop(ScopeSession, 5*usd, 5*usd)},
		{"the largest amounts", Figure{Session: tally.MaxMicro - 1, Day: tally.MaxMicro}, Caps{Session: tally.MaxMicro, Day: tally.MaxMicro, WarnPerMille: 999}, stop(ScopeDay, tally.MaxMicro, tally.MaxMicro)},
		{"a warning near the largest cap", Figure{Session: tally.MaxMicro - tally.MaxMicro/1000}, Caps{Session: tally.MaxMicro, WarnPerMille: 999}, warn(ScopeSession, tally.MaxMicro-tally.MaxMicro/1000, tally.MaxMicro)},
	}
	for _, c := range cases {
		if got := Judge(c.f, c.c); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestJudgeShareIsExact: the warning share is cap*perMille/1000 rounded
// up, for caps up to the largest int64, checked against big integers.
func TestJudgeShareIsExact(t *testing.T) {
	caps := []Micro{1, 2, 3, 7, 999, 1000, 1001, 100, 5_000_000, 100_000_000_000, tally.MaxMicro - 1, tally.MaxMicro, math.MaxInt64}
	for _, cap := range caps {
		for _, per := range []int{1, 2, 10, 333, 500, 800, 999} {
			want := new(big.Int).Mul(big.NewInt(cap), big.NewInt(int64(per)))
			rem := new(big.Int)
			want.DivMod(want, big.NewInt(1000), rem)
			if rem.Sign() != 0 {
				want.Add(want, big.NewInt(1))
			}
			if got := share(cap, per); !want.IsInt64() || got != want.Int64() {
				t.Errorf("share(%d, %d) = %d, want %s", cap, per, got, want)
			}
		}
	}
}

// TestNear: a figure is near its caps at or over the warning point of a
// cap in force (the session figure for the session cap, the day figure for
// the day cap), so at or over a cap too; without a warning share the point
// is the cap itself. Near agrees with Judge: whatever Judge warns or stops
// on is near.
func TestNear(t *testing.T) {
	const usd = 1_000_000
	cases := []struct {
		name string
		f    Figure
		c    Caps
		want bool
	}{
		{"no caps", Figure{Session: 9 * usd, Day: 9 * usd}, Caps{WarnPerMille: 800}, false},
		{"under both warning points", Figure{Session: 4*usd - 1, Day: 16*usd - 1}, Caps{Session: 5 * usd, Day: 20 * usd, WarnPerMille: 800}, false},
		{"at the session warning point", Figure{Session: 4 * usd}, Caps{Session: 5 * usd, Day: 20 * usd, WarnPerMille: 800}, true},
		{"at the day warning point", Figure{Session: 1, Day: 16 * usd}, Caps{Session: 5 * usd, Day: 20 * usd, WarnPerMille: 800}, true},
		{"over a cap", Figure{Session: 6 * usd}, Caps{Session: 5 * usd, WarnPerMille: 800}, true},
		{"the day figure is not held against the session cap", Figure{Session: 1, Day: 9 * usd}, Caps{Session: 5 * usd, WarnPerMille: 800}, false},
		{"the session figure is not held against the day cap", Figure{Session: 9 * usd, Day: 1}, Caps{Day: 5 * usd, WarnPerMille: 800}, false},
		{"no warning share: below the cap", Figure{Session: 5*usd - 1}, Caps{Session: 5 * usd}, false},
		{"no warning share: at the cap", Figure{Session: 5 * usd}, Caps{Session: 5 * usd}, true},
		{"zero spend is near no cap", Figure{}, Caps{Session: 100, Day: 100, WarnPerMille: 1}, false},
	}
	for _, c := range cases {
		if got := Near(c.f, c.c); got != c.want {
			t.Errorf("%s: Near %v, want %v", c.name, got, c.want)
		}
		if v := Judge(c.f, c.c); v.Event != "" && !Near(c.f, c.c) {
			t.Errorf("%s: Judge says %s, Near says no", c.name, v.Event)
		}
	}
}

// TestCauseWords: every cause has a word the activity record's floor
// field accepts, a set prints its words in a fixed order, and each of the
// package's errors has its cause.
func TestCauseWords(t *testing.T) {
	all := Unpriced | SkippedLine | SkippedUsage | Deadline | NoTranscript | Unreadable | DayIncomplete | Outside
	if all != 0xff {
		t.Fatalf("the causes do not fill a byte: %#x", uint8(all))
	}
	want := "unpriced skipped_line skipped_usage deadline no_transcript unreadable day_incomplete outside"
	if got := all.String(); got != want {
		t.Errorf("all causes: %q, want %q", got, want)
	}
	words := all.Words()
	if len(words) != 8 {
		t.Errorf("%d words, want 8 (the record takes at most eight)", len(words))
	}
	for _, w := range words {
		if w == "" || len(w) > 32 || strings.Trim(w, "abcdefghijklmnopqrstuvwxyz_") != "" {
			t.Errorf("word %q is not letters and underscores, at most 32 bytes", w)
		}
	}
	if Cause(0).String() != "" || Cause(0).Words() != nil {
		t.Errorf("no cause prints %q", Cause(0))
	}
	if got := (Deadline | Unpriced).String(); got != "unpriced deadline" {
		t.Errorf("two causes: %q", got)
	}
	for err, c := range map[error]Cause{ErrNoTranscript: NoTranscript, ErrOutside: Outside, ErrUnreadable: Unreadable, ErrState: DayIncomplete} {
		if CauseOf(err) != c {
			t.Errorf("CauseOf(%v) = %q, want %q", err, CauseOf(err), c)
		}
	}
	if CauseOf(nil) != 0 || CauseOf(errors.New("other")) != 0 {
		t.Error("an unknown error has a cause")
	}
}

// TestMark: a mark is won once per key and state dir, survives as an empty
// file of mode 0600 named by a hash (the key, which may hold a session id,
// is not in the name), and is not won where it cannot be kept.
func TestMark(t *testing.T) {
	e := newEnv(t)
	key := "warn:session:11111111-1111-4111-8111-111111111111"
	if !Mark(e.state, key) {
		t.Fatal("the first call did not win")
	}
	if again := Mark(e.state, key); again || Mark(e.state, key) {
		t.Error("a later call won")
	}
	if !Mark(e.state, key+"x") || !Mark(e.state, "") {
		t.Error("another key did not win")
	}
	files := e.spendFiles(t)
	if len(files) != 3 {
		t.Fatalf("files %v, want three marks", files)
	}
	for _, name := range files {
		if filepath.Dir(name) != "marks" || len(filepath.Base(name)) != 64 || strings.Contains(name, "1111") {
			t.Errorf("mark %q is not marks/<64 hex>", name)
		}
		st, err := os.Stat(filepath.Join(Dir(e.state), name))
		if err != nil || st.Size() != 0 || !ostest.ModeIs(st, 0o600) {
			t.Errorf("mark %q: %v %v", name, st, err)
		}
	}
	// a deleted mark is won again, once
	if err := os.RemoveAll(filepath.Join(Dir(e.state), "marks")); err != nil {
		t.Fatal(err)
	}
	if !Mark(e.state, key) || Mark(e.state, key) {
		t.Error("after the marks were deleted the key was not won exactly once")
	}
	// where the marks dir is a symlink nothing is won and nothing written
	other := newEnv(t)
	target := filepath.Join(other.root, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(Dir(other.state), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(Dir(other.state), "marks")); err != nil {
		t.Fatal(err)
	}
	if Mark(other.state, key) {
		t.Error("a mark was won through a symlinked marks dir")
	}
	if ents, _ := os.ReadDir(target); len(ents) != 0 {
		t.Errorf("a mark was written through a symlink: %v", ents)
	}
	// where the state dir cannot be made
	blocked := filepath.Join(other.root, "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if Mark(filepath.Join(blocked, "state"), key) {
		t.Error("a mark was won under a file")
	}
}

// TestPermissions: the spend dir and its marks dir are 0700 and every file
// in them 0600 whatever the umask, a looser dir is tightened, and a
// symlink where the spend dir goes is not written through: the session is
// still counted, from its start each time.
func TestPermissions(t *testing.T) {
	old := ostest.Umask(0)
	defer ostest.Umask(old)
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 5, out: 1000}
	c.put(t, path, asst(noon, "msg_1", modelA, u))
	c.put(t, e.agent("-p", "s-1", "a1"), asst(noon, "msg_2", modelA, u))
	// a spend dir someone made wide open
	if err := os.MkdirAll(Dir(e.state), 0o777); err != nil {
		t.Fatal(err)
	}
	fig := e.fold(t, path)
	if !Mark(e.state, "warn:session:s-1") {
		t.Fatal("no mark")
	}
	if _, err := Today(e.opts(withSweep)); err != nil {
		t.Fatal(err)
	}
	n := 0
	err := filepath.Walk(Dir(e.state), func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		want := os.FileMode(0o600)
		if info.IsDir() {
			want = 0o700
		} else {
			n++
		}
		if !ostest.ModeIs(info, want) || info.Mode()&os.ModeSymlink != 0 {
			t.Errorf("%s has mode %v, want %v", p, info.Mode(), want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("%d files under the spend dir, want a state, a ledger and a mark: %v", n, e.spendFiles(t))
	}

	// a symlink where the spend dir goes
	e2 := newEnv(t)
	target := filepath.Join(e2.root, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e2.state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, Dir(e2.state)); err != nil {
		t.Fatal(err)
	}
	p2 := e2.session("-p", "s-1")
	c.put(t, p2, asst(noon, "msg_1", modelA, u))
	c.put(t, e2.session("-p", "s-2"), asst(noon, "msg_2", modelA, u))
	for i := 0; i < 2; i++ {
		var got Figure
		if n := countCold(func() { got = e2.fold(t, p2) }); n != 1 {
			t.Errorf("fold %d: %d recounts, want 1 (no state can be kept)", i, n)
		}
		// the session figure is whole; the day figure is this session's
		// reading and says so
		if got.Session != cost(t, modelA, u) || got.Day != cost(t, modelA, u) || got.Floor != DayIncomplete {
			t.Errorf("fold %d through a symlinked spend dir: %+v", i, got)
		}
	}
	if Mark(e2.state, "k") {
		t.Error("a mark was won through a symlinked spend dir")
	}
	if _, err := Today(e2.opts(withSweep)); !errors.Is(err, ErrState) {
		t.Errorf("Today through a symlinked spend dir: %v, want ErrState", err)
	}
	if ents, _ := os.ReadDir(target); len(ents) != 0 {
		t.Errorf("written through a symlink: %v", ents)
	}
	_ = fig
}

// TestPrune: files of the package's own that nothing has written to for
// eight days are removed, newer ones and anything else are left, and what
// was removed is rebuilt from the transcripts.
func TestPrune(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 5, out: 1000}
	c.put(t, path, asst(noon, "msg_1", modelA, u))
	before := e.fold(t, path)
	if !Mark(e.state, "warn:session:s-1") {
		t.Fatal("no mark")
	}
	dir := Dir(e.state)
	// things that are not the package's
	keepers := []string{"notes.txt", "x.json", "day-notes", strings.Repeat("g", 64) + ".json", filepath.Join("marks", "readme")}
	for _, name := range keepers {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "day-dir.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".tmp-123"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(e.root, "outside.json")
	if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, strings.Repeat("a", 64)+".json")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	all := e.spendFiles(t)

	// seven days on, nothing is old enough
	if err := Prune(e.state, time.Now().Add(7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := e.spendFiles(t); len(got) != len(all) {
		t.Fatalf("after seven days: %v, was %v", got, all)
	}
	// nine days on, the package's files are gone and the rest stays
	if err := Prune(e.state, time.Now().Add(9*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	left := map[string]bool{}
	for _, name := range e.spendFiles(t) {
		left[name] = true
	}
	for _, name := range keepers {
		if !left[name] {
			t.Errorf("%s was removed; it is not the package's", name)
		}
		delete(left, name)
	}
	delete(left, filepath.Base(link)) // the link itself is left alone
	if len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("the target of a symlink was touched: %v", err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("a symlink was removed: %v", err)
	}
	// everything comes back
	after := e.fold(t, path)
	if after.Session != before.Session || after.Day != before.Day {
		t.Errorf("after a prune %+v, before %+v", after, before)
	}
	if !Mark(e.state, "warn:session:s-1") {
		t.Error("a pruned mark was not won again")
	}
	// no spend dir, and a state dir that is someone's file
	if err := Prune(filepath.Join(e.root, "nowhere"), time.Now()); err != nil {
		t.Errorf("no spend dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(e.root, "spend"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Prune(e.root, time.Now()); err == nil {
		t.Error("a spend dir that is a file was pruned without an error")
	}
}

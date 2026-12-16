package policy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/money"
)

// The budget writers (Plan 11): SetBudget, ClearBudget, AddBudgetExtra,
// PauseBudget, ResumeBudget. Each is one locked read, change and save of
// the user policy file.

func budgetPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "cfg", "overrides.yaml")
}

// dirNames lists dir without the lock file.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if e.Name() != ".overrides.yaml.lock" {
			out = append(out, e.Name())
		}
	}
	return out
}

func mustLoad(t *testing.T, path string) File {
	t.Helper()
	f, _, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSetBudget(t *testing.T) {
	path := budgetPath(t)

	// nothing to set, and a budget with no cap, are refused before any write
	if _, err := SetBudget(path, BudgetPatch{}); err == nil {
		t.Fatal("empty patch accepted")
	}
	if _, err := SetBudget(path, BudgetPatch{Warn: ptr(50)}); !errors.Is(err, ErrBudgetNoCap) {
		t.Fatalf("warn alone on no budget: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a refused set wrote the file")
	}

	// the first set creates the file, 0600, with no backup
	w, err := SetBudget(path, BudgetPatch{Session: ptr(int64(5_000_000))})
	if err != nil || !w.Changed || w.Backup != "" || w.Budget == nil || *w.Budget != (manifest.Budget{SessionMicro: 5_000_000}) {
		t.Fatalf("first set: %+v %v", w, err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v %v", fi, err)
	}
	if got := Render(mustLoad(t, path)); !strings.HasSuffix(got, "version: 2\nbudget:\n  session: 5.00\n") {
		t.Fatalf("file:\n%s", got)
	}

	// a flag not given keeps its value; each change backs the file up first
	w, err = SetBudget(path, BudgetPatch{Day: ptr(int64(20_000_000))})
	if err != nil || !w.Changed || w.Backup == "" || *w.Budget != (manifest.Budget{SessionMicro: 5_000_000, DayMicro: 20_000_000}) {
		t.Fatalf("add day: %+v %v", w, err)
	}
	if b, err := os.ReadFile(w.Backup); err != nil || !strings.Contains(string(b), "session: 5.00") || strings.Contains(string(b), "day:") {
		t.Fatalf("backup: %s %v", b, err)
	}
	if bi, err := os.Stat(w.Backup); err != nil || bi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode: %v %v", bi, err)
	}
	w, err = SetBudget(path, BudgetPatch{Warn: ptr(70)})
	if err != nil || !w.Changed || *w.Budget != (manifest.Budget{SessionMicro: 5_000_000, DayMicro: 20_000_000, WarnPercent: 70}) {
		t.Fatalf("warn: %+v %v", w, err)
	}

	// the same values again change nothing: no write, no backup
	before, _ := os.ReadFile(path)
	names := dirNames(t, filepath.Dir(path))
	w, err = SetBudget(path, BudgetPatch{Session: ptr(int64(5_000_000)), Day: ptr(int64(20_000_000)), Warn: ptr(70)})
	if err != nil || w.Changed || w.Backup != "" || w.Budget == nil || w.Budget.WarnPercent != 70 {
		t.Fatalf("same again: %+v %v", w, err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) || !reflect.DeepEqual(dirNames(t, filepath.Dir(path)), names) {
		t.Fatal("a no-change set wrote something")
	}

	// 0 removes one cap, or puts the warning back at its default
	w, err = SetBudget(path, BudgetPatch{Session: ptr(int64(0)), Warn: ptr(0)})
	if err != nil || !w.Changed || *w.Budget != (manifest.Budget{DayMicro: 20_000_000}) {
		t.Fatalf("remove session: %+v %v", w, err)
	}
	// removing the last cap is not a budget: refused, the file is untouched
	before, _ = os.ReadFile(path)
	if _, err := SetBudget(path, BudgetPatch{Day: ptr(int64(0))}); !errors.Is(err, ErrBudgetNoCap) {
		t.Fatalf("remove last cap: %v", err)
	}
	// amounts the file cannot spell, and a warning out of range
	for name, p := range map[string]BudgetPatch{
		"negative": {Session: ptr(int64(-5_000_000))},
		"fine":     {Session: ptr(int64(5_000_050))},
		"tiny":     {Day: ptr(int64(99))},
		"over":     {Day: ptr(int64(100_000_000_100))},
		"warn 100": {Warn: ptr(100)},
		"warn -1":  {Warn: ptr(-1)},
	} {
		if w, err := SetBudget(path, p); err == nil || w.Changed {
			t.Errorf("%s: %+v %v", name, w, err)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("a refused set changed the file")
	}
	// no temp file is left beside the policy file
	for _, n := range dirNames(t, filepath.Dir(path)) {
		if strings.HasSuffix(n, ".tmp") {
			t.Fatalf("temp file left: %s", n)
		}
	}
}

// TestSetBudgetKeepsTheRestOfTheFile: the writers change the budget and
// nothing else, convert a version 1 file with the conversion backup, and
// refuse to touch a file that does not parse.
func TestSetBudgetKeepsTheRestOfTheFile(t *testing.T) {
	path := budgetPath(t)
	now := time.Now().UTC().Truncate(time.Second)
	writeFile(t, path, "version: 2\nmode: shadow\npacks: {exfil: {action: ask}}\nrules:\n  - {id: no-prod-db, tool: Bash, match: {regex: 'psql .*prod'}, action: deny}\n"+
		"subjects:\n  - {kind: skill, name: canary, grant: {write: [\"/tmp/out\"]}}\n"+
		"temporary:\n  - {id: t-00000001, kind: rule, rule: \"user/no-prod-db\", until: \""+now.Add(time.Hour).Format(time.RFC3339)+"\", added: \""+now.Format(time.RFC3339)+"\"}\n")
	if _, err := SetBudget(path, BudgetPatch{Session: ptr(int64(5_000_000))}); err != nil {
		t.Fatal(err)
	}
	if _, err := AddBudgetExtra(path, "s1", 1_000_000); err != nil {
		t.Fatal(err)
	}
	if _, err := PauseBudget(path, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := ClearBudget(path); err != nil {
		t.Fatal(err)
	}
	f := mustLoad(t, path)
	if f.Mode != manifest.ModeShadow || len(f.Rules) != 1 || len(f.Subjects) != 1 || len(f.Packs) != 1 || f.Budget != nil ||
		len(f.Temporary) != 1 || f.Temporary[0].ID != "t-00000001" {
		t.Fatalf("after the writers: %+v", f)
	}

	// version 1 becomes version 2 with the conversion backup
	v1 := budgetPath(t)
	writeFile(t, v1, "version: 1\nskills:\n  pdf:\n    network: all\n")
	w, err := SetBudget(v1, BudgetPatch{Day: ptr(int64(1_000_000))})
	if err != nil || !strings.Contains(filepath.Base(w.Backup), ".bak-v1-") {
		t.Fatalf("v1: %+v %v", w, err)
	}
	if f := mustLoad(t, v1); f.Version != 2 || f.Budget == nil || len(f.Subjects) != 1 {
		t.Fatalf("v1 converted: %+v", f)
	}

	// a file that does not parse is never rewritten
	bad := budgetPath(t)
	writeFile(t, bad, "version: 2\nbudget: {session: 1e3}\n")
	for name, fn := range map[string]func() (BudgetWrite, error){
		"set":    func() (BudgetWrite, error) { return SetBudget(bad, BudgetPatch{Session: ptr(int64(5_000_000))}) },
		"clear":  func() (BudgetWrite, error) { return ClearBudget(bad) },
		"extra":  func() (BudgetWrite, error) { return AddBudgetExtra(bad, "s1", 1_000_000) },
		"pause":  func() (BudgetWrite, error) { return PauseBudget(bad, time.Hour) },
		"resume": func() (BudgetWrite, error) { return ResumeBudget(bad) },
	} {
		w, err := fn()
		if err == nil || w.Changed || strings.Contains(err.Error(), "1e3") {
			t.Errorf("%s on a broken file: %+v %v", name, w, err)
		}
	}
	if b, _ := os.ReadFile(bad); string(b) != "version: 2\nbudget: {session: 1e3}\n" {
		t.Fatalf("broken file rewritten:\n%s", b)
	}
	if n := dirNames(t, filepath.Dir(bad)); len(n) != 1 {
		t.Fatalf("files beside the broken file: %v", n)
	}
}

// TestAddBudgetExtra (R4): an extra is bound to one valid session id, ends
// eight hours after it was added, and several for one session add up, even
// two written within one second.
func TestAddBudgetExtra(t *testing.T) {
	path := budgetPath(t)
	if _, err := AddBudgetExtra(path, "s1", 1_000_000); !errors.Is(err, ErrNoBudget) {
		t.Fatalf("no budget: %v", err)
	}
	if _, err := SetBudget(path, BudgetPatch{Session: ptr(int64(5_000_000)), Day: ptr(int64(20_000_000))}); err != nil {
		t.Fatal(err)
	}
	// One fixed instant, so every extra below is written "within one
	// second". Save prunes by the wall clock, so the instant is ahead of it.
	fixed := time.Now().Add(24 * time.Hour).UTC()
	budgetNow = func() time.Time { return fixed }
	defer func() { budgetNow = time.Now }()
	at := fixed.Truncate(time.Second)

	before, _ := os.ReadFile(path)
	for _, id := range []string{"", "-rf", "../x", "a/b", "s 1", "s1\n", "$(id)", "*", strings.Repeat("a", 129), "sé"} {
		if w, err := AddBudgetExtra(path, id, 1_000_000); !errors.Is(err, ErrBudgetSession) || w.Changed {
			t.Errorf("session %q: %+v %v", id, w, err)
		}
	}
	for _, micro := range []int64{0, -1_000_000, 50, 1_000_001, 100_000_000_100} {
		if w, err := AddBudgetExtra(path, "s1", micro); !errors.Is(err, ErrBudgetAmount) || w.Changed {
			t.Errorf("amount %d: %+v %v", micro, w, err)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("a refused extra changed the file")
	}

	w1, err := AddBudgetExtra(path, "s1", 1_000_000)
	if err != nil || !w1.Changed || w1.Backup == "" || len(w1.Added) != 1 {
		t.Fatalf("first extra: %+v %v", w1, err)
	}
	e1 := w1.Added[0]
	if e1.Kind != manifest.TempBudgetExtra || e1.Session != "s1" || e1.ExtraMicro != 1_000_000 || !e1.Added.Equal(at) ||
		!e1.Until.Equal(at.Add(8*time.Hour)) || !manifest.ValidTemporaryID(e1.ID) {
		t.Fatalf("entry %+v", e1)
	}
	// the same amount for the same session in the same second is a second
	// extra, not "no change"
	w2, err := AddBudgetExtra(path, "s1", 1_000_000)
	if err != nil || !w2.Changed || len(w2.Added) != 1 || w2.Added[0].ID == e1.ID {
		t.Fatalf("second extra: %+v %v", w2, err)
	}
	w3, err := AddBudgetExtra(path, "s1", 2_500_000)
	if err != nil || w3.Added[0].ID == e1.ID || w3.Added[0].ID == w2.Added[0].ID {
		t.Fatalf("third extra: %+v %v", w3, err)
	}
	if _, err := AddBudgetExtra(path, "s2", 100); err != nil {
		t.Fatal(err)
	}
	f := mustLoad(t, path)
	if len(f.Temporary) != 4 {
		t.Fatalf("temporaries %+v", f.Temporary)
	}
	view := func(now time.Time, session string) BudgetView {
		p, _ := NewAt(now, Layer{File: f, Exists: true}, Layer{})
		v, ok := p.Budget(session)
		if !ok {
			t.Fatal("no budget")
		}
		return v
	}
	if v := view(at, "s1"); v.SessionMicro != 9_500_000 || v.DayMicro != 24_500_000 || len(v.Temporary) != 3 {
		t.Fatalf("s1: %+v", v)
	}
	if v := view(at, "s2"); v.SessionMicro != 5_000_100 || v.DayMicro != 20_000_100 {
		t.Fatalf("s2: %+v", v)
	}
	if v := view(at, "s3"); v.SessionMicro != 5_000_000 || v.Temporary != nil {
		t.Fatalf("s3: %+v", v)
	}
	// the eight-hour backstop: in force one second before, gone at it
	if v := view(at.Add(8*time.Hour-time.Second), "s1"); v.SessionMicro != 9_500_000 {
		t.Fatalf("before the backstop: %+v", v)
	}
	if v := view(at.Add(8*time.Hour), "s1"); v.SessionMicro != 5_000_000 || v.DayMicro != 20_000_000 || v.Temporary != nil {
		t.Fatalf("at the backstop: %+v", v)
	}
}

// TestPauseAndResumeBudget (R4): a pause is for every session, lasts at
// most eight hours, and a second pause replaces the first.
func TestPauseAndResumeBudget(t *testing.T) {
	path := budgetPath(t)
	if _, err := PauseBudget(path, time.Hour); !errors.Is(err, ErrNoBudget) {
		t.Fatalf("no budget: %v", err)
	}
	if w, err := ResumeBudget(path); err != nil || w.Changed {
		t.Fatalf("resume with no file: %+v %v", w, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a refused pause wrote the file")
	}
	if _, err := SetBudget(path, BudgetPatch{Session: ptr(int64(5_000_000))}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []time.Duration{0, -time.Hour, 30 * time.Second, 8*time.Hour + time.Second, 24 * time.Hour} {
		if w, err := PauseBudget(path, d); !errors.Is(err, ErrBudgetPauseFor) || w.Changed {
			t.Errorf("pause for %v: %+v %v", d, w, err)
		}
	}
	w1, err := PauseBudget(path, time.Hour)
	if err != nil || !w1.Changed || len(w1.Added) != 1 || len(w1.Ended) != 0 {
		t.Fatalf("pause: %+v %v", w1, err)
	}
	p1 := w1.Added[0]
	if p1.Kind != manifest.TempBudgetPause || p1.Session != "" || p1.ExtraMicro != 0 || p1.Until.Sub(p1.Added) != time.Hour {
		t.Fatalf("entry %+v", p1)
	}
	l, _, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := l.Budget("anything"); !ok || !v.Paused || !reflect.DeepEqual(v.Temporary, []string{p1.ID}) {
		t.Fatalf("view: %+v %v", v, ok)
	}
	// a second pause replaces the first
	w2, err := PauseBudget(path, 8*time.Hour)
	if err != nil || !w2.Changed || len(w2.Added) != 1 || len(w2.Ended) != 1 || w2.Ended[0].ID != p1.ID {
		t.Fatalf("second pause: %+v %v", w2, err)
	}
	f := mustLoad(t, path)
	if len(f.Temporary) != 1 || f.Temporary[0].Until.Sub(f.Temporary[0].Added) != 8*time.Hour {
		t.Fatalf("after the second pause: %+v", f.Temporary)
	}
	// an extra is untouched by pausing and resuming
	if _, err := AddBudgetExtra(path, "s1", 1_000_000); err != nil {
		t.Fatal(err)
	}
	w3, err := ResumeBudget(path)
	if err != nil || !w3.Changed || len(w3.Ended) != 1 || w3.Ended[0].Kind != manifest.TempBudgetPause {
		t.Fatalf("resume: %+v %v", w3, err)
	}
	f = mustLoad(t, path)
	if len(f.Temporary) != 1 || f.Temporary[0].Kind != manifest.TempBudgetExtra || f.Budget == nil {
		t.Fatalf("after resume: %+v", f)
	}
	if w, err := ResumeBudget(path); err != nil || w.Changed || w.Backup != "" {
		t.Fatalf("resume again: %+v %v", w, err)
	}
}

// A pause that replaces another within one second has an id of its own:
// whoever kept the first pause's id (the inbox's undo of "pause for an
// hour") then ends that pause and never the later one.
func TestPauseBudgetReplacedWithinOneSecondHasItsOwnID(t *testing.T) {
	path := budgetPath(t)
	if _, err := SetBudget(path, BudgetPatch{Session: ptr(int64(5_000_000))}); err != nil {
		t.Fatal(err)
	}
	// One fixed instant; Save prunes by the wall clock, so it is ahead of it.
	fixed := time.Now().Add(time.Hour).UTC()
	budgetNow = func() time.Time { return fixed }
	defer func() { budgetNow = time.Now }()
	w1, err := PauseBudget(path, time.Hour)
	if err != nil || len(w1.Added) != 1 {
		t.Fatalf("pause: %+v %v", w1, err)
	}
	w2, err := PauseBudget(path, 8*time.Hour)
	if err != nil || len(w2.Added) != 1 || len(w2.Ended) != 1 || w2.Ended[0].ID != w1.Added[0].ID {
		t.Fatalf("second pause: %+v %v", w2, err)
	}
	if w2.Added[0].ID == w1.Added[0].ID || !manifest.ValidTemporaryID(w2.Added[0].ID) {
		t.Fatalf("the second pause took the id of the one it replaced: %s", w2.Added[0].ID)
	}
	// ending the first pause's id leaves the second pause in force
	_, _, err = Update(path, func(f *File) (bool, error) { return Apply(f, Edit{EndTemporary: w1.Added[0].ID}) })
	if err != nil {
		t.Fatal(err)
	}
	f := mustLoad(t, path)
	if len(f.Temporary) != 1 || f.Temporary[0].ID != w2.Added[0].ID || f.Temporary[0].Until.Sub(f.Temporary[0].Added) != 8*time.Hour {
		t.Fatalf("after ending the first pause's id: %+v", f.Temporary)
	}
	// a third in the same second does not take the second's id either
	w3, err := PauseBudget(path, time.Hour)
	if err != nil || len(w3.Added) != 1 || w3.Added[0].ID == w2.Added[0].ID {
		t.Fatalf("third pause: %+v %v", w3, err)
	}
	if f := mustLoad(t, path); len(f.Temporary) != 1 {
		t.Fatalf("a pause was doubled: %+v", f.Temporary)
	}
}

func TestClearBudget(t *testing.T) {
	path := budgetPath(t)
	if w, err := ClearBudget(path); err != nil || w.Changed {
		t.Fatalf("clear with no file: %+v %v", w, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("clearing nothing wrote the file")
	}
	if _, err := SetBudget(path, BudgetPatch{Session: ptr(int64(5_000_000))}); err != nil {
		t.Fatal(err)
	}
	if _, err := AddBudgetExtra(path, "s1", 1_000_000); err != nil {
		t.Fatal(err)
	}
	if _, err := PauseBudget(path, time.Hour); err != nil {
		t.Fatal(err)
	}
	w, err := ClearBudget(path)
	if err != nil || !w.Changed || w.Backup == "" || w.Budget != nil || len(w.Ended) != 2 {
		t.Fatalf("clear: %+v %v", w, err)
	}
	f := mustLoad(t, path)
	if f.Budget != nil || len(f.Temporary) != 0 {
		t.Fatalf("after clear: %+v", f)
	}
	if p, _, _ := Load(path, ""); p == nil {
		t.Fatal("no policy")
	} else if _, ok := p.Budget("s1"); ok {
		t.Fatal("a budget after clear")
	}
	if w, err := ClearBudget(path); err != nil || w.Changed {
		t.Fatalf("clear again: %+v %v", w, err)
	}
	// a new budget starts clean: the old extra is not back
	if _, err := SetBudget(path, BudgetPatch{Session: ptr(int64(5_000_000))}); err != nil {
		t.Fatal(err)
	}
	if p, _, _ := Load(path, ""); p == nil {
		t.Fatal("no policy")
	} else if v, _ := p.Budget("s1"); v.SessionMicro != 5_000_000 || v.Paused {
		t.Fatalf("new budget: %+v", v)
	}
}

// TestBudgetWritersDoNotLoseUpdates: extras written at once by several
// writers (the dashboard and the CLI, two Home actions) all land: the lock
// makes read, change and save one step.
func TestBudgetWritersDoNotLoseUpdates(t *testing.T) {
	path := budgetPath(t)
	if _, err := SetBudget(path, BudgetPatch{Session: ptr(int64(5_000_000))}); err != nil {
		t.Fatal(err)
	}
	old := lockDeadline
	lockDeadline = time.Minute
	defer func() { lockDeadline = old }()
	const n = 12
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := AddBudgetExtra(path, "s1", 1_000_000)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	f := mustLoad(t, path)
	seen := map[string]bool{}
	for _, tmp := range f.Temporary {
		seen[tmp.ID] = true
	}
	if len(f.Temporary) != n || len(seen) != n {
		t.Fatalf("%d extras with %d ids, want %d", len(f.Temporary), len(seen), n)
	}
	p, _ := New(Layer{File: f, Exists: true}, Layer{})
	if v, _ := p.Budget("s1"); v.SessionMicro != 5_000_000+n*1_000_000 {
		t.Fatalf("view %+v", v)
	}
}

// TestBudgetWriterLock: a writer that cannot get the lock in time gives up
// with ErrPolicyBusy and writes nothing; the lock file is 0600 beside the
// policy file and a symlink planted there is refused.
func TestBudgetWriterLock(t *testing.T) {
	path := budgetPath(t)
	if _, err := SetBudget(path, BudgetPatch{Session: ptr(int64(5_000_000))}); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(filepath.Dir(path), ".overrides.yaml.lock")
	if got := LockPath(path); got != lockPath {
		t.Fatalf("LockPath %q", got)
	}
	if !lockWorks {
		t.Skip("no cross-process lock on this platform")
	}
	fi, err := os.Lstat(lockPath)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Fatalf("lock file: %v %v", fi, err)
	}
	old := lockDeadline
	lockDeadline = 150 * time.Millisecond
	defer func() { lockDeadline = old }()
	held, err := takeFileLock(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	for name, fn := range map[string]func() (BudgetWrite, error){
		"set":    func() (BudgetWrite, error) { return SetBudget(path, BudgetPatch{Day: ptr(int64(5_000_000))}) },
		"clear":  func() (BudgetWrite, error) { return ClearBudget(path) },
		"extra":  func() (BudgetWrite, error) { return AddBudgetExtra(path, "s1", 1_000_000) },
		"pause":  func() (BudgetWrite, error) { return PauseBudget(path, time.Hour) },
		"resume": func() (BudgetWrite, error) { return ResumeBudget(path) },
	} {
		if w, err := fn(); !errors.Is(err, ErrPolicyBusy) || w.Changed {
			t.Errorf("%s under a held lock: %+v %v", name, w, err)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("a writer without the lock changed the file")
	}
	held.release()
	held.release() // safe twice
	if _, err := SetBudget(path, BudgetPatch{Day: ptr(int64(5_000_000))}); err != nil {
		t.Fatalf("after release: %v", err)
	}

	// a symlink at the lock path is not followed
	other := budgetPath(t)
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Symlink(target, LockPath(other)); err != nil {
		t.Fatal(err)
	}
	if w, err := SetBudget(other, BudgetPatch{Session: ptr(int64(5_000_000))}); err == nil || w.Changed {
		t.Fatalf("symlinked lock: %+v %v", w, err)
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("the symlink was followed")
	}
	if _, err := os.Stat(other); err == nil {
		t.Fatal("the policy file was written without the lock")
	}
}

// TestUpdateIsLoadApplySave: Update is the one locked step the budget
// writers share; fn's error or "no change" writes nothing.
func TestUpdateIsLoadApplySave(t *testing.T) {
	path := budgetPath(t)
	boom := errors.New("boom")
	if _, ch, err := Update(path, func(f *File) (bool, error) { return true, boom }); err != boom || ch {
		t.Fatalf("fn error: %v %v", ch, err)
	}
	if _, ch, err := Update(path, func(f *File) (bool, error) { return false, nil }); err != nil || ch {
		t.Fatalf("no change: %v %v", ch, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("wrote without a change")
	}
	backup, ch, err := Update(path, func(f *File) (bool, error) { return Apply(f, Edit{SetMode: manifest.ModeShadow}) })
	if err != nil || !ch || backup != "" {
		t.Fatalf("first write: %q %v %v", backup, ch, err)
	}
	backup, ch, err = Update(path, func(f *File) (bool, error) {
		if f.Mode != manifest.ModeShadow {
			t.Error("Update did not load the file")
		}
		return Apply(f, Edit{SetMode: manifest.ModeEnforce})
	})
	if err != nil || !ch || backup == "" {
		t.Fatalf("second write: %q %v %v", backup, ch, err)
	}
	// an invalid result is refused by Save and nothing is replaced
	before, _ := os.ReadFile(path)
	if _, ch, err := Update(path, func(f *File) (bool, error) {
		f.Budget = &manifest.Budget{SessionMicro: 49}
		return true, nil
	}); err == nil || ch {
		t.Fatalf("invalid result: %v %v", ch, err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("an invalid result was written")
	}
}

// TestDayExtraDefault (R15, the integrator's ruling on the T2 review): the
// amount Home offers for a day-scope item is a tenth of the day cap,
// rounded UP to a whole cent, and at least 1.00. It is always an amount
// AddBudgetExtra accepts: a day cap with four decimals has a tenth off the
// file's 0.0001 grid (12.3456 gives 1.23456), and the rounding puts it
// back on.
func TestDayExtraDefault(t *testing.T) {
	const usd = money.MicroPerUSD
	for _, c := range []struct{ day, want int64 }{
		{20 * usd, 2 * usd},            // 20.00 -> 2.00
		{12_345_600, 1_240_000},        // 12.3456 -> 1.23456 -> 1.24
		{12_300_000, 1_230_000},        // 12.30 -> 1.23 exactly
		{12_300_100, 1_240_000},        // 12.3001 -> 1.23001 -> 1.24
		{10 * usd, 1 * usd},            // 10.00 -> 1.00
		{10*usd + 100, 1_010_000},      // 10.0001 -> 1.00001 -> 1.01
		{5 * usd, 1 * usd},             // under 10.00: at least 1.00
		{money.MinMicro, 1 * usd},      // 0.0001
		{99_999_900, 10 * usd},         // 99.9999 -> 9.99999 -> 10.00
		{money.MaxMicro, 10_000 * usd}, // 100000 -> 10000.00
		{0, 1 * usd},                   // no day cap: still an amount
		{-5, 1 * usd},                  // never negative
		{1<<63 - 1, money.MaxMicro},    // a cap piled high by extras: the largest amount the file can spell
		{money.MaxMicro * 11, money.MaxMicro},
	} {
		got := DayExtraDefault(c.day)
		if got != c.want {
			t.Errorf("DayExtraDefault(%d) = %d, want %d", c.day, got, c.want)
		}
		if !money.ValidUSD(got) || got%10_000 != 0 || got < usd {
			t.Errorf("DayExtraDefault(%d) = %d: not a whole cent of at least 1.00 that the file can spell", c.day, got)
		}
	}
	// every valid day cap in a spread of four-decimal amounts gives an
	// amount at or above its tenth and less than a cent over it
	for day := money.MinMicro; day <= 200*usd; day += 12_300 {
		got := DayExtraDefault(day)
		if !money.ValidUSD(got) || got%10_000 != 0 || got*10 < day || (got > usd && got*10-day >= 100_000) {
			t.Fatalf("DayExtraDefault(%d) = %d", day, got)
		}
	}

	// AddBudgetExtra takes the default as it is, for a four-decimal day cap
	path := budgetPath(t)
	day := int64(12_345_600)
	if _, err := SetBudget(path, BudgetPatch{Day: &day}); err != nil {
		t.Fatal(err)
	}
	if _, err := AddBudgetExtra(path, "s-1", day/10); !errors.Is(err, ErrBudgetAmount) {
		t.Fatalf("a bare tenth of 12.3456 is off the grid and must be refused: %v", err)
	}
	w, err := AddBudgetExtra(path, "s-1", DayExtraDefault(day))
	if err != nil || !w.Changed || len(w.Added) != 1 || w.Added[0].ExtraMicro != 1_240_000 {
		t.Fatalf("the default for 12.3456: %+v %v", w, err)
	}
	if !strings.Contains(string(mustRead(t, path)), "extra: 1.24\n") {
		t.Fatalf("file:\n%s", mustRead(t, path))
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

package policy

import (
	"errors"
	"path/filepath"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/money"
)

// The budget writers (Plan 11): what `rules budget …` and the dashboard
// call to change the user policy file's budget: block and its temporaries.
// Each is one Update: the file's lock is held across load, change and save,
// the change goes through Apply (so it is validated by a render and a
// strict parse), and Save writes it (a .bak-<ts> backup first, a temp file
// beside the target, 0600, fsync, rename; expired temporaries dropped). A
// file that does not parse is never rewritten.
//
// Nothing here decides who may call: the hook refuses a model-typed
// `rules budget` change, and the dashboard routes sit behind its guard.

// Errors of the budget writers. Their text is fixed.
var (
	// ErrPolicyBusy: another watchdeck process held the policy file's lock
	// for the whole deadline. Nothing was written; trying again is safe.
	ErrPolicyBusy = errors.New("policy: another watchdeck is writing your policy file; try again")
	// ErrNoBudget: an extra or a pause was asked for and the file has no
	// budget: block.
	ErrNoBudget = errors.New("policy: no budget is set")
	// ErrBudgetNoCap: the change would leave a budget with neither a
	// session cap nor a day cap. ClearBudget removes a budget.
	ErrBudgetNoCap = errors.New("policy: a budget needs a session cap or a day cap; clear the budget to remove it")
	// ErrBudgetSession: an extra's session id is empty or not a session id.
	ErrBudgetSession = errors.New("policy: a budget extra is for one session (an id of letters, digits, '.', '_', '-', at most 128 characters)")
	// ErrBudgetAmount: an extra's amount is not one the file can spell.
	ErrBudgetAmount = errors.New("policy: a budget extra is a dollar amount from 0.0001 to 100000 with at most 4 decimals")
	// ErrBudgetPauseFor: a pause's length is under a minute or over
	// manifest.SessionBackstop (8 hours).
	ErrBudgetPauseFor = errors.New("policy: a budget pause lasts from one minute to 8 hours")
)

// lockDeadline is how long a writer waits for the policy file's lock. A
// variable so tests can change it.
var lockDeadline = 2 * time.Second

// budgetNow is the clock for the temporaries the writers add; tests
// replace it.
var budgetNow = time.Now

// LockPath is the lock file the writers hold for the policy file at path:
// a hidden file beside it (.overrides.yaml.lock), 0600, created on the
// first write and left in place.
func LockPath(path string) string {
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".lock")
}

// Update is one locked read, change and save of the user policy file at
// path: it takes the file's lock (LockPath; flock, 2 s, then
// ErrPolicyBusy), loads the file (absent is an empty file; one that does
// not parse is an error and nothing is written), calls fn, and saves when
// fn reports a change. fn changes the file through Apply. Two processes
// that Update the same file never lose each other's change; a writer that
// does not go through Update (LoadFile, Apply, Save by hand) is not held
// back by the lock. On Windows the lock is a no-op.
//
// Every writer of the user policy file goes through here: the budget
// writers below, rulebook's editPolicy (rules, pauses, grants, shadow
// mode, the inbox's fixes), `allow`, the dashboard's grant route and
// `mcp wrap` (TestPolicySaveCallers). Outside the lock stay only
// rulebook's writes of a project's policy file (the lock file would be
// left in the person's repository; no budget writer writes that file).
//
// fn must not call Update for the same file, directly or through one of
// those writers: the second call would wait for its own lock and return
// ErrPolicyBusy. A caller that also holds the settings lock
// (claudesettings.Transact, Locked) takes that one first, then this one.
// The directory and the lock file are created even when fn changes
// nothing.
func Update(path string, fn func(f *File) (changed bool, err error)) (backup string, changed bool, err error) {
	l, err := takeFileLock(path, lockDeadline)
	if err != nil {
		return "", false, err
	}
	defer l.release()
	f, _, err := LoadFile(path)
	if err != nil {
		return "", false, err
	}
	changed, err = fn(&f)
	if err != nil || !changed {
		return "", false, err
	}
	if backup, err = Save(path, f); err != nil {
		return backup, false, err
	}
	return backup, true, nil
}

// BudgetPatch says which parts of the budget SetBudget changes. A nil
// field keeps what the file has.
type BudgetPatch struct {
	Session *int64 // the session cap in micro-dollars; 0 removes the cap
	Day     *int64 // the day cap in micro-dollars; 0 removes the cap
	Warn    *int   // the warning threshold in percent, 1..99; 0 removes the line (the default, 80, applies)
}

// BudgetWrite is what a budget writer did.
type BudgetWrite struct {
	Changed bool
	// Backup is the .bak-<ts> copy written before the change; "" when the
	// file did not exist or nothing changed.
	Backup string
	// Budget is the file's budget after the call; nil for none.
	Budget *manifest.Budget
	// Added is the temporary the call wrote (AddBudgetExtra, PauseBudget).
	Added []manifest.Temporary
	// Ended lists the temporaries the call removed: the pause a new pause
	// replaced, the pauses ResumeBudget ended, every budget temporary
	// ClearBudget took with the block.
	Ended []manifest.Temporary
}

// SetBudget changes the budget: block of the user policy file at path, or
// creates it: each field of p that is set replaces that value, the others
// stay. The result must have at least one cap (ErrBudgetNoCap otherwise)
// and pass manifest.Budget.Validate. The same values again are no change
// and no write. Budget temporaries are left as they are.
func SetBudget(path string, p BudgetPatch) (BudgetWrite, error) {
	if p.Session == nil && p.Day == nil && p.Warn == nil {
		return BudgetWrite{}, errors.New("policy: nothing to set (give a session cap, a day cap or a warning percent)")
	}
	var w BudgetWrite
	backup, changed, err := Update(path, func(f *File) (bool, error) {
		var b manifest.Budget
		if f.Budget != nil {
			b = *f.Budget
		}
		if p.Session != nil {
			b.SessionMicro = *p.Session
		}
		if p.Day != nil {
			b.DayMicro = *p.Day
		}
		if p.Warn != nil {
			b.WarnPercent = *p.Warn
		}
		if b.SessionMicro == 0 && b.DayMicro == 0 {
			return false, ErrBudgetNoCap
		}
		ch, err := Apply(f, Edit{SetBudget: &b})
		w.Budget = cloneBudget(f.Budget)
		return ch, err
	})
	if err != nil {
		return BudgetWrite{}, err
	}
	w.Changed, w.Backup = changed, backup
	return w, nil
}

// ClearBudget removes the budget: block and every budget temporary (extras
// and pauses) from the user policy file at path, so a later budget starts
// clean. Nothing to remove is no change and no write.
func ClearBudget(path string) (BudgetWrite, error) {
	var w BudgetWrite
	backup, changed, err := Update(path, func(f *File) (bool, error) {
		for _, t := range f.Temporary {
			if budgetTemporary(t) {
				w.Ended = append(w.Ended, t.Clone())
			}
		}
		return Apply(f, Edit{ClearBudget: true})
	})
	if err != nil {
		return BudgetWrite{}, err
	}
	if !changed {
		w.Ended = nil
	}
	w.Changed, w.Backup = changed, backup
	return w, nil
}

// AddBudgetExtra raises the budget for the session sessionID by micro
// micro-dollars: one budget_extra temporary, in force from now until
// manifest.SessionBackstop (8 hours) later. Extras add up: a second call,
// even with the same amount in the same second, is a second entry.
// sessionID must be a session id (ErrBudgetSession), micro an amount
// money.ParseUSD returns (ErrBudgetAmount: 0.0001 to 100000 dollars on the
// 0.0001 grid, so a computed amount is rounded to the grid first, as
// DayExtraDefault does), and the file must have a budget (ErrNoBudget);
// otherwise nothing is written.
func AddBudgetExtra(path, sessionID string, micro int64) (BudgetWrite, error) {
	if !manifest.ValidSessionID(sessionID) {
		return BudgetWrite{}, ErrBudgetSession
	}
	if !money.ValidUSD(micro) {
		return BudgetWrite{}, ErrBudgetAmount
	}
	var w BudgetWrite
	backup, changed, err := Update(path, func(f *File) (bool, error) {
		if f.Budget == nil {
			return false, ErrNoBudget
		}
		now := budgetNow().UTC().Truncate(time.Second)
		t := manifest.Temporary{Kind: manifest.TempBudgetExtra, Session: sessionID, ExtraMicro: micro, Added: now, Until: now.Add(manifest.SessionBackstop)}
		if err := freeTemporaryID(f.Temporary, &t); err != nil {
			return false, err
		}
		ch, err := Apply(f, Edit{AddTemporary: &t})
		w.Budget, w.Added = cloneBudget(f.Budget), []manifest.Temporary{t}
		return ch, err
	})
	if err != nil {
		return BudgetWrite{}, err
	}
	w.Changed, w.Backup = changed, backup
	return w, nil
}

// PauseBudget switches the budget off for every session for d (from one
// minute to manifest.SessionBackstop; ErrBudgetPauseFor otherwise): one
// budget_pause temporary. A pause already in the file is replaced, never
// doubled, and the new one never has the id of the one it replaces. The
// file must have a budget (ErrNoBudget).
func PauseBudget(path string, d time.Duration) (BudgetWrite, error) {
	if d < time.Minute || d > manifest.SessionBackstop {
		return BudgetWrite{}, ErrBudgetPauseFor
	}
	var w BudgetWrite
	backup, changed, err := Update(path, func(f *File) (bool, error) {
		if f.Budget == nil {
			return false, ErrNoBudget
		}
		// The new pause's id is looked for among the entries as they were
		// before the old pause is ended: a pause's id is its kind and the
		// second it was added, so one that replaces another within a
		// second would take the same id, and whoever kept the first id
		// (the inbox's undo) would end the wrong pause.
		before := append([]manifest.Temporary(nil), f.Temporary...)
		ended, err := endBudgetPauses(f)
		if err != nil {
			return false, err
		}
		now := budgetNow().UTC().Truncate(time.Second)
		t := manifest.Temporary{Kind: manifest.TempBudgetPause, Added: now, Until: now.Add(d.Truncate(time.Second))}
		if err := freeTemporaryID(before, &t); err != nil {
			return false, err
		}
		if _, err := Apply(f, Edit{AddTemporary: &t}); err != nil {
			return false, err
		}
		w.Budget, w.Added, w.Ended = cloneBudget(f.Budget), []manifest.Temporary{t}, ended
		return true, nil
	})
	if err != nil {
		return BudgetWrite{}, err
	}
	w.Changed, w.Backup = changed, backup
	return w, nil
}

// ResumeBudget ends every budget pause in the user policy file at path.
// No pause is no change and no write. Extras are untouched.
func ResumeBudget(path string) (BudgetWrite, error) {
	var w BudgetWrite
	backup, changed, err := Update(path, func(f *File) (bool, error) {
		ended, err := endBudgetPauses(f)
		w.Budget, w.Ended = cloneBudget(f.Budget), ended
		return len(ended) > 0, err
	})
	if err != nil {
		return BudgetWrite{}, err
	}
	w.Changed, w.Backup = changed, backup
	return w, nil
}

// endBudgetPauses removes every budget_pause entry from f and returns them.
func endBudgetPauses(f *File) ([]manifest.Temporary, error) {
	var ended []manifest.Temporary
	for _, t := range append([]manifest.Temporary(nil), f.Temporary...) {
		if t.Kind != manifest.TempBudgetPause {
			continue
		}
		if _, err := Apply(f, Edit{EndTemporary: t.ID}); err != nil {
			return nil, err
		}
		ended = append(ended, t.Clone())
	}
	return ended, nil
}

// freeTemporaryID gives t the first id no entry of ts has:
// manifest.TemporaryID, then TemporaryIDN with 1, 2, …. An entry written
// in the same second for the same session would otherwise share the id,
// and Apply would take the second for the first written again.
func freeTemporaryID(ts []manifest.Temporary, t *manifest.Temporary) error {
	taken := make(map[string]bool, len(ts))
	for _, cur := range ts {
		taken[cur.ID] = true
	}
	for n := 0; n <= 1<<16; n++ {
		if id := manifest.TemporaryIDN(*t, n); !taken[id] {
			t.ID = id
			return nil
		}
	}
	return errors.New("policy: too many temporaries written this second")
}

func cloneBudget(b *manifest.Budget) *manifest.Budget {
	if b == nil {
		return nil
	}
	c := *b
	return &c
}

// extraCent is one cent in micro-dollars: the step DayExtraDefault rounds to.
const extraCent = money.MicroPerUSD / 100

// DayExtraDefault is the amount offered for a budget item about the day
// cap, when the person is not asked for one (Home's "Allow $X more"): a
// tenth of the day cap dayMicro, rounded up to a whole cent, and at least
// 1.00. It is always an amount AddBudgetExtra accepts: a bare tenth of a
// cap written with four decimals (12.3456) is off the file's 0.0001 grid
// and would be refused; the whole cent above it is not. A cap that extras
// have piled past the largest amount the file can spell gives that
// largest amount (money.MaxMicro).
//
// For an item about the session cap the amount offered is the session cap
// itself, which the file already spells.
func DayExtraDefault(dayMicro int64) int64 {
	cents := dayMicro / (10 * extraCent)
	if dayMicro%(10*extraCent) > 0 {
		cents++
	}
	switch {
	case cents < 100:
		return money.MicroPerUSD
	case cents > money.MaxMicro/extraCent:
		return money.MaxMicro
	}
	return cents * extraCent
}

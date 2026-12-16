package spend

import (
	"errors"
	"io/fs"

	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// onListed is nil except in tests, which change the files between a
// sweep's listing and its reads.
var onListed func()

// onListAsk is nil except in tests, which slow a sweep's listing down or
// count its looks at the clock: it is called before each one.
var onListAsk func()

// sweep folds every session whose main file changed since the day began
// and whose state is behind its files or names another ledger, so the day
// figure covers sessions that no call of their own has counted: one that
// ran before the budget was set, one whose last message came after its
// last hook call, and every session after the ledger was deleted. Finding
// them is Stat and directory listings only (transcript.ModifiedSince).
//
// skip is the resolved main path of a session the caller has just folded,
// and skipGave whether that fold gave the day all of it (gaveAll). The
// result is false when the sweep did not cover every session: the
// deadline passed, the listing failed, a project dir could not be listed
// (the sessions of the others are read all the same), a session's main
// file could not be read, or a session it folded (skip included) did not
// give the day all of it. The clock is looked at before each project dir
// of the listing and before each session (run.dueNow), and a call already
// out of time does not list. A session whose main file is gone since the
// listing (deleted) counts as read: there is nothing left to count.
//
// However it ends, the sweep is recorded in the ledger, whole or
// incomplete (markSwept writes a line only when that changes the ledger's
// state). So a call that does not ask for a sweep does not sweep again
// because of a cut: the sweep is a prompt's work (R31), and the next one
// goes on from the session states this one advanced. After an incomplete
// sweep every figure is DayIncomplete until a sweep reads every session.
func (r *run) sweep(skip string, skipGave bool) (complete bool) {
	d := r.day
	defer func() { d.markSwept(r.now, complete) }()
	if r.expired {
		return false // out of time before the listing
	}
	stop := r.dueNow
	if onListAsk != nil {
		stop = func() bool { onListAsk(); return r.dueNow() }
	}
	refs, err := transcript.ModifiedSince(r.o.ProjectsDir, d.start, stop)
	switch {
	case err == nil:
	case errors.Is(err, transcript.ErrUnlisted):
		// A project dir could not be listed: its sessions are missing. The
		// ones that were listed are read all the same.
	default:
		return false // out of time during the listing (ErrStopped), or it failed
	}
	if onListed != nil {
		onListed()
	}
	complete = err == nil && skipGave
	for i := range refs {
		sf := &refs[i]
		if sf.Main.Resolved == skip {
			continue
		}
		if r.dueNow() {
			return false
		}
		_, floor, err := r.foldSession(sf)
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			complete = false // its main file could not be read
		case err == nil && !gaveAll(floor):
			complete = false
		}
	}
	// the deadline may have cut the last session's read
	return complete && !r.expired
}

// gaveAll reports whether a fold whose floor is floor (run.foldSession's)
// gave the day all that the session's files hold so far: every file of it
// could be read (no Unreadable) and the ledger took its lines (no
// DayIncomplete). A skipped line or usage block is no gap of the day's: it
// is not counted anywhere, and reading it again changes nothing.
func gaveAll(floor Cause) bool { return floor&(Unreadable|DayIncomplete) == 0 }

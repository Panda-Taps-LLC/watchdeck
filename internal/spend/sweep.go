package spend

import (
	"errors"
	"io/fs"

	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// onListed is nil except in tests, which change the files between a
// sweep's listing and its reads.
var onListed func()

// sweep folds every session whose main file changed since the day began
// and whose state is behind its files or names another ledger, so the day
// figure covers sessions that no call of their own has counted: one that
// ran before the budget was set, one whose last message came after its
// last hook call, and every session after the ledger was deleted. Finding
// them is Stat and directory listings only (transcript.ModifiedSince).
//
// skip is the resolved main path of a session the caller has just folded.
// The result is false when the sweep did not cover every session: the
// listing failed, the deadline passed, or a session could not be read. The
// clock is looked at before each project dir of the listing and before each
// session (run.dueNow), and a call already out of time does not list. A
// session whose main file is gone since the listing (deleted) counts as
// read: there is nothing left to count. A sweep that got through its list
// is recorded in the ledger, whole or incomplete, so the next call that
// does not ask for one does not sweep again; after an incomplete one every
// figure is DayIncomplete until a sweep reads every session. A failed
// listing is recorded as incomplete. A sweep the deadline cut short records
// nothing, so a ledger with no sweep yet is swept on by the next call.
func (r *run) sweep(skip string) (complete bool) {
	d := r.day
	if r.expired {
		return false
	}
	refs, err := transcript.ModifiedSince(r.o.ProjectsDir, d.start, r.dueNow)
	switch {
	case errors.Is(err, transcript.ErrStopped):
		return false // out of time during the listing
	case err != nil:
		d.markSwept(r.now, false)
		return false
	}
	if onListed != nil {
		onListed()
	}
	complete = true
	for i := range refs {
		sf := &refs[i]
		if sf.Main.Resolved == skip {
			continue
		}
		if r.dueNow() {
			return false
		}
		if _, _, err := r.foldSession(sf); err != nil && !errors.Is(err, fs.ErrNotExist) {
			complete = false
		}
	}
	if r.expired {
		return false
	}
	d.markSwept(r.now, complete)
	return complete
}

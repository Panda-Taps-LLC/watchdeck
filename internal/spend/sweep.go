package spend

import (
	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// sweep folds every session whose main file changed since the day began
// and whose state is behind its files or names another ledger, so the day
// figure covers sessions that no call of their own has counted: one that
// ran before the budget was set, one whose last message came after its
// last hook call, and every session after the ledger was deleted. Finding
// them is Stat and directory listings only (transcript.ModifiedSince).
//
// skip is the resolved main path of a session the caller has just folded.
// The result is false when the sweep did not cover every session: the
// listing failed, the deadline passed, or a session could not be read. A
// sweep that got through its list is recorded in the ledger, so the next
// call that does not ask for one does not sweep again.
func (r *run) sweep(skip string) (complete bool) {
	d := r.day
	refs, err := transcript.ModifiedSince(r.o.ProjectsDir, d.start)
	if err != nil {
		return false
	}
	complete = true
	for i := range refs {
		sf := &refs[i]
		if sf.Main.Resolved == skip {
			continue
		}
		if r.expired {
			return false
		}
		if _, _, err := r.foldSession(sf); err != nil {
			complete = false
		}
	}
	if r.expired {
		return false
	}
	d.markSwept(r.now)
	return complete
}

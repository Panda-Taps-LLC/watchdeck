// Package spend says what a Claude Code session has cost so far, and what
// every session has cost today, for the spend budget (DESIGN section 21).
// The hook calls Fold with the transcript path it was given and then Judge
// with the caps; the CLI and the dashboard call Today.
//
// The counting is internal/tally's, the same the session index uses: each
// API message once, from the session's main file, its subagent files and
// its model-calls record, priced at list price in whole micro-dollars. The
// session figure counts everything in the session's own files, including
// the rows a fork copied from its parent. The day figure counts each
// message id once across all sessions, and a message belongs to the local
// day its first row was written in.
//
// # State
//
// Everything lives in Dir(StateDir), which is <StateDir>/spend
// (paths.Paths.SpendDir), directories 0700 and files 0600. All of it is a
// cache of the transcripts: deleting any file, or the whole directory,
// costs a recount and never resets a figure.
//
//	<sha256 of the resolved main path>.json   one session's state
//	day-<date and zone offset>.log            one local day's ledger
//	marks/<sha256 of a key>                   once-only marks (Mark)
//
// A session's state holds, for each of its files, the offset read so far,
// the message being counted there and a fingerprint of the bytes before
// the offset (and, once a fold looked for a call, the tool use ids of the
// newest message there that issued any: Options.ToolUseID), plus the
// tokens per model. It is a function of a prefix of
// the session's files, so two processes that write it at once both write
// something true and no lock is needed: it is written to a temp file and
// renamed. It is used only when its version and path match, no file
// shrank, went back in time or vanished, and the fingerprint of every file
// read again matches; otherwise the session is counted again from the
// start. It stores tokens, not dollars, so a new price table needs no
// recount.
//
// A day's ledger is append-only. Its first line is "v1 <day> <nonce>"; the
// file is made complete under a temp name and hard-linked into place, so it
// is seen whole or not at all. Every other line is
//
//	<16 hex of sha256(message id, NUL, model)> <micro-dollars>[ u]
//
// the message's cost so far (u: its model has no list price, counted 0),
// or "swept <unix seconds>" after a sweep that read every session, or
// "swept <unix seconds> incomplete" after one that could not; the last
// sweep line is the ledger's sweep state. A reader takes the
// largest amount per message, so a line written twice, by two processes or
// for a fork's copy of a message, changes nothing. A message whose cost
// falls in a later row (tally.Add takes a larger cache-write total whatever
// its split) keeps the larger amount, so a day figure read along the way
// can be above one counted cold, never below it. Lines that do not parse
// and a last line without its newline are skipped. A session's state names
// the ledger (day and nonce) it has given its messages to; when the ledger
// is another one (deleted and made again, another day, another zone) the
// session's messages of the day are given again.
//
// The sweep makes the day figure complete: it lists the sessions whose main
// file changed since the day began (Stat only) and folds each one whose
// state is behind. It runs when Options.Sweep is set and whenever the
// ledger records no sweep, which is how a deleted ledger is rebuilt.
// However it ends, a sweep is recorded: whole when it read every session,
// incomplete when it did not (the deadline cut it, in its listing or
// between two sessions; the listing failed; a project dir could not be
// listed, when the sessions of the others are read all the same; a
// session's main file could not be read for any reason but its absence; a
// session it folded, or the one the call itself folded, has a subagent
// file or a model-calls record that could not be read, or its lines did
// not reach the ledger). Every day figure is then DayIncomplete until a
// sweep reads every session, and a call without Options.Sweep does not
// sweep again for it: the next sweep is the next call with Options.Sweep
// (the hook's next prompt), and it goes on from the session states the cut
// one advanced.
//
// # Floors
//
// A figure is never a guess. What cannot be counted counts nothing, and
// Figure.Floor says why the figure is then a floor: a model without a list
// price, a line over 2 MiB, a usage block of a shape that cannot be read, a
// subagent file that could not be opened, a deadline that ended the read
// early (the next call goes on from there), a day figure that does not
// cover every session.
//
// The package does no init-time work: it is linked into the hook binary.
// It imports tally, transcript and safeio, and never the session index.
package spend

import (
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// Micro is an amount in millionths of a US dollar (tally.Micro). Caps,
// figures and the ledger hold money as whole Micro, never as a float.
type Micro = tally.Micro

// Options says where the state and the transcripts are, and what a call
// should do.
type Options struct {
	// StateDir is watchdeck's state dir (paths.Paths.StateDir). The
	// package keeps its files in Dir(StateDir).
	StateDir string
	// ProjectsDir is Claude Code's projects dir (paths.Paths
	// .ClaudeProjectsDir). A transcript outside it is refused.
	ProjectsDir string
	// Now is the time of the call; the zero value means time.Now().
	Now time.Time
	// Loc is the zone whose midnight starts the day; nil means time.Local,
	// which is resolved only when a day figure is asked for.
	Loc *time.Location
	// Deadline ends the reading early: what was read is kept, the figure
	// is a floor (Deadline) and a later call goes on: the session's own
	// read on its next call, a sweep on the next call that sweeps (see
	// Sweep, and the package comment). It is checked
	// against the wall clock after every MiB read, and in a sweep before
	// each project dir of its listing and before each session. It does not
	// bound the work between two looks: one project dir's listing, one
	// session's state and stats, up to a MiB of reading. Zero means none.
	Deadline time.Time
	// WantDay asks Fold for the day figure too. Without it Fold reads and
	// writes no ledger, so the messages it reads are in no day figure
	// until a later call counts the session again from its start: one
	// recount by the next Fold with WantDay or the next sweep, after every
	// Fold without it that read anything. A caller that folds a session
	// again and again (the hook) therefore sets WantDay whenever a day
	// figure is shown anywhere, whether or not there is a day cap; the
	// price is the read of the day's ledger.
	WantDay bool
	// Sweep makes the day figure cover the sessions no hook call has
	// counted yet (see the package comment). A ledger that records no
	// sweep, whole or incomplete, is swept whatever Sweep says.
	Sweep bool
	// ToolUseID is the tool use a hook call is about. With it, Fold says
	// in Figure.ToolUseRead whether the row of the message that issued it
	// has been read (see there). Only the session's own files are looked
	// at, never the sessions a sweep reads. Empty means look for nothing.
	ToolUseID string
}

// Cause says why a figure is a floor, or why there is none. It is a set.
type Cause uint8

const (
	// Unpriced: a model has no list price; its tokens count 0.
	Unpriced Cause = 1 << iota
	// SkippedLine: a line was over 2 MiB, or was not JSON although it
	// names a usage block.
	SkippedLine
	// SkippedUsage: a usage block could not be counted (tally.Skip).
	SkippedUsage
	// Deadline: Options.Deadline ended the reading early.
	Deadline
	// NoTranscript: the transcript does not exist (ErrNoTranscript).
	NoTranscript
	// Unreadable: a file could not be read. With ErrUnreadable it is the
	// main file; in a figure it is a subagent file or the model-calls
	// record, which then contributes nothing new.
	Unreadable
	// DayIncomplete: the day figure does not cover every session (the
	// last sweep did not read every session, the ledger could not be used
	// or is over its read cap).
	DayIncomplete
	// Outside: the transcript path is not a session file under the
	// projects dir (ErrOutside).
	Outside
)

// Words are the cause's names, in a fixed order, as the activity record's
// floor field takes them (letters and underscores, at most eight).
func (c Cause) Words() []string {
	var out []string
	for i := 0; i < 8; i++ {
		if c&(1<<i) == 0 {
			continue
		}
		switch Cause(1 << i) {
		case Unpriced:
			out = append(out, "unpriced")
		case SkippedLine:
			out = append(out, "skipped_line")
		case SkippedUsage:
			out = append(out, "skipped_usage")
		case Deadline:
			out = append(out, "deadline")
		case NoTranscript:
			out = append(out, "no_transcript")
		case Unreadable:
			out = append(out, "unreadable")
		case DayIncomplete:
			out = append(out, "day_incomplete")
		case Outside:
			out = append(out, "outside")
		}
	}
	return out
}

// String is Words joined by single spaces, "" for no cause.
func (c Cause) String() string {
	s := ""
	for i, w := range c.Words() {
		if i > 0 {
			s += " "
		}
		s += w
	}
	return s
}

// Figure is what was spent, at list price.
type Figure struct {
	// Session is the session's cost: everything in its own files.
	Session Micro
	// Day is the cost of every session today, each message once. It is 0
	// unless the day figure was asked for.
	Day Micro
	// Date is the local day of Day, "2006-01-02"; "" without a day figure.
	Date string
	// Floor is why Session or Day is a floor; 0 when both are exact.
	Floor Cause
	// SessionFloor is the part of Floor that is about Session: what this
	// session's own files could not give (a model without a list price, a
	// line or a usage block that was skipped, a read of them the deadline
	// cut short). Without it Session is exact, whatever Floor says about
	// the day: other sessions' models, a sweep that did not finish.
	SessionFloor Cause
	// Rows are the session's tokens per model and variant (tally.Cost
	// prices them to Session).
	Rows []tally.ModelUsage
	// ToolUseRead says that an assistant row holding a tool_use block with
	// the id Options.ToolUseID has been read, in the main file or a
	// subagent file, so the message that issued that call is in Session as
	// far as that row gives it: read by this fold, or by an earlier one
	// when that message is still the newest of its file that issued tool
	// uses (another call of the same message, which read the row first).
	// Always false without Options.ToolUseID.
	ToolUseRead bool
}

var (
	// ErrNoTranscript: the transcript path names no file.
	ErrNoTranscript = errors.New("spend: no transcript")
	// ErrOutside: the transcript path is not <projects>/<dir>/<id>.jsonl
	// after its symlinks are resolved, or no projects dir was given.
	ErrOutside = errors.New("spend: transcript is not a session file under the projects dir")
	// ErrUnreadable: the session's main file is not a regular file or
	// could not be read.
	ErrUnreadable = errors.New("spend: transcript could not be read")
	// ErrState: Today could not use the state dir (it is a symlink, not a
	// directory, or cannot be created).
	ErrState = errors.New("spend: state dir could not be used")
)

// CauseOf is the cause that goes with one of the package's errors, 0 for
// nil or any other error.
func CauseOf(err error) Cause {
	switch {
	case errors.Is(err, ErrNoTranscript):
		return NoTranscript
	case errors.Is(err, ErrOutside):
		return Outside
	case errors.Is(err, ErrUnreadable):
		return Unreadable
	case errors.Is(err, ErrState):
		return DayIncomplete
	}
	return 0
}

const dirName = "spend"

// Dir is where the package keeps its files for a state dir:
// <stateDir>/spend, which is paths.Paths.SpendDir().
func Dir(stateDir string) string { return filepath.Join(stateDir, dirName) }

// run is one call's working state.
type run struct {
	o     Options
	now   time.Time
	dir   string // Dir(o.StateDir)
	dirOK bool   // the dir exists, is ours and can be written
	day   *day   // nil when no day figure is wanted

	bytes     int64 // bytes read by this call
	nextCheck int64 // bytes at which the deadline is looked at next
	expired   bool  // the deadline passed

	// call is Options.ToolUseID while the session's own files are read
	// (never during a sweep); found is set when a row holding it is read.
	call  string
	found bool
}

func newRun(o Options) *run {
	r := &run{o: o, now: o.Now, dir: Dir(o.StateDir), nextCheck: deadlineEvery}
	if r.now.IsZero() {
		r.now = time.Now()
	}
	return r
}

// deadlineEvery is how many bytes are read between two looks at the
// deadline. A variable so that a test can make it small.
var deadlineEvery int64 = 1 << 20

// due reports whether the deadline has passed. It looks at the clock at
// most once per deadlineEvery bytes read, so a read always reads that much
// before it can stop.
func (r *run) due() bool {
	if r.expired {
		return true
	}
	if r.o.Deadline.IsZero() || r.bytes < r.nextCheck {
		return false
	}
	r.nextCheck = r.bytes + deadlineEvery
	if time.Now().After(r.o.Deadline) {
		r.expired = true
	}
	return r.expired
}

// dueNow is due without the wait for deadlineEvery bytes: it looks at the
// clock now. The sweep asks it before each session and its listing before
// each project dir, where little or nothing is read, so that many small
// sessions, or a projects dir of many files, cannot hold a call past its
// deadline (the review of 2026-12-14, A4 and B4).
func (r *run) dueNow() bool {
	if !r.expired && !r.o.Deadline.IsZero() && time.Now().After(r.o.Deadline) {
		r.expired = true
	}
	return r.expired
}

// Fold brings the state of the session at transcriptPath up to its files
// and returns what the session has cost. With o.WantDay it also gives the
// session's messages of today to the day's ledger and returns the day
// figure.
//
// transcriptPath is the path a hook is given. It must resolve to
// <o.ProjectsDir>/<dir>/<id>.jsonl (ErrOutside) and be a regular file
// (ErrUnreadable); a path that names nothing is ErrNoTranscript. With an
// error there is no figure: Figure.Floor then holds CauseOf(err) and the
// amounts are 0. Nothing is written for a refused path.
//
// Files are opened without blocking and without following a link. A state
// dir that cannot be used is not an error: the session is counted from its
// start on every call, nothing is written, and a day figure covers this
// session's reading alone (DayIncomplete).
func Fold(o Options, transcriptPath string) (Figure, error) {
	sf, err := transcript.SessionFilesFor(o.ProjectsDir, transcriptPath)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			err = ErrNoTranscript
		case errors.Is(err, transcript.ErrOutsideProjects), errors.Is(err, transcript.ErrBadID), errors.Is(err, transcript.ErrNoProjectsDir):
			err = ErrOutside
		default:
			err = ErrUnreadable
		}
		return Figure{Floor: CauseOf(err)}, err
	}
	r := newRun(o)
	r.dirOK = ensureDir(r.dir) == nil
	if o.WantDay {
		r.day = r.openDay(true)
		defer r.day.close()
	}
	r.call = o.ToolUseID // the session's own files only: not the sweep's
	st, floor, err := r.foldSession(&sf)
	r.call = ""
	if err != nil {
		return Figure{Floor: Unreadable}, ErrUnreadable
	}
	fig := Figure{Rows: append([]tally.ModelUsage(nil), st.Rows...)}
	fig.ToolUseRead = o.ToolUseID != "" && (r.found || st.issued(o.ToolUseID))
	var unpriced []string
	if fig.Session, unpriced = tally.Cost(st.Rows); len(unpriced) > 0 {
		floor |= Unpriced
	}
	if r.expired {
		floor |= Deadline // the deadline cut the session's own read
	}
	fig.SessionFloor = floor &^ DayIncomplete // a ledger that took no line is the day's matter
	if d := r.day; d != nil {
		// The sweep skips this session, which was just folded; what that
		// fold could not give the day makes the sweep incomplete all the
		// same.
		if d.f == nil || ((o.Sweep || !d.swept) && !r.sweep(sf.Main.Resolved, gaveAll(floor))) {
			floor |= DayIncomplete
		}
		floor |= d.floor()
		fig.Day, fig.Date = d.total, d.date
	}
	if r.expired {
		floor |= Deadline
	}
	fig.Floor = floor
	return fig, nil
}

// Today is the day figure: what every session has cost today, each message
// once. Figure.Session and Figure.Rows are empty.
//
// With o.Sweep it first folds every session whose main file changed today
// and whose state is behind, so the figure covers sessions no hook call
// has counted; this creates the state dir and writes to it, and a state
// dir that cannot be used is ErrState. Without o.Sweep it only reads the
// day's ledger and writes nothing: a missing ledger is a figure of 0, and
// the figure is DayIncomplete unless the ledger's last sweep read every
// session.
func Today(o Options) (Figure, error) {
	r := newRun(o)
	if o.Sweep {
		if r.dirOK = ensureDir(r.dir) == nil; !r.dirOK {
			return Figure{Floor: DayIncomplete}, ErrState
		}
	}
	d := r.openDay(o.Sweep)
	r.day = d
	defer d.close()
	var floor Cause
	switch {
	case o.Sweep && d.f == nil:
		return Figure{Date: d.date, Floor: DayIncomplete}, ErrState
	case o.Sweep:
		if !r.sweep("", true) {
			floor |= DayIncomplete
		}
	case !d.swept:
		floor |= DayIncomplete
	}
	floor |= d.floor()
	if r.expired {
		floor |= Deadline
	}
	return Figure{Day: d.total, Date: d.date, Floor: floor}, nil
}

package hook

import (
	"errors"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/money"
	"github.com/Panda-Taps-LLC/watchdeck/internal/spend"
)

// The spend budget stage (Plan 11, DESIGN section 21). The user policy
// file's budget: block caps what a session, and a local day, may spend at
// API list prices. The stage runs on every PreToolUse call, right after
// the policy is loaded and before every other stage, and on every
// UserPromptSubmit. It can do four things and nothing else:
//
//   - stop: the session's figure, or the day's, is at or over its cap. A
//     tool call is denied with continue false and a stopReason, which ends
//     the turn (in a subagent: the subagent's); a prompt is blocked. The
//     rest of the pipeline is not run for a stopped call, so nothing of a
//     rewrite, an allow or another reason leaves the hook.
//   - warn: a figure passed the warning threshold of its cap. Once per
//     session and cap, the next tool call's answer carries a systemMessage;
//     the pipeline's own answer is otherwise untouched. A prompt never
//     warns.
//   - record unknown: the session's figure could not be counted (no
//     transcript, one outside the projects dir, one that cannot be read),
//     or it is only a floor (a model without a list price, a line or a
//     usage block that was skipped, a read the deadline cut short): once
//     per session, with scope session. A floor is judged as it stands; a
//     day figure that is a floor for a reason outside this session
//     (another session's model, a sweep that did not cover every session)
//     is said on the day's own records, not as an unknown. An error never
//     stops anything: the stage then has no opinion.
//   - nothing.
//
// It never answers allow or ask and never changes the pipeline's permission
// decision. In shadow mode it prints nothing: a stop is recorded once per
// session and cap as decision shadow, would deny, and a warning is only
// recorded.
//
// On a tool call the figure should hold the message that issued the call,
// whose transcript row Claude Code may write only after the hook starts.
// So on a session's first tool call, and on a call whose session or day
// figure is at or past the warning point of a cap in force, the stage
// waits up to 250 ms for that row before it judges (waitIssuing). Every
// other call, a prompt, and a call in shadow mode judge at once.
//
// Without a budget in the policy the stage is one check: it reads nothing
// and writes nothing (TestNoBudgetTouchesNoSpendFile). It also has no
// opinion while a budget pause is in force, without a transcript path
// (rules explain, the try box), without a session id, and without a state
// dir to keep its figures and marks in.
//
// The texts are fixed sentences that carry two amounts and nothing else:
// no path, no command, no prompt, nothing a model wrote.

// budgetDeadline bounds the counting of one call, well inside the hook's
// watchdog (DecideTimeout). What was read by then is kept and the next
// call goes on from there. A variable so tests can make it pass.
var budgetDeadline = 1500 * time.Millisecond

// issuingWait bounds the wait for the issuing row (waitIssuing), and
// issuingPoll is the pause between two folds of that wait.
const (
	issuingWait = 250 * time.Millisecond
	issuingPoll = 5 * time.Millisecond
)

// issuingWaitFor is the longest wait for the issuing row: issuingWait, or
// the test's own value.
func (e Env) issuingWaitFor() time.Duration {
	if e.budgetWait != 0 {
		return e.budgetWait
	}
	return issuingWait
}

// testBudgetWork, when set (tests only), runs each time the stage goes
// past its checks and is about to touch the filesystem.
var testBudgetWork func()

// budgetNote is one budget record a call owes (kind budget, R13).
type budgetNote struct {
	Event, Scope string
	Spent, Cap   int64
	Floor        string
	Temporary    string
	Shadow       bool // recorded in shadow mode; a stop there is decision shadow, would deny
}

// budgetResult is the stage's answer for one call.
type budgetResult struct {
	stop    *Output      // the stop or the block; nil when the call goes on
	message string       // the warning to put on the pipeline's answer
	notes   []budgetNote // the records to write
}

// ride puts the stage's warning and records on the pipeline's answer. The
// answer itself is not changed: a warning alone is an Output with nothing
// but the systemMessage.
func (b budgetResult) ride(out *Output, m meta) (*Output, meta) {
	m.Budget = b.notes
	if b.message == "" {
		return out, m
	}
	if out == nil {
		return &Output{SystemMessage: b.message}, m
	}
	o := *out
	o.SystemMessage = b.message
	return &o, m
}

// budgetStage judges the call's session against the budget. prompt is true
// for UserPromptSubmit. It recovers its own panics: a fault in the counting
// is no opinion, never an ask on every call.
func budgetStage(in Input, env Env, lp loadedPolicy, prompt bool) (b budgetResult) {
	v, ok := lp.Policy.Budget(in.SessionID)
	if !ok {
		return budgetResult{} // no budget: the one check, and no file work
	}
	if v.Paused || in.TranscriptPath == "" || env.StateDir == "" || !manifest.ValidSessionID(in.SessionID) {
		return budgetResult{}
	}
	defer func() {
		if recover() != nil {
			b = budgetResult{}
		}
	}()
	if testBudgetWork != nil {
		testBudgetWork()
	}
	shadow := lp.shadow()
	temps := activity.JoinTemporary(v.Temporary)
	caps := spend.Caps{Session: v.SessionMicro, Day: v.DayMicro, WarnPerMille: v.WarnPerMille}
	o := spend.Options{
		StateDir: env.StateDir, ProjectsDir: env.ProjectsDir, Now: env.now, Loc: env.loc,
		Deadline: time.Now().Add(budgetDeadline),
		// The day figure is asked for with a session cap alone too: a fold
		// without it gives its messages to no ledger, and every later sweep
		// would count the session again from its start (R24).
		WantDay: true,
		Sweep:   prompt,
	}
	// A tool call looks for the row of the message that issued it, which
	// may land after the hook starts (see waitIssuing). Shadow mode stops
	// nothing, so it neither looks nor waits.
	look := !prompt && !shadow && in.ToolUseID != ""
	if look {
		o.ToolUseID = in.ToolUseID
	}
	note := func(n budgetNote) {
		n.Temporary, n.Shadow = temps, shadow
		b.notes = append(b.notes, n)
	}
	unknown := func(cause spend.Cause, spent int64) {
		if spend.Mark(env.StateDir, "unknown:"+in.SessionID) {
			note(budgetNote{Event: activity.BudgetUnknown, Scope: activity.ScopeSession, Spent: spent, Cap: caps.Session, Floor: cause.String()})
		}
	}
	fig, err := spend.Fold(o, in.TranscriptPath)
	switch {
	case err == nil:
	case prompt && errors.Is(err, spend.ErrNoTranscript):
		// A session's first prompt: its transcript is not written yet and
		// it has spent nothing. The day may be spent all the same.
		if caps.Day <= 0 {
			return b
		}
		if fig, err = spend.Today(o); err != nil {
			return b
		}
	default:
		unknown(spend.CauseOf(err), 0)
		return b
	}
	if look && !fig.ToolUseRead && (!counted(fig) || spend.Near(fig, caps)) {
		fig = waitIssuing(o, in.TranscriptPath, fig, env.issuingWaitFor())
	}
	// A floor belongs to the figure it is about. The session's own (its
	// files could not be counted whole) is recorded once per session, as an
	// unknown record, and stands on the session's records. What only the
	// day's figure suffers from (another session's model without a list
	// price, a sweep that did not finish) is no floor of this session: it
	// stands on the day's stop and warn records and in today's figure
	// (spend.Today), and makes no unknown record, which is always about a
	// session (scope session).
	own, day := fig.SessionFloor, fig.Floor
	if own != 0 {
		unknown(own, fig.Session)
	}
	floorOf := func(scope string) string {
		if scope == spend.ScopeDay {
			return day.String()
		}
		return own.String()
	}
	if verdict := spend.Judge(fig, caps); verdict.Event == spend.EventStop {
		n := budgetNote{Event: activity.BudgetStop, Scope: verdict.Scope, Spent: verdict.Spent, Cap: verdict.Cap, Floor: floorOf(verdict.Scope)}
		if shadow {
			if spend.Mark(env.StateDir, budgetKey("shadow-stop", verdict.Scope, in.SessionID, fig.Date)) {
				note(n)
			}
			return b
		}
		note(n)
		b.stop = budgetStop(verdict, prompt)
		return b
	}
	if prompt {
		return b // a warning rides on a tool call's answer, never on a prompt
	}
	// Each cap has its own warning: the session's does not hide the day's.
	for _, c := range [2]spend.Caps{{Session: caps.Session, WarnPerMille: caps.WarnPerMille}, {Day: caps.Day, WarnPerMille: caps.WarnPerMille}} {
		w := spend.Judge(fig, c)
		if w.Event != spend.EventWarn || !spend.Mark(env.StateDir, budgetKey("warn", w.Scope, in.SessionID, fig.Date)) {
			continue
		}
		note(budgetNote{Event: activity.BudgetWarn, Scope: w.Scope, Spent: w.Spent, Cap: w.Cap, Floor: floorOf(w.Scope)})
		if shadow {
			continue
		}
		if b.message != "" {
			b.message += " "
		}
		b.message += budgetWarnText(w)
	}
	return b
}

// counted reports whether the figure holds any message of the session.
func counted(fig spend.Figure) bool {
	for _, r := range fig.Rows {
		if r.Messages > 0 {
			return true
		}
	}
	return false
}

// waitIssuing is the wait for the issuing row (R48). Claude Code writes
// the transcript row of the message that issued a tool call while the
// PreToolUse hook runs: about 90 to 95 ms after a fast hook starts
// (capture B2, Claude Code 2.1.347). A call judged before it lands is
// judged on every message but the one that issued it, so a stop comes one
// model call late, and a session's first message, often its costliest, is
// not seen by its first call. The stage waits only where that message can
// matter: on the session's first tool call (no message counted yet) and
// on a call whose session or day figure is at or past the warning point
// of a cap in force (spend.Near). Every other call judges at once.
//
// It folds the session again, issuingPoll apart, until the fold says the
// row is read, for at most wait and never past o.Deadline, and returns the
// latest figure. A row that does not come by then is late, not missing:
// the figure is judged as it stands, with no floor. A fold that fails ends
// the wait with the figure the fold before gave.
func waitIssuing(o spend.Options, transcriptPath string, fig spend.Figure, wait time.Duration) spend.Figure {
	end := time.Now().Add(wait)
	if !o.Deadline.IsZero() && o.Deadline.Before(end) {
		end = o.Deadline
	}
	for !fig.ToolUseRead {
		left := time.Until(end)
		if left <= 0 {
			break
		}
		time.Sleep(min(issuingPoll, left))
		next, err := spend.Fold(o, transcriptPath)
		if err != nil {
			break
		}
		fig = next
	}
	return fig
}

// budgetKey is the once-mark of an event for one session and cap: the
// session's cap once per session, the day's once per session and day.
func budgetKey(event, scope, sessionID, date string) string {
	if scope == spend.ScopeDay {
		return event + ":day:" + date + ":" + sessionID
	}
	return event + ":session:" + sessionID
}

// budgetStop is the answer for a session at or over a cap: on a tool call
// a deny with continue false and a stopReason, on a prompt a block. Both
// are the shapes captured from Claude Code 2.1.346, with nothing added.
func budgetStop(v spend.Verdict, prompt bool) *Output {
	if prompt {
		return &Output{Decision: "block", Reason: "watchdeck: " + budgetReached(v) + ", so this prompt was not sent. " +
			"To go on, raise the budget on watchdeck's Home page, or run `watchdeck rules budget extend <dollars>` in a terminal."}
	}
	no := false
	return &Output{
		Continue: &no,
		StopReason: "watchdeck: " + budgetReached(v) + ". " +
			"To go on, the person raises it on watchdeck's Home page, or with `watchdeck rules budget extend <dollars>` in a terminal.",
		HookSpecificOutput: Specific{
			HookEventName: "PreToolUse", PermissionDecision: Deny,
			PermissionDecisionReason: budgetDenyReason,
		},
	}
}

// budgetDenyReason is the deny reason of a stopped tool call (the tool
// result's text).
const budgetDenyReason = "watchdeck: spend budget reached; this call was not run and the turn ends here."

// budgetReached says which cap was reached, with the cap and the figure.
func budgetReached(v spend.Verdict) string {
	if v.Scope == spend.ScopeDay {
		return "today's $" + money.FormatUSD(v.Cap) + " spend budget is used up (about $" + money.FormatUSD(v.Spent) + " across every session today, at API list prices)"
	}
	return "this session reached its $" + money.FormatUSD(v.Cap) + " spend budget (about $" + money.FormatUSD(v.Spent) + " so far, at API list prices)"
}

// budgetWarnText is the systemMessage of a warning.
func budgetWarnText(v spend.Verdict) string {
	if v.Scope == spend.ScopeDay {
		return "watchdeck: today's sessions have used about $" + money.FormatUSD(v.Spent) + " of the day's $" + money.FormatUSD(v.Cap) + " spend budget (at API list prices)."
	}
	return "watchdeck: this session has used about $" + money.FormatUSD(v.Spent) + " of its $" + money.FormatUSD(v.Cap) + " spend budget (at API list prices)."
}

// promptBudget is the budget stage for UserPromptSubmit: a prompt in a
// session at or over a cap is blocked before any model call. Nothing else
// is ever printed for a prompt. It loads the policy (the cache: two stats
// when no policy file exists) and recovers its own panics.
func promptBudget(in Input, env Env) (out *Output, m meta) {
	defer func() {
		if recover() != nil {
			out, m = nil, meta{}
		}
	}()
	if in.TranscriptPath == "" || env.StateDir == "" || !manifest.ValidSessionID(in.SessionID) {
		return nil, meta{}
	}
	cwd := in.Cwd
	if cwd == "" {
		cwd = env.Home
	}
	b := budgetStage(in, env, loadPolicy(env, cwd), true)
	return b.stop, meta{Budget: b.notes, BudgetStop: b.stop != nil}
}

// budgetRecord is the activity line for one budget note: the base fields,
// the tool's name on a tool call (none on a prompt, which is how the two
// are told apart) and the budget's own six. It never holds the command,
// the tool's input or a reason. The working directory is shown with the
// home directory as ~: no run joins this record.
func budgetRecord(in Input, n budgetNote, home string) activity.Record {
	r := baseRecord(in, activity.KindBudget)
	r.Cwd = tildeHome(r.Cwd, home)
	if in.HookEventName != EventUserPromptSubmit {
		r.ToolName = activity.BudgetTool(in.ToolName)
	}
	r.Event, r.Scope = n.Event, n.Scope
	r.SpentMicro, r.CapMicro = n.Spent, n.Cap
	r.Floor, r.Temporary = n.Floor, n.Temporary
	if n.Shadow {
		r.Shadow = true
		if n.Event == activity.BudgetStop {
			r.Decision, r.Would = activity.DecisionShadow, Deny
		}
	}
	return r
}

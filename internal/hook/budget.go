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
//     per session, with scope session. With a day cap, a day figure that
//     is a floor for a reason outside this session (another session's
//     model, a sweep that did not cover every session): once per day, with
//     scope day. A floor is judged as it stands. An error never stops
//     anything: the stage then has no opinion.
//   - nothing.
//
// It never answers allow or ask and never changes the pipeline's permission
// decision. In shadow mode it prints nothing: a stop is recorded once per
// session and cap as decision shadow, would deny, and a warning is only
// recorded.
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
	// A floor belongs to the figure it is about. The session's own (its
	// files could not be counted whole) is recorded once per session and
	// stands on the session's records. What only the day's figure suffers
	// from (another session's model without a list price, a sweep that did
	// not finish) is no floor of this session: with a day cap it is
	// recorded once per day, with scope day, and stands on the day's
	// records; without one it concerns nothing that is judged.
	own, day := fig.SessionFloor, fig.Floor
	if own != 0 {
		unknown(own, fig.Session)
	}
	if caps.Day > 0 && day&^own != 0 && spend.Mark(env.StateDir, "unknown:day:"+fig.Date) {
		note(budgetNote{Event: activity.BudgetUnknown, Scope: activity.ScopeDay, Spent: fig.Day, Cap: caps.Day, Floor: day.String()})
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
			"Only the person can raise it: on watchdeck's Home page, or with `watchdeck rules budget extend <dollars>` in a terminal.",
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

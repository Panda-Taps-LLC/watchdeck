package rulebook

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/claudesettings"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/money"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/settings"
)

// The spend budget in the inbox (Plan 11; DESIGN section 21). The hook
// writes one activity record of kind budget each time the budget warns,
// stops a session or cannot count. Here those records become inbox items,
// the Home actions on them become temporaries in the user policy file,
// and every change of the budget resolves the items it answers.
//
// An item's id is readable, so repeats fold into one item:
//
//	budget:session:<session id>   a warn or a stop about one session's cap
//	budget:day:<local date>       a warn or a stop about the day's cap
//	budget:unknown:<session id>   the spend could not be counted (or the
//	                              local date when the record names no
//	                              session)
//
// Unlike every other kind, a budget item comes back: it is open while a
// record of its id is newer than the newest resolution of that id still in
// force. So "allow more" closes it, and the hook's next stop of the same
// session opens it again under the same id. A day item is not listed after
// its date, and no budget item is older than DefaultInboxWindow. A dismiss
// suppresses nothing later: every budget stop reads the same, so a
// signature would silence the budget for good.
//
// Because times decide what is open, two rules keep a wrong time from
// making an item that no answer closes. A record stamped more than
// budgetSkew after the clock is left out: the hook stamps a record with
// the time it writes it. And a resolution of a budget item is never
// stamped before the record it answers (ResolutionTS), so a record a few
// seconds ahead of the clock (a clock that was set back) is closed by one
// answer.

// ItemBudget is the inbox kind for the spend budget.
const ItemBudget ItemKind = "budget"

const (
	budgetIDPrefix = "budget:"
	budgetWhat     = "Spend budget"
	budgetDate     = "2006-01-02"
	// budgetSkew is how far after the clock a record's time may be and
	// still make an item. The hook and the reader share one machine's
	// clock, so a record ahead of it means the clock was set back, or the
	// line was not the hook's.
	budgetSkew = time.Minute
	// budgetToolMax is the longest tool name an item shows, in bytes (a
	// tool's name is at most that long); a longer one in a record is shown
	// as activity.BudgetToolOther.
	budgetToolMax = 128
	// budgetFloorOther stands in an item's floor for every word of a
	// record's floor that is not one of budgetFloorWords.
	budgetFloorOther = "other"
)

// budgetFloorWords are the cause words the hook writes in a record's floor:
// the names internal/spend gives its causes (TestBudgetFloorWordsAreSpends
// keeps the two lists the same). An item shows these and no other word.
var budgetFloorWords = [...]string{
	"unpriced", "skipped_line", "skipped_usage", "deadline",
	"no_transcript", "unreadable", "day_incomplete", "outside",
}

func knownFloorWord(w string) bool {
	for _, k := range budgetFloorWords {
		if w == k {
			return true
		}
	}
	return false
}

// inboxClock is the clock of the budget items and of the resolutions the
// budget writers append, when the caller gives none (InboxInput.Now,
// Input.Now); tests replace it.
var inboxClock = time.Now

// ResolutionTS is the time a resolution of it written at now carries (RFC
// 3339 with nanoseconds, UTC): now, except for a budget item whose newest
// record is not older than now. A budget item is open while a record is
// newer than its newest resolution, so its resolution is stamped one
// nanosecond after the record it answers at the earliest; a record up to
// budgetSkew ahead of the clock is then closed by one answer all the same.
// Every caller that resolves a budget item with Resolve passes this as the
// resolution's TS; the budget writers here do.
func ResolutionTS(it Item, now time.Time) string {
	if it.Kind == ItemBudget && !it.TS.Before(now) {
		now = it.TS.Add(time.Nanosecond)
	}
	return now.UTC().Format(time.RFC3339Nano)
}

// BudgetItem is what a budget item says beyond the base fields. It holds
// numbers and fixed words only: never a command, a prompt or a path.
type BudgetItem struct {
	// Event is warn, stop or unknown; Scope the cap it concerns, session
	// or day ("" on an unknown that names none). Both are the newest
	// record's.
	Event string `json:"event"`
	Scope string `json:"scope"`
	// Date is the local day of a day-scope item, "2006-01-02".
	Date string `json:"date,omitempty"`
	// SpentMicro and CapMicro are the newest record's amounts in
	// micro-dollars, the cap with the extras then in force; SpentUSD and
	// CapUSD are the same as decimal dollars without a sign ("" for a cap
	// of zero).
	SpentMicro int64  `json:"spent_micro"`
	CapMicro   int64  `json:"cap_micro"`
	SpentUSD   string `json:"spent_usd"`
	CapUSD     string `json:"cap_usd"`
	// Floor is why the figure is a floor, as cause words: those of
	// budgetFloorWords (unpriced, skipped_line, …) and "other" for anything
	// else a record held; empty when the figure is whole. Never null.
	Floor []string `json:"floor"`
	// Prompt is true when the newest record is a prompt block; false for a
	// tool call, and then Tool is the tool's name ("other" for a name the
	// record could not carry or one over budgetToolMax bytes).
	Prompt bool   `json:"prompt"`
	Tool   string `json:"tool,omitempty"`
	// ExtraMicro is what "allow more for this session" adds (R28): the
	// session cap as the user file has it for a session item, a tenth of
	// the day cap (policy.DayExtraDefault) for a day item. It is 0, and
	// ExtraUSD "", when no extra can be offered: an unknown item, an item
	// that names no session, a cap the user file no longer has.
	ExtraMicro int64  `json:"extra_micro"`
	ExtraUSD   string `json:"extra_usd"`

	// set: the user file has a budget, so it can be paused.
	set bool
	// sessions: see Sessions. Not in the JSON.
	sessions []BudgetSession
}

// BudgetSession is one session an open budget item is about, and whether
// one of that session's open records is a stop.
type BudgetSession struct {
	ID   string
	Stop bool
}

// Sessions are the sessions an open warn or stop item is about, sorted by
// id: a session item's own session; for a day item, each session with an
// open stop record when the item says stop, else each session with an open
// record. A day cap stops every session that runs on, so one day item can
// be about several sessions while it names one (Item.SessionID). An
// unknown item is about none.
func (b *BudgetItem) Sessions() []BudgetSession {
	if b == nil {
		return nil
	}
	return slices.Clone(b.sessions)
}

// budgetSessions is Sessions for the open records of one item; last is
// the newest of them.
func budgetSessions(open []budgetRecord, last activity.Record) []BudgetSession {
	if last.Event == activity.BudgetUnknown {
		return nil
	}
	var out []BudgetSession
	at := map[string]int{}
	for _, rec := range open {
		r := rec.r
		stop := r.Event == activity.BudgetStop
		if !manifest.ValidSessionID(r.SessionID) || r.Event == activity.BudgetUnknown || (last.Event == activity.BudgetStop && !stop) {
			continue
		}
		if i, seen := at[r.SessionID]; seen {
			out[i].Stop = out[i].Stop || stop
			continue
		}
		at[r.SessionID] = len(out)
		out = append(out, BudgetSession{ID: r.SessionID, Stop: stop})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// budgetRecord is one budget record of the activity log with its time.
type budgetRecord struct {
	ts time.Time
	r  activity.Record
}

// budgetFold collects the budget records per item id.
type budgetFold struct {
	now   time.Time
	loc   *time.Location
	byID  map[string][]budgetRecord
	dates map[string]string
}

func newBudgetFold(now time.Time, loc *time.Location) *budgetFold {
	if loc == nil {
		loc = time.Local
	}
	return &budgetFold{now: now, loc: loc, byID: map[string][]budgetRecord{}, dates: map[string]string{}}
}

// add takes one record of kind budget. A record ValidBudget refuses (a
// hand-written line), one shadow mode only observed, one older than
// DefaultInboxWindow, one stamped more than budgetSkew after the clock and
// a day-scope one of an earlier local day are left out.
func (f *budgetFold) add(r activity.Record) {
	if activity.ValidBudget(r) != nil || r.Shadow {
		return
	}
	t, err := time.Parse(time.RFC3339Nano, r.TS)
	if err != nil || t.Before(f.now.Add(-DefaultInboxWindow)) || t.After(f.now.Add(budgetSkew)) {
		return
	}
	date := t.In(f.loc).Format(budgetDate)
	today := f.now.In(f.loc).Format(budgetDate)
	var id string
	switch {
	case r.Event == activity.BudgetUnknown && r.SessionID != "":
		id = budgetIDPrefix + activity.BudgetUnknown + ":" + r.SessionID
	case r.Event == activity.BudgetUnknown:
		if date < today {
			return
		}
		id = budgetIDPrefix + activity.BudgetUnknown + ":" + date
	case r.Scope == activity.ScopeDay:
		if date < today {
			return
		}
		id = budgetIDPrefix + activity.ScopeDay + ":" + date
		f.dates[id] = date
	default:
		id = budgetIDPrefix + activity.ScopeSession + ":" + r.SessionID
	}
	f.byID[id] = append(f.byID[id], budgetRecord{ts: t, r: r})
}

// items are the open budget items: per id, the records newer than the
// newest resolution in force. The newest of them gives the event, the
// amounts and the time. The session and the project come from the record
// that opened the item, the oldest open one; when the item says stop, from
// the oldest open stop, so that it names a session that was stopped and
// not one whose warning happened to come first (for a day item that is the
// session an extra goes to: the hook writes one day warning per session).
// The user policy file is read once, for the amounts an extra would add; a
// file that cannot be read offers none.
func (f *budgetFold) items(p paths.Paths, live map[string][]Resolution) []Item {
	if len(f.byID) == 0 {
		return nil
	}
	var user *manifest.Budget
	if pf, _, err := policy.LoadFile(p.OverridesFile()); err == nil {
		user = pf.Budget
	}
	var out []Item
	for id, recs := range f.byID {
		var cutoff time.Time
		for _, rs := range live[id] {
			if t, err := time.Parse(time.RFC3339Nano, rs.TS); err == nil && t.After(cutoff) {
				cutoff = t
			}
		}
		var open []budgetRecord
		for _, rec := range recs {
			if rec.ts.After(cutoff) {
				open = append(open, rec)
			}
		}
		if len(open) == 0 {
			continue
		}
		sort.SliceStable(open, func(i, j int) bool { return open[i].ts.Before(open[j].ts) })
		first, last := open[0].r, open[len(open)-1].r
		if last.Event == activity.BudgetStop {
			for _, rec := range open {
				if rec.r.Event == activity.BudgetStop {
					first = rec.r
					break
				}
			}
		}
		tool := last.ToolName
		if len(tool) > budgetToolMax {
			tool = activity.BudgetToolOther
		}
		b := &BudgetItem{
			Event: last.Event, Scope: last.Scope, Date: f.dates[id],
			SpentMicro: last.SpentMicro, CapMicro: last.CapMicro, SpentUSD: money.FormatUSD(last.SpentMicro),
			Floor: floorWords(last.Floor), Prompt: tool == "", Tool: tool, set: user != nil,
			sessions: budgetSessions(open, last),
		}
		if b.CapMicro > 0 {
			b.CapUSD = money.FormatUSD(b.CapMicro)
		}
		if user != nil && b.Event != activity.BudgetUnknown && manifest.ValidSessionID(first.SessionID) {
			switch {
			case b.Scope == activity.ScopeSession:
				b.ExtraMicro = user.SessionMicro
			case b.Scope == activity.ScopeDay && user.DayMicro > 0:
				b.ExtraMicro = policy.DayExtraDefault(user.DayMicro)
			}
		}
		if b.ExtraMicro > 0 {
			b.ExtraUSD = money.FormatUSD(b.ExtraMicro)
		}
		agent := first.AgentType
		if agent == "" {
			agent = first.AgentID
		}
		out = append(out, Item{
			ID: id, Kind: ItemBudget, TS: open[len(open)-1].ts.UTC(), Harness: activity.DefaultHarness(last.Harness),
			SessionID: first.SessionID, Agent: agent, Project: projectOf(first.Cwd, p.Home),
			What: budgetWhat, Why: budgetWhy(b.Event, b.Scope), Authority: authorityHook, Budget: b,
		})
	}
	return out
}

// floorWords splits a record's floor (words joined by one space or one
// comma) into its words; never nil. Only the words of budgetFloorWords are
// kept; whatever else the record holds becomes one budgetFloorOther at the
// end, so the item still says the figure is a floor.
func floorWords(s string) []string {
	out := []string{}
	other := false
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' }) {
		if knownFloorWord(w) {
			out = append(out, w)
		} else {
			other = true
		}
	}
	if other {
		out = append(out, budgetFloorOther)
	}
	return out
}

// budgetWhy is the item's sentence for the CLI's list; the dashboard has
// its own.
func budgetWhy(event, scope string) string {
	switch {
	case event == activity.BudgetStop && scope == activity.ScopeDay:
		return "today's spend budget was reached; sessions are stopped"
	case event == activity.BudgetStop:
		return "this session reached its spend budget and was stopped"
	case event == activity.BudgetWarn && scope == activity.ScopeDay:
		return "most of today's spend budget is used"
	case event == activity.BudgetWarn:
		return "this session has used most of its spend budget"
	}
	return "the spend could not be counted in full"
}

// budgetAllowFor is AllowFor for a budget item: nothing for an unknown
// item or when the user file has no budget any more; else session when an
// extra can be offered, and 1h (the pause).
func budgetAllowFor(it Item) []string {
	b := it.Budget
	if b == nil || b.Event == activity.BudgetUnknown || !b.set {
		return nil
	}
	var out []string
	if b.ExtraMicro > 0 && manifest.ValidSessionID(it.SessionID) {
		out = append(out, AllowSession)
	}
	return append(out, AllowHour)
}

// budgetAllowRefusal is the sentence for a budget item AllowBudget does
// not take for forWord.
func budgetAllowRefusal(it Item, forWord string) string {
	b := it.Budget
	switch {
	case b == nil || b.Event == activity.BudgetUnknown:
		return "the spend could not be counted; there is nothing here to allow"
	case !b.set:
		return "no budget is set any more; there is nothing here to allow"
	case forWord == AllowSession && !manifest.ValidSessionID(it.SessionID):
		return "this item names no session; pause the budget for an hour instead"
	case forWord == AllowSession:
		return "your policy file no longer has that cap; pause the budget for an hour or set a new cap"
	}
	return "there is nothing here to allow for a while"
}

// BudgetResult is what a change of the budget did: the write of the user
// policy file, the ids of the temporaries it added, and the ids of the
// inbox items it resolved (never null).
type BudgetResult struct {
	Write        policy.BudgetWrite
	TemporaryIDs []string
	Resolved     []string
}

// budgetAct is one change of the budget and the resolutions of the inbox
// items it answers, under the settings lock (claudesettings.Locked, the
// lock the inbox's undo holds) and, inside write, the policy file's lock:
// the settings lock first, then the policy lock (R26). Either lock held
// elsewhere, or a write the policy refuses, returns the error with nothing
// written.
//
// The open budget items are listed before the write, by the clock and in
// the zone of in (Input.Now, Input.Loc). own, when set, is the id of the
// item a Home action was taken on. It must still be open in that listing:
// an item that was answered since the caller listed it (a second click, a
// second process) is ErrAllowRefused with nothing written, so one item
// never adds two extras; an inbox that cannot be listed is that listing's
// error, with nothing written either. own gets an allow resolution naming
// the temporaries the write added, so Undo ends exactly those. Every
// other open item answers(it, w) accepts gets a plain acknowledge. Without
// own, listing the inbox is best effort: when it cannot be listed the
// budget is still changed and nothing is resolved. Each resolution is
// stamped ResolutionTS of the item it answers. A resolution that cannot
// be appended after the write is an error that says the budget was
// changed.
func budgetAct(in Input, own string, write func() (policy.BudgetWrite, error), answers func(it Item, w policy.BudgetWrite) bool) (BudgetResult, error) {
	out := BudgetResult{TemporaryIDs: []string{}, Resolved: []string{}}
	stateDir := in.Paths.StateDir
	now := in.Now
	if now.IsZero() {
		now = inboxClock()
	}
	err := claudesettings.Locked(stateDir, func() error {
		var open []Item
		var ownItem *Item
		items, err := Open(InboxInput{Paths: in.Paths, Now: now, Loc: in.Loc})
		if err != nil && own != "" {
			return err
		}
		for i := range items {
			if items[i].Kind != ItemBudget {
				continue
			}
			open = append(open, items[i])
			if items[i].ID == own {
				ownItem = &items[i]
			}
		}
		if own != "" && ownItem == nil {
			return allowRefused{"this item is no longer open; it was answered already"}
		}
		w, err := write()
		if err != nil {
			return err
		}
		out.Write = w
		for _, t := range w.Added {
			out.TemporaryIDs = append(out.TemporaryIDs, t.ID)
		}
		resolve := func(it Item, r Resolution) error {
			r.ID, r.TS = it.ID, ResolutionTS(it, now)
			if err := Resolve(stateDir, r); err != nil {
				return fmt.Errorf("rulebook: the budget was changed, but the inbox could not be updated: %w", err)
			}
			out.Resolved = append(out.Resolved, r.ID)
			return nil
		}
		if ownItem != nil {
			if err := resolve(*ownItem, Resolution{Action: ResolveAllow, TemporaryIDs: out.TemporaryIDs}); err != nil {
				return err
			}
		}
		for _, it := range open {
			if it.ID == own || answers == nil || !answers(it, w) {
				continue
			}
			if err := resolve(it, Resolution{Action: ResolveAcknowledge}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// budgetStopOrWarn reports a budget item that is a warn or a stop.
func budgetStopOrWarn(it Item) bool {
	return it.Budget != nil && it.Budget.Event != activity.BudgetUnknown
}

// BudgetSet changes the user file's budget (policy.SetBudget) and, when
// that changed the file, resolves the open warn and stop items the change
// answers: those about the session cap when p sets it, those about the day
// cap when p sets it, and the warns when p sets the warning threshold. A
// session that is still over its new cap is stopped again by the hook, and
// that record opens its item again.
func BudgetSet(in Input, p policy.BudgetPatch) (BudgetResult, error) {
	return budgetAct(in, "", func() (policy.BudgetWrite, error) {
		return policy.SetBudget(in.Paths.OverridesFile(), p)
	}, func(it Item, w policy.BudgetWrite) bool {
		if !w.Changed || !budgetStopOrWarn(it) {
			return false
		}
		b := it.Budget
		return (p.Session != nil && b.Scope == activity.ScopeSession) ||
			(p.Day != nil && b.Scope == activity.ScopeDay) ||
			(p.Warn != nil && b.Event == activity.BudgetWarn)
	})
}

// BudgetOff removes the budget and its temporaries (policy.ClearBudget)
// and resolves every open budget item, the unknown ones too.
func BudgetOff(in Input) (BudgetResult, error) {
	return budgetAct(in, "", func() (policy.BudgetWrite, error) {
		return policy.ClearBudget(in.Paths.OverridesFile())
	}, func(Item, policy.BudgetWrite) bool { return true })
}

// BudgetExtend raises the budget for one session by micro micro-dollars
// (policy.AddBudgetExtra) and resolves the open warn and stop items that
// name that session: its session item, and a day item that names it.
func BudgetExtend(in Input, sessionID string, micro int64) (BudgetResult, error) {
	return budgetAct(in, "", func() (policy.BudgetWrite, error) {
		return policy.AddBudgetExtra(in.Paths.OverridesFile(), sessionID, micro)
	}, func(it Item, _ policy.BudgetWrite) bool { return budgetStopOrWarn(it) && it.SessionID == sessionID })
}

// BudgetPause switches the budget off for every session for d
// (policy.PauseBudget) and resolves every open warn and stop item.
func BudgetPause(in Input, d time.Duration) (BudgetResult, error) {
	return budgetAct(in, "", func() (policy.BudgetWrite, error) {
		return policy.PauseBudget(in.Paths.OverridesFile(), d)
	}, func(it Item, _ policy.BudgetWrite) bool { return budgetStopOrWarn(it) })
}

// BudgetResume ends every budget pause (policy.ResumeBudget). It answers
// no inbox item.
func BudgetResume(in Input) (BudgetResult, error) {
	return budgetAct(in, "", func() (policy.BudgetWrite, error) {
		return policy.ResumeBudget(in.Paths.OverridesFile())
	}, nil)
}

// AllowBudget is Home's allow on a budget item (R15, R28): for
// AllowSession, one extra of it.Budget.ExtraMicro for the session the item
// names (for a day item that says stop, the session of its oldest open
// stop; see items); for AllowHour, a pause of the budget for an hour, for
// every session. The item gets an allow resolution naming the temporary,
// so Undo ends exactly that temporary; the other items the write answers
// (BudgetExtend, BudgetPause) get a plain acknowledge. An item AllowFor
// does not offer forWord for, and one that is no longer open when the
// settings lock is held, is ErrAllowRefused and nothing is written.
func AllowBudget(in Input, it Item, forWord string) (BudgetResult, error) {
	if it.Kind != ItemBudget {
		return BudgetResult{}, errors.New("rulebook: not a budget item")
	}
	if forWord != AllowSession && forWord != AllowHour {
		return BudgetResult{}, errors.New("rulebook: allow for session or 1h")
	}
	if err := allowRefusal(it, forWord); err != nil {
		return BudgetResult{}, err
	}
	path := in.Paths.OverridesFile()
	if forWord == AllowSession {
		session, micro := it.SessionID, it.Budget.ExtraMicro
		return budgetAct(in, it.ID, func() (policy.BudgetWrite, error) {
			return policy.AddBudgetExtra(path, session, micro)
		}, func(o Item, _ policy.BudgetWrite) bool { return budgetStopOrWarn(o) && o.SessionID == session })
	}
	return budgetAct(in, it.ID, func() (policy.BudgetWrite, error) {
		return policy.PauseBudget(path, time.Hour)
	}, func(o Item, _ policy.BudgetWrite) bool { return budgetStopOrWarn(o) })
}

// BudgetForSpecs are the lengths a budget pause takes. A budget pause is
// for every session, so there is no session spelling.
const BudgetForSpecs = "1h or 8h"

// BudgetFor reads a budget pause's length: "1h" (also for ""), or "8h".
func BudgetFor(spec string) (time.Duration, error) {
	switch spec {
	case "", "1h":
		return time.Hour, nil
	case "8h":
		return 8 * time.Hour, nil
	}
	return 0, errors.New("rulebook: pause the budget for " + BudgetForSpecs)
}

// BudgetStatus is the user policy file's budget and the budget temporaries
// in force, as `rules budget` and GET /api/budget show them. The caps are
// the user file's own: without a project file's lowering and without any
// session's extras. Amounts are micro-dollars and, beside them, decimal
// dollars without a sign ("" for a cap that is not set).
type BudgetStatus struct {
	// Set is false when the user file has no budget block, cannot be read
	// or does not parse (then Error says why, in the parser's value-free
	// words).
	Set          bool   `json:"set"`
	SessionMicro int64  `json:"session_micro"`
	SessionUSD   string `json:"session_usd"`
	DayMicro     int64  `json:"day_micro"`
	DayUSD       string `json:"day_usd"`
	// WarnPercent is the warning threshold in force, 1..99 (80 when the
	// file gives none); 0 without a budget.
	WarnPercent int `json:"warn_percent"`
	// PausedUntil is when the pause in force ends (RFC 3339, UTC), "" when
	// the budget is not paused.
	PausedUntil string `json:"paused_until"`
	// Temporaries are the extras and the pause in force, in file order;
	// never null.
	Temporaries []BudgetTemporary `json:"temporaries"`
	Error       string            `json:"error"`
}

// BudgetTemporary is one budget temporary in force.
type BudgetTemporary struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`    // budget_extra | budget_pause
	Session    string `json:"session"` // an extra's session; "" for the pause
	ExtraMicro int64  `json:"extra_micro"`
	ExtraUSD   string `json:"extra_usd"`
	Until      string `json:"until"` // RFC 3339, UTC
	Sentence   string `json:"sentence"`
}

// BudgetNow reads the user policy file and reports its budget at now. It
// writes nothing.
func BudgetNow(in Input, now time.Time) BudgetStatus {
	st := BudgetStatus{Temporaries: []BudgetTemporary{}}
	path := in.Paths.OverridesFile()
	f, _, err := policy.LoadFile(path)
	if err != nil {
		// LoadFile names the file by its absolute path; the status names
		// it under ~ as `rules budget --json` and GET /api/budget do
		st.Error = err.Error()
		if full := manifest.DisplayPath(path) + ": "; strings.HasPrefix(st.Error, full) {
			st.Error = manifest.DisplayPath(tilde(path, in.Paths.Home)) + ": " + st.Error[len(full):]
		}
		return st
	}
	if f.Budget == nil {
		return st
	}
	b := *f.Budget
	st.Set, st.SessionMicro, st.DayMicro, st.WarnPercent = true, b.SessionMicro, b.DayMicro, b.WarnPerMille()/10
	if b.SessionMicro > 0 {
		st.SessionUSD = money.FormatUSD(b.SessionMicro)
	}
	if b.DayMicro > 0 {
		st.DayUSD = money.FormatUSD(b.DayMicro)
	}
	for _, t := range f.Temporary {
		if !t.Active(now) || (t.Kind != manifest.TempBudgetExtra && t.Kind != manifest.TempBudgetPause) {
			continue
		}
		v := BudgetTemporary{ID: t.ID, Kind: t.Kind, Session: t.Session, Until: t.Until.UTC().Format(time.RFC3339), Sentence: temporarySentence(t)}
		if t.Kind == manifest.TempBudgetExtra {
			v.ExtraMicro, v.ExtraUSD = t.ExtraMicro, money.FormatUSD(t.ExtraMicro)
		} else if v.Until > st.PausedUntil {
			st.PausedUntil = v.Until
		}
		st.Temporaries = append(st.Temporaries, v)
	}
	return st
}

// BudgetAnyToolHook reports whether one of the settings files Claude Code
// reads here registers watchdeck's hook for every tool (a PreToolUse group
// with matcher * or none). Only then is the budget checked on every tool
// call; without it, it is checked at each prompt and on the tools already
// registered (R17). It only reads; a file it cannot read counts as
// registering nothing.
func BudgetAnyToolHook(in Input) bool {
	need := settings.Extra{Pre: []string{settings.MatcherAnyTool}}
	for _, l := range claudesettings.Locate(in.Paths, in.ProjectRoot) {
		if _, missing, err := settings.ExtraStatus(l.Path, need); err == nil && len(missing) == 0 {
			return true
		}
	}
	return false
}

// BudgetWatchWarning is one sentence for a user file that has a budget
// while no settings file registers the hook for every tool, "" otherwise.
// It is a warning only (the search-hook precedent): the budget is still
// checked at each prompt and on every tool that is registered.
func BudgetWatchWarning(in Input) string {
	if f, _, err := policy.LoadFile(in.Paths.OverridesFile()); err != nil || f.Budget == nil {
		return ""
	}
	if BudgetAnyToolHook(in) {
		return ""
	}
	return "The budget is checked at each prompt and on the tools already watched, not on every tool yet; run " + paths.BinaryName + " enforce install again so it covers every tool."
}

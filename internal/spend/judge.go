package spend

// Caps are the budget as one session sees it, in micro-dollars: a cap of 0
// is not set. WarnPerMille is the share of a cap at which to warn, in
// thousandths (800 is 80%); a value outside 1 to 999 means no warning.
type Caps struct {
	Session, Day Micro
	WarnPerMille int
}

// The events and scopes of a Verdict. They are the words of the activity
// record of kind budget.
const (
	EventWarn = "warn"
	EventStop = "stop"

	ScopeSession = "session"
	ScopeDay     = "day"
)

// Verdict is what a figure means under the caps. Event is "" (nothing to
// do), EventWarn or EventStop; Scope says which cap, Spent and Cap are that
// cap's figure and amount.
type Verdict struct {
	Event, Scope string
	Spent, Cap   Micro
}

// Judge compares a figure with the caps. It is pure. A cap is reached when
// the figure is at or over it: that is a stop, the session cap looked at
// first. Otherwise a figure at or over WarnPerMille thousandths of a cap is
// a warning, again the session's first. A figure that is a floor is judged
// as it stands.
func Judge(f Figure, c Caps) Verdict {
	if c.Session > 0 && f.Session >= c.Session {
		return Verdict{Event: EventStop, Scope: ScopeSession, Spent: f.Session, Cap: c.Session}
	}
	if c.Day > 0 && f.Day >= c.Day {
		return Verdict{Event: EventStop, Scope: ScopeDay, Spent: f.Day, Cap: c.Day}
	}
	if c.WarnPerMille < 1 || c.WarnPerMille > 999 {
		return Verdict{}
	}
	if c.Session > 0 && f.Session >= share(c.Session, c.WarnPerMille) {
		return Verdict{Event: EventWarn, Scope: ScopeSession, Spent: f.Session, Cap: c.Session}
	}
	if c.Day > 0 && f.Day >= share(c.Day, c.WarnPerMille) {
		return Verdict{Event: EventWarn, Scope: ScopeDay, Spent: f.Day, Cap: c.Day}
	}
	return Verdict{}
}

// share is the smallest amount that is at least perMille thousandths of
// cap: cap*perMille/1000 rounded up, computed without overflow.
func share(cap Micro, perMille int) Micro {
	p := Micro(perMille)
	q, rem := cap/1000, cap%1000
	n := q*p + rem*p/1000
	if rem*p%1000 != 0 {
		n++
	}
	return n
}

package ui

import (
	"sync"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/money"
	"github.com/Panda-Taps-LLC/watchdeck/internal/spend"
)

// Today's figure for GET /api/budget (Plan 11, R18): what every session
// has cost today at API list prices, from spend.Today with a sweep, so it
// covers sessions no hook call has counted. The dashboard computes it at
// most once per todayMaxAge, when a request asks and the one it has is
// older or was computed on another local day; requests in between get the
// one it has. It is not computed
// without a budget (nothing would read it, and the sweep writes state for
// every session of the day) and never under --no-transcripts, when the
// dashboard reads no transcript. The dashboard only counts: it writes the
// spend state the hook also writes, and never a budget record.

const (
	// todayMaxAge is how long a computed figure is served.
	todayMaxAge = 15 * time.Second
	// todayDeadline bounds one computation; what was read is kept and the
	// next one goes on (the figure is then a floor, and says so).
	todayDeadline = 2 * time.Second
	// pruneEvery is how often the spend state is pruned after the start.
	pruneEvery = 24 * time.Hour
)

// The one-word reasons for an absent figure (budgetJSON.TodayReason).
const (
	todayNoBudget      = "no_budget"
	todayNoTranscripts = "no_transcripts"
	todayUnavailable   = "unavailable"
)

// todayCache is the figure last computed. mu is held across a computation,
// so two requests never sweep at once.
type todayCache struct {
	mu     sync.Mutex
	have   bool
	at     time.Time // Options.Now when fig was computed
	fig    spend.Figure
	err    error
	pruned time.Time // Options.Now of the last spend.Prune
}

// todayFigure is today's figure, or nil and the reason there is none.
// budgetSet is whether the user file has a budget.
func (s *Server) todayFigure(budgetSet bool) (*todayJSON, string) {
	switch {
	case s.opts.NoTranscripts:
		return nil, todayNoTranscripts
	case !budgetSet:
		return nil, todayNoBudget
	}
	c := &s.today
	c.mu.Lock()
	defer c.mu.Unlock()
	now := s.opts.Now()
	if !c.have || now.Sub(c.at) >= todayMaxAge || now.Before(c.at) || !sameLocalDay(c.at, now, s.opts.Local) {
		if now.Sub(c.pruned) >= pruneEvery {
			s.pruneSpendLocked(now)
		}
		c.fig, c.err = spend.Today(spend.Options{
			StateDir:    s.opts.Paths.StateDir,
			ProjectsDir: s.opts.Paths.ClaudeProjectsDir(),
			Now:         now,
			Loc:         s.opts.Local,
			Deadline:    time.Now().Add(todayDeadline), // the wall clock: spend checks it against time.Now
			Sweep:       true,
		})
		c.have, c.at = true, now
	}
	if c.err != nil {
		return nil, todayUnavailable
	}
	floor := c.fig.Floor.Words()
	if floor == nil {
		floor = []string{}
	}
	return &todayJSON{
		Date: c.fig.Date, SpentMicro: c.fig.Day, SpentUSD: money.FormatUSD(c.fig.Day),
		Floor: floor, Incomplete: c.fig.Floor&(spend.DayIncomplete|spend.Deadline) != 0,
		AsOf: c.at.UTC().Format(time.RFC3339),
	}, ""
}

// sameLocalDay reports whether a and b fall on one day in loc (time.Local
// when nil). A figure computed on another day is not served: just after
// midnight it would name the day before, while the inbox, listed by the
// same clock and zone, already lists the new one. The comparison is of
// the times, not of the figure's Date, so a figure that could not be
// computed (it has no date) is cached the same way.
func sameLocalDay(a, b time.Time, loc *time.Location) bool {
	if loc == nil {
		loc = time.Local
	}
	ay, am, ad := a.In(loc).Date()
	by, bm, bd := b.In(loc).Date()
	return ay == by && am == bm && ad == bd
}

// pruneSpend removes the spend state nothing has touched for eight days
// (spend.Prune: only the package's own files, only inside its dir). Serve
// calls it once at the start; after that a figure's computation does, once
// a day. A missing dir is nothing to do.
func (s *Server) pruneSpend() {
	s.today.mu.Lock()
	defer s.today.mu.Unlock()
	s.pruneSpendLocked(s.opts.Now())
}

func (s *Server) pruneSpendLocked(now time.Time) {
	s.today.pruned = now
	_ = spend.Prune(s.opts.Paths.StateDir, now) // best effort: the state is a cache
}

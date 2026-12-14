package policy

import (
	"math"
	"sort"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
)

// Spend budget (Plan 11). The user policy file's budget: block caps what a
// session and a local day may spend at API list prices; the hook stops a
// session that reaches a cap. This file holds what a policy says about the
// budget (Budget) and the writers of the block and its temporaries
// (budgetwrite.go). It knows nothing about counting: internal/spend counts
// and this package never imports it.

// BudgetView is the budget as one session sees it at the policy's load
// time (NewAt's now).
type BudgetView struct {
	// SessionMicro and DayMicro are the caps in micro-dollars, 0 for a cap
	// that is not set. The session cap is the user file's, lowered by the
	// project file's when that is lower; every budget extra in force for
	// this session is then added to both caps that are set.
	SessionMicro, DayMicro int64
	// WarnPerMille is the warning threshold in thousandths of a cap (800
	// when the file gives none).
	WarnPerMille int
	// Paused is true while a budget pause is in force: the budget is off
	// for every session.
	Paused bool
	// Temporary lists the ids of the budget temporaries in force for this
	// session (the pause, this session's extras), sorted; nil when none.
	Temporary []string
}

// mergeBudget is the budget NewAt keeps: the user file's block with its
// session cap lowered by the project file's (never raised, never created).
// A project file cannot give a person a budget, raise the session cap, set
// the day cap or move the warning threshold; each of those is reported
// through warn (`policy check` prints them). The comparison is with the cap
// in the user file, before any extra.
func mergeBudget(user, project *manifest.Budget, warn func(field, reason string)) *manifest.Budget {
	if project != nil {
		if project.DayMicro != 0 {
			warn("budget.day", "only the user file can set a day budget")
		}
		if project.WarnPercent != 0 {
			warn("budget.warn", "only the user file can set the warning threshold")
		}
		switch {
		case project.SessionMicro == 0:
		case user == nil:
			warn("budget.session", "applies only when your own file sets a budget")
		case user.SessionMicro != 0 && project.SessionMicro > user.SessionMicro:
			warn("budget.session", "higher than yours; a project file can only lower it")
		}
	}
	if user == nil {
		return nil
	}
	b := *user
	if project != nil && project.SessionMicro != 0 && (b.SessionMicro == 0 || project.SessionMicro < b.SessionMicro) {
		b.SessionMicro = project.SessionMicro
	}
	return &b
}

// Budget is the spend budget as the session with sessionID sees it; ok is
// false when the user file has no budget (a nil policy, no file, a file
// that did not parse, or a file without the block). A project file never
// makes ok true.
//
// The view already holds everything the caller needs to judge a figure:
// the project's lowering of the session cap, and the extras in force for
// this session added to each cap that is set (several extras add up; an
// extra never turns a cap that is not set into one). A session id that is
// empty or not a valid id matches no extra. While a pause is in force the
// caps are still reported and Paused is true.
func (p *Policy) Budget(sessionID string) (v BudgetView, ok bool) {
	if p == nil || p.budget == nil {
		return BudgetView{}, false
	}
	v = BudgetView{SessionMicro: p.budget.SessionMicro, DayMicro: p.budget.DayMicro, WarnPerMille: p.budget.WarnPerMille()}
	var extra int64
	for _, t := range p.temps {
		switch t.Kind {
		case manifest.TempBudgetPause:
			v.Paused = true
			v.Temporary = append(v.Temporary, t.ID)
		case manifest.TempBudgetExtra:
			if sessionID == "" || t.Session != sessionID || t.ExtraMicro <= 0 {
				continue
			}
			extra = addMicro(extra, t.ExtraMicro)
			v.Temporary = append(v.Temporary, t.ID)
		}
	}
	if v.SessionMicro != 0 {
		v.SessionMicro = addMicro(v.SessionMicro, extra)
	}
	if v.DayMicro != 0 {
		v.DayMicro = addMicro(v.DayMicro, extra)
	}
	sort.Strings(v.Temporary)
	return v, true
}

// addMicro adds two non-negative amounts and stops at the largest int64:
// a pile of extras can make a cap very large, never small or negative.
func addMicro(a, b int64) int64 {
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}

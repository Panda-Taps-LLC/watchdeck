// Package report builds `watchdeck report`: what Claude Code did on this
// machine over the last days, read from its transcripts alone (DESIGN
// section 25). It needs no setup, no session index and no activity log, it
// opens transcripts read-only and it writes nothing.
//
// Every API message is counted once across all sessions, on the local day of
// its first row: a fork copies its parent's messages with their ids, so a sum
// of per-session totals would count them twice. Tool calls, refusals and
// findings are counted once per tool use id for the same reason.
//
// The package does no init-time work: cmd/watchdeck links it and is also the
// hook binary.
package report

import (
	"cmp"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/mapmodel"
	"github.com/Panda-Taps-LLC/watchdeck/internal/pricing"
	"github.com/Panda-Taps-LLC/watchdeck/internal/projectscope"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// MaxDays bounds Options.Days.
const MaxDays = 365

// Options says what to read.
type Options struct {
	ProjectsDir string
	Home        string
	Now         time.Time
	Days        int // calendar days in Now's location, today included
	// Progress, when set, is told how much will be read before reading.
	Progress func(sessions int, bytes int64)
}

// Report is the whole answer. Text from transcripts (project paths, model
// names) is made printable here, so every surface is safe to print.
type Report struct {
	From     string `json:"from"` // first and last local day, 2006-01-02
	To       string `json:"to"`
	Days     int    `json:"days"`
	PricesOf string `json:"prices_of"`
	Sessions int    `json:"sessions"`
	Projects int    `json:"projects"`
	Calls    int    `json:"tool_calls"`
	Spend    Spend  `json:"spend"`
	// Partial: some rows or files could not be read, so counts are floors.
	Partial     bool      `json:"partial"`
	UnreadFiles int       `json:"unread_files,omitempty"`
	ByDay       []Day     `json:"by_day"`
	ByProject   []Project `json:"by_project"`
	ByModel     []Model   `json:"by_model"`
	RuleMatches []Match   `json:"rule_matches"`
	Refused     []Refused `json:"refused"`
	Secrets     []Secret  `json:"secrets"`
}

// Spend is an amount at list price. Floor is set when tokens without a list
// price are left out of USD (UnpricedTokens) or rows could not be read.
type Spend struct {
	USD            float64 `json:"usd"`
	Tokens         int64   `json:"tokens"`
	UnpricedTokens int64   `json:"unpriced_tokens,omitempty"`
	Floor          bool    `json:"floor"`
}

type Day struct {
	Date string `json:"date"`
	Spend
}

type Project struct {
	Name     string `json:"name"`
	Sessions int    `json:"sessions"`
	Spend
}

type Model struct {
	Name string `json:"name"`
	// Listed: the price table names the model, so the name is public.
	Listed bool `json:"listed"`
	Spend
}

// Match is one built-in rule and the past calls it matches at its default.
type Match struct {
	Rule        string `json:"rule"` // "<pack>/<id>"
	Action      string `json:"action"`
	Description string `json:"description"`
	Calls       int    `json:"calls"`
}

// Refused counts the calls one party refused. By is one of the session
// map's words: deny_rule, classifier, hook, blocked. A person's own "No" is
// not counted: how a transcript records it has not been verified.
type Refused struct {
	By    string `json:"by"`
	Calls int    `json:"calls"`
}

// Secret is one kind of secret-shaped string and where it was last seen. It
// never holds the string.
type Secret struct {
	Label       string    `json:"label"`
	Places      int       `json:"places"`
	Sessions    int       `json:"sessions"`
	LastSeen    time.Time `json:"last_seen"`
	LastProject string    `json:"last_project"`
	LastSession string    `json:"last_session"`
}

// Build reads the window's sessions and adds them up.
func Build(o Options) (*Report, error) {
	loc := o.Now.Location()
	y, m, d := o.Now.Date()
	from := time.Date(y, m, d-o.Days+1, 0, 0, 0, 0, loc)
	to := time.Date(y, m, d+1, 0, 0, 0, 0, loc)
	// a relative dir would lose the subagent files and the model-calls
	// records, which are checked against the resolved projects dir
	if abs, err := filepath.Abs(o.ProjectsDir); err == nil && o.ProjectsDir != "" {
		o.ProjectsDir = abs
	}
	files, err := transcript.ModifiedSince(o.ProjectsDir, from, nil)
	if err != nil && !errors.Is(err, transcript.ErrUnlisted) {
		return nil, err
	}
	r := &Report{Days: o.Days, From: from.Format(time.DateOnly), To: o.Now.Format(time.DateOnly), PricesOf: pricing.TableDate, Partial: err != nil}
	// oldest first, so a fork's copied messages count for the parent
	slices.Reverse(files)
	if o.Progress != nil {
		var n int64
		for i := range files {
			n += files[i].Main.Size
			for _, f := range files[i].SubagentFiles {
				n += f.Size
			}
		}
		o.Progress(len(files), n)
	}
	r.merge(files, readAll(files, o.Home, from, to), o, from)
	return r, nil
}

// readAll reads the sessions on every processor; the result keeps the order
// of files, so the sums do not depend on which finished first.
func readAll(files []transcript.SessionFiles, home string, from, to time.Time) []*session {
	out := make([]*session, len(files))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), 8, max(len(files), 1)) {
		wg.Go(func() {
			for i := range next {
				out[i] = readSession(&files[i], home, from, to)
			}
		})
	}
	for i := range files {
		next <- i
	}
	close(next)
	wg.Wait()
	return out
}

type msgKey struct{ id, model string }

type counted struct {
	message
	project, day int
}

func (r *Report) merge(files []transcript.SessionFiles, ss []*session, o Options, from time.Time) {
	loc := o.Now.Location()
	for i := range o.Days {
		r.ByDay = append(r.ByDay, Day{Date: from.AddDate(0, 0, i).Format(time.DateOnly)})
	}
	dayAt := map[string]int{}
	for i := range r.ByDay {
		dayAt[r.ByDay[i].Date] = i
	}
	projectAt := map[string]int{}
	msgAt := map[msgKey]int{}
	var msgs []counted
	calls, refused := map[string]bool{}, map[string]bool{}
	type seenKey struct{ pattern, where, ref string }
	found := map[seenKey]bool{}
	matchAt, refusedAt, secretAt := map[string]int{}, map[string]int{}, map[string]int{}
	for i, s := range ss {
		r.UnreadFiles += s.unread
		r.Partial = r.Partial || s.usageLost
		if len(s.messages)+len(s.calls) == 0 {
			continue
		}
		name := s.cwd
		if name == "" {
			name = filepath.Base(files[i].ProjectDir)
		}
		pi, ok := projectAt[name]
		if !ok {
			pi = len(r.ByProject)
			projectAt[name] = pi
			r.ByProject = append(r.ByProject, Project{Name: manifest.Printable(projectscope.Display(name, o.Home))})
		}
		r.Sessions++
		r.ByProject[pi].Sessions++
		for _, m := range s.messages {
			k := msgKey{m.use.ID, m.use.Model}
			if at, dup := msgAt[k]; dup {
				if total(m.use) > total(msgs[at].use) {
					msgs[at].use = m.use
				}
				continue
			}
			msgAt[k] = len(msgs)
			msgs = append(msgs, counted{m, pi, dayAt[m.ts.In(loc).Format(time.DateOnly)]})
		}
		for _, c := range s.calls {
			if c.id != "" {
				if calls[c.id] {
					continue
				}
				calls[c.id] = true
			}
			r.Calls++
			for _, h := range c.hits {
				id := h.Pack + "/" + h.Rule
				at, ok := matchAt[id]
				if !ok {
					at = len(r.RuleMatches)
					matchAt[id] = at
					r.RuleMatches = append(r.RuleMatches, Match{Rule: id, Action: string(h.Action), Description: h.Description})
				}
				r.RuleMatches[at].Calls++
			}
		}
		for _, f := range s.refusals {
			if f.who == mapmodel.AuthorityUser || refused[f.id] {
				continue
			}
			refused[f.id] = true
			at, ok := refusedAt[f.who]
			if !ok {
				at = len(r.Refused)
				refusedAt[f.who] = at
				r.Refused = append(r.Refused, Refused{By: f.who})
			}
			r.Refused[at].Calls++
		}
		here := map[string]bool{}
		for _, f := range s.findings {
			k := seenKey{f.pattern, f.where, f.ref}
			if found[k] {
				continue
			}
			found[k] = true
			at, ok := secretAt[f.pattern]
			if !ok {
				at = len(r.Secrets)
				secretAt[f.pattern] = at
				r.Secrets = append(r.Secrets, Secret{Label: f.label})
			}
			x := &r.Secrets[at]
			x.Places++
			if !here[f.pattern] {
				here[f.pattern] = true
				x.Sessions++
			}
			if !f.ts.Before(x.LastSeen) {
				x.LastSeen, x.LastProject, x.LastSession = f.ts, r.ByProject[pi].Name, s.id
			}
		}
	}
	modelAt := map[string]int{}
	for _, m := range msgs {
		at, ok := modelAt[m.use.Model]
		if !ok {
			at = len(r.ByModel)
			modelAt[m.use.Model] = at
			_, listed := pricing.Lookup(m.use.Model, "")
			r.ByModel = append(r.ByModel, Model{Name: manifest.Printable(m.use.Model), Listed: listed})
		}
		for _, s := range []*Spend{&r.Spend, &r.ByDay[m.day].Spend, &r.ByProject[m.project].Spend, &r.ByModel[at].Spend} {
			s.add(m.use)
		}
	}
	r.Spend.Floor = r.Spend.Floor || r.Partial
	r.Projects = len(r.ByProject)
	slices.SortStableFunc(r.ByProject, func(a, b Project) int { return bySpend(a.Spend, b.Spend, a.Name, b.Name) })
	slices.SortStableFunc(r.ByModel, func(a, b Model) int { return bySpend(a.Spend, b.Spend, a.Name, b.Name) })
	slices.SortFunc(r.RuleMatches, func(a, b Match) int {
		// "ask" sorts before "log": what would have stopped comes first
		return cmp.Or(cmp.Compare(a.Action, b.Action), cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Rule, b.Rule))
	})
	slices.SortFunc(r.Refused, func(a, b Refused) int { return cmp.Or(cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.By, b.By)) })
	slices.SortFunc(r.Secrets, func(a, b Secret) int { return cmp.Or(b.LastSeen.Compare(a.LastSeen), cmp.Compare(a.Label, b.Label)) })
}

func bySpend(a, b Spend, an, bn string) int {
	return cmp.Or(cmp.Compare(b.USD, a.USD), cmp.Compare(b.Tokens, a.Tokens), cmp.Compare(an, bn))
}

func total(m tally.MsgUsage) int64 {
	return m.Input + m.Output + m.CacheRead + m.CacheWrite5m + m.CacheWrite1h
}

func (s *Spend) add(m tally.MsgUsage) {
	n := total(m)
	s.Tokens = min(s.Tokens+n, tally.MaxTotal)
	usd, ok := tally.USD(tally.ModelUsage{Model: m.Model, Variant: m.Variant, Input: m.Input, Output: m.Output, CacheRead: m.CacheRead, CacheWrite5m: m.CacheWrite5m, CacheWrite1h: m.CacheWrite1h})
	if !ok {
		s.UnpricedTokens = min(s.UnpricedTokens+n, tally.MaxTotal)
		s.Floor = true
		return
	}
	s.USD += usd
}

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

	"github.com/Panda-Taps-LLC/watchdeck/internal/leakscan"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/mapmodel"
	"github.com/Panda-Taps-LLC/watchdeck/internal/pricing"
	"github.com/Panda-Taps-LLC/watchdeck/internal/projectscope"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rules"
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
	// AskCalls counts the calls that match a rule that asks, each once
	// however many rules it matches.
	AskCalls int `json:"ask_calls"`
	// PowerShellCalls counts the calls of the PowerShell tool, which the
	// built-in rules do not read: they know shell commands as Bash has them.
	PowerShellCalls int       `json:"powershell_calls,omitempty"`
	Refused         []Refused `json:"refused"`
	Secrets         []Secret  `json:"secrets"`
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

// Secret is one kind of secret-shaped string and the sessions that hold
// one, newest first. It never holds the string.
type Secret struct {
	Label    string     `json:"label"`
	Places   int        `json:"places"`
	Sessions []Sighting `json:"sessions"`
}

// Sighting is one session with a secret-shaped string in it. Where lists
// the kinds of text it was in: prompt, reply, input or result.
type Sighting struct {
	Session  string    `json:"session"`
	Project  string    `json:"project"`
	LastSeen time.Time `json:"last_seen"`
	Where    []string  `json:"where"`
}

// Build reads the window's sessions and adds them up.
func Build(o Options) (*Report, error) {
	win := window{loc: o.Now.Location(), first: dayNumber(o.Now.Date()) - int64(o.Days-1), days: o.Days}
	// noon of the day before the window: early enough whatever its clock did
	y, m, d := o.Now.Date()
	from := time.Date(y, m, d-o.Days, 12, 0, 0, 0, win.loc)
	// a relative dir would lose the subagent files and the model-calls
	// records, which are checked against the resolved projects dir
	if abs, err := filepath.Abs(o.ProjectsDir); err == nil && o.ProjectsDir != "" {
		o.ProjectsDir = abs
	}
	files, err := transcript.ModifiedSince(o.ProjectsDir, from, nil)
	if err != nil && !errors.Is(err, transcript.ErrUnlisted) {
		return nil, err
	}
	r := &Report{Days: o.Days, From: win.date(0), To: win.date(o.Days - 1), PricesOf: pricing.TableDate, Partial: err != nil}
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
	r.merge(files, readAll(files, o.Home, win), o, win)
	return r, nil
}

// readAll reads the sessions on every processor; the result keeps the order
// of files, so the sums do not depend on which finished first.
func readAll(files []transcript.SessionFiles, home string, w window) []*session {
	out := make([]*session, len(files))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), 8, max(len(files), 1)) {
		wg.Go(func() {
			for i := range next {
				out[i] = readSession(&files[i], home, w)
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

func (r *Report) merge(files []transcript.SessionFiles, ss []*session, o Options, win window) {
	unlisted := r.Partial   // whole sessions may be missing
	lossy := map[int]bool{} // projects with a session that lost tokens
	for i := range o.Days {
		r.ByDay = append(r.ByDay, Day{Date: win.date(i)})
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
			r.ByProject = append(r.ByProject, Project{Name: safeName(projectscope.Display(name, o.Home))})
		}
		if s.usageLost {
			lossy[pi] = true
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
			day, ok := win.day(m.ts)
			if !ok {
				continue // readSession keeps none outside the window
			}
			msgAt[k] = len(msgs)
			msgs = append(msgs, counted{m, pi, day})
		}
		for _, c := range s.calls {
			if c.id != "" {
				if calls[c.id] {
					continue
				}
				calls[c.id] = true
			}
			r.Calls++
			if c.powershell {
				r.PowerShellCalls++
			}
			asks := false
			for _, h := range c.hits {
				asks = asks || h.Action != rules.Log
				id := h.Pack + "/" + h.Rule
				at, ok := matchAt[id]
				if !ok {
					at = len(r.RuleMatches)
					matchAt[id] = at
					r.RuleMatches = append(r.RuleMatches, Match{Rule: id, Action: string(h.Action), Description: h.Description})
				}
				r.RuleMatches[at].Calls++
			}
			if asks {
				r.AskCalls++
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
		here := map[string]int{} // pattern -> this session's sighting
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
			si, ok := here[f.pattern]
			if !ok {
				si = len(x.Sessions)
				here[f.pattern] = si
				x.Sessions = append(x.Sessions, Sighting{Session: s.id, Project: r.ByProject[pi].Name})
			}
			g := &x.Sessions[si]
			if f.ts.After(g.LastSeen) {
				g.LastSeen = f.ts
			}
			if !slices.Contains(g.Where, f.where) {
				g.Where = append(g.Where, f.where)
			}
		}
	}
	modelAt := map[string]int{}
	for _, m := range msgs {
		// a listed model goes under the table's own name for it, so nothing a
		// transcript wrote into an id's suffix is printed
		name, listed := pricing.Canonical(m.use.Model)
		if !listed {
			name = m.use.Model
		}
		at, ok := modelAt[name]
		if !ok {
			at = len(r.ByModel)
			modelAt[name] = at
			if !listed {
				name = safeName(name)
			}
			r.ByModel = append(r.ByModel, Model{Name: name, Listed: listed})
		}
		for _, s := range []*Spend{&r.Spend, &r.ByDay[m.day].Spend, &r.ByProject[m.project].Spend, &r.ByModel[at].Spend} {
			s.add(m.use)
		}
	}
	if r.Partial {
		// which day and model the lost tokens belong to is not known; which
		// project is, unless whole sessions could not be listed
		r.Spend.Floor = true
		for i := range r.ByDay {
			r.ByDay[i].Floor = true
		}
		for i := range r.ByModel {
			r.ByModel[i].Floor = true
		}
		for i := range r.ByProject {
			r.ByProject[i].Floor = r.ByProject[i].Floor || unlisted || lossy[i]
		}
	}
	r.Projects = len(r.ByProject)
	slices.SortStableFunc(r.ByProject, func(a, b Project) int { return bySpend(a.Spend, b.Spend, a.Name, b.Name) })
	slices.SortStableFunc(r.ByModel, func(a, b Model) int { return bySpend(a.Spend, b.Spend, a.Name, b.Name) })
	slices.SortFunc(r.RuleMatches, func(a, b Match) int {
		// "ask" sorts before "log": what would have stopped comes first
		return cmp.Or(cmp.Compare(a.Action, b.Action), cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Rule, b.Rule))
	})
	slices.SortFunc(r.Refused, func(a, b Refused) int { return cmp.Or(cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.By, b.By)) })
	for i := range r.Secrets {
		slices.SortFunc(r.Secrets[i].Sessions, func(a, b Sighting) int {
			return cmp.Or(b.LastSeen.Compare(a.LastSeen), cmp.Compare(a.Session, b.Session))
		})
	}
	slices.SortFunc(r.Secrets, func(a, b Secret) int {
		return cmp.Or(b.Sessions[0].LastSeen.Compare(a.Sessions[0].LastSeen), cmp.Compare(a.Label, b.Label))
	})
}

// safeName is a project path or model name fit to print: unprintable
// characters replaced, and withheld whole when it is itself secret-shaped.
func safeName(s string) string {
	if len(leakscan.Scan(s)) > 0 {
		return "(name withheld: it looks like a secret)"
	}
	return manifest.Printable(s)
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

package report

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/mapmodel"
)

// Home is where a shared report points.
const Home = "https://github.com/Panda-Taps-LLC/watchdeck"

// Issues is where a person can say what is wrong or missing: watchdeck sends
// nothing by itself, so this is the only way to hear of it.
const Issues = Home + "/issues"

const (
	maxProjects = 8
	maxModels   = 8
	maxRules    = 8
	// sessions named per kind of secret
	maxSightings = 3
)

// WriteText prints the full report. It names projects and sessions, so it
// is for the person's own eyes; WriteShare is the one to post.
func (r *Report) WriteText(w io.Writer) {
	p := func(format string, a ...any) { fmt.Fprintf(w, format, a...) }
	p("Claude Code on this machine, %s\n\n", r.window())
	r.headline(p)
	p("\nBy project\n")
	r.projects(p)
	p("\nBy model\n")
	r.models(p, false)
	p("\nCalls that match watchdeck's built-in rules\n")
	r.matches(p)
	p("\nRefused calls\n")
	if len(r.Refused) == 0 {
		p("  none recorded\n")
	}
	for _, x := range r.Refused {
		p("  %6s  %s\n", count(x.Calls), refusedBy(x.By))
	}
	p("\nPossible secrets seen in sessions\n")
	if len(r.Secrets) == 0 {
		p("  none found\n")
	}
	for _, s := range r.Secrets {
		p("  %6s  %s, in %s\n", count(s.Places), s.Label, plural(len(s.Sessions), "session"))
		for i, g := range s.Sessions {
			if i == maxSightings {
				p("          and %s more\n", plural(len(s.Sessions)-i, "session"))
				break
			}
			p("          %s, %s, in %s\n            claude --resume %s\n", g.LastSeen.Local().Format("2 Jan"), g.Project, whereWords(g.Where), g.Session)
		}
	}
	if len(r.Secrets) > 0 {
		p("  Matched by shape, so an example key counts too. The keys themselves are not kept or shown.\n")
	}
	p("\n%s\n", r.fineprint())
	if r.UnreadFiles > 0 {
		p("%s could not be read.\n", plural(r.UnreadFiles, "session file"))
	}
	p("Read from this machine's transcripts; nothing was sent or saved.\n")
	setup := "be asked before risky calls, such as a download piped into a shell"
	if r.AskCalls > 0 {
		verb := "are"
		if r.AskCalls == 1 {
			verb = "is"
		}
		// rules that ask are listed first, the most frequent of them on top
		p("\n%s of the calls above %s the kind watchdeck asks you about first.\nMost often: %s\n", count(r.AskCalls), verb, r.RuleMatches[0].Description)
		setup = "be asked next time; it asks before changing anything"
	}
	p("\nNext:  watchdeck setup            %s\n", setup)
	p("       watchdeck report --share   the same numbers without names or paths (--copy: to the clipboard)\n")
	p("       watchdeck                  every session, live, in your browser\n")
	p("\nSomething wrong or missing? %s\n", Issues)
}

// WriteShare prints the version made to be posted. It is built only from
// numbers, dates, this program's own words, built-in rule descriptions and
// model names on the public price list; no text that came from a transcript
// reaches it. Possible secrets are left out on purpose: a post should not
// say that a transcript holds one.
func (r *Report) WriteShare(w io.Writer) {
	p := func(format string, a ...any) { fmt.Fprintf(w, format, a...) }
	p("My Claude Code, %s\n\n", r.window())
	r.headline(p)
	p("\nBy model\n")
	r.models(p, true)
	p("\nCalls that match watchdeck's built-in rules\n")
	r.matches(p)
	p("\n%s\n", r.fineprint())
	p("Made with watchdeck report: %s\n", Home)
}

func (r *Report) headline(p func(string, ...any)) {
	p("  %s   %s, %s, %s, %s tokens\n", r.Spend.amount(), plural(r.Sessions, "session"), plural(r.Projects, "project"), plural(r.Calls, "tool call"), short(r.Spend.Tokens))
	top := -1
	for i, d := range r.ByDay {
		if d.USD > 0 && (top < 0 || d.USD > r.ByDay[top].USD) {
			top = i
		}
	}
	if top >= 0 {
		p("  %s   busiest day %s, %s\n", r.bars(r.ByDay[top].USD), date(r.ByDay[top].Date, "2 Jan"), r.ByDay[top].amount())
	}
}

// bars is one block per day, scaled to the busiest; a day without spend is
// a dot. A window over 60 days is drawn as 60 bars at most.
func (r *Report) bars(top float64) string {
	const levels = "▁▂▃▄▅▆▇█"
	days := r.ByDay
	if len(days) > 60 {
		days = days[len(days)-60:]
	}
	blocks := []rune(levels)
	var b strings.Builder
	for _, d := range days {
		if d.USD <= 0 {
			b.WriteRune('·')
			continue
		}
		b.WriteRune(blocks[min(int(d.USD/top*float64(len(blocks))), len(blocks)-1)])
	}
	return b.String()
}

func (r *Report) projects(p func(string, ...any)) {
	for i, x := range r.ByProject {
		if i == maxProjects {
			var rest Spend
			for _, y := range r.ByProject[i:] {
				rest.USD += y.USD
				rest.Floor = rest.Floor || y.Floor
			}
			p("  %18s  %s more\n", rest.amount(), count(len(r.ByProject)-i))
			return
		}
		p("  %18s  %s (%s)\n", x.amount(), x.Name, plural(x.Sessions, "session"))
	}
}

// models lists the models; public folds every model the price list does not
// name into one line, since such a name can be private.
func (r *Report) models(p func(string, ...any), public bool) {
	var other Spend
	n, shown := 0, 0
	for _, x := range r.ByModel {
		if (public && !x.Listed) || shown == maxModels {
			n++
			other.USD += x.USD
			other.Tokens += x.Tokens
			other.UnpricedTokens += x.UnpricedTokens
			other.Floor = other.Floor || x.Floor
			continue
		}
		shown++
		p("  %18s  %s (%s tokens)\n", x.amount(), x.Name, short(x.Tokens))
	}
	if n > 0 {
		p("  %18s  %s (%s tokens)\n", other.amount(), plural(n, "other model"), short(other.Tokens))
	}
}

func (r *Report) matches(p func(string, ...any)) {
	if n := r.PowerShellCalls; n > 0 {
		defer p("  Not checked: %s, which the rules cannot read yet.\n", plural(n, "PowerShell command"))
	}
	if len(r.RuleMatches) == 0 {
		p("  none\n")
		return
	}
	for i, m := range r.RuleMatches {
		if i == maxRules {
			p("          and %s more\n", plural(len(r.RuleMatches)-i, "rule"))
			break
		}
		what := "note"
		if m.Action != "log" {
			what = "ask "
		}
		p("  %6s  %s  %s\n", count(m.Calls), what, m.Description)
	}
	p("  ask: with watchdeck set up, you are asked before such a call. note: it is only written down.\n  Matched on the text of the call, whether or not it ran.\n")
}

func (r *Report) window() string {
	return fmt.Sprintf("last %s (%s to %s)", plural(r.Days, "day"), date(r.From, "2 Jan 2006"), date(r.To, "2 Jan 2006"))
}

// fineprint goes with every amount, the shared one above all.
func (r *Report) fineprint() string {
	s := "Amounts are estimates at Anthropic's API list prices as read on " + r.PricesOf + ", not a bill: a subscription is billed differently."
	if r.Spend.UnpricedTokens > 0 {
		s += "\n\"at least\": " + short(r.Spend.UnpricedTokens) + " tokens are from models that list does not price."
	}
	if r.Partial {
		s += "\n\"at least\": some session data could not be read."
	}
	return s
}

// whereWords says in what kinds of text a string was seen, always in the
// same order.
func whereWords(where []string) string {
	var out []string
	for _, w := range [][2]string{{"prompt", "your prompt"}, {"reply", "a reply"}, {"input", "a tool's input"}, {"result", "a tool's result"}} {
		if slices.Contains(where, w[0]) {
			out = append(out, w[1])
		}
	}
	return strings.Join(out, " and ")
}

func refusedBy(who string) string {
	switch who {
	case mapmodel.AuthorityDenyRule:
		return "by a deny rule in Claude Code's settings"
	case mapmodel.AuthorityClassifier:
		return "by Claude Code's auto check"
	case mapmodel.AuthorityHook:
		return "by watchdeck or another add-on"
	}
	return "blocked, reason not recorded"
}

// amount is a figure in dollars. Tokens with no price at all give "no list
// price", never a zero.
func (s Spend) amount() string {
	if s.USD == 0 && s.UnpricedTokens > 0 {
		return "no list price"
	}
	sign := "≈ "
	if s.Floor {
		sign = "at least "
	}
	if s.USD > 0 && s.USD < 0.005 && !s.Floor {
		return "under $0.01"
	}
	whole, cents, _ := strings.Cut(strconv.FormatFloat(s.USD, 'f', 2, 64), ".")
	return sign + "$" + thousands(whole) + "." + cents
}

func count(n int) string { return thousands(strconv.Itoa(n)) }

func thousands(d string) string {
	for i := len(d) - 3; i > 0; i -= 3 {
		d = d[:i] + "," + d[i:]
	}
	return d
}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return count(n) + " " + one + "s"
}

// short writes a token count with three digits at most: 812, 9.4k, 167k, 1.2B.
func short(n int64) string {
	f, unit := float64(n), ""
	for _, u := range []string{"k", "M", "B", "T"} {
		if f < 999.5 {
			break
		}
		f, unit = f/1000, u
	}
	if unit != "" && f < 9.95 {
		return strconv.FormatFloat(f, 'f', 1, 64) + unit
	}
	return strconv.FormatFloat(f, 'f', 0, 64) + unit
}

func date(day, layout string) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return day
	}
	return t.Format(layout)
}

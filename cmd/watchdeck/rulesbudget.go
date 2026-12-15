package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/money"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
	"github.com/Panda-Taps-LLC/watchdeck/internal/spend"
)

// The spend budget on the command line (Plan 11): `rules budget` shows it
// and writes nothing; `rules budget set|off|extend|pause|resume` change the
// user policy file through rulebook (the settings lock, then the policy
// file's lock), after a confirm (--yes without a terminal), and close the
// inbox items they answer.
//
// The grammar is strict on purpose. A change is always behind a word that
// is the first argument after `budget`; with flags only the command reads.
// The hook's guard relies on that: it lets a model type the flags-only
// form and refuses any form with a word. So no flag here ever changes
// anything by itself, a word that is not a subcommand is a usage error,
// and flags are spelled out in full with two dashes (no single dash, no
// abbreviation).

// budgetClock is the clock of `rules budget`, of the status screen's Budget
// line and of doctor's budget check, and budgetZone the zone whose midnight
// starts the day of today's figure (nil is time.Local, the zone the hook
// counts in). Tests replace both.
var (
	budgetClock = time.Now
	budgetZone  *time.Location
)

// budgetInput is rulesInput with the budget's clock and zone: the user
// policy file, and the settings files Claude Code reads here.
func budgetInput() (rulebook.Input, error) {
	in, err := rulesInput()
	in.Now, in.Loc = budgetClock(), budgetZone
	return in, err
}

// rulesBudget is `rules budget …`.
func rulesBudget(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "set":
			return budgetSet(args[1:], stdout, stderr)
		case "off":
			return budgetOff(args[1:], stdout, stderr)
		case "extend":
			return budgetExtend(args[1:], stdout, stderr)
		case "pause":
			return budgetPause(args[1:], stdout, stderr)
		case "resume":
			return budgetResume(args[1:], stdout, stderr)
		}
		return rulesUsageErr(stderr, "budget: unknown subcommand %q (set, off, extend, pause or resume; alone it shows the budget)", args[0])
	}
	// flags only: this form reads and never writes
	asJSON := false
	for _, a := range args {
		switch {
		case a == "-h" || a == "--help":
			fmt.Fprint(stdout, rulesUsage)
			return 0
		case a == "--json" && !asJSON:
			asJSON = true
		case a == "--json":
			return rulesUsageErr(stderr, "budget: --json is given twice")
		case strings.HasPrefix(a, "-"):
			return rulesUsageErr(stderr, "unknown flag %q", a)
		default:
			return rulesUsageErr(stderr, "budget: a subcommand (set, off, extend, pause or resume) comes first, before any flag")
		}
	}
	return budgetShow(asJSON, stdout, stderr)
}

// budgetDoc is `rules budget --json`: rulebook.BudgetStatus (the user
// file's own budget and the temporaries in force), today's figure as the
// spend state has it, whether the hook is registered for every tool, and
// the file. Its keys are those of the dashboard's GET /api/budget, without
// the nonce and without the time the figure was computed.
type budgetDoc struct {
	rulebook.BudgetStatus
	Today *budgetToday `json:"today"`
	// TodayReason says why Today is null: "no_budget" (also for a policy
	// file that does not load), else "".
	TodayReason string `json:"today_reason"`
	AnyToolHook bool   `json:"any_tool_hook"`
	File        string `json:"file"`
}

// budgetToday is today's figure: every session's spend on this local day,
// at API list prices. Floor lists why the figure is a lower bound (never
// null); Incomplete is true when not every session is counted.
type budgetToday struct {
	Date       string   `json:"date"`
	SpentMicro int64    `json:"spent_micro"`
	SpentUSD   string   `json:"spent_usd"`
	Floor      []string `json:"floor"`
	Incomplete bool     `json:"incomplete"`
}

// budgetTodayFigure reads today's figure from the spend state and writes
// nothing: no sweep, so it holds what the hook and the dashboard have
// counted so far. A day nobody has counted is a figure of zero marked
// incomplete.
func budgetTodayFigure(hp paths.Paths, now time.Time) budgetToday {
	fig, _ := spend.Today(spend.Options{StateDir: hp.StateDir, ProjectsDir: hp.ClaudeProjectsDir(), Now: now, Loc: budgetZone})
	t := budgetToday{Date: fig.Date, SpentMicro: fig.Day, SpentUSD: money.FormatUSD(fig.Day), Floor: fig.Floor.Words(),
		Incomplete: fig.Floor&(spend.DayIncomplete|spend.Deadline) != 0}
	if t.Floor == nil {
		t.Floor = []string{}
	}
	return t
}

// counted reports whether the figure says anything: false for a day with
// nothing counted and not every session looked at.
func (t budgetToday) counted() bool { return t.SpentMicro > 0 || !t.Incomplete }

// amount is the figure in words: "$0.42", or "at least $0.42" for a floor.
func (t budgetToday) amount() string {
	if len(t.Floor) > 0 {
		return "at least $" + t.SpentUSD
	}
	return "$" + t.SpentUSD
}

// why says in words why the figure is a floor, "" when it is exact.
func (t budgetToday) why() string {
	var parts []string
	add := func(s string) {
		if !slices.Contains(parts, s) {
			parts = append(parts, s)
		}
	}
	for _, w := range t.Floor {
		switch w {
		case "day_incomplete":
			add("not every session is counted yet")
		case "unpriced":
			add("a model without a list price counts as nothing")
		case "deadline":
			add("the count ran out of time")
		default:
			add("some usage could not be read")
		}
	}
	return strings.Join(parts, "; ")
}

// budgetCaps is a budget in words: "session $5.00, day $20.00, warning at
// 80%", a cap that is not set left out.
func budgetCaps(sessionMicro, dayMicro int64, warnPercent int) string {
	var parts []string
	if sessionMicro > 0 {
		parts = append(parts, "session $"+money.FormatUSD(sessionMicro))
	}
	if dayMicro > 0 {
		parts = append(parts, "day $"+money.FormatUSD(dayMicro))
	}
	return strings.Join(append(parts, fmt.Sprintf("warning at %d%%", warnPercent)), ", ")
}

func budgetCapsOf(b manifest.Budget) string {
	return budgetCaps(b.SessionMicro, b.DayMicro, b.WarnPerMille()/10)
}

// budgetTemporaryLine is one extra or pause in force, with the command
// that ends it.
func budgetTemporaryLine(t rulebook.BudgetTemporary) string {
	if t.Kind == manifest.TempBudgetPause {
		return fmt.Sprintf("paused for every session until %s (%s; end it early with: %s rules budget resume)", localTime(t.Until), t.ID, paths.BinaryName)
	}
	return fmt.Sprintf("raised by $%s for session %s until %s (%s; end it early with: %s rules resume %s)", t.ExtraUSD, t.Session, localTime(t.Until), t.ID, paths.BinaryName, t.ID)
}

// budgetProjectLine says what the project file here does to the session
// cap, "" when it does nothing (a project file can only lower that cap, or
// give one to a budget that has a day cap alone).
func budgetProjectLine(hp paths.Paths, st rulebook.BudgetStatus) string {
	user, project, _ := policyFiles(hp)
	if project == "" {
		return ""
	}
	p, _, err := policy.Load(user, project)
	if err != nil {
		return fmt.Sprintf("in this project: unknown (the project's %s does not load; %s policy check says why)", manifest.ProjectOverridesFile, paths.BinaryName)
	}
	v, ok := p.Budget("")
	if !ok || v.SessionMicro == st.SessionMicro {
		return ""
	}
	how := "lowers it"
	if st.SessionMicro == 0 {
		how = "sets it"
	}
	return fmt.Sprintf("in this project: session $%s (the project's %s %s)", money.FormatUSD(v.SessionMicro), manifest.ProjectOverridesFile, how)
}

// budgetShow is `rules budget [--json]`. It only reads: the policy file,
// the settings files and the spend state.
func budgetShow(asJSON bool, stdout, stderr io.Writer) int {
	in, err := budgetInput()
	if err != nil {
		return rulesErr(stderr, err)
	}
	hp := in.Paths
	st := rulebook.BudgetNow(in, in.Now)
	doc := budgetDoc{BudgetStatus: st, TodayReason: "no_budget", AnyToolHook: rulebook.BudgetAnyToolHook(in), File: displayHome(hp.OverridesFile(), hp.Home)}
	if st.Set {
		today := budgetTodayFigure(hp, in.Now)
		doc.Today, doc.TodayReason = &today, ""
	}
	if asJSON {
		if code := writeJSON(stdout, stderr, doc); code != 0 {
			return code
		}
		if st.Error != "" {
			return 2
		}
		return 0
	}
	if st.Error != "" {
		return rulesErr(stderr, errors.New("budget: "+st.Error))
	}
	if !st.Set {
		fmt.Fprintf(stdout, "spend budget: off (set one with: %s rules budget set --session 5)\n", paths.BinaryName)
		return 0
	}
	fmt.Fprintf(stdout, "spend budget: %s\n", budgetCaps(st.SessionMicro, st.DayMicro, st.WarnPercent))
	if line := budgetProjectLine(hp, st); line != "" {
		fmt.Fprintln(stdout, line)
	}
	switch t := *doc.Today; {
	case !t.counted():
		fmt.Fprintf(stdout, "today (%s): nothing counted yet\n", t.Date)
	default:
		line := fmt.Sprintf("today (%s): %s", t.Date, t.amount())
		if st.DayMicro > 0 {
			line += " of $" + st.DayUSD
		}
		line += ", at API list prices"
		if why := t.why(); why != "" {
			line += " (" + why + ")"
		}
		fmt.Fprintln(stdout, line)
	}
	if len(st.Temporaries) == 0 {
		fmt.Fprintln(stdout, "no extra or pause in force")
	}
	for _, t := range st.Temporaries {
		fmt.Fprintln(stdout, budgetTemporaryLine(t))
	}
	if !budgetNote(stdout, in) {
		fmt.Fprintln(stdout, "every tool call is checked")
	}
	return 0
}

// budgetNote prints, as a warning only, that shadow mode is on (a stop is
// then only recorded; whole-branch review D3) and where the budget is not
// checked (R17): no hook at all, a hook not registered for every tool, the
// plugin's hooks, or no hook on UserPromptSubmit, both in the words of
// doctor's budget check (budgetShadowClause, budgetWhereNote). It reports
// whether it printed the second. Its callers have a budget: a show with
// one, and a set, extend, pause or resume that wrote one.
func budgetNote(stdout io.Writer, in rulebook.Input) bool {
	if on, err := policy.ShadowOn(in.Paths.OverridesFile()); err == nil && on {
		fmt.Fprintln(stdout, "Note:", budgetShadowClause())
	}
	w := budgetWhereNote(in.Paths)
	if w != "" {
		fmt.Fprintln(stdout, "Note:", w)
	}
	return w != ""
}

// budgetArgv is the arguments of one budget subcommand.
type budgetArgv struct {
	vals map[string]string // value flags that were given
	pos  []string
	yes  bool
}

// budgetTakes says what a value flag of sub takes.
func budgetTakes(sub, flag string) string {
	switch {
	case flag == "--warn":
		return "a whole percent from 1 to 99"
	case flag == "--for":
		return rulebook.BudgetForSpecs
	case sub == "extend":
		return "a session id"
	}
	return "a dollar amount such as 5 or 2.50, or the word off"
}

// budgetArgs reads the arguments of `rules budget <sub>`: --yes, the value
// flags in valued as "--name VALUE" or "--name=VALUE" (each at most once;
// a value is never empty and never starts with a dash), and positional
// words. Anything else that starts with a dash is an unknown flag: there
// is no single-dash spelling and no abbreviation. usage is the complaint,
// "" when the arguments are fine.
func budgetArgs(sub string, args []string, valued ...string) (a budgetArgv, usage string) {
	a.vals = map[string]string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--yes" {
			a.yes = true
			continue
		}
		name, val, eq := strings.Cut(arg, "=")
		if slices.Contains(valued, name) {
			if !eq && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				val = args[i+1]
				i++
			}
			if val == "" {
				return a, fmt.Sprintf("budget %s: %s takes %s", sub, name, budgetTakes(sub, name))
			}
			if _, twice := a.vals[name]; twice {
				return a, fmt.Sprintf("budget %s: %s is given twice", sub, name)
			}
			a.vals[name] = val
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return a, fmt.Sprintf("unknown flag %q", arg)
		}
		a.pos = append(a.pos, arg)
	}
	return a, ""
}

// budgetOnFile is the user policy file's budget block as written (nil for
// none); a file that does not load is an error.
func budgetOnFile(hp paths.Paths) (*manifest.Budget, error) {
	f, _, err := policy.LoadFile(hp.OverridesFile())
	if err != nil {
		return nil, fmt.Errorf("budget: %w", err)
	}
	return f.Budget, nil
}

func errNoBudget() error {
	return fmt.Errorf("budget: no budget is set (set one with: %s rules budget set --session 5)", paths.BinaryName)
}

func errLastCap() error {
	return fmt.Errorf("budget set: a budget needs a session cap or a day cap; to remove the budget run: %s rules budget off", paths.BinaryName)
}

// budgetConfirm asks before a budget write, as the sibling commands do;
// false means nothing may be written and the command exits 1.
func budgetConfirm(stdout, stderr io.Writer, yes bool) bool {
	c := newConsole(stdout, stderr, yes)
	ok, answered := c.ask("Apply? (a .bak-<ts> backup is written first)", true)
	if !answered {
		fmt.Fprintln(stdout, "Not applied: no terminal to confirm; rerun with --yes.")
		return false
	}
	if !ok {
		fmt.Fprintln(stdout, "Not applied.")
	}
	return ok
}

// budgetWrote prints what a budget write did, before its error if any: the
// file and its backup, and each inbox item the write answered.
func budgetWrote(stdout io.Writer, hp paths.Paths, res rulebook.BudgetResult) {
	if res.Write.Changed {
		fmt.Fprintln(stdout, "wrote", displayHome(hp.OverridesFile(), hp.Home))
		if res.Write.Backup != "" {
			fmt.Fprintln(stdout, "backup", displayHome(res.Write.Backup, hp.Home))
		}
	}
	for _, id := range res.Resolved {
		fmt.Fprintln(stdout, "closed inbox item", id)
	}
}

// budgetErr is the exit for a budget write that failed. A lock held by
// another watchdeck (policy.ErrPolicyBusy, the settings lock's timeout)
// arrives here as it is: nothing was written, and running the command
// again is safe.
func budgetErr(stderr io.Writer, err error) int {
	switch {
	case errors.Is(err, policy.ErrNoBudget):
		err = errNoBudget()
	case errors.Is(err, policy.ErrBudgetNoCap):
		err = errLastCap()
	}
	return rulesErr(stderr, err)
}

// budgetPercent reads a warning threshold: one or two digits, 1 to 99.
func budgetPercent(s string) (int, bool) {
	if len(s) == 0 || len(s) > 2 || s[0] == '0' {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, true
}

// budgetSet is rules budget set [--session USD|off] [--day USD|off]
// [--warn PCT] [--yes].
func budgetSet(args []string, stdout, stderr io.Writer) int {
	a, usage := budgetArgs("set", args, "--session", "--day", "--warn")
	if usage != "" {
		return rulesUsageErr(stderr, "%s", usage)
	}
	if len(a.pos) > 0 {
		return rulesUsageErr(stderr, "budget set: unexpected argument %q (the caps are flags: --session, --day)", a.pos[0])
	}
	var patch policy.BudgetPatch
	for _, name := range []string{"--session", "--day"} {
		v, given := a.vals[name]
		if !given {
			continue
		}
		var micro int64 // 0 removes the cap
		if v != "off" {
			m, err := money.ParseUSD(v)
			if err != nil {
				return rulesUsageErr(stderr, "budget set: %s takes %s (%s)", name, budgetTakes("set", name), money.USDRule)
			}
			micro = m
		}
		if name == "--session" {
			patch.Session = &micro
		} else {
			patch.Day = &micro
		}
	}
	if v, given := a.vals["--warn"]; given {
		pct, ok := budgetPercent(v)
		if !ok {
			return rulesUsageErr(stderr, "budget set: --warn takes %s", budgetTakes("set", "--warn"))
		}
		patch.Warn = &pct
	}
	if patch.Session == nil && patch.Day == nil && patch.Warn == nil {
		return rulesUsageErr(stderr, "budget set: give at least one of --session, --day, --warn")
	}
	in, err := budgetInput()
	if err != nil {
		return rulesErr(stderr, err)
	}
	cur, err := budgetOnFile(in.Paths)
	if err != nil {
		return rulesErr(stderr, err)
	}
	var next manifest.Budget
	if cur != nil {
		next = *cur
	}
	if patch.Session != nil {
		next.SessionMicro = *patch.Session
	}
	if patch.Day != nil {
		next.DayMicro = *patch.Day
	}
	if patch.Warn != nil {
		next.WarnPercent = *patch.Warn
	}
	switch {
	case next.SessionMicro == 0 && next.DayMicro == 0 && cur == nil:
		return rulesErr(stderr, errors.New("budget set: no budget is set, and a budget needs a cap: give --session or --day"))
	case next.SessionMicro == 0 && next.DayMicro == 0:
		return rulesErr(stderr, errLastCap())
	case cur != nil && next.SessionMicro == cur.SessionMicro && next.DayMicro == cur.DayMicro && next.WarnPerMille() == cur.WarnPerMille():
		// the same in effect (--warn 80 on a file without a warn line too)
		fmt.Fprintf(stdout, "nothing changed: the budget is already %s\n", budgetCapsOf(*cur))
		return 0
	}
	plan := "Set the spend budget: " + budgetCapsOf(next) + "."
	if cur != nil {
		plan += " It was: " + budgetCapsOf(*cur) + "."
	}
	fmt.Fprintln(stdout, plan)
	if !budgetConfirm(stdout, stderr, a.yes) {
		return 1
	}
	in.Now = budgetClock()
	res, err := rulebook.BudgetSet(in, patch)
	budgetWrote(stdout, in.Paths, res)
	if err != nil {
		return budgetErr(stderr, err)
	}
	switch b := res.Write.Budget; {
	case b == nil: // not reachable: a set always leaves a budget
	case !res.Write.Changed:
		fmt.Fprintf(stdout, "nothing changed: the budget is already %s\n", budgetCapsOf(*b))
	default:
		fmt.Fprintf(stdout, "spend budget: %s\n", budgetCapsOf(*b))
	}
	budgetNote(stdout, in)
	return 0
}

// budgetOff is rules budget off [--yes]: the budget goes, with every extra
// and pause. A hook registration for every tool that only the budget needed
// stays until the next install; a note says so (budgetStrayNotes).
func budgetOff(args []string, stdout, stderr io.Writer) int {
	a, usage := budgetArgs("off", args)
	if usage != "" {
		return rulesUsageErr(stderr, "%s", usage)
	}
	if len(a.pos) > 0 {
		return rulesUsageErr(stderr, "budget off takes no arguments (to remove one cap: budget set --session off)")
	}
	in, err := budgetInput()
	if err != nil {
		return rulesErr(stderr, err)
	}
	cur, err := budgetOnFile(in.Paths)
	if err != nil {
		return rulesErr(stderr, err)
	}
	if cur == nil {
		fmt.Fprintln(stdout, "nothing changed: no budget is set")
		return 0
	}
	fmt.Fprintf(stdout, "Remove the spend budget (%s), with every extra and pause: no session is warned or stopped for its spend after that.\n", budgetCapsOf(*cur))
	if !budgetConfirm(stdout, stderr, a.yes) {
		return 1
	}
	in.Now = budgetClock()
	res, err := rulebook.BudgetOff(in)
	budgetWrote(stdout, in.Paths, res)
	if err != nil {
		return budgetErr(stderr, err)
	}
	if !res.Write.Changed {
		fmt.Fprintln(stdout, "nothing changed: no budget is set")
		return 0
	}
	fmt.Fprintln(stdout, "spend budget off")
	for _, n := range budgetStrayNotes(in.Paths) {
		fmt.Fprintln(stdout, "Note:", n)
	}
	return 0
}

// budgetCandidate is a session with an open budget item, and why.
type budgetCandidate struct {
	session, why string
	stop         bool
}

// budgetCandidates lists the sessions `budget extend` may mean without
// --session: each session an open warn or stop item of the inbox is about
// (rulebook.BudgetItem.Sessions: for a day item every session the day cap
// stopped, not only the one it names), once, sorted by id. An item that
// says the spend could not be counted names no cap to raise and is not a
// candidate.
func budgetCandidates(in rulebook.Input) ([]budgetCandidate, error) {
	items, err := rulebook.Open(rulebook.InboxInput{Paths: in.Paths, Now: in.Now, Loc: in.Loc})
	if err != nil {
		return nil, err
	}
	var out []budgetCandidate
	for _, it := range items {
		b := it.Budget
		if it.Kind != rulebook.ItemBudget || b == nil {
			continue
		}
		for _, s := range b.Sessions() {
			c := budgetCandidate{session: s.ID, stop: s.Stop}
			switch {
			case s.Stop && b.Scope == activity.ScopeDay:
				c.why = "stopped at today's budget"
			case s.Stop && b.Scope == activity.ScopeSession:
				c.why = "stopped at its budget"
			case b.Scope == activity.ScopeDay:
				c.why = "most of today's budget is used"
			case b.Scope == activity.ScopeSession:
				c.why = "most of its budget is used"
			default:
				continue
			}
			if i := slices.IndexFunc(out, func(o budgetCandidate) bool { return o.session == c.session }); i >= 0 {
				if c.stop && !out[i].stop {
					out[i] = c // a stop says more than a warning
				}
				continue
			}
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].session < out[j].session })
	return out, nil
}

// budgetExtend is rules budget extend USD [--session ID] [--yes]: one
// extra for one session. Without --session it is the one session with an
// open budget item; none or several is exit 2 with their ids (ids only:
// an item's project path is never printed here).
func budgetExtend(args []string, stdout, stderr io.Writer) int {
	a, usage := budgetArgs("extend", args, "--session")
	if usage != "" {
		return rulesUsageErr(stderr, "%s", usage)
	}
	if len(a.pos) != 1 {
		return rulesUsageErr(stderr, "budget extend takes one dollar amount, such as 2.50")
	}
	micro, err := money.ParseUSD(a.pos[0])
	if err != nil {
		return rulesUsageErr(stderr, "budget extend: the amount is %s", money.USDRule)
	}
	session, named := a.vals["--session"]
	if named && !manifest.ValidSessionID(session) {
		return rulesUsageErr(stderr, "budget extend: --session takes a session id (letters, digits, '.', '_', '-')")
	}
	in, err := budgetInput()
	if err != nil {
		return rulesErr(stderr, err)
	}
	cur, err := budgetOnFile(in.Paths)
	if err != nil {
		return rulesErr(stderr, err)
	}
	if cur == nil {
		return rulesErr(stderr, errNoBudget())
	}
	// a named session needs no listing; it is still read, to say when no
	// open item is about that session (a mistyped id raises nothing)
	cands, cerr := budgetCandidates(in)
	if !named {
		if cerr != nil {
			return rulesErr(stderr, cerr)
		}
		switch len(cands) {
		case 0:
			return rulesErr(stderr, errors.New("budget extend: no session has an open budget item in the inbox; name the session with --session <id>"))
		case 1:
			session = cands[0].session
		default:
			names := make([]string, len(cands))
			for i, c := range cands {
				names[i] = c.session + " (" + c.why + ")"
			}
			return rulesErr(stderr, fmt.Errorf("budget extend: %d sessions have an open budget item; name one with --session <id>: %s", len(cands), strings.Join(names, ", ")))
		}
	}
	fmt.Fprintf(stdout, "Raise the budget by $%s for session %s, for eight hours at most; extras add up.\n", money.FormatUSD(micro), session)
	if named && cerr == nil && !slices.ContainsFunc(cands, func(c budgetCandidate) bool { return c.session == session }) {
		fmt.Fprintf(stdout, "No open budget item names this session: if the id is mistyped, the extra raises nothing (%s inbox lists the sessions that were warned or stopped).\n", paths.BinaryName)
	}
	if !budgetConfirm(stdout, stderr, a.yes) {
		return 1
	}
	in.Now = budgetClock()
	res, err := rulebook.BudgetExtend(in, session, micro)
	budgetWrote(stdout, in.Paths, res)
	if err != nil {
		return budgetErr(stderr, err)
	}
	for _, t := range res.Write.Added {
		fmt.Fprintf(stdout, "raised the budget by $%s for session %s until %s (%s; end it early with: %s rules resume %s)\n",
			money.FormatUSD(t.ExtraMicro), t.Session, localTime(t.Until.Format(time.RFC3339)), t.ID, paths.BinaryName, t.ID)
	}
	budgetNote(stdout, in)
	return 0
}

// budgetPause is rules budget pause [--for 1h|8h] [--yes]: the budget is
// off for every session until then; a new pause replaces the one in force.
func budgetPause(args []string, stdout, stderr io.Writer) int {
	a, usage := budgetArgs("pause", args, "--for")
	if usage != "" {
		return rulesUsageErr(stderr, "%s", usage)
	}
	if len(a.pos) > 0 {
		return rulesUsageErr(stderr, "budget pause takes no arguments (a budget pause is for every session; its length is --for %s)", rulebook.BudgetForSpecs)
	}
	d, err := rulebook.BudgetFor(a.vals["--for"])
	if err != nil {
		return rulesUsageErr(stderr, "budget pause: --for takes %s", rulebook.BudgetForSpecs)
	}
	in, err := budgetInput()
	if err != nil {
		return rulesErr(stderr, err)
	}
	cur, err := budgetOnFile(in.Paths)
	if err != nil {
		return rulesErr(stderr, err)
	}
	if cur == nil {
		return rulesErr(stderr, errNoBudget())
	}
	length := "an hour"
	if d > time.Hour {
		length = "eight hours"
	}
	fmt.Fprintf(stdout, "Pause the spend budget for %s, for every session: nothing is warned or stopped until then; what is spent meanwhile still counts afterwards.\n", length)
	if !budgetConfirm(stdout, stderr, a.yes) {
		return 1
	}
	in.Now = budgetClock()
	res, err := rulebook.BudgetPause(in, d)
	budgetWrote(stdout, in.Paths, res)
	if err != nil {
		return budgetErr(stderr, err)
	}
	for _, t := range res.Write.Added {
		fmt.Fprintf(stdout, "paused the budget until %s (%s; end it early with: %s rules budget resume)\n", localTime(t.Until.Format(time.RFC3339)), t.ID, paths.BinaryName)
	}
	budgetNote(stdout, in)
	return 0
}

// budgetResume is rules budget resume [--yes]: the pause ends now. Extras
// stay; `rules resume <id>` ends one of those.
func budgetResume(args []string, stdout, stderr io.Writer) int {
	a, usage := budgetArgs("resume", args)
	if usage != "" {
		return rulesUsageErr(stderr, "%s", usage)
	}
	if len(a.pos) > 0 {
		return rulesUsageErr(stderr, "budget resume takes no arguments (to end one extra: %s rules resume <id>)", paths.BinaryName)
	}
	in, err := budgetInput()
	if err != nil {
		return rulesErr(stderr, err)
	}
	st := rulebook.BudgetNow(in, in.Now)
	if st.Error != "" {
		return rulesErr(stderr, errors.New("budget: "+st.Error))
	}
	if st.PausedUntil == "" {
		fmt.Fprintln(stdout, "nothing changed: the budget is not paused")
		return 0
	}
	fmt.Fprintln(stdout, "End the budget pause now: sessions are warned and stopped again.")
	if !budgetConfirm(stdout, stderr, a.yes) {
		return 1
	}
	in.Now = budgetClock()
	res, err := rulebook.BudgetResume(in)
	budgetWrote(stdout, in.Paths, res)
	if err != nil {
		return budgetErr(stderr, err)
	}
	if !res.Write.Changed {
		fmt.Fprintln(stdout, "nothing changed: the budget is not paused")
		return 0
	}
	fmt.Fprintln(stdout, "resumed the budget")
	budgetNote(stdout, in)
	return 0
}

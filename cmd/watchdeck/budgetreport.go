package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/money"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
	"github.com/Panda-Taps-LLC/watchdeck/internal/settings"
)

// The spend budget outside `rules budget` (Plan 11): the status screen's
// Budget line, doctor's budget check and its wordings for a budget-only
// need (R27), a budget record in `activity`, and a budget item in `inbox`.
// All of them only read: the policy file, the settings files and the day
// ledger, never a transcript (no sweep).

// budgetStatusLine is the status screen's Budget line: the caps, today's
// figure when the day ledger has one, and the pause. It is "" without a
// budget, and for a policy file that does not load (doctor's budget check
// says why). It writes nothing.
func budgetStatusLine(hp paths.Paths, now time.Time) string {
	st := rulebook.BudgetNow(rulebook.Input{Paths: hp}, now)
	if !st.Set {
		return ""
	}
	var caps []string
	if st.SessionMicro > 0 {
		caps = append(caps, "session $"+st.SessionUSD)
	}
	if st.DayMicro > 0 {
		caps = append(caps, "day $"+st.DayUSD)
	}
	line := "Budget: " + strings.Join(caps, ", ")
	if t := budgetTodayFigure(hp, now); t.counted() {
		line += "; today " + t.amount()
	}
	if st.PausedUntil != "" {
		line += "; paused until " + localTime(st.PausedUntil)
	}
	return line
}

// budgetReason is doctor's file-tools reason for a file tool that only the
// spend budget needs hooked (R27).
const budgetReason = "the spend budget"

// settingsFile is one of the settings files Claude Code merges here.
type settingsFile struct {
	label, path string
	local       bool // a settings.local.json: not shown when absent
	project     bool // a project's file, not the user's
}

// settingsFilesAt are the four settings files Claude Code merges for a
// session in root: the user's two, and the project's two when they are not
// the user's (root is home).
func settingsFilesAt(hp paths.Paths, root string) []settingsFile {
	userPath := hp.ClaudeSettings()
	files := []settingsFile{
		{label: "user settings", path: userPath},
		{label: "user local", path: filepath.Join(hp.ClaudeDir, "settings.local.json"), local: true},
	}
	if pp := paths.ProjectSettings(root); pp != userPath {
		files = append(files,
			settingsFile{label: "project settings", path: pp, project: true},
			settingsFile{label: "project local", path: filepath.Join(root, ".claude", "settings.local.json"), local: true, project: true})
	}
	return files
}

// budgetHooksHere reads, as doctor does for a session in the working
// directory, whether the plugin is on and what each settings file
// registers (rulebook.BudgetCoverageAt: doctor, the note of `rules budget`
// and the dashboard's warning read the same facts, R37). A file that
// cannot be read registers nothing.
func budgetHooksHere(hp paths.Paths) rulebook.BudgetCoverage {
	cwd, _ := os.Getwd()
	root := paths.ProjectRoot(cwd, hp.Home)
	if root == "" {
		root = cwd
	}
	return rulebook.BudgetCoverageAt(hp, root)
}

// pluginBudgetLimit is what the plugin's hooks cannot do for the budget,
// and what the one remedy costs: a settings install beside the plugin
// registers every tool, but doctor's registration check then warns that
// each call is decided twice. So neither check sends a person round in a
// circle (review of T4b).
func pluginBudgetLimit() string { return rulebook.BudgetPluginLimit() }

// budgetWhere says where the hook checks the budget: warn is false only
// when it is checked on every tool call and at each prompt. The parts are
// doctor's words, and `rules budget` prints them as its note; the dashboard
// says the same in its own words (rulebook.BudgetCoverage.Warning).
func budgetWhere(h rulebook.BudgetCoverage) (warn bool, parts []string) {
	bin := paths.BinaryName
	atPrompt := "at each prompt and "
	if !h.PromptChecked() {
		atPrompt = ""
	}
	switch h.Checked() {
	case rulebook.BudgetCheckedEvery:
		parts = append(parts, "checked on every tool call")
	case rulebook.BudgetCheckedPlugin:
		warn = true
		parts = append(parts, "hook partial: the plugin's hooks do not register every tool, so the budget is checked at each prompt and on the plugin's tools only "+pluginBudgetLimit())
	case rulebook.BudgetCheckedProject:
		warn = true
		// what other projects get depends on the user's own files, which
		// may register nothing at all: say only that it is not every tool
		parts = append(parts, fmt.Sprintf("hook partial: only this project's settings register the hook for every tool, so in other projects not every tool call is checked: %s enforce install adds it for every project", bin))
	case rulebook.BudgetCheckedPartial:
		warn = true
		parts = append(parts, fmt.Sprintf("hook partial: the hook is not registered for every tool, so the budget is checked %son the tools already hooked only: %s enforce install adds it", atPrompt, bin))
	default:
		warn = true
		parts = append(parts, fmt.Sprintf("not checked: no hook is registered, so nothing checks the budget (%s setup)", bin))
	}
	if h.PromptUnchecked() {
		warn = true
		parts = append(parts, fmt.Sprintf("a prompt is not checked: the hook is not registered on UserPromptSubmit, so a stopped session's next prompt is sent (%s enforce install adds it)", bin))
	}
	return warn, parts
}

// doctorBudget adds the "budget" check: the user file's caps, the extras
// and the pause in force, shadow mode, and where the hook checks the
// budget. A budget that is paused, only observed, or not checked on every
// tool call is a warning; nothing here fails the report.
func doctorBudget(add func(name, status, format string, a ...any), hp paths.Paths, now time.Time, shadow bool, h rulebook.BudgetCoverage) {
	const name = "budget"
	st := rulebook.BudgetNow(rulebook.Input{Paths: hp}, now)
	switch {
	case st.Error != "":
		add(name, statusWarn, "unknown: %s; no budget is enforced until the policy file loads", st.Error)
		return
	case !st.Set:
		add(name, statusPass, "off: no spend budget is set")
		return
	}
	bin := paths.BinaryName
	status := statusPass
	parts := []string{budgetCaps(st.SessionMicro, st.DayMicro, st.WarnPercent)}
	extras := 0
	for _, t := range st.Temporaries {
		if t.Kind == manifest.TempBudgetExtra {
			extras++
		}
	}
	if extras > 0 {
		parts = append(parts, fmt.Sprintf("%d extra%s in force", extras, plural(extras)))
	}
	if st.PausedUntil != "" {
		status = statusWarn
		parts = append(parts, fmt.Sprintf("paused until %s: no session is warned or stopped until then (end it with: %s rules budget resume)", localTime(st.PausedUntil), bin))
	}
	if shadow {
		status = statusWarn
		parts = append(parts, budgetShadowClause())
	}
	warn, where := budgetWhere(h)
	if warn {
		status = statusWarn
	}
	add(name, status, "%s", strings.Join(append(parts, where...), "; "))
}

// budgetShadowClause is what doctor's budget check and the note of `rules
// budget` say under shadow mode.
func budgetShadowClause() string {
	return fmt.Sprintf("shadow mode is on, so a stop is only recorded (%s rules shadow off)", paths.BinaryName)
}

// budgetWhereNote is the note `rules budget` prints, for a user file with a
// budget, when the budget is not checked on every tool call and at each
// prompt (R17): doctor's own words for it, or "" when it is.
func budgetWhereNote(hp paths.Paths) string {
	warn, parts := budgetWhere(budgetHooksHere(hp))
	if !warn {
		return ""
	}
	return strings.Join(parts, "; ")
}

// strayAnyTool reports whether the settings file f registers our hook for
// every tool (PreToolUse *) while the policy, for f's scope, needs no such
// group (settings.StrayWildcard; whole-branch review B5): what a removed
// spend budget leaves until `enforce install` narrows it. A settings.local
// file is not looked at: no install command writes one.
func strayAnyTool(f settingsFile, need settings.Extra) bool {
	if f.local {
		return false
	}
	stray, err := settings.StrayWildcard(f.path, need)
	return err == nil && stray
}

// strayAnyToolClause is doctor's clause for such a file.
func strayAnyToolClause(project bool) string {
	return fmt.Sprintf("it registers the hook for every tool (PreToolUse %s), which the policy no longer needs, so every tool call runs it: %s enforce install%s narrows it",
		settings.MatcherAnyTool, paths.BinaryName, projectFlag(project))
}

// budgetStrayNotes are the notes `rules budget off` prints, one per
// settings file here (the user's, this project's) that still registers the
// hook for every tool now that the policy no longer needs it (B5): each
// tool call keeps running the hook, at a cost and with no opinion, until
// the install named narrows the registration.
func budgetStrayNotes(hp paths.Paths) []string {
	cwd, _ := os.Getwd()
	root := paths.ProjectRoot(cwd, hp.Home)
	if root == "" {
		root = cwd
	}
	var out []string
	for _, f := range settingsFilesAt(hp, root) {
		if strayAnyTool(f, policyExtra(f.project)) {
			out = append(out, fmt.Sprintf("every tool call still runs the hook: %s registers it for every tool (PreToolUse %s), which the policy no longer needs; %s enforce install%s narrows it",
				displayHome(f.path, hp.Home), settings.MatcherAnyTool, paths.BinaryName, projectFlag(f.project)))
		}
	}
	return out
}

// hooksMissingText is the end of a settings file's doctor line when the
// policy needs registrations the file lacks (missing, from need): which
// tools have rules no hook sees, and, apart from those, whether only the
// spend budget asks for the hook on every tool (R27). gates is what the
// policy needs without the budget; the file is read again for it only
// when the budget is part of what is missing.
func hooksMissingText(path string, missing []string, gates settings.Extra, budget, project bool) string {
	install := paths.BinaryName + " enforce install" + projectFlag(project)
	anyTool := "PreToolUse " + settings.MatcherAnyTool
	rules := func(list []string) string {
		return fmt.Sprintf("the policy has rules for tools with no hook registered (%s)", strings.Join(list, ", "))
	}
	if !budget || !slices.Contains(missing, anyTool) {
		return fmt.Sprintf("%s: %s adds them", rules(missing), install)
	}
	_, gm, err := settings.ExtraStatus(path, gates)
	switch {
	case err != nil || slices.Contains(gm, anyTool):
		// a rule names every tool: the rule is the reason
		return fmt.Sprintf("%s: %s adds them", rules(missing), install)
	case len(gm) == 0:
		return fmt.Sprintf("your spend budget needs the hook on every tool, and it is not registered for every tool here (%s): until it is, the budget is checked at each prompt and on the tools hooked here; %s adds it", anyTool, install)
	}
	return fmt.Sprintf("%s, and your spend budget needs the hook on every tool (%s): %s adds them", rules(gm), anyTool, install)
}

// budgetRecordText is a budget record in `activity`: the status (event,
// scope, amounts in dollars, the floor's words, shadow) and the tool, or
// "prompt" for a blocked prompt. A line of kind budget the hook would not
// write shows none of its text.
func budgetRecordText(r activity.Record) (status, what string) {
	if activity.ValidBudget(r) != nil {
		return "not a budget record", "-"
	}
	parts := []string{r.Event}
	if r.Scope != "" {
		parts = append(parts, r.Scope)
	}
	words := strings.FieldsFunc(r.Floor, func(c rune) bool { return c == ' ' || c == ',' })
	// an unknown with nothing spent is one the hook could not count at all
	// (it writes the session cap beside it): no amount, not "$0.00 of $5.00"
	if r.Event != activity.BudgetUnknown || r.SpentMicro > 0 {
		amount := "$" + money.FormatUSD(r.SpentMicro)
		if len(words) > 0 {
			amount = "at least " + amount
		}
		parts = append(parts, amount)
		if r.CapMicro > 0 {
			parts = append(parts, "of $"+money.FormatUSD(r.CapMicro))
		}
	}
	status = strings.Join(parts, " ")
	if len(words) > 0 {
		status += " (" + strings.Join(words, ", ") + ")"
	}
	switch {
	case r.Shadow && r.Would != "":
		status += " (shadow: would " + r.Would + ")"
	case r.Shadow:
		status += " (shadow)"
	}
	what = r.ToolName
	if what == "" {
		what = "prompt"
	}
	return status, what
}

// budgetWays are the commands that answer a budget item, from what Home
// offers for it (rulebook.AllowFor): raise the cap for its session, or
// pause the budget. A day item about several sessions (one day cap stops
// every session that runs on) names them all, so the extra goes to the
// session meant and not only to the one the item names. "" when there is
// nothing to raise (an item that says the spend could not be counted, a
// budget that is gone).
func budgetWays(it rulebook.Item) string {
	var ways []string
	for _, w := range rulebook.AllowFor(it) {
		switch w {
		case rulebook.AllowSession:
			// AllowFor offers it only for a valid session id
			session := it.SessionID
			if ss := it.Budget.Sessions(); len(ss) > 1 {
				ids := make([]string, len(ss))
				for i, s := range ss {
					ids[i] = s.ID
				}
				session = "<id> (one of " + strings.Join(ids, ", ") + ")"
			}
			ways = append(ways, paths.BinaryName+" rules budget extend <dollars> --session "+session)
		case rulebook.AllowHour:
			ways = append(ways, paths.BinaryName+" rules budget pause")
		}
	}
	return strings.Join(ways, ", or ")
}

// budgetFixLine is a budget item's fix line in `inbox`.
func budgetFixLine(it rulebook.Item, ack string) string {
	if ways := budgetWays(it); ways != "" {
		return ways + "; not now: " + ack
	}
	return "none; " + ack
}

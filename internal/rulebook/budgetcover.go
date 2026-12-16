package rulebook

import (
	"path/filepath"

	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/settings"
	"github.com/Panda-Taps-LLC/watchdeck/internal/skills"
)

// BudgetCoverage is where watchdeck's hook is registered, as the spend
// budget sees it. Doctor's budget check, the note of `rules budget` and the
// dashboard's warning and state line all read it (R37), so they never say
// different things.
type BudgetCoverage struct {
	PluginOn    bool // the plugin's hooks are active
	AnyHooks    bool // some settings file registers the hook
	AnyToolUser bool // a user-scope settings file registers it for every tool
	AnyToolHere bool // a project-scope settings file here does
	Prompt      bool // some settings file registers it on UserPromptSubmit
}

// Where the budget is checked (BudgetCoverage.Checked), in the order the
// cases are tried.
const (
	BudgetCheckedEvery   = "every_call"   // a user-scope file registers every tool
	BudgetCheckedPlugin  = "plugin"       // the plugin's hooks: each prompt and the plugin's tools
	BudgetCheckedProject = "project_only" // every tool, but only in this project's settings
	BudgetCheckedPartial = "partial"      // the tools already registered only
	BudgetCheckedNone    = "none"         // nothing registered: nothing checks the budget
)

// Add takes what one settings file registers; project marks a project's
// file (not the user's).
func (c *BudgetCoverage) Add(path string, project bool, st settings.Status) {
	if st.Count() == 0 {
		return
	}
	c.AnyHooks = true
	c.Prompt = c.Prompt || st.PromptHook
	if _, missing, err := settings.ExtraStatus(path, settings.Extra{Pre: []string{settings.MatcherAnyTool}}); err == nil && len(missing) == 0 {
		if project {
			c.AnyToolHere = true
		} else {
			c.AnyToolUser = true
		}
	}
}

// BudgetCoverageAt reads, for a session in root, whether the plugin is on
// and what each of the four settings files Claude Code merges registers:
// the user's two, and the project's two when root is set and is not home.
// A file that cannot be read registers nothing.
func BudgetCoverageAt(p paths.Paths, root string) BudgetCoverage {
	var c BudgetCoverage
	claudeDir := p.ClaudeDir
	if claudeDir == "" {
		claudeDir = filepath.Join(p.Home, ".claude")
	}
	if _, on, err := skills.PluginActive(claudeDir, root, paths.BinaryName); err == nil && on {
		c.PluginOn = true
	}
	type file struct {
		path    string
		project bool
	}
	user := p.ClaudeSettings()
	files := []file{{user, false}, {filepath.Join(claudeDir, "settings.local.json"), false}}
	if pp := paths.ProjectSettings(root); root != "" && pp != user {
		files = append(files, file{pp, true}, file{filepath.Join(root, ".claude", "settings.local.json"), true})
	}
	for _, f := range files {
		if st, err := settings.Inspect(f.path); err == nil {
			c.Add(f.path, f.project, st)
		}
	}
	return c
}

// Checked is where the budget is checked: one of the BudgetChecked words.
func (c BudgetCoverage) Checked() string {
	switch {
	case c.AnyToolUser:
		return BudgetCheckedEvery
	case c.PluginOn:
		return BudgetCheckedPlugin
	case c.AnyToolHere:
		return BudgetCheckedProject
	case c.AnyHooks:
		return BudgetCheckedPartial
	}
	return BudgetCheckedNone
}

// PromptChecked reports whether a prompt is checked: the plugin registers
// UserPromptSubmit, a settings install from before the lifecycle hooks does
// not.
func (c BudgetCoverage) PromptChecked() bool { return c.PluginOn || c.Prompt }

// PromptUnchecked reports whether something is registered but a prompt is
// not checked: a stopped session's next prompt is then sent.
func (c BudgetCoverage) PromptUnchecked() bool { return c.AnyHooks && !c.PromptChecked() }

// BudgetPluginLimit is what the plugin's hooks cannot do for the budget and
// what the one remedy costs: a settings install beside the plugin registers
// every tool, but each Bash call is then decided twice. Doctor's words.
func BudgetPluginLimit() string {
	return "(a known limit of the plugin: " + paths.BinaryName + " enforce install would add every tool, but beside the plugin each Bash call is then decided twice)"
}

// Warning is the dashboard's sentence for c: doctor's budget line in the
// dashboard's words (R37), "" when every tool call and each prompt are
// checked.
func (c BudgetCoverage) Warning() string {
	bin := paths.BinaryName
	var w string
	switch c.Checked() {
	case BudgetCheckedNone:
		return "The budget is not checked: nothing watches Claude Code's tools yet, so no session is warned or stopped; run " + bin + " setup."
	case BudgetCheckedPlugin:
		return "The budget is checked at each prompt and on the plugin's tools only. This is a known limit of the plugin: " + bin + " enforce install would add every tool, but beside the plugin each Bash call is then decided twice."
	case BudgetCheckedEvery:
		if !c.PromptUnchecked() {
			return ""
		}
		// "either" would follow a sentence that says something is checked
		return "The budget is checked on every tool call, but a prompt is not checked, so a stopped session's next prompt is still sent; " + bin + " enforce install adds that too."
	case BudgetCheckedProject:
		w = "Only this project's settings watch every tool, so in other projects not every tool call is checked; run " + bin + " enforce install to cover every project."
	default:
		at := "at each prompt and "
		if c.PromptUnchecked() {
			at = ""
		}
		w = "The budget is checked " + at + "on the tools already watched only, not on every tool call; run " + bin + " enforce install again so it covers every tool."
	}
	if c.PromptUnchecked() {
		w += " A prompt is not checked either, so a stopped session's next prompt is still sent; " + bin + " enforce install adds that too."
	}
	return w
}

// BudgetWatchWarning is the dashboard's warning after a budget write: for
// a user file that has a budget, BudgetCoverage.Warning for the project of
// in, "" otherwise. It is a warning only (the search-hook precedent): the
// budget is still checked wherever something is registered.
func BudgetWatchWarning(in Input) string {
	if f, _, err := policy.LoadFile(in.Paths.OverridesFile()); err != nil || f.Budget == nil {
		return ""
	}
	return BudgetCoverageAt(in.Paths, in.ProjectRoot).Warning()
}

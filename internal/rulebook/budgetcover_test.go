package rulebook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/settings"
)

// Plan 11, R37: where the budget is checked. Doctor's budget line, the note
// of `rules budget` and the dashboard's warning read one BudgetCoverage, so
// the three say the same thing in every state.

// coverInstall writes what enforce install writes into path: the base
// groups, and the group for every tool when the user file has a budget.
func coverInstall(t *testing.T, in Input, path string) {
	t.Helper()
	bin := filepath.Join(in.Paths.Home, "bin", paths.BinaryName)
	if _, err := settings.InstallWith(path, bin, settings.NeededExtra(in.Paths.OverridesFile(), "", nil)); err != nil {
		t.Fatal(err)
	}
}

// coverDropPrompt removes the UserPromptSubmit group from path, as an
// install made before the lifecycle hooks has none.
func coverDropPrompt(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	hooks, _ := doc["hooks"].(map[string]any)
	if _, ok := hooks["UserPromptSubmit"]; !ok {
		t.Fatalf("no UserPromptSubmit in %s", path)
	}
	delete(hooks, "UserPromptSubmit")
	out, _ := json.Marshal(doc)
	writeFile(t, path, string(out))
}

// coverPlugin lists the watchdeck plugin as installed (enabled by default).
func coverPlugin(t *testing.T, in Input) {
	t.Helper()
	writeFile(t, filepath.Join(in.Paths.ClaudeDir, "plugins", "installed_plugins.json"),
		`{"version":2,"plugins":{"`+paths.BinaryName+`@`+paths.BinaryName+`":[{"scope":"user","installPath":"/fake/plugin","version":"0.1.0"}]}}`)
}

func TestBudgetCoverageStates(t *testing.T) {
	in, proj := budgetEnv(t)
	in.ProjectRoot = proj
	user := in.Paths.ClaudeSettings()
	check := func(state, checked string, prompt bool) {
		t.Helper()
		c := BudgetCoverageAt(in.Paths, in.ProjectRoot)
		if c.Checked() != checked || c.PromptChecked() != prompt {
			t.Errorf("%s: checked %q prompt %v, want %q %v (%+v)", state, c.Checked(), c.PromptChecked(), checked, prompt, c)
		}
	}
	check("no settings file", BudgetCheckedNone, false)

	// the base install (Bash, Skill, the lifecycle groups) before the budget
	bin := filepath.Join(in.Paths.Home, "bin", paths.BinaryName)
	if _, err := settings.Install(user, bin); err != nil {
		t.Fatal(err)
	}
	check("base install", BudgetCheckedPartial, true)
	coverDropPrompt(t, user)
	check("base install, no prompt group", BudgetCheckedPartial, false)

	coverInstall(t, in, user)
	check("every tool", BudgetCheckedEvery, true)
	coverDropPrompt(t, user)
	check("every tool, no prompt group", BudgetCheckedEvery, false)

	// every tool in the project's file only
	writeFile(t, user, "{}\n")
	coverInstall(t, in, paths.ProjectSettings(proj))
	check("this project only", BudgetCheckedProject, true)
	// without a project root the project's file is not read
	if c := BudgetCoverageAt(in.Paths, ""); c.Checked() != BudgetCheckedNone {
		t.Errorf("no project root: %q", c.Checked())
	}
	writeFile(t, paths.ProjectSettings(proj), "{}\n")

	// the plugin's hooks alone: each prompt, the plugin's tools
	coverPlugin(t, in)
	check("plugin only", BudgetCheckedPlugin, true)
	// a settings install for every tool beside the plugin is every tool
	coverInstall(t, in, user)
	check("plugin and every tool", BudgetCheckedEvery, true)
}

// TestBudgetWatchWarningSaysWhatIsTrue (R37): the dashboard's warning
// after a budget write says what doctor's budget line says, in the
// dashboard's words: not checked when nothing is registered, the plugin's
// limit with the cost of the remedy, the project-only and partial cases,
// and an unchecked prompt.
func TestBudgetWatchWarningSaysWhatIsTrue(t *testing.T) {
	in, proj := budgetEnv(t)
	in.ProjectRoot = proj
	user := in.Paths.ClaudeSettings()
	bin := paths.BinaryName
	noPrompt := " A prompt is not checked either, so a stopped session's next prompt is still sent; " + bin + " enforce install adds that too."
	cases := []struct {
		state string
		setup func()
		want  string
	}{
		{"no settings file", func() {},
			"The budget is not checked: nothing watches Claude Code's tools yet, so no session is warned or stopped; run " + bin + " setup."},
		{"base install", func() {
			if _, err := settings.Install(user, filepath.Join(in.Paths.Home, "bin", bin)); err != nil {
				t.Fatal(err)
			}
		}, "The budget is checked at each prompt and on the tools already watched only, not on every tool call; run " + bin + " enforce install again so it covers every tool."},
		{"base install, no prompt group", func() { coverDropPrompt(t, user) },
			"The budget is checked on the tools already watched only, not on every tool call; run " + bin + " enforce install again so it covers every tool." + noPrompt},
		{"every tool", func() { coverInstall(t, in, user) }, ""},
		{"every tool, no prompt group", func() { coverDropPrompt(t, user) },
			"The budget is checked on every tool call, but a prompt is not checked, so a stopped session's next prompt is still sent; " + bin + " enforce install adds that too."},
		{"this project only", func() {
			writeFile(t, user, "{}\n")
			coverInstall(t, in, paths.ProjectSettings(proj))
		}, "Only this project's settings watch every tool, so in other projects not every tool call is checked; run " + bin + " enforce install to cover every project."},
		{"plugin only", func() {
			writeFile(t, paths.ProjectSettings(proj), "{}\n")
			coverPlugin(t, in)
		}, "The budget is checked at each prompt and on the plugin's tools only. This is a known limit of the plugin: " + bin + " enforce install would add every tool, but beside the plugin each Bash call is then decided twice."},
		// a settings install for every tool beside the plugin: nothing to say
		{"plugin and every tool", func() { coverInstall(t, in, user) }, ""},
	}
	for _, c := range cases {
		c.setup()
		if got := BudgetWatchWarning(in); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.state, got, c.want)
		}
		// the same coverage, the same state: no word on screen says hook
		if got := BudgetWatchWarning(in); strings.Contains(strings.ToLower(got), "hook") {
			t.Errorf("%s: the dashboard's warning says hook: %q", c.state, got)
		}
	}
	// no budget, no warning, whatever is registered
	if _, err := policy.ClearBudget(in.Paths.OverridesFile()); err != nil {
		t.Fatal(err)
	}
	writeFile(t, user, "{}\n")
	if w := BudgetWatchWarning(in); w != "" {
		t.Errorf("warning without a budget: %q", w)
	}
}

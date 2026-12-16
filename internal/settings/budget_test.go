package settings

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
)

// TestBudgetNeedsAnyToolRegistration (Plan 11, R17): a spend budget in the
// user policy file needs the hook on every tool, because any call can be
// the one that reaches a cap. NeededExtra then names the one PreToolUse *
// group, whatever else the policy gates; the need holds while the budget
// is paused, a project file's budget alone does not create it, and the
// plugin's static registration does not cover it.
func TestBudgetNeedsAnyToolRegistration(t *testing.T) {
	dir := t.TempDir()
	up := filepath.Join(dir, "overrides.yaml")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	anyTool := Extra{Pre: []string{MatcherAnyTool}}

	write(up, "version: 2\nbudget: {session: 5}\n")
	if e := NeededExtra(up, "", nil); !reflect.DeepEqual(e, anyTool) {
		t.Fatalf("budget: %+v", e)
	}
	if e := NeededExtra(up, "", allTwins); !reflect.DeepEqual(e, anyTool) {
		t.Fatalf("budget, native rules installed: %+v", e)
	}
	// with every pack off and nothing else gated, the budget alone needs it
	write(up, "version: 2\nbudget: {day: 20}\npacks: {secrets-read: off, persistence: off, cred-in-write: off}\n")
	if e := NeededExtra(up, "", allTwins); !reflect.DeepEqual(e, anyTool) {
		t.Fatalf("budget only: %+v", e)
	}
	// other gates do not add groups beside the wildcard (one spawn per call);
	// the PostToolUse group is separate
	write(up, `version: 2
budget: {session: 5, day: 20, warn: 70}
packs: {prompt-injection: on}
subjects:
  - {kind: mcp, name: github, tools: {'delete_*': deny}}
  - {kind: tool, name: web, match: {tools: [WebFetch]}, domains: {deny: ['*.pastebin.com']}}
`)
	if e := NeededExtra(up, "", nil); !reflect.DeepEqual(e, Extra{Pre: []string{MatcherAnyTool}, Post: []string{MatcherPostWeb}}) {
		t.Fatalf("budget with gates: %+v", e)
	}
	// a pause switches the budget off for a while, not the registration
	now := time.Now().UTC().Truncate(time.Second)
	write(up, "version: 2\nbudget: {session: 5}\ntemporary:\n  - {id: t-00000001, kind: budget_pause, until: \""+
		now.Add(time.Hour).Format(time.RFC3339)+"\", added: \""+now.Format(time.RFC3339)+"\"}\n")
	if e := NeededExtra(up, "", nil); !reflect.DeepEqual(e, anyTool) {
		t.Fatalf("paused budget: %+v", e)
	}
	// the plugin's hooks.json has no * group: PluginUncovered says so
	if got := PluginUncovered(NeededExtra(up, "", nil)); !reflect.DeepEqual(got, []string{MatcherAnyTool}) {
		t.Fatalf("plugin: uncovered %v, want [*]", got)
	}

	// a project file's budget does not create the need: without one in the
	// user file there is no budget
	proj := filepath.Join(dir, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	pp := filepath.Join(proj, manifest.ProjectOverridesFile)
	write(pp, "version: 2\nbudget: {session: 2}\n")
	if err := os.Remove(up); err != nil {
		t.Fatal(err)
	}
	if e := NeededExtra(up, pp, nil); !reflect.DeepEqual(e, Extra{Pre: []string{MatcherFiles}}) {
		t.Fatalf("project-only budget: %+v", e)
	}
	// a user file that does not parse has no budget; it registers the three
	// tool groups as before
	write(up, "version: 2\nbudget: {session: 1e3}\n")
	if e := NeededExtra(up, "", nil); !reflect.DeepEqual(e, Extra{Pre: []string{MatcherFiles, MatcherWeb, MatcherMCP}}) {
		t.Fatalf("malformed budget: %+v", e)
	}
}

// TestBudgetInstallRoundTrip: an install made before the budget was set
// lacks the * group (ExtraStatus names it missing: what a "run enforce
// install again" note reads); installing with the budget's need moves our
// hook into the one * group and keeps the five other registrations, the
// prompt hook among them; with the budget removed the next install goes
// back to the specific groups; uninstall restores the file byte for byte.
func TestBudgetInstallRoundTrip(t *testing.T) {
	p := copyFixture(t)
	orig, _ := os.ReadFile(p)
	up := filepath.Join(t.TempDir(), "overrides.yaml")

	if _, err := InstallWith(p, testBinary, NeededExtra(up, "", nil)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(up, []byte("version: 2\nbudget: {session: 5}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	need := NeededExtra(up, "", nil)
	if _, missing, err := ExtraStatus(p, need); err != nil || !reflect.DeepEqual(missing, []string{"PreToolUse *"}) {
		t.Fatalf("before the install: missing %v %v", missing, err)
	}
	ch, err := InstallWith(p, testBinary, need)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Removed) != 3 || !strings.Contains(strings.Join(ch.Added, "\n"), "(matcher *)") {
		t.Fatalf("change: %+v", ch)
	}
	if present, missing, err := ExtraStatus(p, need); err != nil || len(missing) != 0 || !reflect.DeepEqual(present, []string{"PreToolUse *"}) {
		t.Fatalf("after the install: present %v missing %v %v", present, missing, err)
	}
	st, err := Inspect(p)
	if err != nil || !st.Complete || !st.PromptHook || !st.StartHook || !st.EndHook || !st.DeniedHook {
		t.Fatalf("status: %+v %v", st, err)
	}
	if dups, _ := Duplicates(p); len(dups) != 0 {
		t.Fatalf("duplicates: %v", dups)
	}
	if left, _ := UnhookedTools(p, []string{"Task", "Grep", "WebFetch", "mcp__x__y", "Read"}); len(left) != 0 {
		t.Fatalf("tools without the hook: %v", left)
	}
	if ch, _ := InstallWith(p, testBinary, need); ch.Changed() {
		t.Fatalf("second install changed: %+v", ch)
	}

	// while the budget's need is there, the * group is not a stray
	if stray, err := StrayWildcard(p, need); err != nil || stray {
		t.Fatalf("stray with the budget: %v %v", stray, err)
	}

	// the budget is removed: until the next install every tool still runs
	// the hook, and StrayWildcard says so (whole-branch review B5: nothing
	// told the person); the next install drops the * group
	if err := os.WriteFile(up, []byte("version: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if stray, err := StrayWildcard(p, NeededExtra(up, "", nil)); err != nil || !stray {
		t.Fatalf("stray after the budget went: %v %v", stray, err)
	}
	ch, err = InstallWith(p, testBinary, NeededExtra(up, "", nil))
	if err != nil || len(ch.Removed) != 1 || !strings.Contains(ch.Removed[0], "(matcher *)") {
		t.Fatalf("budget removed: %+v %v", ch, err)
	}
	if stray, err := StrayWildcard(p, NeededExtra(up, "", nil)); err != nil || stray {
		t.Fatalf("stray after the install: %v %v", stray, err)
	}
	if st, _ := Inspect(p); !st.Complete {
		t.Fatalf("status after: %+v", st)
	}
	if _, err := Uninstall(p); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(p)
	if !bytes.Equal(orig, after) {
		t.Fatalf("uninstall did not restore:\n%s", after)
	}
}

// TestNeededParts (Plan 11, review of T2): NeededParts gives NeededExtra
// and, apart, what the gates and rules need without the spend budget, and
// whether there is a budget. A budget alone leaves the gates part empty,
// so the plugin's static registration covers it (PluginUncovered) while
// the whole need does not; a gate on a tool the plugin does not register
// stays in the gates part beside a budget, by its own name; without a
// budget the two parts are the same; a malformed file has no budget.
func TestNeededParts(t *testing.T) {
	dir := t.TempDir()
	up := filepath.Join(dir, "overrides.yaml")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(up, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	off := "packs: {secrets-read: off, persistence: off, cred-in-write: off}\n"

	write("version: 2\nbudget: {day: 20}\n" + off)
	need, gates, budget := NeededParts(up, "", allTwins)
	if !budget || !reflect.DeepEqual(need, Extra{Pre: []string{MatcherAnyTool}}) || len(gates.Pre)+len(gates.Post) != 0 {
		t.Fatalf("budget only: need %+v gates %+v budget %v", need, gates, budget)
	}
	if !reflect.DeepEqual(need, NeededExtra(up, "", allTwins)) {
		t.Fatal("need is not NeededExtra")
	}
	if miss := PluginUncovered(need); !reflect.DeepEqual(miss, []string{MatcherAnyTool}) {
		t.Fatalf("the whole need under the plugin: %v", miss)
	}
	if miss := PluginUncovered(gates); len(miss) != 0 {
		t.Fatalf("the gates under the plugin: %v", miss)
	}

	write("version: 2\nbudget: {session: 5}\n" + off + "subjects:\n  - {kind: agent, name: x, match: {agent_type: Explore}, tools: {deny: [Task]}}\n")
	need, gates, budget = NeededParts(up, "", allTwins)
	if !budget || !reflect.DeepEqual(need, Extra{Pre: []string{MatcherAnyTool}}) || !reflect.DeepEqual(gates, Extra{Pre: []string{"Task"}}) {
		t.Fatalf("budget and an agent gate: need %+v gates %+v budget %v", need, gates, budget)
	}
	if miss := PluginUncovered(gates); !reflect.DeepEqual(miss, []string{"Task"}) {
		t.Fatalf("the agent gate under the plugin: %v", miss)
	}

	write("version: 2\n" + off + "subjects:\n  - {kind: agent, name: x, match: {agent_type: Explore}, tools: {deny: [Task]}}\n")
	need, gates, budget = NeededParts(up, "", allTwins)
	if budget || !reflect.DeepEqual(need, gates) || !reflect.DeepEqual(need, Extra{Pre: []string{"Task"}}) {
		t.Fatalf("no budget: need %+v gates %+v budget %v", need, gates, budget)
	}

	// a project file's budget is no budget here, as for NeededExtra
	pp := filepath.Join(dir, manifest.ProjectOverridesFile)
	if err := os.WriteFile(pp, []byte("version: 2\nbudget: {session: 1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	write("version: 2\n" + off)
	if need, gates, budget = NeededParts(up, pp, allTwins); budget || len(need.Pre) != 0 || len(gates.Pre) != 0 {
		t.Fatalf("project-only budget: need %+v gates %+v budget %v", need, gates, budget)
	}

	write("version: 2\nbudget: {session: -1}\n")
	groups := Extra{Pre: []string{MatcherFiles, MatcherWeb, MatcherMCP}}
	if need, gates, budget = NeededParts(up, "", nil); budget || !reflect.DeepEqual(need, groups) || !reflect.DeepEqual(gates, groups) {
		t.Fatalf("a file that does not load: need %+v gates %+v budget %v", need, gates, budget)
	}
}

// TestStrayWildcardOnlyOurs (whole-branch review B5): StrayWildcard reports
// our hook in a wildcard PreToolUse group (* or no matcher) that need does not ask
// for; someone else's wildcard group, a file without one and a missing file
// are not strays, and nothing is written.
func TestStrayWildcardOnlyOurs(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	files := Extra{Pre: []string{MatcherFiles}}
	if stray, err := StrayWildcard(p, files); err != nil || stray {
		t.Fatalf("missing file: %v %v", stray, err)
	}
	for name, c := range map[string]struct {
		text  string
		stray bool
	}{
		"theirs *":         {`{"hooks":{"PreToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"/opt/other/audit-hook"}]}]}}`, false},
		"ours *":           {`{"hooks":{"PreToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"/opt/bin/watchdeck hook"}]}]}}`, true},
		"ours, no matcher": {`{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"/opt/bin/watchdeck hook"}]}]}}`, true},
		"ours Bash":        {`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/opt/bin/watchdeck hook"}]}]}}`, false},
		"no hooks":         {`{"permissions":{}}`, false},
	} {
		if err := os.WriteFile(p, []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if stray, err := StrayWildcard(p, files); err != nil || stray != c.stray {
			t.Errorf("%s: stray %v (%v), want %v", name, stray, err, c.stray)
		}
		// a need with a wildcard has no stray
		if stray, _ := StrayWildcard(p, Extra{Pre: []string{MatcherAnyTool}}); stray {
			t.Errorf("%s: stray beside a wildcard need", name)
		}
		if after, _ := os.ReadFile(p); string(after) != c.text {
			t.Errorf("%s: the file was changed", name)
		}
	}
}

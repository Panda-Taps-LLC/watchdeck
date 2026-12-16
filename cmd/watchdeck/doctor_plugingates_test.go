package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDoctorPluginUncoveredGates: with the plugin on, doctor fails when the
// policy gates a tool the plugin's static hooks.json does not register, and
// names it (review 2026-10-14); a Grep|Glob gate is covered.
func TestDoctorPluginUncoveredGates(t *testing.T) {
	e := newTestEnv(t)
	passSelfTest(t)
	ov := filepath.Join(e.cfg, "watchdeck", "overrides.yaml")
	writeFile(t, ov, "version: 2\nsubjects:\n  - {kind: tool, name: s, match: {tools: [Grep, Glob]}, paths: {deny: ['~/secrets/**']}}\n")
	if c := checkNamed(t, runDoctor(true), "plugin gates"); c.Status != statusPass {
		t.Fatalf("search gates: %+v", c)
	}
	writeFile(t, ov, "version: 2\nsubjects:\n  - {kind: agent, name: x, match: {agent_type: Explore}, tools: {deny: [Task]}}\n")
	if c := checkNamed(t, runDoctor(true), "plugin gates"); c.Status != statusFail || !strings.Contains(c.Message, "Task") {
		t.Fatalf("agent gate: %+v", c)
	}
}

// TestDoctorPluginBudget (Plan 11, review of T2): a spend budget needs the
// hook on every tool, which the plugin's static hooks cannot give. That is
// not a gate that never fires: under the plugin's hooks the budget is still
// checked at every prompt and on every tool the plugin registers. So a
// plugin-only install with a budget is a warning that says exactly that,
// never the gates failure; a real uncovered gate beside the budget still
// fails and names its tool, not "*"; and once a settings file registers
// every tool the check passes.
func TestDoctorPluginBudget(t *testing.T) {
	e := newTestEnv(t)
	passSelfTest(t)
	ov := filepath.Join(e.cfg, "watchdeck", "overrides.yaml")

	writeFile(t, ov, "version: 2\nbudget:\n  session: 5.00\n")
	c := checkNamed(t, runDoctor(true), "plugin gates")
	if c.Status != statusWarn {
		t.Fatalf("a budget under the plugin's hooks: %+v", c)
	}
	// enforce install beside the plugin decides each call twice, which the
	// registration check then warns of (review of T4b): the warning says so
	for _, want := range []string{"budget", "every prompt", "watchdeck enforce install", "every tool", "known limit of the plugin", "decided twice"} {
		if !strings.Contains(c.Message, want) {
			t.Errorf("the warning lacks %q: %s", want, c.Message)
		}
	}
	for _, not := range []string{"never fire", "gates *", "instead of the plugin", "adds a hook for every tool"} {
		if strings.Contains(c.Message, not) {
			t.Errorf("the warning says %q, which is untrue for a budget: %s", not, c.Message)
		}
	}

	// a paused budget is the same need: the check does not move with the clock
	now := time.Now().UTC().Truncate(time.Second)
	writeFile(t, ov, "version: 2\nbudget:\n  day: 20\ntemporary:\n  - {id: t-0a1b2c3d, kind: budget_pause, until: \""+
		now.Add(time.Hour).Format(time.RFC3339)+"\", added: \""+now.Format(time.RFC3339)+"\"}\n")
	if c := checkNamed(t, runDoctor(true), "plugin gates"); c.Status != statusWarn {
		t.Fatalf("a paused budget: %+v", c)
	}

	// a gate the plugin does not register still fails, and names the tool
	writeFile(t, ov, "version: 2\nbudget:\n  session: 5.00\nsubjects:\n  - {kind: agent, name: x, match: {agent_type: Explore}, tools: {deny: [Task]}}\n")
	c = checkNamed(t, runDoctor(true), "plugin gates")
	if c.Status != statusFail || !strings.Contains(c.Message, "gates Task,") || strings.Contains(c.Message, "*") {
		t.Fatalf("a budget and an agent gate: %+v", c)
	}

	// no budget, nothing uncovered: as before
	writeFile(t, ov, "version: 2\n")
	if c := checkNamed(t, runDoctor(true), "plugin gates"); c.Status != statusPass {
		t.Fatalf("no budget: %+v", c)
	}

	// a settings install made before the budget registers the hook, but
	// not for every tool: still the warning
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	writeFile(t, ov, "version: 2\nbudget:\n  session: 5.00\n")
	if c := checkNamed(t, runDoctor(true), "plugin gates"); c.Status != statusWarn {
		t.Fatalf("a budget beside an install that predates it: %+v", c)
	}

	// the install after the budget registers every tool
	if code := cmdEnforce([]string{"install"}); code != 0 {
		t.Fatalf("enforce install exit %d", code)
	}
	c = checkNamed(t, runDoctor(true), "plugin gates")
	if c.Status != statusPass || !strings.Contains(c.Message, "budget") {
		t.Fatalf("a budget with every tool registered in the settings: %+v", c)
	}
}

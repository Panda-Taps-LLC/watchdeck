package main

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/money"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
)

const policyUsage = `usage: watchdeck policy check

Validates your overrides.yaml and the project .watchdeck.yaml (the git
root of the current directory), prints the spend budget in force (the caps
after the project file has lowered the session cap, the warning threshold,
a pause), lists the project entries that are ignored, and lints the gates:
  - a domain entry "example.com" covers only that host, not its subdomains;
    the check names entries without a "*.example.com" twin;
  - a rule regex that does not compile (the hook then fails closed).
Exit 0 when both files are valid (warnings included), 1 when one is not.
`

// cmdPolicy is `watchdeck policy check` (M6.3).
func cmdPolicy(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "check" {
		fmt.Fprint(stderr, policyUsage)
		return 3
	}
	hp, _, err := hostPaths()
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck policy:", err)
		return 2
	}
	userPath, projectPath, _ := policyFiles(hp)
	p, warns, err := policy.Load(userPath, projectPath)
	if err != nil {
		fmt.Fprintln(stdout, "invalid:", err)
		return 1
	}
	fmt.Fprintf(stdout, "user file:    %s\n", displayHome(userPath, hp.Home))
	if p.Shadow() {
		fmt.Fprintf(stdout, "mode:         shadow (rules are observed, not enforced; %s rules shadow off)\n", paths.BinaryName)
	}
	if line := budgetLine(p, userPath, time.Now()); line != "" {
		fmt.Fprintf(stdout, "budget:       %s\n", line)
	}
	if projectPath != "" {
		fmt.Fprintf(stdout, "project file: %s\n", displayHome(projectPath, hp.Home))
	}
	lines := policyLint(p)
	for _, w := range warns {
		lines = append(lines, w.String())
	}
	if len(lines) == 0 {
		fmt.Fprintln(stdout, "ok: no warnings")
		return 0
	}
	for _, l := range lines {
		fmt.Fprintln(stdout, "warning:", l)
	}
	return 0
}

// policyLint returns the lint warnings for a loaded policy.
func policyLint(p *policy.Policy) []string {
	var out []string
	for _, s := range p.Subjects() {
		if s.Kind != policy.KindTool || s.Domains == nil {
			continue
		}
		for _, list := range [][]string{s.Domains.Deny, s.Domains.Ask} {
			have := map[string]bool{}
			for _, e := range list {
				have[strings.ToLower(e)] = true
			}
			for _, e := range list {
				le := strings.ToLower(e)
				if le == "*" || strings.HasPrefix(le, "*.") || have["*."+le] {
					continue
				}
				out = append(out, fmt.Sprintf("subjects.tool:%s.domains: %s covers only that host, not its subdomains; add *.%s if you meant them",
					manifest.DisplayPath(s.Name), manifest.DisplayPath(e), manifest.DisplayPath(e)))
			}
		}
	}
	for _, r := range p.Rules() {
		if r.Match.Regex == "" {
			continue
		}
		if _, err := regexp.Compile(r.Match.Regex); err != nil {
			out = append(out, "rules."+r.ID+": the regex does not compile; the hook treats this rule as matching (fail closed)")
		}
	}
	return out
}

// budgetLine is the text of `policy check`'s budget: line, or "" when no
// budget is in force (Plan 11): the caps as the hook applies them to a
// session without an extra, what the project file did to the session cap,
// the warning threshold, how many extras are in force and whether the
// budget is paused. A project file's ignored budget keys are not said
// here: they arrive as policy.Load's warnings.
func budgetLine(p *policy.Policy, userPath string, now time.Time) string {
	v, ok := p.Budget("")
	if !ok {
		return ""
	}
	var own manifest.Budget
	extras := 0
	if uf, _, err := policy.LoadFile(userPath); err == nil {
		if uf.Budget != nil {
			own = *uf.Budget
		}
		for _, t := range uf.Temporary {
			if t.Kind == manifest.TempBudgetExtra && t.Active(now) {
				extras++
			}
		}
	}
	var parts []string
	if v.SessionMicro != 0 {
		part := "session $" + money.FormatUSD(v.SessionMicro)
		switch {
		case own.SessionMicro == 0:
			part += " (set by the project file)"
		case v.SessionMicro < own.SessionMicro:
			part += " (the project file lowers it from $" + money.FormatUSD(own.SessionMicro) + ")"
		}
		parts = append(parts, part)
	}
	if v.DayMicro != 0 {
		parts = append(parts, "day $"+money.FormatUSD(v.DayMicro))
	}
	parts = append(parts, fmt.Sprintf("warning at %d%%", v.WarnPerMille/10))
	line := strings.Join(parts, ", ")
	switch {
	case extras == 1:
		line += "; 1 extra in force"
	case extras > 1:
		line += fmt.Sprintf("; %d extras in force", extras)
	}
	if v.Paused {
		line += "; paused (" + paths.BinaryName + " rules budget resume)"
	}
	return line
}

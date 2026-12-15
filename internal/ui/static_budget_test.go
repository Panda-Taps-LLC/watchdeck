package ui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
	"github.com/Panda-Taps-LLC/watchdeck/internal/spend"
)

// jsBlock returns the text from the first occurrence of head in src to the
// brace that closes the first "{" at or after it (the object literal head
// opens), or "". Braces are counted as they come, so a "${…}" inside the
// block is balanced and does not end it early.
func jsBlock(src, head string) string {
	i := strings.Index(src, head)
	if i < 0 {
		return ""
	}
	open := strings.IndexByte(src[i:], '{')
	if open < 0 {
		return ""
	}
	depth := 0
	for j := i + open; j < len(src); j++ {
		switch src[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[i : j+1]
			}
		}
	}
	return ""
}

// jsFunc returns the body of the two-space top-level function name in a
// page module (from its line to the next one), or "".
func jsFunc(src, name string) string {
	re := regexp.MustCompile(`(?s)\n  (?:async )?function ` + regexp.QuoteMeta(name) + `\(.*?\n  \}\n`)
	return re.FindString(src)
}

// TestRulesWiresBudget pins the Rules page's Spend budget group (Plan 11
// T5): it asks GET /api/budget for a write confirmation only with the flag
// (built from an unquoted key, as the copy lint wants), retries with a
// fresh one, writes every change through write() (the page's one caller of
// writeWithConfirm) with the budget's confirmation, sends a cap as the text
// typed (never a number), removes a cap with "off" only as the lesser
// action, pauses for an hour or resumes, turns the budget off with off
// alone, sits after the five groups, and keeps the budget's temporaries out
// of the Temporary notice and the try box's pause note.
func TestRulesWiresBudget(t *testing.T) {
	rules := staticSrc(t, "static/rules.js")
	for _, want := range []string{
		`const BUDGET_GET = BUDGET + "?" + new URLSearchParams({ nonce: 1 });`,
		`const BUDGET_PAUSE = BUDGET + "/pause";`,
		`const BUDGET_KINDS = new Set(["budget_extra", "budget_pause"]);`,
		`api.get(mint ? BUDGET_GET : BUDGET)`,
		`refetch: () => loadBudget(true),`,
		`const r = await write({ ...opts, conf: BUDGET_CONF });`,
		`(v) => (payload[which] = v)`,
		`alt: cur && other > 0 ? { label: B.removeCap, payload: { [which]: "off" } } : null,`,
		`payload: resume ? { action: "resume" } : { action: "pause", for: "1h" },`,
		`payload: { off: true } },`,
		`payload: { end_temporary: t.id } });`,
		`...groups, budgetBlock());`,
		`.filter((t) => !BUDGET_KINDS.has(t.kind));`,
		`.some((t) => t.session && !BUDGET_KINDS.has(t.kind))`,
		`if (budget.error) return wrap(`,
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("rules.js lacks %q", want)
		}
	}
	setCap := jsFunc(rules, "setCap")
	if setCap == "" {
		t.Fatal("rules.js has no setCap(which)")
	}
	for _, bad := range []string{"Number(", "parseFloat(", "parseInt(", "1e6", "1_000_000"} {
		if strings.Contains(setCap, bad) {
			t.Errorf("setCap() contains %q: a cap goes to the route as the text typed", bad)
		}
	}
	// A poll of the budget never asks for a confirmation: only loadBudget
	// with mint does, and only write()'s retry and the list view call it so.
	if n := strings.Count(rules, "BUDGET_GET"); n != 2 {
		t.Errorf("rules.js names BUDGET_GET %d times; want the declaration and loadBudget's one GET", n)
	}
}

// TestHomeWiresBudget pins Home's budget pieces (Plan 11 T5): today's
// figure comes from a plain GET /api/budget (Home never takes a budget
// write confirmation, R34), a budget item's button and filled button say
// what its first answer does, a budget item cannot be hidden for good, and
// its answers go through the needs route as the other items' do.
func TestHomeWiresBudget(t *testing.T) {
	home := staticSrc(t, "static/home.js")
	for _, want := range []string{
		`const BUDGET = "/api/budget";`,
		`const body = await api.get(BUDGET);`,
		`if (budget) verb = budgetVerb(it, allowFor[0] || "");`,
		`if (ch.budget) return budgetVerb(it, c === "allow" ? st.for : "");`,
		`hidden: ch.budget,`,
		`if (ch.budget) why = budgetWhy(it);`,
		`ch.budget ? N.budget.notNow : N.justAck`,
		`if (item.kind === "budget") loadBudget();`,
		`nudge(loadBudget);`,
	} {
		if !strings.Contains(home, want) {
			t.Errorf("home.js lacks %q", want)
		}
	}
	for _, bad := range []string{"URLSearchParams", "nonce: 1", "/api/budget/"} {
		if strings.Contains(home, bad) {
			t.Errorf("home.js contains %q: Home reads the budget, it never writes it or takes its confirmation", bad)
		}
	}
	if strings.Contains(home, "fetch(") {
		t.Error("home.js calls fetch( of its own")
	}
}

// TestCopyCoversBudgetWords: every word the budget routes send has copy, so
// no state is shown as a bare code: each place the budget is checked
// (rulebook.BudgetChecked*, GET /api/budget's checked), each reason today's
// figure is absent (other than no budget, which shows nothing), and each
// cause a spend figure is only a floor (spend.Cause.Words).
func TestCopyCoversBudgetWords(t *testing.T) {
	cp := staticSrc(t, "static/copy.js")
	budget := jsBlock(cp, "    budget: {\n      title: \"Spend budget\"")
	if budget == "" {
		t.Fatal("copy.js has no rules.budget block")
	}
	where := jsBlock(budget, "where: {")
	for _, w := range []string{rulebook.BudgetCheckedEvery, rulebook.BudgetCheckedPlugin, rulebook.BudgetCheckedProject, rulebook.BudgetCheckedPartial, rulebook.BudgetCheckedNone} {
		if !regexp.MustCompile(`\n\s*` + w + `: "`).MatchString(where) {
			t.Errorf("COPY.rules.budget.where has no sentence for %q", w)
		}
	}
	today := jsBlock(cp, "    today: {")
	reason := jsBlock(today, "reason: {")
	for _, w := range []string{todayNoTranscripts, todayUnavailable} {
		if !regexp.MustCompile(`\n\s*` + w + `: "`).MatchString(reason) {
			t.Errorf("COPY.home.today.reason has no line for %q", w)
		}
	}
	floor := jsBlock(cp, "floorWords: {")
	if floor == "" {
		t.Fatal("copy.js has no floorWords block")
	}
	for i := 0; i < 8; i++ {
		for _, w := range spend.Cause(1 << i).Words() {
			if !regexp.MustCompile(`\n\s*` + w + `: "`).MatchString(floor) {
				t.Errorf("COPY.home.need.budget.floorWords has no words for %q", w)
			}
		}
	}
	// R15's three answers, word for word.
	for _, want := range []string{
		"allowMore: (usd) => `Allow $${usd} more for this session`,",
		`pauseHour: "Pause the budget for an hour",`,
		`notNow: "Not now",`,
		"line: (usd, cap, floor) => `Today ${floor ? \"≥\" : \"≈\"} $${usd}${cap ? ` of $${cap}` : \"\"}`,",
	} {
		if !strings.Contains(cp, want) {
			t.Errorf("copy.js lacks %q", want)
		}
	}
}

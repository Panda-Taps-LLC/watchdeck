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
		// #/rules/budget, Home's link: focus on the group once it shows,
		// kept across the page's later renders
		`budgetAsked = view === "list" && kind === "budget";`,
		`if (headFocused || (budgetAsked && (budget || budgetError))) {`,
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
	// Turn off's cancel gives focus back to Turn off…, not to another row's
	// control (the opener's row is the first key; the session's Set… once
	// the budget is off and that row is gone).
	turnOff := jsFunc(rules, "turnOff")
	if !regexp.MustCompile(`payload: \{ off: true \} \},(?:\s*//[^\n]*)*\s*"off",\s*"session",\s*\);`).MatchString(turnOff) {
		t.Errorf("turnOff does not give focus back to its own row first:\n%s", turnOff)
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
		`ch.budget ? N.budget.notNow : many ? N.ackAll(many) : N.justAck`,
		`if (item.kind === "budget") loadBudget();`,
		`nudge(loadBudget);`,
		// today's link opens the budget group itself, and its name is the
		// text it shows (WCAG 2.5.3): no aria-label
		`h("a", { class: "home-today-link", href: "#/rules/budget", title: T.title }, text)`,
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

// TestBudgetSheetSaysWhatIsTrue pins two lines of a budget item's sheet
// (Plan 11 T5 review). Allowing more for a session promises no second
// notice: the hook warns a session once per cap scope and an extra does not
// take that back (internal/hook budgetKey), so a session warned before is
// stopped at the new cap without one. And an item whose spend could not be
// counted names no cap it does not have: under a day-only budget its record
// carries none (cap_usd ""), so that sentence speaks of the session's spend.
func TestBudgetSheetSaysWhatIsTrue(t *testing.T) {
	cp := staticSrc(t, "static/copy.js")
	need := jsBlock(cp, "      budget: {\n        what: \"the spend budget\"")
	if need == "" {
		t.Fatal("copy.js has no home.need.budget block")
	}
	// entry is one key of that block, up to the next key at its depth.
	entry := func(key string) string {
		m := regexp.MustCompile(`(?s)\n        ` + key + `: (.*?)\n        [A-Za-z/]`).FindStringSubmatch(need)
		if m == nil {
			t.Fatalf("home.need.budget has no %s", key)
		}
		return m[1]
	}
	allow := entry("allowSession")
	if !strings.Contains(allow, "is stopped again at the new cap") {
		t.Errorf("allowSession no longer says the session is stopped at the new cap: %s", allow)
	}
	for _, bad := range []string{"notice", "warn"} {
		if strings.Contains(strings.ToLower(allow), bad) {
			t.Errorf("allowSession promises a %s the hook does not give again: %s", bad, allow)
		}
	}
	counted := entry("counted")
	if !regexp.MustCompile(`^\(spent, cap\) =>\s*\(?cap\s*\?`).MatchString(counted) {
		t.Errorf("counted does not choose its sentence by whether there is a cap: %s", counted)
	}
	for _, want := range []string{
		"`Only $${spent} of its $${cap} budget could be counted.`",
		"`Only $${spent} of this session's spend could be counted.`",
	} {
		if !strings.Contains(counted, want) {
			t.Errorf("counted lacks %s: %s", want, counted)
		}
	}
	// and the sheet hands it the item's cap as the route sends it
	if !strings.Contains(staticSrc(t, "static/home.js"), `lines.push(B.counted(spent, b.cap_usd));`) {
		t.Error("home.js budgetWhy no longer passes b.cap_usd to counted")
	}
}

// copyEntry is the text after "key: " in block, up to the end of its line
// (a one-line entry: a string, or an arrow function on one line), or "".
func copyEntry(block, key string) string {
	m := regexp.MustCompile(`\n\s*` + regexp.QuoteMeta(key) + `: (.*?),?\n`).FindStringSubmatch(block)
	if m == nil {
		return ""
	}
	return m[1]
}

// TestBudgetNoTranscriptsSaysStillCounted (Plan 11 review E3): under
// `ui --no-transcripts` only the dashboard skips today's figure; the hook
// still counts every session and stops it at the caps (internal/hook reads
// no dashboard flag). The line says the figure is not shown here, never
// that the spend is not counted.
func TestBudgetNoTranscriptsSaysStillCounted(t *testing.T) {
	cp := staticSrc(t, "static/copy.js")
	line := copyEntry(jsBlock(jsBlock(cp, "    today: {"), "reason: {"), todayNoTranscripts)
	if line == "" {
		t.Fatal("COPY.home.today.reason has no no_transcripts line")
	}
	if strings.Contains(line, "not counted") {
		t.Errorf("no_transcripts says the spend is not counted, but sessions are still counted and stopped: %s", line)
	}
	for _, want := range []string{"not shown here", "still counts", "stops them at the caps"} {
		if !strings.Contains(line, want) {
			t.Errorf("no_transcripts lacks %q: %s", want, line)
		}
	}
}

// TestBudgetCopyNamesTheSubscription (Plan 11 review E5): the budget's two
// headline texts carry section 18's clause, so a subscriber reads the
// dollars as list-price estimates, not as a bill.
func TestBudgetCopyNamesTheSubscription(t *testing.T) {
	cp := staticSrc(t, "static/copy.js")
	for _, c := range []struct{ name, entry string }{
		{"COPY.home.today.title", copyEntry(jsBlock(cp, "    today: {"), "title")},
		{"COPY.rules.budget.lead", copyEntry(jsBlock(cp, "    budget: {\n      title: \"Spend budget\""), "lead")},
	} {
		if !strings.Contains(c.entry, "API list prices; a subscription is billed differently, and the caps are in these list-price dollars") {
			t.Errorf("%s does not say a subscription is billed differently: %s", c.name, c.entry)
		}
	}
}

// TestBudgetSessionCapSaysAProjectMayLowerIt (Plan 11 review C2): the
// Rules page shows the user file's session cap, while a project's own
// policy file may lower it for its sessions (or, beside a day-only budget,
// set one). The session row says so whenever a budget is set.
func TestBudgetSessionCapSaysAProjectMayLowerIt(t *testing.T) {
	cp := staticSrc(t, "static/copy.js")
	b := jsBlock(cp, "    budget: {\n      title: \"Spend budget\"")
	for key, want := range map[string]string{
		"sessionProject":     `"This is the cap in your overrides file; a project's own policy file can set a lower one for its sessions."`,
		"sessionProjectNone": `"A project's own policy file can still set one for its sessions."`,
	} {
		if got := copyEntry(b, key); got != want {
			t.Errorf("COPY.rules.budget.%s = %s, want %s", key, got, want)
		}
	}
	rules := staticSrc(t, "static/rules.js")
	if !strings.Contains(rules, `set ? (budget.session_micro > 0 ? B.sessionProject : B.sessionProjectNone) : null,`) {
		t.Error("rules.js does not give the session row the project hint while a budget is set")
	}
}

// TestBudgetDollarsFollowTheCap (Plan 11 review E6): a spend beside a cap
// shows as many decimals as the cap has, at least two (a $0.001 cap is not
// "About $0.00 of its $0.001"), still cut down, never rounded up; and, like
// the caps (money.FormatUSD), with no thousands commas. Every spend shown
// beside a cap is given that cap.
func TestBudgetDollarsFollowTheCap(t *testing.T) {
	cp := staticSrc(t, "static/copy.js")
	fn := regexp.MustCompile(`(?s)\nexport function dollars\(micro, cap = ""\) \{\n.*?\n\}\n?`).FindString(cp + "\n")
	if fn == "" {
		t.Fatal(`copy.js has no dollars(micro, cap = "")`)
	}
	for _, want := range []string{
		`Math.min(4, Math.max(2, `, // decimals: the cap's, from 2 to 4
		`Math.floor(micro / unit)`, // cut down
	} {
		if !strings.Contains(fn, want) {
			t.Errorf("dollars lacks %q:\n%s", want, fn)
		}
	}
	if strings.Contains(fn, "toLocale") {
		t.Errorf("dollars still writes thousands commas, which no cap has:\n%s", fn)
	}
	home := staticSrc(t, "static/home.js")
	for _, want := range []string{`const spent = dollars(b.spent_micro, b.cap_usd);`, `const spent = dollars(t.spent_micro, cap);`} {
		if !strings.Contains(home, want) {
			t.Errorf("home.js lacks %q", want)
		}
	}
	if !strings.Contains(staticSrc(t, "static/rules.js"), `T.line(dollars(t.spent_micro, cap), cap, floor)`) {
		t.Error("rules.js does not give today's spend the day cap's decimals")
	}
	for _, f := range []string{"static/home.js", "static/rules.js"} {
		if m := regexp.MustCompile(`\bdollars\([^,()]*\)`).FindString(staticSrc(t, f)); m != "" {
			t.Errorf("%s calls %s without the cap beside it", f, m)
		}
	}
}

// TestHomeDaySheetNamesTheSession (Plan 11 review E2): a day item's allow
// raises one session, the one the item names (rulebook's oldest open stop),
// and every other stopped session stays stopped. The sheet names that
// session by a short id with a link to it, and says what the others need.
func TestHomeDaySheetNamesTheSession(t *testing.T) {
	cp := staticSrc(t, "static/copy.js")
	b := jsBlock(cp, "      budget: {\n        what: \"the spend budget\"")
	if got := copyEntry(b, "dayTo"); got != `"The extra goes to one session only:"` {
		t.Errorf("COPY.home.need.budget.dayTo = %s", got)
	}
	others := jsBlock(b, "dayOthers: {")
	for _, want := range []string{
		`stop: ["Every other session that today's cap stopped stays stopped: raise it when it shows here again, or run ", { code: extendCmd }, " in a terminal."],`,
		`warn: ["Every other session that reaches today's cap is stopped as before: raise it when it shows here, or run ", { code: extendCmd }, " in a terminal."],`,
	} {
		if !strings.Contains(others, want) {
			t.Errorf("COPY.home.need.budget.dayOthers lacks %s:\n%s", want, others)
		}
	}
	if !strings.Contains(cp, "const extendCmd = \"watchdeck rules budget extend <dollars> --session <id>\";") {
		t.Error("copy.js does not name the extend command for one session")
	}
	home := staticSrc(t, "static/home.js")
	for _, want := range []string{
		`const sid = st.for === "session" ? daySession(it) : "";`,
		`lines.push([N.budget.dayTo, " ", h("code", null, short), " ", h("a", { class: "need-sheet-link need-sheet-session", href: "#/sessions/" + encodeURIComponent(sid), "aria-label": N.budget.openSessionLabel(short) }, N.budget.openSession)]);`,
		`lines.push(richText(it.budget.event === "stop" ? N.budget.dayOthers.stop : N.budget.dayOthers.warn));`,
	} {
		if !strings.Contains(home, want) {
			t.Errorf("home.js lacks %q", want)
		}
	}
	day := regexp.MustCompile(`(?s)\nfunction daySession\(.*?\n\}\n`).FindString(home)
	if !strings.Contains(day, `it.kind === "budget" && b.scope === "day" && it.session_id ? it.session_id : ""`) {
		t.Errorf("daySession does not pick a day item's session alone:\n%s", day)
	}
}

// TestBudgetSessionLinkNameStartsWithItsText (Plan 11 review E7, WCAG
// 2.5.3 Label in Name): each "Open the session" link's accessible name
// begins with the words it shows, so a voice command for the visible text
// finds it.
func TestBudgetSessionLinkNameStartsWithItsText(t *testing.T) {
	cp := staticSrc(t, "static/copy.js")
	for _, c := range []struct{ name, block string }{
		{"COPY.rules.budget", jsBlock(cp, "    budget: {\n      title: \"Spend budget\"")},
		{"COPY.home.need.budget", jsBlock(cp, "      budget: {\n        what: \"the spend budget\"")},
	} {
		shown := copyEntry(c.block, "openSession")
		label := copyEntry(c.block, "openSessionLabel")
		if shown == "" || label == "" {
			t.Errorf("%s lacks openSession or openSessionLabel", c.name)
			continue
		}
		text := strings.Trim(shown, `"`)
		if !strings.HasPrefix(label, "(id) => `"+text+" ${id}`") {
			t.Errorf("%s.openSessionLabel = %s; its name must begin with %q", c.name, label, text)
		}
	}
}

// TestBudgetExtraSaysWhenItEnds (Plan 11 review): an extra ends with its
// session, or at the 8 h backstop at the latest. The Rules row says "or by"
// that time with its date and hh:mm, rounded up to the minute, never
// earlier than the extra really ends.
func TestBudgetExtraSaysWhenItEnds(t *testing.T) {
	cp := staticSrc(t, "static/copy.js")
	b := jsBlock(cp, "    budget: {\n      title: \"Spend budget\"")
	if got, want := copyEntry(b, "extraUntil"), "(when) => `ends with its session, or by ${when} at the latest`"; got != want {
		t.Errorf("COPY.rules.budget.extraUntil = %s, want %s", got, want)
	}
	rules := staticSrc(t, "static/rules.js")
	if !strings.Contains(rules, `h("span", null, B.extraUntil(latestBy(t.until))),`) {
		t.Error("rules.js does not give an extra's row B.extraUntil(latestBy(t.until))")
	}
	latest := jsFunc(rules, "latestBy")
	for _, want := range []string{
		"Math.ceil(d.getTime() / 60000) * 60000", // up to the minute
		`C.temp.onDay(`,                          // always with its date
		`pad2(m.getHours()) + ":" + pad2(m.getMinutes())`,
	} {
		if !strings.Contains(latest, want) {
			t.Errorf("latestBy lacks %q:\n%s", want, latest)
		}
	}
}

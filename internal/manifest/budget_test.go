package manifest

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestBudgetParse (Plan 11, R1 and R2): the budget block holds a session
// cap, a day cap and a warning percent. An amount is a plain decimal number
// with at most four decimals, read as text; everything else is refused with
// an error that names the field and the rule, never the value.
// ParseOverrides agrees on error-ness for every row (the fuzz invariant).
func TestBudgetParse(t *testing.T) {
	const evil = "EVIL| requested but not granted"
	amount := "must be a dollar amount such as 5 or 2.50"
	for _, c := range []struct {
		name, body string
		want       *Budget // nil with err "" = no budget
		err        string
	}{
		{"absent", "", nil, ""},
		{"null", "budget:\n", nil, ""},
		{"both", "budget:\n  session: 5.00\n  day: 20\n", &Budget{SessionMicro: 5_000_000, DayMicro: 20_000_000}, ""},
		{"all three", "budget:\n  session: 5.00\n  day: 20\n  warn: 70\n", &Budget{SessionMicro: 5_000_000, DayMicro: 20_000_000, WarnPercent: 70}, ""},
		{"session only", "budget: {session: 0.25}\n", &Budget{SessionMicro: 250_000}, ""},
		{"day only", "budget: {day: 100000}\n", &Budget{DayMicro: 100_000_000_000}, ""},
		{"smallest", "budget: {session: 0.0001}\n", &Budget{SessionMicro: 100}, ""},
		{"comment", "budget:\n  session: 5 # dollars\n", &Budget{SessionMicro: 5_000_000}, ""},
		{"warn bounds", "budget: {day: 1, warn: 1}\n", &Budget{DayMicro: 1_000_000, WarnPercent: 1}, ""},
		{"warn 99", "budget: {day: 1, warn: 99}\n", &Budget{DayMicro: 1_000_000, WarnPercent: 99}, ""},
		{"warn default written", "budget: {day: 1, warn: 80}\n", &Budget{DayMicro: 1_000_000, WarnPercent: 80}, ""},
		{"null caps", "budget:\n  session:\n  day: 3\n", &Budget{DayMicro: 3_000_000}, ""},

		{"empty mapping", "budget: {}\n", nil, "budget: needs session or day"},
		{"warn alone", "budget: {warn: 50}\n", nil, "budget: needs session or day"},
		{"null both", "budget:\n  session:\n  day: ~\n", nil, "budget: needs session or day"},
		{"zero", "budget: {session: 0}\n", nil, "budget.session: " + amount},
		{"zero decimals", "budget: {day: 0.00}\n", nil, "budget.day: " + amount},
		{"negative", "budget: {session: -5}\n", nil, "budget.session: " + amount},
		{"negative float", "budget: {day: -0.5}\n", nil, "budget.day: " + amount},
		{"plus", "budget: {session: +5}\n", nil, "budget.session: " + amount},
		{"exponent", "budget: {session: 1e3}\n", nil, "budget.session: " + amount},
		{"float exponent", "budget: {session: 5.0e0}\n", nil, "budget.session: " + amount},
		{"hex", "budget: {session: 0x10}\n", nil, "budget.session: " + amount},
		{"octal", "budget: {session: 0o17}\n", nil, "budget.session: " + amount},
		{"old octal", "budget: {session: 017}\n", nil, "budget.session: " + amount},
		{"binary", "budget: {session: 0b11}\n", nil, "budget.session: " + amount},
		{"underscore", "budget: {session: 1_000}\n", nil, "budget.session: " + amount},
		{"five decimals", "budget: {session: 5.00000}\n", nil, "budget.session: " + amount},
		{"bare point", "budget: {session: 5.}\n", nil, "budget.session: " + amount},
		{"leading point", "budget: {session: .5}\n", nil, "budget.session: " + amount},
		{"over", "budget: {day: 100000.0001}\n", nil, "budget.day: " + amount},
		{"far over", "budget: {day: 99999999999999999999999}\n", nil, "budget.day: " + amount},
		{"seven digits", "budget: {day: 1000000}\n", nil, "budget.day: " + amount},
		{"inf", "budget: {day: .inf}\n", nil, "budget.day: " + amount},
		{"nan", "budget: {day: .nan}\n", nil, "budget.day: " + amount},
		{"bool", "budget: {day: true}\n", nil, "budget.day: " + amount},
		{"quoted", "budget: {day: \"5\"}\n", nil, "budget.day: " + amount},
		{"single quoted", "budget: {day: '5.00'}\n", nil, "budget.day: " + amount},
		{"words", "budget: {day: \"" + evil + "\"}\n", nil, "budget.day: " + amount},
		{"list", "budget: {day: [5]}\n", nil, "budget.day: " + amount},
		{"mapping", "budget: {day: {a: 1}}\n", nil, "budget.day: " + amount},
		{"tagged", "budget:\n  day: !!float 5\n", nil, "budget.day: " + amount},
		{"str tag", "budget:\n  day: !!str 5\n", nil, "budget.day: " + amount},
		{"block scalar", "budget:\n  day: |\n    5\n", nil, "budget.day: " + amount},
		{"currency", "budget: {day: $5}\n", nil, "budget.day: " + amount},
		{"alias", "packs: {exfil: &a on}\nbudget:\n  day: *a\n", nil, "budget.day: " + amount},
		{"warn zero", "budget: {day: 1, warn: 0}\n", nil, "budget.warn: must be a whole percent from 1 to 99"},
		{"warn 100", "budget: {day: 1, warn: 100}\n", nil, "budget.warn: must be a whole percent from 1 to 99"},
		{"warn fraction", "budget: {day: 1, warn: 0.8}\n", nil, "budget.warn: must be a whole percent from 1 to 99"},
		{"warn float", "budget: {day: 1, warn: 80.0}\n", nil, "budget.warn: must be a whole percent from 1 to 99"},
		{"warn negative", "budget: {day: 1, warn: -5}\n", nil, "budget.warn: must be a whole percent from 1 to 99"},
		{"warn octal", "budget: {day: 1, warn: 077}\n", nil, "budget.warn: must be a whole percent from 1 to 99"},
		{"warn hex", "budget: {day: 1, warn: 0x50}\n", nil, "budget.warn: must be a whole percent from 1 to 99"},
		{"warn quoted", "budget: {day: 1, warn: \"80\"}\n", nil, "budget.warn: must be a whole percent from 1 to 99"},
		{"warn words", "budget: {day: 1, warn: \"" + evil + "\"}\n", nil, "budget.warn: must be a whole percent from 1 to 99"},
		{"warn percent sign", "budget: {day: 1, warn: 80%}\n", nil, "budget.warn: must be a whole percent from 1 to 99"},
		{"unknown key", "budget: {day: 1, \"" + evil + "\": 1}\n", nil, "unknown field"},
		{"off key", "budget: {off: true}\n", nil, "unknown field"},
		{"scalar", "budget: 5\n", nil, "invalid overrides"},
		{"list block", "budget: [5]\n", nil, "invalid overrides"},
		{"string block", "budget: \"" + evil + "\"\n", nil, "invalid overrides"},
		{"duplicate key", "budget: {day: 1}\nbudget: {day: 2}\n", nil, "invalid overrides"},
		{"duplicate cap", "budget:\n  day: 1\n  day: 2\n", nil, "invalid overrides"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := []byte("version: 2\n" + c.body)
			f, err := ParsePolicyFile(src)
			_, oerr := ParseOverrides(src)
			if (err == nil) != (oerr == nil) {
				t.Fatalf("ParsePolicyFile err %v, ParseOverrides err %v", err, oerr)
			}
			if c.err == "" {
				if err != nil {
					t.Fatalf("err %v", err)
				}
				if !reflect.DeepEqual(f.Budget, c.want) {
					t.Fatalf("Budget %+v, want %+v", f.Budget, c.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted, Budget %+v", f.Budget)
			}
			if !strings.Contains(err.Error(), c.err) {
				t.Fatalf("err %q lacks %q", err, c.err)
			}
			if strings.Contains(err.Error(), "EVIL") || strings.Contains(err.Error(), "|") {
				t.Fatalf("err %q echoes the value", err)
			}
		})
	}

	// A version 1 file has no budget key.
	if _, err := ParsePolicyFile([]byte("version: 1\nbudget: {day: 5}\n")); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("v1 with budget: %v", err)
	}
}

// TestBudgetHostileYAML: the lexer pre-scan (safeio.ScanYAML) refuses a
// deeply nested or alias-heavy budget block before the decoder sees it, and
// a huge number never reaches integer arithmetic.
func TestBudgetHostileYAML(t *testing.T) {
	// more aliases than the pre-scan allows (safeio.MaxAliases), one of them
	// the day cap
	anchors := "version: 2\npacks: {exfil: &a on}\nbudget:\n  session: &cap 5\n  day: *cap\nrule_overrides:\n"
	for i := 0; i < 20; i++ {
		anchors += "  \"exfil/r" + strconv.Itoa(i) + "\": *a\n"
	}
	for name, src := range map[string]string{
		"nested flow":    "version: 2\nbudget: {day: " + strings.Repeat("[", 5000) + "\n",
		"nested mapping": "version: 2\nbudget: " + strings.Repeat("{session: ", 100) + "\n",
		"many aliases":   anchors,
	} {
		for parser, parse := range map[string]func([]byte) error{
			"ParsePolicyFile": func(b []byte) error { _, err := ParsePolicyFile(b); return err },
			"ParseOverrides":  func(b []byte) error { _, err := ParseOverrides(b); return err },
		} {
			if err := parse([]byte(src)); err == nil || err.Error() != "malformed YAML (too deeply nested)" {
				t.Errorf("%s, %s: %v", name, parser, err)
			}
		}
	}
	// 4000 digits: a value-free amount error, no panic, no overflow.
	_, err := ParsePolicyFile([]byte("version: 2\nbudget: {session: " + strings.Repeat("9", 4000) + "}\n"))
	if err == nil || !strings.Contains(err.Error(), "budget.session: must be a dollar amount") || strings.Contains(err.Error(), "999") {
		t.Errorf("long digits: %v", err)
	}
	// An anchored plain number is still that number, and the decoder hands
	// an alias to it over as the same node: both read 5. An alias to
	// anything else is refused like the thing itself (TestBudgetParse).
	f, err := ParsePolicyFile([]byte("version: 2\nbudget:\n  session: &cap 5\n  day: *cap\n"))
	if err != nil || f.Budget == nil || *f.Budget != (Budget{SessionMicro: 5_000_000, DayMicro: 5_000_000}) {
		t.Errorf("anchor and alias: %+v %v", f.Budget, err)
	}
	if _, err := ParsePolicyFile([]byte("version: 2\nbudget:\n  session: &cap 5e0\n  day: *cap\n")); err == nil || !strings.Contains(err.Error(), "budget.session: must be a dollar amount") {
		t.Errorf("anchored exponent: %v", err)
	}
}

// TestBudgetProjectFileParses (R3): a project file may carry any budget key
// the user file may; which of them apply is internal/policy's decision
// (NewAt ignores day and warn with a warning).
func TestBudgetProjectFileParses(t *testing.T) {
	f, err := ParseProjectPolicyFile([]byte("version: 2\nbudget: {session: 2, day: 9, warn: 50}\n"))
	if err != nil || f.Budget == nil || *f.Budget != (Budget{SessionMicro: 2_000_000, DayMicro: 9_000_000, WarnPercent: 50}) {
		t.Fatalf("project budget: %+v %v", f.Budget, err)
	}
	// Budget temporaries are refused there like every other temporary.
	src := "version: 2\ntemporary:\n  - {id: t-0000abcd, kind: budget_pause, until: \"2026-12-13T11:00:00Z\", added: \"2026-12-13T10:00:00Z\"}\n"
	if _, err := ParseProjectPolicyFile([]byte(src)); err == nil || !strings.Contains(err.Error(), "temporary: not allowed in a project file") {
		t.Fatalf("project budget pause: %v", err)
	}

	// The needs-a-cap rule is the user file's alone (whole-branch review
	// B1): a project block holding only keys internal/policy ignores (warn,
	// day) or nothing parses, so the project's other entries stay in force,
	// for the hook's rules and for the sandbox's skill view alike. The user
	// file still refuses such a block (TestBudgetParse "warn alone").
	rule := "rules:\n  - {id: no-curl, tool: Bash, match: {argv0: [curl]}, action: deny}\n" +
		"subjects:\n  - {kind: skill, name: pdf, grant: {network: localhost}}\n"
	for name, c := range map[string]struct {
		body string
		want Budget
	}{
		"warn alone":    {"budget: {warn: 50}\n", Budget{WarnPercent: 50}},
		"day alone":     {"budget: {day: 9}\n", Budget{DayMicro: 9_000_000}},
		"day and warn":  {"budget: {day: 9, warn: 50}\n", Budget{DayMicro: 9_000_000, WarnPercent: 50}},
		"empty mapping": {"budget: {}\n", Budget{}},
		"null caps":     {"budget:\n  session:\n  day: ~\n", Budget{}},
	} {
		src := []byte("version: 2\n" + c.body + rule)
		f, err := ParseProjectPolicyFile(src)
		if err != nil || f.Budget == nil || *f.Budget != c.want {
			t.Errorf("%s: project Budget %+v, err %v; want %+v", name, f.Budget, err, c.want)
			continue
		}
		if len(f.Rules) != 1 || f.Rules[0].ID != "no-curl" {
			t.Errorf("%s: the project's rules were not kept: %+v", name, f.Rules)
		}
		o, err := parseOverrides(src, true)
		if err != nil || o.Skills["pdf"].Network == nil || *o.Skills["pdf"].Network != NetLocalhost {
			t.Errorf("%s: the project's skill view: %+v, err %v", name, o.Skills, err)
		}
		_, uerr := ParsePolicyFile(src)
		if _, oerr := ParseOverrides(src); (uerr == nil) != (oerr == nil) {
			t.Errorf("%s: user parsers disagree: %v / %v", name, uerr, oerr)
		}
		if needsCap := c.want.SessionMicro == 0 && c.want.DayMicro == 0; needsCap != (uerr != nil && strings.Contains(uerr.Error(), "budget: needs session or day")) {
			t.Errorf("%s: user file err %v", name, uerr)
		}
	}
	// A value the parser refuses is still refused in a project file, with
	// the field and no value.
	for name, c := range map[string]struct{ body, want string }{
		"warn 100":    {"budget: {warn: 100}\n", "budget.warn: must be a whole percent from 1 to 99"},
		"warn quoted": {"budget: {warn: \"EVIL|\"}\n", "budget.warn: must be a whole percent from 1 to 99"},
		"day zero":    {"budget: {day: 0}\n", "budget.day: must be a dollar amount"},
		"session exp": {"budget: {session: 1e3}\n", "budget.session: must be a dollar amount"},
		"unknown key": {"budget: {weekly: 5}\n", "unknown field"},
	} {
		src := []byte("version: 2\n" + c.body)
		_, err := ParseProjectPolicyFile(src)
		_, oerr := parseOverrides(src, true)
		if err == nil || oerr == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "EVIL") {
			t.Errorf("%s: project err %v / %v, want %q", name, err, oerr, c.want)
		}
	}
}

// TestBudgetCloneIsDeep pins the Clone trap: policy.Apply works on a clone,
// so a Clone that dropped or shared Budget would lose or leak the caps on
// every other edit.
func TestBudgetCloneIsDeep(t *testing.T) {
	f := PolicyFile{Version: 2, Budget: &Budget{SessionMicro: 5_000_000, DayMicro: 20_000_000, WarnPercent: 70}}
	c := f.Clone()
	if c.Budget == nil || *c.Budget != *f.Budget {
		t.Fatalf("Clone dropped Budget: %+v", c.Budget)
	}
	c.Budget.SessionMicro = 1
	if f.Budget.SessionMicro != 5_000_000 {
		t.Fatal("Clone shares Budget")
	}
	if (PolicyFile{}).Clone().Budget != nil {
		t.Fatal("Clone invented a Budget")
	}
	// Project survives a Clone too: policy.Apply checks the clone with
	// the project rules (fix wave R47 b).
	if !(PolicyFile{Project: true}).Clone().Project || (PolicyFile{}).Clone().Project {
		t.Fatal("Clone does not keep Project")
	}
}

// TestProjectParserMarksTheFile (fix wave R47 b): a file read by the
// project parser says so, version 1 and 2 alike; the user parsers never
// set it.
func TestProjectParserMarksTheFile(t *testing.T) {
	for _, src := range []string{"version: 2\nbudget: {warn: 50}\n", "version: 2\n", "version: 1\nskills:\n  pdf:\n    network: localhost\n"} {
		f, err := ParseProjectPolicyFile([]byte(src))
		if err != nil || !f.Project {
			t.Errorf("%q: project parse Project=%v err %v", src, f.Project, err)
		}
		if u, err := ParsePolicyFile([]byte(src)); err == nil && u.Project {
			t.Errorf("%q: the user parser set Project", src)
		}
	}
}

func TestBudgetValidate(t *testing.T) {
	for _, c := range []struct {
		b    Budget
		want string
	}{
		{Budget{SessionMicro: 5_000_000}, ""},
		{Budget{DayMicro: 100}, ""},
		{Budget{SessionMicro: 100_000_000_000, DayMicro: 100, WarnPercent: 99}, ""},
		{Budget{}, "budget: needs session or day"},
		{Budget{WarnPercent: 50}, "budget: needs session or day"},
		{Budget{SessionMicro: -1}, "budget.session: "},
		{Budget{SessionMicro: 50}, "budget.session: "},
		{Budget{SessionMicro: 150}, "budget.session: "},
		{Budget{DayMicro: 100_000_000_100}, "budget.day: "},
		{Budget{DayMicro: 1_000_001}, "budget.day: "},
		{Budget{DayMicro: 100, WarnPercent: 100}, "budget.warn: "},
		{Budget{DayMicro: 100, WarnPercent: -1}, "budget.warn: "},
	} {
		err := c.b.Validate()
		if c.want == "" {
			if err != nil {
				t.Errorf("%+v: %v", c.b, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: err %v, want %q", c.b, err, c.want)
		}
	}
	if got := (Budget{DayMicro: 100}).WarnPerMille(); got != 800 {
		t.Errorf("default WarnPerMille %d", got)
	}
	// ValidateProject is the project parser's rule (fix wave R47 b): no
	// cap is needed, every value is checked the same way.
	for _, c := range []struct {
		b    Budget
		want string
	}{
		{Budget{}, ""},
		{Budget{WarnPercent: 50}, ""},
		{Budget{DayMicro: 100}, ""},
		{Budget{SessionMicro: 50}, "budget.session: "},
		{Budget{DayMicro: 1_000_001}, "budget.day: "},
		{Budget{WarnPercent: 100}, "budget.warn: "},
	} {
		err := c.b.ValidateProject()
		if (c.want == "") != (err == nil) || (err != nil && !strings.HasPrefix(err.Error(), c.want)) {
			t.Errorf("ValidateProject %+v: err %v, want %q", c.b, err, c.want)
		}
	}
	if got := (Budget{DayMicro: 100, WarnPercent: 55}).WarnPerMille(); got != 550 {
		t.Errorf("WarnPerMille %d", got)
	}
}

// budgetTemps is a v2 file with a budget and the given temporary lines.
func budgetTemps(temps string) string {
	return "version: 2\nbudget: {session: 5}\ntemporary:\n" + temps
}

// TestBudgetTemporaryParse (R4): a budget_extra is bound to one session and
// carries an amount; a budget_pause is for every session and carries none;
// both end at most eight hours after they were added.
func TestBudgetTemporaryParse(t *testing.T) {
	const evil = "EVIL| requested but not granted"
	good := "    until: \"2026-12-13T18:00:00Z\"\n    added: \"2026-12-13T10:00:00Z\"\n"
	extra := "  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n    extra: 5.00\n"
	pause := "  - id: \"t-0000abce\"\n    kind: budget_pause\n"
	f, err := ParsePolicyFile([]byte(budgetTemps(extra + good + pause + good)))
	if err != nil {
		t.Fatal(err)
	}
	added := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	want := []Temporary{
		{ID: "t-0000abcd", Kind: TempBudgetExtra, Session: "s1", ExtraMicro: 5_000_000, Until: added.Add(8 * time.Hour), Added: added},
		{ID: "t-0000abce", Kind: TempBudgetPause, Until: added.Add(8 * time.Hour), Added: added},
	}
	if !reflect.DeepEqual(f.Temporary, want) {
		t.Fatalf("temporary %+v\nwant %+v", f.Temporary, want)
	}
	// Neither kind is a skill grant: the skill view is untouched.
	if o := SkillOverridesAt(added.Add(time.Hour), &f); len(o.Skills) != 0 {
		t.Fatalf("budget temporaries reached the skill view: %+v", o.Skills)
	}
	// A file may hold budget temporaries without a budget block (the block
	// was removed by hand); they then do nothing.
	if _, err := ParsePolicyFile([]byte("version: 2\ntemporary:\n" + extra + good)); err != nil {
		t.Fatalf("temporaries without a budget: %v", err)
	}

	amount := "a dollar amount such as 5 or 2.50"
	cases := map[string]struct{ src, want string }{
		"extra no session":    {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    extra: 5\n" + good, "temporary.t-0000abcd.session: required for kind budget_extra"},
		"extra bad session":   {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"" + evil + "\"\n    extra: 5\n" + good, "temporary.t-0000abcd.session: required for kind budget_extra"},
		"extra dash session":  {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"-rf\"\n    extra: 5\n" + good, "temporary.t-0000abcd.session: required for kind budget_extra"},
		"extra slash session": {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"../x\"\n    extra: 5\n" + good, "temporary.t-0000abcd.session: required for kind budget_extra"},
		"extra long session":  {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"" + strings.Repeat("a", 129) + "\"\n    extra: 5\n" + good, "temporary.t-0000abcd.session: required for kind budget_extra"},
		"extra no amount":     {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n" + good, "temporary.t-0000abcd.extra: required for kind budget_extra, " + amount},
		"extra zero":          {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n    extra: 0\n" + good, "temporary.t-0000abcd.extra: required for kind budget_extra, " + amount},
		"extra negative":      {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n    extra: -5\n" + good, "temporary.t-0000abcd.extra: required for kind budget_extra, " + amount},
		"extra exponent":      {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n    extra: 1e3\n" + good, "temporary.t-0000abcd.extra: required for kind budget_extra, " + amount},
		"extra over":          {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n    extra: 100001\n" + good, "temporary.t-0000abcd.extra: required for kind budget_extra, " + amount},
		"extra quoted":        {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n    extra: \"" + evil + "\"\n" + good, "temporary.t-0000abcd.extra: required for kind budget_extra, " + amount},
		"extra with rule":     {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n    extra: 5\n    rule: \"exfil/x\"\n" + good, "temporary.t-0000abcd.rule: not allowed for kind budget_extra"},
		"extra with skill":    {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n    extra: 5\n    skill: \"canary\"\n" + good, "temporary.t-0000abcd.skill: not allowed for kind budget_extra"},
		"extra with grant":    {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n    extra: 5\n    grant: {network: all}\n" + good, "temporary.t-0000abcd.grant: not allowed for kind budget_extra"},
		"extra over 8h":       {"  - id: \"t-0000abcd\"\n    kind: budget_extra\n    session: \"s1\"\n    extra: 5\n    until: \"2026-12-13T18:00:01Z\"\n    added: \"2026-12-13T10:00:00Z\"\n", "temporary.t-0000abcd.until: at most 8 hours after added"},
		"pause with session":  {pause + "    session: \"s1\"\n" + good, "temporary.t-0000abce.session: not allowed for kind budget_pause"},
		"pause with extra":    {pause + "    extra: 5\n" + good, "temporary.t-0000abce.extra: not allowed for kind budget_pause"},
		"pause with rule":     {pause + "    rule: \"exfil/x\"\n" + good, "temporary.t-0000abce.rule: not allowed for kind budget_pause"},
		"pause with skill":    {pause + "    skill: \"canary\"\n" + good, "temporary.t-0000abce.skill: not allowed for kind budget_pause"},
		"pause with grant":    {pause + "    grant: {network: all}\n" + good, "temporary.t-0000abce.grant: not allowed for kind budget_pause"},
		"pause over 8h":       {pause + "    until: \"2026-12-13T18:00:01Z\"\n    added: \"2026-12-13T10:00:00Z\"\n", "temporary.t-0000abce.until: at most 8 hours after added"},
		"pause until first":   {pause + "    until: \"2026-12-13T09:00:00Z\"\n    added: \"2026-12-13T10:00:00Z\"\n", "temporary.t-0000abce.until: must be after added"},
		"rule with extra":     {"  - id: \"t-0000abcd\"\n    kind: rule\n    rule: \"exfil/x\"\n    extra: 5\n" + good, "temporary.t-0000abcd.extra: not allowed for kind rule"},
		"grant with extra":    {"  - id: \"t-0000abcd\"\n    kind: grant\n    skill: \"canary\"\n    grant: {network: all}\n    extra: 5\n" + good, "temporary.t-0000abcd.extra: not allowed for kind grant"},
		"unknown kind":        {"  - id: \"t-0000abcd\"\n    kind: budget\n" + good, "temporary.t-0000abcd.kind: must be rule, grant, budget_extra or budget_pause"},
	}
	for name, c := range cases {
		src := budgetTemps(c.src)
		_, err := ParsePolicyFile([]byte(src))
		if err == nil {
			t.Errorf("%s: accepted\n%s", name, src)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q, want %q", name, err, c.want)
		}
		if strings.Contains(err.Error(), "EVIL") || strings.Contains(err.Error(), "|") {
			t.Errorf("%s: error echoes the value: %v", name, err)
		}
		if _, oerr := ParseOverrides([]byte(src)); oerr == nil {
			t.Errorf("%s: ParseOverrides accepted", name)
		}
	}
}

// TestBudgetTemporaryIDs: the new kinds leave every existing id as it was
// (the amount is not in the hash), and an extra's id depends on its session.
func TestBudgetTemporaryIDs(t *testing.T) {
	added := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	// pinned before the budget kinds existed (TestTemporaryIDStable's entry)
	old := Temporary{Kind: TempRule, Rule: "exfil/x", Session: "s1", Added: added}
	if got := TemporaryID(old); got != TemporaryIDN(old, 0) || !ValidTemporaryID(got) {
		t.Fatalf("id %q", got)
	}
	a := Temporary{Kind: TempBudgetExtra, Session: "s1", ExtraMicro: 5_000_000, Added: added}
	b := a
	b.ExtraMicro = 1_000_000
	if TemporaryID(a) != TemporaryID(b) {
		t.Fatal("the amount is in the id")
	}
	c := a
	c.Session = "s2"
	if TemporaryID(a) == TemporaryID(c) {
		t.Fatal("the session is not in the id")
	}
	if TemporaryIDN(a, 1) == TemporaryID(a) || TemporaryIDN(a, 1) == TemporaryIDN(a, 2) {
		t.Fatal("TemporaryIDN does not separate same-second extras")
	}
	if TemporaryID(Temporary{Kind: TempBudgetPause, Added: added}) == TemporaryID(Temporary{Kind: TempBudgetExtra, Added: added}) {
		t.Fatal("the kind is not in the id")
	}
}

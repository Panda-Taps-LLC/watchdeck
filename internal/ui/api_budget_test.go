package ui

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/ostest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
	"github.com/Panda-Taps-LLC/watchdeck/internal/settings"
)

// Plan 11, T4a: GET /api/budget and the three budget write routes (R18).

const (
	budgetSessA = "aaaaaaaa-1111-4111-8111-111111111111"
	budgetSessB = "bbbbbbbb-2222-4222-8222-222222222222"
)

type budgetView struct {
	rulebook.BudgetStatus
	Today *struct {
		Date       string   `json:"date"`
		SpentMicro int64    `json:"spent_micro"`
		SpentUSD   string   `json:"spent_usd"`
		Floor      []string `json:"floor"`
		Incomplete bool     `json:"incomplete"`
		AsOf       string   `json:"as_of"`
	} `json:"today"`
	TodayReason     string `json:"today_reason"`
	AnyToolHook     bool   `json:"any_tool_hook"`
	Checked         string `json:"checked"`
	PromptChecked   bool   `json:"prompt_checked"`
	File            string `json:"file"`
	Nonce           string `json:"nonce"`
	NonceTTLSeconds int    `json:"nonce_ttl_seconds"`
}

type budgetWriteView struct {
	Changed      bool                  `json:"changed"`
	Written      []string              `json:"written"`
	Backups      []string              `json:"backups"`
	TemporaryIDs []string              `json:"temporary_ids"`
	Resolved     []string              `json:"resolved"`
	Budget       rulebook.BudgetStatus `json:"budget"`
	AnyToolHook  bool                  `json:"any_tool_hook"`
	Warning      string                `json:"warning"`
	Nonce        string                `json:"nonce"`
	Error        string                `json:"error"`
}

// getBudget is GET /api/budget?nonce=1: the answer with a nonce for the
// budget writes, as the Rules page asks for it.
func getBudget(t *testing.T, ts *testServer) (budgetView, string) {
	t.Helper()
	return getBudgetAt(t, ts, "?nonce=1")
}

// getBudgetAt is GET /api/budget with query ("" is Home's poll, which
// takes no nonce).
func getBudgetAt(t *testing.T, ts *testServer, query string) (budgetView, string) {
	t.Helper()
	resp, b := ts.do(t, req{Path: "/api/budget" + query, Token: ts.s.Token()})
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/budget%s = %d %s", query, resp.StatusCode, b)
	}
	var v budgetView
	decode(t, b, &v)
	return v, string(b)
}

func postBudget(t *testing.T, ts *testServer, path, body string) (int, budgetWriteView, []byte) {
	t.Helper()
	resp, b := ts.do(t, req{Method: "POST", Path: path, Body: body, Origin: "auto", Token: ts.s.Token(), Header: jsonCT()})
	var v budgetWriteView
	decode(t, b, &v)
	return resp.StatusCode, v, b
}

// setBudgetFile gives the user file a budget of 5.00 a session and 20.00 a
// day.
func setBudgetFile(t *testing.T, o Options) {
	t.Helper()
	s, d := int64(5_000_000), int64(20_000_000)
	if _, err := policy.SetBudget(o.Paths.OverridesFile(), policy.BudgetPatch{Session: &s, Day: &d}); err != nil {
		t.Fatal(err)
	}
}

func userBudget(t *testing.T, o Options) *manifest.Budget {
	t.Helper()
	f, _, err := policy.LoadFile(o.Paths.OverridesFile())
	if err != nil {
		t.Fatal(err)
	}
	return f.Budget
}

func budgetStop(o Options, scope, session string, ago time.Duration, spent, limit int64) activity.Record {
	return activity.Record{Kind: activity.KindBudget, TS: time.Now().Add(-ago).UTC().Format(time.RFC3339Nano), SessionID: session, Cwd: o.Cwd,
		Event: activity.BudgetStop, Scope: scope, SpentMicro: spent, CapMicro: limit}
}

func TestBudgetGetShape(t *testing.T) {
	ostest.NotOnWindowsYet(t)
	o := fixtureOptions(t)
	ts := startServer(t, o)
	v, raw := getBudget(t, ts)
	if v.Set || v.SessionMicro != 0 || v.SessionUSD != "" || v.WarnPercent != 0 || v.PausedUntil != "" || v.Error != "" {
		t.Errorf("no budget: %s", raw)
	}
	if v.Today != nil || v.TodayReason != todayNoBudget {
		t.Errorf("no budget, yet today = %+v reason %q", v.Today, v.TodayReason)
	}
	if v.AnyToolHook {
		t.Errorf("any_tool_hook without a settings file")
	}
	if !strings.Contains(raw, `"temporaries":[]`) || !strings.Contains(raw, `"today":null`) {
		t.Errorf("lists must not be null and today must be there: %s", raw)
	}
	if v.File == "" || strings.Contains(raw, o.Paths.Home) {
		t.Errorf("file = %q; the answer must not hold the home directory: %s", v.File, raw)
	}
	checkNonce(t, v.Nonce, v.NonceTTLSeconds)

	setBudgetFile(t, o)
	if _, err := policy.AddBudgetExtra(o.Paths.OverridesFile(), budgetSessA, 2_500_000); err != nil {
		t.Fatal(err)
	}
	if _, err := policy.PauseBudget(o.Paths.OverridesFile(), time.Hour); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(o.Paths.Home, "bin", "watchdeck")
	if _, err := settings.InstallWith(o.Paths.ClaudeSettings(), bin, settings.NeededExtra(o.Paths.OverridesFile(), "", nil)); err != nil {
		t.Fatal(err)
	}
	v, raw = getBudget(t, ts)
	if !v.Set || v.SessionMicro != 5_000_000 || v.SessionUSD != "5.00" || v.DayMicro != 20_000_000 || v.DayUSD != "20.00" || v.WarnPercent != 80 {
		t.Errorf("caps: %s", raw)
	}
	if v.PausedUntil == "" || len(v.Temporaries) != 2 {
		t.Fatalf("temporaries: %s", raw)
	}
	for _, tm := range v.Temporaries {
		if !manifest.ValidTemporaryID(tm.ID) || tm.Until == "" || tm.Sentence == "" {
			t.Errorf("temporary %+v", tm)
		}
		if tm.Kind == manifest.TempBudgetExtra && (tm.Session != budgetSessA || tm.ExtraMicro != 2_500_000 || tm.ExtraUSD != "2.50") {
			t.Errorf("extra %+v", tm)
		}
	}
	if !v.AnyToolHook {
		t.Errorf("the * group enforce install wrote is not reported: %s", raw)
	}
	// a file that does not parse is an answer, not a failure
	if err := os.WriteFile(o.Paths.OverridesFile(), []byte("version: 2\nbudget: {session: nope}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	v, raw = getBudget(t, ts)
	if v.Set || v.Error == "" || strings.Contains(raw, "nope") {
		t.Errorf("a broken file: %s", raw)
	}
	if v.Today != nil || v.TodayReason != todayUnavailable {
		t.Errorf("a broken file: today %+v, reason %q", v.Today, v.TodayReason)
	}
}

// TestBudgetGetSaysWhereItIsChecked (R37): the Rules page's state line
// reads where the budget is checked from the same facts doctor reads.
func TestBudgetGetSaysWhereItIsChecked(t *testing.T) {
	ostest.NotOnWindowsYet(t)
	o := fixtureOptions(t)
	ts := startServer(t, o)
	setBudgetFile(t, o)
	v, raw := getBudgetAt(t, ts, "")
	if v.Checked != rulebook.BudgetCheckedNone || v.PromptChecked {
		t.Errorf("no settings file: %s", raw)
	}
	bin := filepath.Join(o.Paths.Home, "bin", "watchdeck")
	if _, err := settings.Install(o.Paths.ClaudeSettings(), bin); err != nil {
		t.Fatal(err)
	}
	if v, raw = getBudgetAt(t, ts, ""); v.Checked != rulebook.BudgetCheckedPartial || !v.PromptChecked {
		t.Errorf("base install: %s", raw)
	}
	if _, err := settings.InstallWith(o.Paths.ClaudeSettings(), bin, settings.NeededExtra(o.Paths.OverridesFile(), "", nil)); err != nil {
		t.Fatal(err)
	}
	if v, raw = getBudgetAt(t, ts, ""); v.Checked != rulebook.BudgetCheckedEvery || !v.PromptChecked {
		t.Errorf("every tool: %s", raw)
	}
}

// TestBudgetWriteWarnsWhatGetSays (R37): the warning a budget write answers
// with and the state line GET /api/budget feeds are worked out for the same
// project (the dashboard's own, or the ?project= of the request), so the
// toast after a change never contradicts the page. In every state the
// write's warning is the coverage's own sentence for that project, it is
// empty exactly when GET says every tool call and each prompt are checked,
// and any_tool_hook is the same on both.
func TestBudgetWriteWarnsWhatGetSays(t *testing.T) {
	ostest.NotOnWindowsYet(t)
	o := fixtureOptions(t)
	ts := startServer(t, o)
	setBudgetFile(t, o)
	root := paths.ProjectRoot(o.Cwd, o.Paths.Home)
	if root == "" {
		t.Fatal("the fixture's cwd has no git root")
	}
	user, project := o.Paths.ClaudeSettings(), paths.ProjectSettings(root)
	bin := filepath.Join(o.Paths.Home, "bin", "watchdeck")
	everyTool := func(path string) {
		t.Helper()
		if _, err := settings.InstallWith(path, bin, settings.NeededExtra(o.Paths.OverridesFile(), "", nil)); err != nil {
			t.Fatal(err)
		}
	}
	empty := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plugin := filepath.Join(o.Paths.ClaudeDir, "plugins", "installed_plugins.json")
	states := []struct {
		name    string
		setup   func()
		checked string
	}{
		{"nothing registered", func() {}, rulebook.BudgetCheckedNone},
		{"base install", func() {
			if _, err := settings.Install(user, bin); err != nil {
				t.Fatal(err)
			}
		}, rulebook.BudgetCheckedPartial},
		{"every tool", func() { everyTool(user) }, rulebook.BudgetCheckedEvery},
		{"this project only", func() { empty(user); everyTool(project) }, rulebook.BudgetCheckedProject},
		{"plugin only", func() {
			empty(project)
			if err := os.WriteFile(plugin, []byte(`{"version":2,"plugins":{"watchdeck@watchdeck":[{"scope":"user","installPath":"/fake/plugin","version":"0.1.0"}]}}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}, rulebook.BudgetCheckedPlugin},
	}
	for i, st := range states {
		st.setup()
		g, raw := getBudget(t, ts)
		if g.Checked != st.checked {
			t.Fatalf("%s: GET says checked %q, want %q: %s", st.name, g.Checked, st.checked, raw)
		}
		code, w, b := postBudget(t, ts, "/api/budget", `{"nonce":"`+g.Nonce+`","warn":`+strconv.Itoa(60+i)+`}`)
		if code != 200 || !w.Changed {
			t.Fatalf("%s: set = %d %s", st.name, code, b)
		}
		want := rulebook.BudgetCoverageAt(o.Paths, root).Warning()
		if w.Warning != want {
			t.Errorf("%s: the write warns\n %q\nwhere the page's project is\n %q", st.name, w.Warning, want)
		}
		if (w.Warning == "") != (g.Checked == rulebook.BudgetCheckedEvery && g.PromptChecked) {
			t.Errorf("%s: warning %q beside GET's checked %q, prompt_checked %v", st.name, w.Warning, g.Checked, g.PromptChecked)
		}
		if w.AnyToolHook != g.AnyToolHook {
			t.Errorf("%s: any_tool_hook %v on the write, %v on GET", st.name, w.AnyToolHook, g.AnyToolHook)
		}
	}
	// a ?project= the dashboard does not know is refused before the
	// confirmation is spent, on a write as on GET
	g, _ := getBudget(t, ts)
	resp, b := ts.do(t, req{Method: "POST", Path: "/api/budget?project=/nowhere", Body: `{"nonce":"` + g.Nonce + `","warn":50}`, Origin: "auto", Token: ts.s.Token(), Header: jsonCT()})
	if resp.StatusCode != 400 {
		t.Errorf("unknown project = %d %s", resp.StatusCode, b)
	}
	if code, _, b := postBudget(t, ts, "/api/budget", `{"nonce":"`+g.Nonce+`","warn":50}`); code != 200 {
		t.Errorf("the confirmation was spent by a refused project: %d %s", code, b)
	}
}

func TestBudgetSet(t *testing.T) {
	o := fixtureOptions(t)
	ts := startServer(t, o)
	g, _ := getBudget(t, ts)
	code, v, b := postBudget(t, ts, "/api/budget", `{"nonce":"`+g.Nonce+`","session":"5.00","day":"20","warn":70}`)
	if code != 200 || !v.Changed || v.Nonce == "" || v.Nonce == g.Nonce {
		t.Fatalf("set = %d %s", code, b)
	}
	if bud := userBudget(t, o); bud == nil || bud.SessionMicro != 5_000_000 || bud.DayMicro != 20_000_000 || bud.WarnPercent != 70 {
		t.Fatalf("file budget = %+v", bud)
	}
	if !v.Budget.Set || v.Budget.SessionUSD != "5.00" || v.Budget.DayUSD != "20.00" || v.Budget.WarnPercent != 70 {
		t.Errorf("answer's budget = %+v", v.Budget)
	}
	if len(v.Written) != 1 || strings.Contains(string(b), o.Paths.Home) {
		t.Errorf("written = %v; no home directory in the answer: %s", v.Written, b)
	}
	// R17, R37: nothing registered yet, and the answer says the budget is
	// not checked at all
	if v.AnyToolHook || !strings.Contains(v.Warning, "not checked") {
		t.Errorf("warning = %q, any_tool_hook %v", v.Warning, v.AnyToolHook)
	}
	for _, list := range [][]string{v.Backups, v.TemporaryIDs, v.Resolved} {
		if list == nil {
			t.Errorf("a null list: %s", b)
		}
	}
	// only what is named changes; null and "off" each remove one cap; a
	// null warn puts the default back
	code, v, b = postBudget(t, ts, "/api/budget", `{"nonce":"`+v.Nonce+`","session":"off","warn":null}`)
	if code != 200 || len(v.Backups) != 1 {
		t.Fatalf("session off = %d %s", code, b)
	}
	if bud := userBudget(t, o); bud.SessionMicro != 0 || bud.DayMicro != 20_000_000 || bud.WarnPercent != 0 {
		t.Errorf("after session off: %+v", bud)
	}
	if v.Budget.WarnPercent != 80 || v.Budget.SessionUSD != "" {
		t.Errorf("answer's budget = %+v", v.Budget)
	}
	code, v, b = postBudget(t, ts, "/api/budget", `{"nonce":"`+v.Nonce+`","session":"2.5","day":null}`)
	if code != 200 {
		t.Fatalf("day null = %d %s", code, b)
	}
	if bud := userBudget(t, o); bud.SessionMicro != 2_500_000 || bud.DayMicro != 0 {
		t.Errorf("after day null: %+v", bud)
	}
	// the same values again: no write
	code, v, b = postBudget(t, ts, "/api/budget", `{"nonce":"`+v.Nonce+`","session":"2.50"}`)
	if code != 200 || v.Changed || len(v.Written) != 0 {
		t.Errorf("same value = %d %s", code, b)
	}
	// removing the last cap is refused; the file is as it was
	code, v, b = postBudget(t, ts, "/api/budget", `{"nonce":"`+v.Nonce+`","session":"off"}`)
	if code != 400 || v.Nonce == "" || !strings.Contains(v.Error, "cap") {
		t.Errorf("last cap off = %d %s", code, b)
	}
	if bud := userBudget(t, o); bud == nil || bud.SessionMicro != 2_500_000 {
		t.Errorf("a refused set changed the file: %+v", bud)
	}
	// an explicit off removes the block
	code, v, b = postBudget(t, ts, "/api/budget", `{"nonce":"`+v.Nonce+`","off":true}`)
	if code != 200 || !v.Changed || v.Budget.Set {
		t.Fatalf("off = %d %s", code, b)
	}
	if bud := userBudget(t, o); bud != nil {
		t.Errorf("after off: %+v", bud)
	}
	// off again: nothing to remove, still a 200
	code, v, b = postBudget(t, ts, "/api/budget", `{"nonce":"`+v.Nonce+`","off":true}`)
	if code != 200 || v.Changed {
		t.Errorf("off twice = %d %s", code, b)
	}
}

// Amounts are decimal dollar strings read by money.ParseUSD: a JSON number
// never is one, and nothing malformed spends the nonce.
func TestBudgetSetValidation(t *testing.T) {
	o := fixtureOptions(t)
	ts := startServer(t, o)
	g, _ := getBudget(t, ts)
	n := g.Nonce
	for _, body := range []string{
		`{"nonce":"` + n + `"}`,
		`{"nonce":"` + n + `","off":false}`,
		`{"nonce":"` + n + `","session":5}`,
		`{"nonce":"` + n + `","session":5.00}`,
		`{"nonce":"` + n + `","day":20.5}`,
		`{"nonce":"` + n + `","session":true}`,
		`{"nonce":"` + n + `","session":{"usd":"5"}}`,
		`{"nonce":"` + n + `","session":""}`,
		`{"nonce":"` + n + `","session":"$5"}`,
		`{"nonce":"` + n + `","session":"5.00001"}`,
		`{"nonce":"` + n + `","session":"1e3"}`,
		`{"nonce":"` + n + `","session":"-5"}`,
		`{"nonce":"` + n + `","session":"0"}`,
		`{"nonce":"` + n + `","day":"100000.01"}`,
		`{"nonce":"` + n + `","day":" 5"}`,
		`{"nonce":"` + n + `","session":"OFF"}`,
		`{"nonce":"` + n + `","session":"5","warn":"80"}`,
		`{"nonce":"` + n + `","session":"5","warn":80.5}`,
		`{"nonce":"` + n + `","session":"5","warn":0}`,
		`{"nonce":"` + n + `","session":"5","warn":100}`,
		`{"nonce":"` + n + `","session":"5","warn":-1}`,
		`{"nonce":"` + n + `","session":"5","warn":8e1}`,
		`{"nonce":"` + n + `","session":"5","off":true}`,
		`{"nonce":"` + n + `","warn":50,"off":true}`,
		`{"nonce":"` + n + `","session":"5","cap":"9"}`,
		`{"nonce":"` + n + `","session":"5"} {"x":1}`,
		`{"session":"5"}`,
	} {
		code, v, b := postBudget(t, ts, "/api/budget", body)
		if code != 400 || v.Error == "" {
			t.Errorf("%s = %d %s, want 400", body, code, b)
		}
		if strings.Contains(v.Error, "100000.01") || strings.Contains(v.Error, "5.00001") {
			t.Errorf("%s: the error repeats the amount: %q", body, v.Error)
		}
	}
	if userBudget(t, o) != nil {
		t.Fatalf("a refused body wrote a budget")
	}
	// none of that spent the nonce
	code, _, b := postBudget(t, ts, "/api/budget", `{"nonce":"`+n+`","session":"5"}`)
	if code != 200 {
		t.Errorf("the nonce after the 400s = %d %s, want it still good", code, b)
	}
}

func TestBudgetExtend(t *testing.T) {
	o := fixtureOptions(t)
	ts := startServer(t, o)
	g, _ := getBudget(t, ts)
	// no budget: a conflict, nothing written, a fresh nonce
	code, v, b := postBudget(t, ts, "/api/budget/extend", `{"nonce":"`+g.Nonce+`","session":"`+budgetSessA+`","amount":"2.50"}`)
	if code != 409 || v.Nonce == "" || !strings.Contains(v.Error, "no budget") {
		t.Fatalf("extend without a budget = %d %s", code, b)
	}
	setBudgetFile(t, o)
	n := v.Nonce
	for _, body := range []string{
		`{"nonce":"` + n + `","session":"` + budgetSessA + `"}`,
		`{"nonce":"` + n + `","amount":"2.50"}`,
		`{"nonce":"` + n + `","session":"` + budgetSessA + `","amount":2.5}`,
		`{"nonce":"` + n + `","session":"` + budgetSessA + `","amount":"2,50"}`,
		`{"nonce":"` + n + `","session":"` + budgetSessA + `","amount":"0"}`,
		`{"nonce":"` + n + `","session":"` + budgetSessA + `","amount":"off"}`,
		`{"nonce":"` + n + `","session":"../x","amount":"2.50"}`,
		`{"nonce":"` + n + `","session":"a b","amount":"2.50"}`,
		`{"nonce":"` + n + `","session":"` + budgetSessA + `","amount":"2.50","for":"8h"}`,
		`{"session":"` + budgetSessA + `","amount":"2.50"}`,
	} {
		code, v, b := postBudget(t, ts, "/api/budget/extend", body)
		if code != 400 || v.Error == "" {
			t.Errorf("%s = %d %s, want 400", body, code, b)
		}
	}
	code, v, b = postBudget(t, ts, "/api/budget/extend", `{"nonce":"`+n+`","session":"`+budgetSessA+`","amount":"2.50"}`)
	if code != 200 || !v.Changed || len(v.TemporaryIDs) != 1 {
		t.Fatalf("extend = %d %s", code, b)
	}
	if len(v.Budget.Temporaries) != 1 || v.Budget.Temporaries[0].ID != v.TemporaryIDs[0] || v.Budget.Temporaries[0].Session != budgetSessA || v.Budget.Temporaries[0].ExtraUSD != "2.50" {
		t.Errorf("answer's budget = %+v", v.Budget)
	}
	// extras add up: a second one is a second entry
	code, v, b = postBudget(t, ts, "/api/budget/extend", `{"nonce":"`+v.Nonce+`","session":"`+budgetSessA+`","amount":"2.50"}`)
	if code != 200 || len(v.Budget.Temporaries) != 2 {
		t.Errorf("second extend = %d %s", code, b)
	}
}

func TestBudgetPauseAndResume(t *testing.T) {
	o := fixtureOptions(t)
	ts := startServer(t, o)
	g, _ := getBudget(t, ts)
	code, v, b := postBudget(t, ts, "/api/budget/pause", `{"nonce":"`+g.Nonce+`","action":"pause"}`)
	if code != 409 || v.Nonce == "" {
		t.Fatalf("pause without a budget = %d %s", code, b)
	}
	setBudgetFile(t, o)
	n := v.Nonce
	for _, body := range []string{
		`{"nonce":"` + n + `"}`,
		`{"nonce":"` + n + `","action":"stop"}`,
		`{"nonce":"` + n + `","action":"pause","for":"2h"}`,
		`{"nonce":"` + n + `","action":"pause","for":"session=` + budgetSessA + `"}`,
		`{"nonce":"` + n + `","action":"resume","for":"1h"}`,
		`{"nonce":"` + n + `","action":"pause","until":"tomorrow"}`,
		`{"action":"pause"}`,
	} {
		code, v, b := postBudget(t, ts, "/api/budget/pause", body)
		if code != 400 || v.Error == "" {
			t.Errorf("%s = %d %s, want 400", body, code, b)
		}
	}
	code, v, b = postBudget(t, ts, "/api/budget/pause", `{"nonce":"`+n+`","action":"pause"}`)
	if code != 200 || len(v.TemporaryIDs) != 1 || v.Budget.PausedUntil == "" {
		t.Fatalf("pause = %d %s", code, b)
	}
	until, err := time.Parse(time.RFC3339, v.Budget.PausedUntil)
	if err != nil || time.Until(until) < 59*time.Minute || time.Until(until) > 61*time.Minute {
		t.Errorf("paused until %q, want an hour from now (%v)", v.Budget.PausedUntil, err)
	}
	// a second pause replaces the first
	code, v, b = postBudget(t, ts, "/api/budget/pause", `{"nonce":"`+v.Nonce+`","action":"pause","for":"8h"}`)
	if code != 200 || len(v.Budget.Temporaries) != 1 {
		t.Fatalf("pause 8h = %d %s", code, b)
	}
	if until, _ := time.Parse(time.RFC3339, v.Budget.PausedUntil); time.Until(until) < 7*time.Hour {
		t.Errorf("paused until %q, want eight hours", v.Budget.PausedUntil)
	}
	code, v, b = postBudget(t, ts, "/api/budget/pause", `{"nonce":"`+v.Nonce+`","action":"resume"}`)
	if code != 200 || !v.Changed || v.Budget.PausedUntil != "" || len(v.Budget.Temporaries) != 0 {
		t.Fatalf("resume = %d %s", code, b)
	}
	code, v, b = postBudget(t, ts, "/api/budget/pause", `{"nonce":"`+v.Nonce+`","action":"resume"}`)
	if code != 200 || v.Changed {
		t.Errorf("resume twice = %d %s", code, b)
	}
}

// R14: every budget write resolves the inbox items it answers.
func TestBudgetWritesResolveNeeds(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessA, 3*time.Minute, 5_100_000, 5_000_000))
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessB, 2*time.Minute, 5_200_000, 5_000_000))
	ts := startServer(t, o)
	open := func() string {
		v, _ := getNeeds(t, ts)
		return strings.Join(itemIDs(v), " ")
	}
	a, b2 := "budget:session:"+budgetSessA, "budget:session:"+budgetSessB
	if got := open(); !strings.Contains(got, a) || !strings.Contains(got, b2) {
		t.Fatalf("open = %q", got)
	}
	g, _ := getBudget(t, ts)
	code, v, b := postBudget(t, ts, "/api/budget/extend", `{"nonce":"`+g.Nonce+`","session":"`+budgetSessA+`","amount":"1"}`)
	if code != 200 || len(v.Resolved) != 1 || v.Resolved[0] != a {
		t.Fatalf("extend = %d %s", code, b)
	}
	if got := open(); strings.Contains(got, a) || !strings.Contains(got, b2) {
		t.Errorf("after the extend, open = %q", got)
	}
	code, v, b = postBudget(t, ts, "/api/budget", `{"nonce":"`+v.Nonce+`","session":"10"}`)
	if code != 200 || len(v.Resolved) != 1 || v.Resolved[0] != b2 {
		t.Fatalf("set = %d %s", code, b)
	}
	if got := open(); strings.Contains(got, "budget:") {
		t.Errorf("after the set, open = %q", got)
	}
	// the session is stopped again at its new cap: the same id comes back
	time.Sleep(5 * time.Millisecond)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessB, 0, 10_100_000, 10_000_000))
	time.Sleep(5 * time.Millisecond)
	if got := open(); !strings.Contains(got, b2) {
		t.Fatalf("a newer stop did not reopen the item: %q", got)
	}
	code, v, b = postBudget(t, ts, "/api/budget/pause", `{"nonce":"`+v.Nonce+`","action":"pause"}`)
	if code != 200 || len(v.Resolved) != 1 {
		t.Fatalf("pause = %d %s", code, b)
	}
	if got := open(); strings.Contains(got, "budget:") {
		t.Errorf("after the pause, open = %q", got)
	}
}

// The guard, the method, the nonce, the body size and unknown fields, for
// each of the four routes, as the /api/rules routes refuse them.
func TestBudgetRoutesRefusals(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	before := readFile(t, o.Paths.OverridesFile())
	ts := startServer(t, o)
	tok := ts.s.Token()
	posts := map[string]string{
		"/api/budget":        `"session":"9"`,
		"/api/budget/extend": `"session":"` + budgetSessA + `","amount":"1"`,
		"/api/budget/pause":  `"action":"pause"`,
	}
	for path, fields := range posts {
		g, _ := getBudget(t, ts)
		good := `{"nonce":"` + g.Nonce + `",` + fields + `}`
		// no token; no Origin; another origin; a cross-site fetch
		if resp, _ := ts.do(t, req{Method: "POST", Path: path, Body: good, Origin: "auto", Header: jsonCT()}); resp.StatusCode != 401 {
			t.Errorf("%s without a token = %d, want 401", path, resp.StatusCode)
		}
		if resp, _ := ts.do(t, req{Method: "POST", Path: path, Body: good, Token: tok, Header: jsonCT()}); resp.StatusCode != 403 {
			t.Errorf("%s without an Origin = %d, want 403", path, resp.StatusCode)
		}
		if resp, _ := ts.do(t, req{Method: "POST", Path: path, Body: good, Origin: "http://evil.example", Token: tok, Header: jsonCT()}); resp.StatusCode != 403 {
			t.Errorf("%s from another origin = %d, want 403", path, resp.StatusCode)
		}
		h := map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"}
		if resp, _ := ts.do(t, req{Method: "POST", Path: path, Body: good, Origin: "auto", Token: tok, Header: h}); resp.StatusCode != 403 {
			t.Errorf("%s cross-site = %d, want 403", path, resp.StatusCode)
		}
		// not JSON; over the body cap
		if resp, _ := ts.do(t, req{Method: "POST", Path: path, Body: good, Origin: "auto", Token: tok, Header: map[string]string{"Content-Type": "text/plain"}}); resp.StatusCode != 415 {
			t.Errorf("%s as text/plain = %d, want 415", path, resp.StatusCode)
		}
		big := `{"nonce":"` + g.Nonce + `",` + fields + `,"pad":"` + strings.Repeat("a", 1<<20) + `"}`
		if resp, _ := ts.do(t, req{Method: "POST", Path: path, Body: big, Origin: "auto", Token: tok, Header: jsonCT()}); resp.StatusCode != 413 {
			t.Errorf("%s over 1 MiB = %d, want 413", path, resp.StatusCode)
		}
		// other methods
		for _, m := range []string{"PUT", "DELETE", "PATCH"} {
			resp, _ := ts.do(t, req{Method: m, Path: path, Body: good, Origin: "auto", Token: tok, Header: jsonCT()})
			if resp.StatusCode != 405 || !strings.Contains(resp.Header.Get("Allow"), "POST") {
				t.Errorf("%s %s = %d (Allow %q), want 405", m, path, resp.StatusCode, resp.Header.Get("Allow"))
			}
		}
		if path != "/api/budget" {
			if resp, _ := ts.do(t, req{Path: path, Token: tok}); resp.StatusCode != 405 {
				t.Errorf("GET %s = %d, want 405", path, resp.StatusCode)
			}
		}
		// unknown field, empty body, not an object, no nonce: 400 and the
		// nonce is still good
		for _, body := range []string{
			`{"nonce":"` + g.Nonce + `",` + fields + `,"extra_field":1}`,
			``,
			`[]`,
			`{` + fields + `}`,
			`{"nonce":"",` + fields + `}`,
		} {
			h := jsonCT()
			resp, b := ts.do(t, req{Method: "POST", Path: path, Body: body, Origin: "auto", Token: tok, Header: h})
			if resp.StatusCode != 400 {
				t.Errorf("%s %q = %d %s, want 400", path, body, resp.StatusCode, b)
			}
		}
		// a nonce of another purpose, then an unknown one: 403 with a fresh
		// nonce, nothing written
		for _, purpose := range []string{purposeRules, purposeNeeds, purposeEnforce, purposeConfig} {
			other, err := ts.s.issueNonce(purpose)
			if err != nil {
				t.Fatal(err)
			}
			code, v, b := postBudget(t, ts, path, `{"nonce":"`+other+`",`+fields+`}`)
			if code != 403 || v.Error != "stale nonce" || v.Nonce == "" {
				t.Errorf("%s with a %s nonce = %d %s, want 403 stale nonce", path, purpose, code, b)
			}
		}
		code, v, b := postBudget(t, ts, path, `{"nonce":"0123456789abcdef0123456789abcdef",`+fields+`}`)
		if code != 403 || v.Nonce == "" {
			t.Errorf("%s with an unknown nonce = %d %s", path, code, b)
		}
		if got := readFile(t, o.Paths.OverridesFile()); got != before {
			t.Fatalf("%s: a refused request changed the policy file:\n%s", path, got)
		}
		// a budget nonce is not a rules nonce
		code, _, b = postJSON(t, ts, "/api/rules", `{"nonce":"`+g.Nonce+`","end_temporary":"all"}`)
		if code != 403 {
			t.Errorf("a budget nonce on /api/rules = %d %s, want 403", code, b)
		}
		// after all of that the first nonce still works once, and only once
		code, v, b = postBudget(t, ts, path, good)
		if code != 200 {
			t.Errorf("%s with its nonce after the refusals = %d %s", path, code, b)
		}
		code, v2, b := postBudget(t, ts, path, good)
		if code != 403 || v2.Error != "stale nonce" || v2.Nonce == "" || v2.Nonce == v.Nonce {
			t.Errorf("%s second use = %d %s, want 403 stale nonce with a new nonce", path, code, b)
		}
		// put the file back for the next route
		if err := os.WriteFile(o.Paths.OverridesFile(), []byte(before), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// GET is guarded too, and takes no other method's place
	if resp, _ := ts.do(t, req{Path: "/api/budget"}); resp.StatusCode != 401 {
		t.Errorf("GET /api/budget without a token = %d, want 401", resp.StatusCode)
	}
	if resp, _ := ts.do(t, req{Path: "/api/budget", Host: "evil.example:80", Token: tok}); resp.StatusCode != 403 {
		t.Errorf("GET /api/budget with another Host = %d, want 403", resp.StatusCode)
	}
}

// R26: the policy file's lock held by another watchdeck is a 409 with the
// fixed message and a fresh nonce; nothing was written and the retry works.
func TestBudgetWriteUnderABusyPolicyLock(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the lock's 2 s deadline")
	}
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	appendRec(t, o.Paths.Activity, budgetStop(o, activity.ScopeSession, budgetSessA, time.Minute, 5_100_000, 5_000_000))
	ts := startServer(t, o)
	path := o.Paths.OverridesFile()

	held, free, holder := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, _, err := policy.Update(path, func(*policy.File) (bool, error) {
			close(held)
			<-free
			return false, nil
		})
		holder <- err
	}()
	var once sync.Once
	release := func() { once.Do(func() { close(free) }) }
	t.Cleanup(release)
	select {
	case <-held:
	case err := <-holder:
		t.Fatalf("the lock was not taken: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the lock was not taken in 5 s")
	}
	g, _ := getBudget(t, ts)
	code, v, b := postBudget(t, ts, "/api/budget/extend", `{"nonce":"`+g.Nonce+`","session":"`+budgetSessA+`","amount":"1"}`)
	if code != 409 || v.Error != policyBusyMessage || v.Nonce == "" {
		t.Fatalf("extend under a held policy lock = %d %s", code, b)
	}
	// Home's action on the item is refused the same way
	nv, _ := getNeeds(t, ts)
	ncode, nw, nb := postNeed(t, ts, "budget:session:"+budgetSessA, `{"nonce":"`+nv.Nonce+`","action":"allow","for":"session"}`)
	if ncode != 409 || nw.Error != policyBusyMessage || nw.Nonce == "" {
		t.Fatalf("allow under a held policy lock = %d %s", ncode, nb)
	}
	release()
	if err := <-holder; err != nil {
		t.Fatal(err)
	}
	if st := rulebook.BudgetNow(rulebook.Input{Paths: o.Paths}, time.Now()); len(st.Temporaries) != 0 {
		t.Fatalf("an extra was written while the lock was held: %+v", st.Temporaries)
	}
	if n, _ := getNeeds(t, ts); len(n.Items) != 1 {
		t.Errorf("the item was resolved while the lock was held")
	}
	code, v, b = postBudget(t, ts, "/api/budget/extend", `{"nonce":"`+v.Nonce+`","session":"`+budgetSessA+`","amount":"1"}`)
	if code != 200 || len(v.TemporaryIDs) != 1 {
		t.Errorf("retry after release = %d %s", code, b)
	}
}

// copyB1 copies the fork-and-compaction fixture into the projects dir and
// stamps every file with mt.
func copyB1(t *testing.T, o Options, mt time.Time) {
	t.Helper()
	src := filepath.Join("..", "transcript", "testdata", "b1-fork-compact", "projects")
	dst := o.Paths.ClaudeProjectsDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(to, b, 0o600); err != nil {
			return err
		}
		return os.Chtimes(to, mt, mt)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Today's figure: spend.Today with a sweep over the projects dir, each
// message once (the fork's copies of its parent's messages are not counted
// twice), kept for 15 s, absent without a budget and under
// --no-transcripts.
func TestBudgetTodayFigure(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	day := time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)
	clock := day
	var mu sync.Mutex
	o.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	o.Local = time.UTC
	copyB1(t, o, day.Add(-time.Hour))
	ts := startServer(t, o)

	v, raw := getBudget(t, ts)
	if v.Today == nil || v.TodayReason != "" {
		t.Fatalf("no figure: %s", raw)
	}
	// the day over parent and fork, each message id once (the b1 fixture)
	if v.Today.Date != "2026-12-13" || v.Today.SpentMicro != 8599 || v.Today.SpentUSD != "0.0086" {
		t.Errorf("today = %+v", *v.Today)
	}
	if v.Today.Incomplete || len(v.Today.Floor) != 0 || !strings.Contains(raw, `"floor":[]`) {
		t.Errorf("a whole figure is reported as a floor: %s", raw)
	}
	if v.Today.AsOf != day.Format(time.RFC3339) {
		t.Errorf("as_of = %q", v.Today.AsOf)
	}
	// the state is under the state dir, 0700, and nowhere else
	if fi, err := os.Stat(o.Paths.SpendDir()); err != nil || !ostest.ModeIs(fi, 0o700) {
		t.Errorf("spend dir: %v %v", fi, err)
	}

	// within 15 s the figure is not computed again: a session that grows
	// is not seen yet, and is after the cache's time
	grown := filepath.Join(o.Paths.ClaudeProjectsDir(), "-Users-you-proj", "33333333-3333-4333-8333-333333333333.jsonl")
	row := `{"type":"assistant","timestamp":"2026-12-13T22:30:00.000Z","message":{"id":"msg_new1","model":"claude-haiku-5-5","usage":{"input_tokens":1000000,"output_tokens":0}}}` + "\n"
	if err := os.WriteFile(grown, []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(grown, day, day); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	clock = day.Add(10 * time.Second)
	mu.Unlock()
	if v, _ := getBudget(t, ts); v.Today == nil || v.Today.SpentMicro != 8599 || v.Today.AsOf != day.Format(time.RFC3339) {
		t.Errorf("ten seconds later the figure was computed again: %+v", v.Today)
	}
	mu.Lock()
	clock = day.Add(16 * time.Second)
	mu.Unlock()
	v, raw = getBudget(t, ts)
	if v.Today == nil || v.Today.SpentMicro <= 8599 || v.Today.AsOf != day.Add(16*time.Second).Format(time.RFC3339) {
		t.Errorf("sixteen seconds later the figure is still the old one: %s", raw)
	}

	// no budget: no figure, and the reason says so
	if _, err := policy.ClearBudget(o.Paths.OverridesFile()); err != nil {
		t.Fatal(err)
	}
	if v, raw := getBudget(t, ts); v.Today != nil || v.TodayReason != todayNoBudget {
		t.Errorf("without a budget: %s", raw)
	}
}

// Today's figure is computed again when the local day changes, even inside
// its 15 s: just after midnight GET /api/budget names the new day, as the
// inbox, listed by the same clock and zone, already does. A day without a
// figure (one that could not be computed) is computed again the same way.
func TestBudgetTodayNewDayRecomputes(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	west := time.FixedZone("west", -8*3600)
	before := time.Date(2026, 12, 14, 23, 59, 55, 0, west)
	clock := before
	var mu sync.Mutex
	o.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	o.Local = west
	copyB1(t, o, before.Add(-time.Hour))
	ts := startServer(t, o)

	v, raw := getBudgetAt(t, ts, "")
	if v.Today == nil || v.Today.Date != "2026-12-14" {
		t.Fatalf("before midnight: %s", raw)
	}
	mu.Lock()
	clock = before.Add(10 * time.Second) // 00:00:05 on 2026-12-15 there
	mu.Unlock()
	v, raw = getBudgetAt(t, ts, "")
	if v.Today == nil || v.Today.Date != "2026-12-15" || v.Today.AsOf != clock.UTC().Format(time.RFC3339) {
		t.Fatalf("ten seconds after midnight the figure is still the day before's: %s", raw)
	}
	// the b1 sessions were written the day before: none of their spend is today's
	if v.Today.SpentMicro != 0 {
		t.Errorf("the new day starts with the day before's spend: %s", raw)
	}
	// within the new day the 15 s still hold
	mu.Lock()
	clock = clock.Add(5 * time.Second)
	mu.Unlock()
	if v2, raw := getBudgetAt(t, ts, ""); v2.Today == nil || v2.Today.AsOf != v.Today.AsOf {
		t.Errorf("five seconds later in the same day the figure was computed again: %s", raw)
	}
}

// TestBudgetSurfacesCarryNoSecret (the leak tests' rule, for the budget):
// the dashboard reads usage numbers from the transcripts. A secret-shaped
// string in a session's text, tool input or working directory reaches
// neither GET /api/budget nor the spend state the figure's computation
// writes. A model name and a message id are what the count is keyed by:
// the spend state keeps them (as the session index keeps model names), and
// GET /api/budget carries neither.
func TestBudgetSurfacesCarryNoSecret(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	day := time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)
	o.Now = func() time.Time { return day }
	o.Local = time.UTC
	copyB1(t, o, day.Add(-time.Hour))
	row := func(v map[string]any) string { return jsonStr(t, v) + "\n" }
	const idMarker, modelMarker = "IDMARKER0000FAKE", "MODELMARKER0000FAKE"
	usage := map[string]any{"input_tokens": 1000, "output_tokens": 1000}
	body := row(map[string]any{"type": "user", "timestamp": "2026-12-13T22:00:00.000Z", "cwd": "/Users/you/" + fakeToken,
		"message": map[string]any{"role": "user", "content": "use " + fakeToken}}) +
		row(map[string]any{"type": "assistant", "timestamp": "2026-12-13T22:00:01.000Z", "cwd": "/Users/you/" + fakeToken,
			"message": map[string]any{"id": "msg_leak1", "model": "claude-haiku-5-5", "usage": usage, "content": []any{
				map[string]any{"type": "text", "text": "the key is " + fakeToken},
				map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"command": "curl -H " + fakeToken}}}}}) +
		row(map[string]any{"type": "assistant", "timestamp": "2026-12-13T22:00:02.000Z",
			"message": map[string]any{"id": "msg_" + idMarker, "model": "claude-haiku-5-5", "usage": usage}}) +
		row(map[string]any{"type": "assistant", "timestamp": "2026-12-13T22:00:03.000Z",
			"message": map[string]any{"id": "msg_leak3", "model": "model-" + modelMarker, "usage": usage}})
	p := filepath.Join(o.Paths.ClaudeProjectsDir(), "-Users-you-proj", "44444444-4444-4444-8444-444444444444.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, day.Add(-time.Minute), day.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	ts := startServer(t, o)
	v, raw := getBudget(t, ts)
	if v.Today == nil || v.Today.SpentMicro <= 8599 {
		t.Fatalf("the session with the marker was not counted: %s", raw)
	}
	// the model without a price makes the figure a floor, by a fixed word
	if len(v.Today.Floor) != 1 || v.Today.Floor[0] != "unpriced" {
		t.Errorf("floor = %v, want unpriced", v.Today.Floor)
	}
	for _, bad := range []string{fakeToken, fakeToken[:9], idMarker, modelMarker, "msg_", "haiku", ".jsonl", o.Paths.Home} {
		if strings.Contains(raw, bad) {
			t.Errorf("GET /api/budget holds %q: %s", bad, raw)
		}
	}
	files := 0
	err := filepath.WalkDir(o.Paths.SpendDir(), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), fakeToken) || strings.Contains(string(b), fakeToken[:9]) || strings.Contains(p, fakeToken[:9]) {
			t.Errorf("the spend state %s holds the marker", filepath.Base(p))
		}
		if fi, err := d.Info(); err != nil || !ostest.ModeIs(fi, 0o600) {
			t.Errorf("%s: mode %v, want 0600 (%v)", filepath.Base(p), fi.Mode().Perm(), err)
		}
		return nil
	})
	if err != nil || files == 0 {
		t.Fatalf("the spend state was not written: %d files, %v", files, err)
	}
}

// Under --no-transcripts the dashboard reads no transcript: there is no
// figure, the reason says why, and no spend state is written.
func TestBudgetTodayAbsentWithoutTranscripts(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	o.NoTranscripts = true
	o.Local = time.UTC
	day := time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)
	o.Now = func() time.Time { return day }
	copyB1(t, o, day.Add(-time.Hour))
	ts := startServer(t, o)
	v, raw := getBudget(t, ts)
	if v.Today != nil || v.TodayReason != todayNoTranscripts {
		t.Fatalf("under --no-transcripts: %s", raw)
	}
	if !v.Set || v.SessionUSD != "5.00" {
		t.Errorf("the caps are still shown: %s", raw)
	}
	if _, err := os.Stat(o.Paths.SpendDir()); !os.IsNotExist(err) {
		t.Errorf("a spend dir was made under --no-transcripts (%v)", err)
	}
}

// The dashboard prunes the spend state when it starts and once a day
// after that, when a figure is computed: files of its own that nothing has
// touched for eight days go. It never writes a budget record.
func TestBudgetServePrunesSpendState(t *testing.T) {
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	start := time.Now()
	clock := start
	var mu sync.Mutex
	o.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	dir := o.Paths.SpendDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "day-2026-11-01+0000.log")
	fresh := filepath.Join(dir, "day-2026-12-13+0000.log")
	other := filepath.Join(dir, "notes.txt") // not a name the spend package makes
	stale := func(p string, age time.Duration) {
		t.Helper()
		if err := os.WriteFile(p, []byte("v1 x 0123456789abcdef\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, start.Add(-age), start.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	stale(old, 9*24*time.Hour)
	stale(fresh, 7*24*time.Hour+12*time.Hour)
	stale(other, 30*24*time.Hour)
	// at the start, before any request
	ts := startServer(t, o)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("a ledger nine days old is still there after the start (%v)", err)
	}
	for _, p := range []string{fresh, other} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("pruned at the start: %v", err)
		}
	}
	// The second ledger passes eight days of age twelve hours in. A
	// figure computed within a day of the last prune does not prune; the
	// first one computed after a day does.
	step := func(d time.Duration) {
		mu.Lock()
		clock = start.Add(d)
		mu.Unlock()
		getBudget(t, ts)
	}
	step(time.Hour)
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("pruned an hour after the start: %v", err)
	}
	step(23 * time.Hour)
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("pruned again within a day of the last prune: %v", err)
	}
	step(25 * time.Hour)
	if _, err := os.Stat(fresh); !os.IsNotExist(err) {
		t.Errorf("a day after the start the ledger, now over eight days old, is still there (%v)", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("a file that is not the spend package's was removed: %v", err)
	}
	if _, err := os.Stat(o.Paths.Activity); !os.IsNotExist(err) {
		b, _ := os.ReadFile(o.Paths.Activity)
		t.Errorf("the dashboard wrote to the activity log: %s", b)
	}
}

// R34: Home polls GET /api/budget for today's figure. A poll takes no
// nonce, so no number of polls uses up the cap of live budget nonces and
// evicts the one the Rules page holds for a write. A nonce is minted only
// for ?nonce=1.
func TestBudgetGetMintsANonceOnlyWhenAsked(t *testing.T) {
	o := fixtureOptions(t)
	ts := startServer(t, o)
	plain, raw := getBudgetAt(t, ts, "")
	if plain.Nonce != "" || plain.NonceTTLSeconds != 0 || !strings.Contains(raw, `"nonce":""`) || !strings.Contains(raw, `"nonce_ttl_seconds":0`) {
		t.Fatalf("a plain GET carries a nonce: %s", raw)
	}
	held, _ := getBudget(t, ts) // the Rules page's
	checkNonce(t, held.Nonce, held.NonceTTLSeconds)
	for i := 0; i <= maxNonces; i++ { // Home's polls
		if v, raw := getBudgetAt(t, ts, ""); v.Nonce != "" {
			t.Fatalf("poll %d minted a nonce: %s", i, raw)
		}
	}
	for _, q := range []string{"?nonce=", "?nonce=0", "?nonce=true", "?nonce=11", "?nonces=1", "?project=&nonce=yes"} {
		if v, raw := getBudgetAt(t, ts, q); v.Nonce != "" || v.NonceTTLSeconds != 0 {
			t.Errorf("GET /api/budget%s minted a nonce: %s", q, raw)
		}
	}
	live := 0
	ts.s.nonceMu.Lock()
	for k := range ts.s.nonces {
		if strings.HasPrefix(k, purposeBudget+":") {
			live++
		}
	}
	ts.s.nonceMu.Unlock()
	if live != 1 {
		t.Errorf("%d live budget nonces after the polls, want the one that was asked for", live)
	}
	code, v, b := postBudget(t, ts, "/api/budget", `{"nonce":"`+held.Nonce+`","session":"5"}`)
	if code != 200 || !v.Changed {
		t.Fatalf("the nonce minted before the polls = %d %s, want it still good", code, b)
	}
	// a write's answer carries the next nonce, so the page need not ask again
	code, _, b = postBudget(t, ts, "/api/budget", `{"nonce":"`+v.Nonce+`","warn":70}`)
	if code != 200 {
		t.Errorf("the nonce from a write's answer = %d %s", code, b)
	}
}

// The date of a day item and the date of today's figure come from one
// clock and one zone, the server's: Home never shows a day item for one
// date beside a figure for another. The answers to an item are stamped by
// that clock too. Two zones a day apart, so that on any machine at least
// one of them is not the machine's own date; the clock is months from the
// suite's.
func TestBudgetItemDateAndTodayDateAgree(t *testing.T) {
	at := time.Date(2026, 6, 30, 23, 30, 0, 0, time.UTC)
	for _, zone := range []struct {
		name string
		loc  *time.Location
		date string
	}{
		{"east", time.FixedZone("east", 14*3600), "2026-07-01"},
		{"west", time.FixedZone("west", -12*3600), "2026-06-30"},
	} {
		t.Run(zone.name, func(t *testing.T) {
			o := fixtureOptions(t)
			setBudgetFile(t, o)
			o.Now = func() time.Time { return at }
			o.Local = zone.loc
			rec := func(session string, ts time.Time) activity.Record {
				r := budgetStop(o, activity.ScopeDay, session, 0, 20_100_000, 20_000_000)
				r.TS = ts.UTC().Format(time.RFC3339Nano)
				return r
			}
			y, m, d := at.In(zone.loc).Date()
			midnight := time.Date(y, m, d, 0, 0, 0, 0, zone.loc)
			appendRec(t, o.Paths.Activity, rec(budgetSessB, midnight.Add(-time.Second))) // the day before, there
			appendRec(t, o.Paths.Activity, rec(budgetSessA, at.Add(-time.Minute)))
			ts := startServer(t, o)
			g, raw := getBudgetAt(t, ts, "")
			if g.Today == nil || g.Today.Date != zone.date {
				t.Fatalf("today = %s, want %s", raw, zone.date)
			}
			v, nraw := getBudgetNeeds(t, ts)
			if len(v.Items) != 1 {
				t.Fatalf("needs = %s, want today's day item alone", nraw)
			}
			it := v.Items[0]
			if it.ID != "budget:day:"+g.Today.Date || it.Budget == nil || it.Budget.Date != g.Today.Date || it.SessionID != budgetSessA {
				t.Fatalf("the day item is %s (%+v) beside a figure for %s", it.ID, it.Budget, g.Today.Date)
			}
			// "allow more for this session" lists the inbox by the same clock
			// and zone under the lock, finds the item and closes it
			code, w, body := postNeed(t, ts, it.ID, `{"nonce":"`+v.Nonce+`","action":"allow","for":"session"}`)
			if code != 200 {
				t.Fatalf("allow = %d %s", code, body)
			}
			if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 0 {
				t.Fatalf("the item is still open: %s", raw)
			}
			live, err := os.ReadFile(filepath.Join(o.Paths.StateDir, rulebook.InboxFile))
			if err != nil || !strings.Contains(string(live), `"ts":"2026-06-30T23:30:00Z"`) {
				t.Errorf("the resolution is not stamped by the server's clock: %s (%v)", live, err)
			}
			// the hook's next stop, newer than that answer, reopens it (the
			// server's clock stands still here, so the record is ten seconds
			// ahead of it); "Not now" closes it, and the stop after that one
			// opens it once more
			appendRec(t, o.Paths.Activity, rec(budgetSessA, at.Add(10*time.Second)))
			if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 1 || v.Items[0].ID != it.ID {
				t.Fatalf("needs = %s", raw)
			}
			if code, w, body = postNeed(t, ts, it.ID, `{"nonce":"`+w.Nonce+`","action":"acknowledge"}`); code != 200 {
				t.Fatalf("not now = %d %s", code, body)
			}
			if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 0 {
				t.Fatalf("not now did not close the item: %s", raw)
			}
			appendRec(t, o.Paths.Activity, rec(budgetSessA, at.Add(20*time.Second)))
			if v, raw := getBudgetNeeds(t, ts); len(v.Items) != 1 {
				t.Errorf("a stop after \"Not now\" did not reopen the item; was the answer stamped by another clock? %s", raw)
			}
		})
	}
}

// today.incomplete: a session file the dashboard cannot read leaves the
// figure a floor that says so, with the readable sessions still counted.
func TestBudgetTodayIncomplete(t *testing.T) {
	if ostest.NoModes() {
		t.Skip("root reads a file of mode 000")
	}
	o := fixtureOptions(t)
	setBudgetFile(t, o)
	day := time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)
	o.Now = func() time.Time { return day }
	o.Local = time.UTC
	copyB1(t, o, day.Add(-time.Hour))
	locked := filepath.Join(o.Paths.ClaudeProjectsDir(), "-Users-you-proj", "55555555-5555-4555-8555-555555555555.jsonl")
	row := `{"type":"assistant","timestamp":"2026-12-13T22:30:00.000Z","message":{"id":"msg_locked1","model":"claude-haiku-5-5","usage":{"input_tokens":1000000,"output_tokens":0}}}` + "\n"
	if err := os.WriteFile(locked, []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(locked, day.Add(-time.Minute), day.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o600) })
	ts := startServer(t, o)
	v, raw := getBudgetAt(t, ts, "")
	if v.Today == nil {
		t.Fatalf("no figure: %s", raw)
	}
	if !v.Today.Incomplete || !slices.Contains(v.Today.Floor, "day_incomplete") {
		t.Errorf("a figure that misses a session is not marked: %s", raw)
	}
	if v.Today.SpentMicro != 8599 {
		t.Errorf("spent = %d, want the readable sessions' 8599", v.Today.SpentMicro)
	}
}

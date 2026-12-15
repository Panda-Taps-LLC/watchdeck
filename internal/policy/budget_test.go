package policy

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rules"
)

// Spend budget (Plan 11): the budget: block, budget temporaries, the view
// the hook reads, the cache and the registration need.

// budgetV2 is a v2 file in Render's exact form with a budget, an extra and
// a pause.
const budgetV2 = `# watchdeck policy file. Edited by ` + "`watchdeck allow`" + ` and the dashboard; hand edits are fine (comments are not kept).
version: 2
mode: shadow
budget:
  session: 5.00
  day: 20.00
  warn: 70
packs:
  "exfil": on
temporary:
  - id: "t-0a1b2c3d"
    kind: budget_extra
    session: "s1"
    extra: 2.50
    until: "2026-12-13T18:00:00Z"
    added: "2026-12-13T10:00:00Z"
  - id: "t-4e5f6071"
    kind: budget_pause
    until: "2026-12-13T11:00:00Z"
    added: "2026-12-13T10:00:00Z"
`

func budgetAt(h, m int) time.Time { return time.Date(2026, 12, 13, h, m, 0, 0, time.UTC) }

func TestBudgetRenderRoundTrip(t *testing.T) {
	f, err := manifest.ParsePolicyFile([]byte(budgetV2))
	if err != nil {
		t.Fatal(err)
	}
	if f.Budget == nil || *f.Budget != (manifest.Budget{SessionMicro: 5_000_000, DayMicro: 20_000_000, WarnPercent: 70}) {
		t.Fatalf("budget %+v", f.Budget)
	}
	if len(f.Temporary) != 2 || f.Temporary[0].ExtraMicro != 2_500_000 || f.Temporary[1].Kind != manifest.TempBudgetPause {
		t.Fatalf("temporary %+v", f.Temporary)
	}
	text := Render(f)
	if text != budgetV2 {
		t.Fatalf("render differs:\n%s\n---\n%s", text, budgetV2)
	}
	// A hand-written file renders canonically and stably.
	hand, err := manifest.ParsePolicyFile([]byte("version: 2\nbudget: {day: 20, session: 0.5}\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := Render(hand)
	if !strings.HasSuffix(got, "version: 2\nbudget:\n  session: 0.50\n  day: 20.00\n") {
		t.Fatalf("canonical render:\n%s", got)
	}
	back, err := manifest.ParsePolicyFile([]byte(got))
	if err != nil || Render(back) != got {
		t.Fatalf("not stable: %v\n%s", err, Render(back))
	}
	// One cap only renders that cap; no warn line unless one was written.
	if one := Render(File{Version: 2, Budget: &manifest.Budget{DayMicro: 100}}); !strings.HasSuffix(one, "version: 2\nbudget:\n  day: 0.0001\n") {
		t.Fatalf("day only:\n%s", one)
	}
	// No budget, no block.
	if strings.Contains(Render(File{Version: 2}), "budget") {
		t.Fatal("an empty file rendered a budget")
	}
	// Save and LoadFile agree.
	p := filepath.Join(t.TempDir(), "overrides.yaml")
	if _, err := Save(p, File{Version: 2, Budget: &manifest.Budget{SessionMicro: 1_234_500}}); err != nil {
		t.Fatal(err)
	}
	if lf, _, err := LoadFile(p); err != nil || lf.Budget == nil || lf.Budget.SessionMicro != 1_234_500 {
		t.Fatalf("LoadFile after Save: %+v %v", lf.Budget, err)
	}
}

// TestBudgetSaveRefusesWhatWouldNotRoundTrip: an amount the file format
// cannot spell (finer than a ten-thousandth of a dollar, out of bounds) is
// never written rounded: Apply and Save refuse it.
func TestBudgetSaveRefusesWhatWouldNotRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "overrides.yaml")
	now := time.Now().UTC().Truncate(time.Second)
	for name, f := range map[string]File{
		"fine session": {Version: 2, Budget: &manifest.Budget{SessionMicro: 5_000_050}},
		"tiny day":     {Version: 2, Budget: &manifest.Budget{DayMicro: 49}},
		"over":         {Version: 2, Budget: &manifest.Budget{DayMicro: 100_000_000_100}},
		"negative":     {Version: 2, Budget: &manifest.Budget{SessionMicro: -5_000_000}},
		"no cap":       {Version: 2, Budget: &manifest.Budget{WarnPercent: 50}},
		"warn 100":     {Version: 2, Budget: &manifest.Budget{DayMicro: 100, WarnPercent: 100}},
		"fine extra": {Version: 2, Temporary: []manifest.Temporary{{ID: "t-00000001", Kind: manifest.TempBudgetExtra, Session: "s1",
			ExtraMicro: 5_000_001, Added: now, Until: now.Add(time.Hour)}}},
		"zero extra": {Version: 2, Temporary: []manifest.Temporary{{ID: "t-00000001", Kind: manifest.TempBudgetExtra, Session: "s1",
			Added: now, Until: now.Add(time.Hour)}}},
		"extra on a rule": {Version: 2, Temporary: []manifest.Temporary{{ID: "t-00000001", Kind: manifest.TempRule, Rule: "exfil/curl-data-file",
			ExtraMicro: 5_000_000, Added: now, Until: now.Add(time.Hour)}}},
		"extra on a pause": {Version: 2, Temporary: []manifest.Temporary{{ID: "t-00000001", Kind: manifest.TempBudgetPause,
			ExtraMicro: 5_000_000, Added: now, Until: now.Add(time.Hour)}}},
	} {
		if _, err := Save(p, f); err == nil {
			t.Errorf("%s: saved", name)
		}
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s: a file was written", name)
		}
	}
}

func TestBudgetApply(t *testing.T) {
	var f File
	b := manifest.Budget{SessionMicro: 5_000_000}
	if ch, err := Apply(&f, Edit{SetBudget: &b}); err != nil || !ch {
		t.Fatalf("set: changed=%v err=%v", ch, err)
	}
	if f.Version != 2 || f.Budget == nil || *f.Budget != b {
		t.Fatalf("after set: %+v", f.Budget)
	}
	// Apply keeps its own copy.
	b.SessionMicro = 1
	if f.Budget.SessionMicro != 5_000_000 {
		t.Fatal("Apply shares the caller's Budget")
	}
	same := manifest.Budget{SessionMicro: 5_000_000}
	if ch, err := Apply(&f, Edit{SetBudget: &same}); err != nil || ch {
		t.Fatalf("set again: changed=%v err=%v", ch, err)
	}
	before := Render(f)
	for name, bad := range map[string]manifest.Budget{
		"no cap": {}, "fine": {SessionMicro: 5_000_050}, "over": {DayMicro: 100_000_000_100}, "negative": {DayMicro: -100}, "warn": {DayMicro: 100, WarnPercent: 100},
	} {
		if ch, err := Apply(&f, Edit{SetBudget: &bad}); err == nil || ch {
			t.Errorf("%s: changed=%v err=%v", name, ch, err)
		}
		if Render(f) != before {
			t.Fatalf("%s: a refused budget changed the file", name)
		}
	}

	// ClearBudget removes the block and every budget temporary, and leaves
	// the other temporaries.
	now := time.Now().UTC().Truncate(time.Second)
	for _, tmp := range []manifest.Temporary{
		{Kind: manifest.TempBudgetExtra, Session: "s1", ExtraMicro: 1_000_000, Added: now, Until: now.Add(time.Hour)},
		{Kind: manifest.TempBudgetPause, Added: now, Until: now.Add(time.Hour)},
		{Kind: manifest.TempRule, Rule: "exfil/curl-data-file", Added: now, Until: now.Add(time.Hour)},
	} {
		tmp := tmp
		if ch, err := Apply(&f, Edit{AddTemporary: &tmp}); err != nil || !ch {
			t.Fatalf("add %s: %v %v", tmp.Kind, ch, err)
		}
	}
	if ch, err := Apply(&f, Edit{ClearBudget: true}); err != nil || !ch {
		t.Fatalf("clear: changed=%v err=%v", ch, err)
	}
	if f.Budget != nil || len(f.Temporary) != 1 || f.Temporary[0].Kind != manifest.TempRule {
		t.Fatalf("after clear: %+v %+v", f.Budget, f.Temporary)
	}
	if ch, err := Apply(&f, Edit{ClearBudget: true}); err != nil || ch {
		t.Fatalf("clear again: changed=%v err=%v", ch, err)
	}
	// Stale budget temporaries alone are a change too.
	g := File{Version: 2, Temporary: []manifest.Temporary{{ID: "t-00000001", Kind: manifest.TempBudgetPause, Added: now, Until: now.Add(time.Hour)}}}
	if ch, err := Apply(&g, Edit{ClearBudget: true}); err != nil || !ch || len(g.Temporary) != 0 {
		t.Fatalf("clear stale: changed=%v err=%v %+v", ch, err, g.Temporary)
	}
}

// TestBudgetSurvivesApply pins the Clone trap (TestPolicyModeSurvivesApply's
// twin): Apply starts from f.Clone(), so a Clone that dropped Budget would
// remove the caps on every other edit.
func TestBudgetSurvivesApply(t *testing.T) {
	want := manifest.Budget{SessionMicro: 5_000_000, DayMicro: 20_000_000, WarnPercent: 70}
	b := want
	f := File{Version: 2, Budget: &b}
	now := time.Now().UTC().Truncate(time.Second)
	r := manifest.PolicyRule{ID: "user-0000abcd", Tool: "Bash", Match: manifest.RuleMatch{Literals: []string{"MARKED"}}, Action: "deny"}
	tmp := manifest.Temporary{Kind: manifest.TempRule, Rule: "exfil/curl-data-file", Added: now, Until: now.Add(time.Hour)}
	for _, c := range []struct {
		name string
		e    Edit
	}{
		{"rule", Edit{PutRule: &r}},
		{"grant", Edit{Kind: KindSkill, Name: "docx", Grant: manifest.Edit{Caches: ptr(true)}}},
		{"pack", Edit{Pack: "exfil", PackSetting: &manifest.Toggle{Action: "ask"}}},
		{"mode", Edit{SetMode: manifest.ModeShadow}},
		{"temporary", Edit{AddTemporary: &tmp}},
	} {
		if ch, err := Apply(&f, c.e); err != nil || !ch {
			t.Fatalf("%s: changed=%v err=%v", c.name, ch, err)
		}
		if f.Budget == nil || *f.Budget != want {
			t.Fatalf("%s dropped or changed the budget: %+v", c.name, f.Budget)
		}
	}
	// and the mode survives a budget edit
	nb := manifest.Budget{DayMicro: 1_000_000}
	if ch, err := Apply(&f, Edit{SetBudget: &nb}); err != nil || !ch || f.Mode != manifest.ModeShadow || len(f.Rules) != 1 {
		t.Fatalf("budget edit: changed=%v err=%v mode=%q rules=%d", ch, err, f.Mode, len(f.Rules))
	}
}

// TestBudgetView (R2 to R4): the view one session sees.
func TestBudgetView(t *testing.T) {
	f, err := manifest.ParsePolicyFile([]byte(budgetV2))
	if err != nil {
		t.Fatal(err)
	}
	user := Layer{File: f, Exists: true}

	// No budget: nothing, for a nil policy too.
	empty, _ := New(Layer{}, Layer{})
	if v, ok := empty.Budget("s1"); ok || !reflect.DeepEqual(v, BudgetView{}) {
		t.Fatalf("empty: %+v %v", v, ok)
	}
	var none *Policy
	if v, ok := none.Budget("s1"); ok || !reflect.DeepEqual(v, BudgetView{}) {
		t.Fatalf("nil policy: %+v %v", v, ok)
	}

	// 10:30: the extra and the pause are both in force.
	p, warns := NewAt(budgetAt(10, 30), user, Layer{})
	if len(warns) != 0 {
		t.Fatalf("warnings %+v", warns)
	}
	v, ok := p.Budget("s1")
	want := BudgetView{SessionMicro: 7_500_000, DayMicro: 22_500_000, WarnPerMille: 700, Paused: true, Temporary: []string{"t-0a1b2c3d", "t-4e5f6071"}}
	if !ok || !reflect.DeepEqual(v, want) {
		t.Fatalf("s1 at 10:30: %+v %v\nwant %+v", v, ok, want)
	}
	// Another session sees the pause and no extra.
	v, ok = p.Budget("s2")
	want = BudgetView{SessionMicro: 5_000_000, DayMicro: 20_000_000, WarnPerMille: 700, Paused: true, Temporary: []string{"t-4e5f6071"}}
	if !ok || !reflect.DeepEqual(v, want) {
		t.Fatalf("s2 at 10:30: %+v %v", v, ok)
	}
	// An empty or invalid session id never picks up an extra.
	for _, id := range []string{"", "-rf", "../s1", "s1 ", "S1", strings.Repeat("s", 129)} {
		if v, ok := p.Budget(id); !ok || v.SessionMicro != 5_000_000 || v.DayMicro != 20_000_000 || len(v.Temporary) != 1 {
			t.Errorf("session %q: %+v %v", id, v, ok)
		}
	}

	// 11:00: until is exclusive, so the pause has ended; the extra has not.
	p, _ = NewAt(budgetAt(11, 0), user, Layer{})
	v, ok = p.Budget("s1")
	want = BudgetView{SessionMicro: 7_500_000, DayMicro: 22_500_000, WarnPerMille: 700, Temporary: []string{"t-0a1b2c3d"}}
	if !ok || !reflect.DeepEqual(v, want) {
		t.Fatalf("s1 at 11:00: %+v %v", v, ok)
	}
	// 17:59:59 the extra holds; 18:00:00 (eight hours after it was added) it
	// is gone and the session is back at its cap.
	p, _ = NewAt(budgetAt(18, 0).Add(-time.Second), user, Layer{})
	if v, _ := p.Budget("s1"); v.SessionMicro != 7_500_000 {
		t.Fatalf("one second before the backstop: %+v", v)
	}
	p, _ = NewAt(budgetAt(18, 0), user, Layer{})
	v, ok = p.Budget("s1")
	want = BudgetView{SessionMicro: 5_000_000, DayMicro: 20_000_000, WarnPerMille: 700}
	if !ok || !reflect.DeepEqual(v, want) {
		t.Fatalf("s1 at 18:00: %+v %v", v, ok)
	}
	if v.Temporary != nil {
		t.Fatalf("Temporary %v, want nil", v.Temporary)
	}
}

// TestBudgetExtrasAddUp (R4): several extras for one session add up and
// raise both caps; a cap that is not set stays unset; the default warning
// threshold is 80 percent.
func TestBudgetExtrasAddUp(t *testing.T) {
	now := budgetAt(12, 0)
	extra := func(id, session string, micro int64) manifest.Temporary {
		return manifest.Temporary{ID: id, Kind: manifest.TempBudgetExtra, Session: session, ExtraMicro: micro, Added: now.Add(-time.Hour), Until: now.Add(time.Hour)}
	}
	f := File{Version: 2, Budget: &manifest.Budget{SessionMicro: 5_000_000, DayMicro: 20_000_000}, Temporary: []manifest.Temporary{
		extra("t-00000003", "s1", 1_000_000),
		extra("t-00000001", "s1", 2_000_000),
		extra("t-00000002", "s2", 50_000_000),
		{ID: "t-00000004", Kind: manifest.TempBudgetExtra, Session: "s1", ExtraMicro: 9_000_000, Added: now.Add(-9 * time.Hour), Until: now.Add(-time.Hour)}, // expired
		{ID: "t-00000005", Kind: manifest.TempRule, Rule: "exfil/curl-data-file", Session: "s1", Added: now.Add(-time.Hour), Until: now.Add(time.Hour)},
	}}
	p, _ := NewAt(now, Layer{File: f, Exists: true}, Layer{})
	v, ok := p.Budget("s1")
	want := BudgetView{SessionMicro: 8_000_000, DayMicro: 23_000_000, WarnPerMille: 800, Temporary: []string{"t-00000001", "t-00000003"}}
	if !ok || !reflect.DeepEqual(v, want) {
		t.Fatalf("s1: %+v %v\nwant %+v", v, ok, want)
	}
	if v, _ := p.Budget("s2"); v.SessionMicro != 55_000_000 || v.DayMicro != 70_000_000 {
		t.Fatalf("s2: %+v", v)
	}
	// A rule pause is not a budget temporary, and a budget temporary is not
	// a rule pause.
	if _, ok := p.Paused("exfil", "curl-data-file", "s1"); !ok {
		t.Fatal("the rule pause is gone")
	}
	if v, _ := p.Budget("s3"); v.Paused || v.Temporary != nil {
		t.Fatalf("s3: %+v", v)
	}

	// A cap that is not set stays unset under an extra.
	day := File{Version: 2, Budget: &manifest.Budget{DayMicro: 20_000_000}, Temporary: []manifest.Temporary{extra("t-00000001", "s1", 2_000_000)}}
	p, _ = NewAt(now, Layer{File: day, Exists: true}, Layer{})
	if v, _ := p.Budget("s1"); v.SessionMicro != 0 || v.DayMicro != 22_000_000 {
		t.Fatalf("day only: %+v", v)
	}
	ses := File{Version: 2, Budget: &manifest.Budget{SessionMicro: 1_000_000}, Temporary: []manifest.Temporary{extra("t-00000001", "s1", 2_000_000)}}
	p, _ = NewAt(now, Layer{File: ses, Exists: true}, Layer{})
	if v, _ := p.Budget("s1"); v.SessionMicro != 3_000_000 || v.DayMicro != 0 {
		t.Fatalf("session only: %+v", v)
	}

	// Many large extras saturate; they never wrap into a small or negative cap.
	big := File{Version: 2, Budget: &manifest.Budget{SessionMicro: 100_000_000_000}}
	for i := 0; i < 200; i++ {
		big.Temporary = append(big.Temporary, manifest.Temporary{ID: fmt.Sprintf("t-%08x", i), Kind: manifest.TempBudgetExtra, Session: "s1",
			ExtraMicro: 100_000_000_000, Added: now.Add(-time.Hour), Until: now.Add(time.Hour)})
	}
	p, _ = NewAt(now, Layer{File: big, Exists: true}, Layer{})
	if v, _ := p.Budget("s1"); v.SessionMicro != 201*100_000_000_000 || v.DayMicro != 0 {
		t.Fatalf("large extras: %+v", v)
	}
	p.budget.SessionMicro = 1<<63 - 1 - 50
	if v, _ := p.Budget("s1"); v.SessionMicro != 1<<63-1 {
		t.Fatalf("saturation: %+v", v)
	}
}

// TestBudgetProjectFile (R3): a project file's session cap lowers the
// person's and never raises it; its day cap and warning threshold are
// ignored with a warning; with no budget in the user file a project budget
// does nothing at all.
func TestBudgetProjectFile(t *testing.T) {
	budget := func(s, d int64, w int) Layer {
		return Layer{Exists: true, File: File{Version: 2, Budget: &manifest.Budget{SessionMicro: s, DayMicro: d, WarnPercent: w}}}
	}
	warned := func(ws []Warning, field string) bool {
		for _, w := range ws {
			if w.Source == manifest.SourceProject && w.Field == field {
				return true
			}
		}
		return false
	}
	now := budgetAt(12, 0)

	// lowers
	p, ws := NewAt(now, budget(5_000_000, 20_000_000, 0), budget(2_000_000, 0, 0))
	if v, ok := p.Budget("s"); !ok || v.SessionMicro != 2_000_000 || v.DayMicro != 20_000_000 || len(ws) != 0 {
		t.Fatalf("lower: %+v %v %+v", v, ok, ws)
	}
	// never raises, and says the project's higher cap is ignored (review
	// of T2: `policy check` was silent about it)
	p, ws = NewAt(now, budget(5_000_000, 20_000_000, 0), budget(50_000_000, 0, 0))
	if v, _ := p.Budget("s"); v.SessionMicro != 5_000_000 || len(ws) != 1 || !warned(ws, "budget.session") {
		t.Fatalf("raise: %+v %+v", v, ws)
	}
	if got, want := ws[0].String(), "project policy ignored: budget.session (higher than yours; a project file can only lower it)"; got != want {
		t.Fatalf("warning %q, want %q", got, want)
	}
	// the same cap changes nothing and ignores nothing
	p, ws = NewAt(now, budget(5_000_000, 20_000_000, 0), budget(5_000_000, 0, 0))
	if v, _ := p.Budget("s"); v.SessionMicro != 5_000_000 || len(ws) != 0 {
		t.Fatalf("equal: %+v %+v", v, ws)
	}
	// an extra of yours does not make the project's cap "lower": the
	// comparison is with the cap in your file
	ux := budget(5_000_000, 0, 0)
	ux.File.Temporary = []manifest.Temporary{{ID: "t-00000001", Kind: manifest.TempBudgetExtra, Session: "s", ExtraMicro: 3_000_000, Added: now.Add(-time.Hour), Until: now.Add(time.Hour)}}
	if _, ws = NewAt(now, ux, budget(6_000_000, 0, 0)); !warned(ws, "budget.session") {
		t.Fatalf("higher than the file's cap, under cap plus extra: %+v", ws)
	}
	// the person has a day cap only: the project's session cap applies
	p, ws = NewAt(now, budget(0, 20_000_000, 0), budget(2_000_000, 0, 0))
	if v, ok := p.Budget("s"); !ok || v.SessionMicro != 2_000_000 || v.DayMicro != 20_000_000 || len(ws) != 0 {
		t.Fatalf("day-only user: %+v %v %+v", v, ok, ws)
	}
	// day and warn from the project are ignored and reported
	p, ws = NewAt(now, budget(5_000_000, 20_000_000, 70), budget(2_000_000, 1_000_000, 10))
	v, _ := p.Budget("s")
	if v.SessionMicro != 2_000_000 || v.DayMicro != 20_000_000 || v.WarnPerMille != 700 {
		t.Fatalf("project day and warn applied: %+v", v)
	}
	if !warned(ws, "budget.day") || !warned(ws, "budget.warn") || warned(ws, "budget.session") {
		t.Fatalf("warnings %+v", ws)
	}
	for _, w := range ws {
		if !strings.HasPrefix(w.String(), "project policy ignored: budget.") {
			t.Errorf("warning text %q", w.String())
		}
	}
	// no budget in the user file: the project's does nothing, and says so
	p, ws = NewAt(now, Layer{Exists: true, File: File{Version: 2}}, budget(2_000_000, 1_000_000, 10))
	if v, ok := p.Budget("s"); ok || !reflect.DeepEqual(v, BudgetView{}) {
		t.Fatalf("project-only budget applied: %+v", v)
	}
	if !warned(ws, "budget.session") || !warned(ws, "budget.day") || !warned(ws, "budget.warn") {
		t.Fatalf("project-only warnings %+v", ws)
	}
	// an extra is added after the lowering, so the person's extra counts in
	// a project with a lower cap
	u := budget(5_000_000, 20_000_000, 0)
	u.File.Temporary = []manifest.Temporary{{ID: "t-00000001", Kind: manifest.TempBudgetExtra, Session: "s", ExtraMicro: 3_000_000, Added: now.Add(-time.Hour), Until: now.Add(time.Hour)}}
	p, _ = NewAt(now, u, budget(2_000_000, 0, 0))
	if v, _ := p.Budget("s"); v.SessionMicro != 5_000_000 || v.DayMicro != 23_000_000 {
		t.Fatalf("extra over a lowered cap: %+v", v)
	}
	// the user's file is not changed by the merge
	if u.File.Budget.SessionMicro != 5_000_000 {
		t.Fatal("NewAt changed the user layer's budget")
	}
}

// TestBudgetProjectBlockWithoutCapKeepsTheFile (whole-branch review B1): a
// project file whose budget block holds only keys a project cannot set
// (warn, day) or nothing loads, its keys are reported as ignored, and the
// rest of the file (here a deny rule) stays in force. Before, the block
// made the whole project file invalid and the hook dropped every rule in it.
func TestBudgetProjectBlockWithoutCapKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "state", CacheFile)
	up := filepath.Join(dir, "cfg", "overrides.yaml")
	pp := filepath.Join(dir, "proj", manifest.ProjectOverridesFile)
	writeFile(t, up, "version: 2\nbudget: {session: 5}\n")
	rule := "rules:\n  - {id: no-curl, tool: Bash, match: {argv0: [curl]}, action: deny}\n"
	for block, ignored := range map[string][]string{
		"budget: {warn: 50}\n":         {"budget.warn"},
		"budget: {day: 9}\n":           {"budget.day"},
		"budget: {day: 9, warn: 50}\n": {"budget.day", "budget.warn"},
		"budget: {}\n":                 nil,
	} {
		writeFile(t, pp, "version: 2\n"+block+rule)
		p, ws, err := Load(up, pp)
		if err != nil {
			t.Fatalf("%q: %v", block, err)
		}
		var got []string
		for _, w := range ws {
			if w.Source != manifest.SourceProject || !strings.HasPrefix(w.String(), "project policy ignored: budget.") {
				t.Errorf("%q: warning %q", block, w.String())
			}
			got = append(got, w.Field)
		}
		if !reflect.DeepEqual(got, ignored) {
			t.Errorf("%q: ignored %v, want %v", block, got, ignored)
		}
		kept := false
		for _, r := range p.Rules() {
			kept = kept || (r.ID == "no-curl" && r.Source == manifest.SourceProject)
		}
		if !kept {
			t.Errorf("%q: the project's rule was dropped: %+v", block, p.Rules())
		}
		if v, ok := p.Budget("s1"); !ok || v.SessionMicro != 5_000_000 || v.DayMicro != 0 || v.WarnPerMille != 800 {
			t.Errorf("%q: budget %+v %v", block, v, ok)
		}
		for i := 0; i < 2; i++ { // parsed, then from the cache
			if l := LoadCached(cache, up, pp); l.ProjectErr != nil || l.UserErr != nil {
				t.Errorf("%q (load %d): %v / %v", block, i, l.UserErr, l.ProjectErr)
			}
		}
	}
}

// TestBudgetProjectWriteWithoutCap (fix wave R47 b): a project file whose
// budget block holds no cap, which LoadProjectFile accepts (B1), can be
// written: Apply and Save check a project's file with the project rules,
// so a rulebook write to it (a rule here) succeeds and keeps the block.
// The user file keeps its needs-a-cap refusal. A refusal that remains for
// a project file names the file.
func TestBudgetProjectWriteWithoutCap(t *testing.T) {
	rule := func(id string) *manifest.PolicyRule {
		return &manifest.PolicyRule{ID: id, Tool: "Bash", Match: manifest.RuleMatch{Argv0: []string{"curl"}}, Action: "deny"}
	}
	for block, want := range map[string]manifest.Budget{
		"budget: {warn: 50}\n":         {WarnPercent: 50},
		"budget: {day: 9}\n":           {DayMicro: 9_000_000},
		"budget: {day: 9, warn: 50}\n": {DayMicro: 9_000_000, WarnPercent: 50},
		"budget: {}\n":                 {},
	} {
		pp := filepath.Join(t.TempDir(), "proj", manifest.ProjectOverridesFile)
		writeFile(t, pp, "version: 2\n"+block)
		f, _, err := LoadProjectFile(pp)
		if err != nil {
			t.Fatalf("%q: load: %v", block, err)
		}
		if ch, err := Apply(&f, Edit{PutRule: rule("no-curl")}); err != nil || !ch {
			t.Errorf("%q: Apply(PutRule) changed=%v err=%v", block, ch, err)
			continue
		}
		backup, err := Save(pp, f)
		if err != nil {
			t.Errorf("%q: Save: %v", block, err)
			continue
		}
		// The old file was version 2: an ordinary backup, not the
		// conversion backup that is kept for good.
		if !strings.HasPrefix(filepath.Base(backup), manifest.ProjectOverridesFile+".bak-") || strings.Contains(backup, ".bak-v1-") {
			t.Errorf("%q: backup %q", block, backup)
		}
		back, _, err := LoadProjectFile(pp)
		if err != nil || back.Budget == nil || *back.Budget != want || len(back.Rules) != 1 || back.Rules[0].ID != "no-curl" {
			t.Errorf("%q: after the write: budget %+v rules %+v err %v", block, back.Budget, back.Rules, err)
		}
		// a second edit of the same file (Apply works on a clone)
		if ch, err := Apply(&back, Edit{DeleteRule: "no-curl"}); err != nil || !ch {
			t.Errorf("%q: second Apply changed=%v err=%v", block, ch, err)
		}
	}

	// A project file that does not exist yet is checked as one too: a
	// temporary, which only the user file may hold, is refused, naming the
	// file.
	pp := filepath.Join(t.TempDir(), "new", manifest.ProjectOverridesFile)
	f, exists, err := LoadProjectFile(pp)
	if err != nil || exists {
		t.Fatalf("absent project file: exists=%v err=%v", exists, err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	tmp := manifest.Temporary{Kind: manifest.TempRule, Rule: "exfil/curl-data-file", Added: now, Until: now.Add(time.Hour)}
	if ch, err := Apply(&f, Edit{AddTemporary: &tmp}); err == nil || ch ||
		!strings.Contains(err.Error(), manifest.ProjectOverridesFile+": temporary: not allowed in a project file") {
		t.Errorf("temporary in a project file: changed=%v err=%v", ch, err)
	}

	// The user file keeps the needs-a-cap rule, in Apply and in Save, and
	// its errors are unchanged.
	up := filepath.Join(t.TempDir(), "cfg", "overrides.yaml")
	writeFile(t, up, "version: 2\nbudget: {warn: 50}\n")
	if _, _, err := LoadFile(up); err == nil || !strings.Contains(err.Error(), "overrides.yaml: budget: needs session or day") {
		t.Errorf("user file without a cap loaded: %v", err)
	}
	uf := File{Version: 2, Budget: &manifest.Budget{WarnPercent: 50}}
	if ch, err := Apply(&uf, Edit{PutRule: rule("no-curl")}); err == nil || ch || !strings.HasPrefix(err.Error(), "budget: needs session or day") {
		t.Errorf("user Apply without a cap: changed=%v err=%v", ch, err)
	}
	if ch, err := Apply(&uf, Edit{SetBudget: &manifest.Budget{WarnPercent: 60}}); err == nil || ch || !strings.HasPrefix(err.Error(), "edit: budget: needs session or day") {
		t.Errorf("user SetBudget without a cap: changed=%v err=%v", ch, err)
	}
	if _, err := Save(up, uf); err == nil || err.Error() != "refusing to write an invalid policy file: budget: needs session or day (a dollar amount each; remove the block for no budget)" {
		t.Errorf("user Save without a cap: %v", err)
	}

	// What still refuses a project write names the file: an amount the
	// file cannot spell, through Apply and Save.
	pp = filepath.Join(t.TempDir(), "proj", manifest.ProjectOverridesFile)
	writeFile(t, pp, "version: 2\nbudget: {warn: 50}\n")
	pf, _, err := LoadProjectFile(pp)
	if err != nil {
		t.Fatal(err)
	}
	pf.Budget = &manifest.Budget{SessionMicro: 5_000_050}
	named := func(err error, prefix string) bool {
		return err != nil && strings.HasPrefix(err.Error(), prefix+manifest.ProjectOverridesFile+": ") &&
			strings.Contains(err.Error(), "budget.session: must be a dollar amount")
	}
	if ch, err := Apply(&pf, Edit{PutRule: rule("no-curl")}); ch || !named(err, "") {
		t.Errorf("project Apply with a bad amount: changed=%v err=%v", ch, err)
	}
	if ch, err := Apply(&pf, Edit{SetBudget: &manifest.Budget{SessionMicro: 5_000_050}}); ch || !named(err, "") {
		t.Errorf("project SetBudget with a bad amount: changed=%v err=%v", ch, err)
	}
	if _, err := Save(pp, pf); !named(err, "refusing to write an invalid policy file: ") {
		t.Errorf("project Save with a bad amount: %v", err)
	}
	if b, err := os.ReadFile(pp); err != nil || string(b) != "version: 2\nbudget: {warn: 50}\n" {
		t.Errorf("a refused project write changed the file: %q %v", b, err)
	}
	// A project's block without a cap is the parser's (B1), so SetBudget
	// may write one there.
	pf.Budget = &manifest.Budget{WarnPercent: 50}
	if ch, err := Apply(&pf, Edit{SetBudget: &manifest.Budget{WarnPercent: 60}}); err != nil || !ch || *pf.Budget != (manifest.Budget{WarnPercent: 60}) {
		t.Errorf("project SetBudget without a cap: changed=%v err=%v budget %+v", ch, err, pf.Budget)
	}
}

// TestBudgetInvalidUserFileGivesNoBudget: a user file that does not parse
// contributes nothing, so there is no budget, whatever the project file
// says (the hook answers ask while the file is broken; it never stops a
// session over a budget it cannot read).
func TestBudgetInvalidUserFileGivesNoBudget(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "state", CacheFile)
	up := filepath.Join(dir, "cfg", "overrides.yaml")
	pp := filepath.Join(dir, "proj", manifest.ProjectOverridesFile)
	writeFile(t, pp, "version: 2\nbudget: {session: 2}\n")
	for _, bad := range []string{
		"version: 2\nbudget: {session: 1e3}\n",
		"version: 2\nbudget: {}\n",
		"version: 2\nbudget: {session: 5}\ntemporary:\n  - {id: t-00000001, kind: budget_extra, session: \"../x\", extra: 5, until: \"2999-01-01T01:00:00Z\", added: \"2999-01-01T00:00:00Z\"}\n",
		"version: 9\nbudget: {session: 5}\n",
	} {
		writeFile(t, up, bad)
		for i := 0; i < 2; i++ { // parsed, then from the cache
			l := LoadCached(cache, up, pp)
			if l.UserErr == nil {
				t.Fatalf("%q: no error", bad)
			}
			if v, ok := l.Policy.Budget("s1"); ok {
				t.Fatalf("%q (load %d): budget %+v", bad, i, v)
			}
			if l.Policy.ExtraMatchers(rules.Config{}).All {
				t.Fatalf("%q: a broken file asked for the any-tool registration", bad)
			}
		}
	}
	// Once the file parses the budget is there, lowered by the project.
	writeFile(t, up, "version: 2\nbudget: {session: 5}\n")
	l := LoadCached(cache, up, pp)
	if v, ok := l.Policy.Budget("s1"); !ok || v.SessionMicro != 2_000_000 || l.UserErr != nil {
		t.Fatalf("fixed: %+v %v %v", v, ok, l.UserErr)
	}
	if _, _, err := Load(up, pp); err != nil {
		t.Fatal(err)
	}
}

// TestPolicyCacheVersionIsFour: a version 3 cache doc (an older binary,
// which held "unknown field" for a file with a budget) is never read: the
// file is parsed again and the cache rewritten at 4. The budget and its
// temporaries survive the JSON round trip exactly.
func TestPolicyCacheVersionIsFour(t *testing.T) {
	if CacheVersion != 4 {
		t.Fatalf("CacheVersion %d", CacheVersion)
	}
	dir := t.TempDir()
	up := filepath.Join(dir, "cfg", "overrides.yaml")
	pp := filepath.Join(dir, "proj", manifest.ProjectOverridesFile)
	writeFile(t, up, "version: 2\nbudget: {session: 5, day: 20, warn: 70}\ntemporary:\n"+
		"  - {id: t-00000001, kind: budget_extra, session: s1, extra: 2.5, until: \"2999-01-01T08:00:00Z\", added: \"2999-01-01T00:00:00Z\"}\n"+
		"  - {id: t-00000002, kind: budget_pause, until: \"2999-01-01T01:00:00Z\", added: \"2999-01-01T00:00:00Z\"}\n")
	writeFile(t, pp, "version: 2\nbudget: {session: 2, day: 1}\n")
	cache := filepath.Join(dir, "state", CacheFile)
	writeCache(cache, cacheDoc{V: 3, User: keyOf(up), Project: keyOf(pp), UserErr: "invalid overrides: unknown field"})
	l := LoadCached(cache, up, pp)
	if !l.Rebuilt || l.UserErr != nil || l.ProjectErr != nil {
		t.Fatalf("loaded: rebuilt=%v err=%v %v", l.Rebuilt, l.UserErr, l.ProjectErr)
	}
	want := BudgetView{SessionMicro: 4_500_000, DayMicro: 22_500_000, WarnPerMille: 700, Paused: true, Temporary: []string{"t-00000001", "t-00000002"}}
	if v, ok := l.Policy.Budget("s1"); !ok || !reflect.DeepEqual(v, want) {
		t.Fatalf("fresh view: %+v %v", v, ok)
	}
	got, err := os.ReadFile(cache)
	if err != nil || !strings.Contains(string(got), `"v":4`) || strings.Contains(string(got), "user_err") {
		t.Fatalf("cache after: %s %v", got, err)
	}
	// No float is in the cache: the caps are whole micro-dollars.
	if !strings.Contains(string(got), `"SessionMicro":5000000`) || !strings.Contains(string(got), `"ExtraMicro":2500000`) {
		t.Fatalf("cache: %s", got)
	}
	l2 := LoadCached(cache, up, pp)
	if l2.Rebuilt {
		t.Fatal("second load rebuilt")
	}
	if v, ok := l2.Policy.Budget("s1"); !ok || !reflect.DeepEqual(v, want) {
		t.Fatalf("cached view: %+v %v", v, ok)
	}
	if !reflect.DeepEqual(l.Warnings, l2.Warnings) || len(l2.Warnings) != 1 || l2.Warnings[0].Field != "budget.day" {
		t.Fatalf("warnings %+v / %+v", l.Warnings, l2.Warnings)
	}
	if same, ok := CacheMatchesFresh(cache, up, pp); !ok || !same {
		t.Fatalf("CacheMatchesFresh = %v %v", same, ok)
	}
}

// TestBudgetNeedsAnyToolMatcher (R17): a budget in the user file makes the
// policy need the any-tool registration, whatever else is configured; it
// stays needed while the budget is paused; a project file's budget alone
// needs nothing.
func TestBudgetNeedsAnyToolMatcher(t *testing.T) {
	off := rules.Config{Packs: map[string]rules.PackConfig{}}
	f := false
	for _, pk := range rules.Packs() {
		off.Packs[pk.Name] = rules.PackConfig{Enabled: &f}
	}
	now := budgetAt(12, 0)
	b := File{Version: 2, Budget: &manifest.Budget{DayMicro: 20_000_000}}
	p, _ := NewAt(now, Layer{File: b, Exists: true}, Layer{})
	if m := p.ExtraMatchers(off); !reflect.DeepEqual(m, Matchers{All: true, Budget: true}) {
		t.Fatalf("budget: %+v", m)
	}
	// GateMatchers leaves the budget out: nothing here is a gate
	if m := p.GateMatchers(off); !reflect.DeepEqual(m, Matchers{}) {
		t.Fatalf("budget, gates only: %+v", m)
	}
	paused := b.Clone()
	paused.Temporary = []manifest.Temporary{{ID: "t-00000001", Kind: manifest.TempBudgetPause, Added: now.Add(-time.Minute), Until: now.Add(time.Hour)}}
	p, _ = NewAt(now, Layer{File: paused, Exists: true}, Layer{})
	if v, _ := p.Budget("s"); !v.Paused {
		t.Fatal("not paused")
	}
	if m := p.ExtraMatchers(off); !m.All {
		t.Fatalf("paused budget: %+v", m)
	}
	p, _ = NewAt(now, Layer{}, Layer{File: b, Exists: true})
	if m := p.ExtraMatchers(off); !reflect.DeepEqual(m, Matchers{}) {
		t.Fatalf("project-only budget: %+v", m)
	}
	// A wildcard gate beside the budget: both need every tool, and
	// GateMatchers says which of the two it is. Without a budget the two
	// functions agree.
	gated := b.Clone()
	gated.Subjects = []manifest.PolicySubject{{Kind: KindAgent, Name: "x", Match: manifest.SubjectMatch{AgentType: "Explore"}, AgentTools: &manifest.GateLists{Deny: []string{"T*"}}}}
	p, _ = NewAt(now, Layer{File: gated, Exists: true}, Layer{})
	if m, g := p.ExtraMatchers(off), p.GateMatchers(off); !m.All || !m.Budget || !g.All || g.Budget {
		t.Fatalf("budget and a wildcard gate: %+v, gates %+v", m, g)
	}
	gated.Budget = nil
	p, _ = NewAt(now, Layer{File: gated, Exists: true}, Layer{})
	if m, g := p.ExtraMatchers(off), p.GateMatchers(off); !reflect.DeepEqual(m, g) || !m.All || m.Budget {
		t.Fatalf("a wildcard gate, no budget: %+v, gates %+v", m, g)
	}
	var none *Policy
	if m := none.GateMatchers(off); !reflect.DeepEqual(m, Matchers{}) {
		t.Fatalf("nil policy: %+v", m)
	}
	// A budget is not a gate: GatesFor and Relevant keep their meaning.
	p, _ = NewAt(now, Layer{File: b, Exists: true}, Layer{})
	if p.GatesFor("Task") || p.Relevant(off, "Task") {
		t.Fatal("a budget made a tool gated")
	}
}

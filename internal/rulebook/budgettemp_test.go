package rulebook

import (
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
)

// TestBudgetTemporariesAreListed (Plan 11): a budget extra and a budget
// pause are entries of the same temporary: list as a rule pause, so the
// Rules page's notice and `rules pause` list them; each gets a sentence of
// its own, never a rule pause's with an empty rule name. `End` ends one by
// id like any other.
func TestBudgetTemporariesAreListed(t *testing.T) {
	in := Input{Paths: testEnv(t)}
	path := in.Paths.OverridesFile()
	if _, err := policy.SetBudget(path, policy.BudgetPatch{Session: ptrInt64(5_000_000)}); err != nil {
		t.Fatal(err)
	}
	ex, err := policy.AddBudgetExtra(path, "s1", 2_500_000)
	if err != nil {
		t.Fatal(err)
	}
	pa, err := policy.PauseBudget(path, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	views := ListTemporaries(in)
	if len(views) != 2 {
		t.Fatalf("views %+v", views)
	}
	want := map[string]string{
		manifest.TempBudgetExtra: "Budget raised by $2.50 for one session",
		manifest.TempBudgetPause: "Budget paused for every session",
	}
	for _, v := range views {
		if v.Sentence != want[v.Kind] || v.ID == "" || v.Until == "" || strings.Contains(v.Sentence, "  ") {
			t.Errorf("view %+v, want sentence %q", v, want[v.Kind])
		}
	}
	if views[0].Session != "s1" || views[1].Session != "" {
		t.Errorf("sessions: %+v", views)
	}
	if err := End(in, pa.Added[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := loadTemps(t, in); len(got) != 1 || got[0].ID != ex.Added[0].ID {
		t.Fatalf("after end: %+v", got)
	}
}

func ptrInt64(v int64) *int64 { return &v }

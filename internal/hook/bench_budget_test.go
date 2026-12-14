package hook

import (
	"os"
	"path/filepath"
	"testing"
)

// BenchmarkPromptNoBudget: what a UserPromptSubmit pays for the budget
// check when the policy has no budget (the policy cache, then one check).
func BenchmarkPromptNoBudget(b *testing.B) {
	f := newBudgetFx(b)
	in := f.prompt(b1Fork)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if out, _ := promptBudget(in, f.env); out != nil {
			b.Fatal("an answer without a budget")
		}
	}
}

// BenchmarkPromptNoBudgetWithPolicy is the same with a user policy file.
func BenchmarkPromptNoBudgetWithPolicy(b *testing.B) {
	f := newBudgetFx(b)
	os.WriteFile(filepath.Join(f.env.UserCfgDir, "overrides.yaml"), []byte(richUser), 0o600)
	in := f.prompt(b1Fork)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if out, _ := promptBudget(in, f.env); out != nil {
			b.Fatal("an answer without a budget")
		}
	}
}

// BenchmarkBudgetIdle: a tool call under a budget far away, nothing new in
// the transcript.
func BenchmarkBudgetIdle(b *testing.B) {
	f := newBudgetFx(b)
	os.WriteFile(filepath.Join(f.env.UserCfgDir, "overrides.yaml"), []byte("version: 2\nbudget: {session: 1000, day: 1000}\n"), 0o600)
	in := f.bash(b1Fork, "git status")
	lp := loadPolicy(f.env, f.cwd)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if r := budgetStage(in, f.env, lp, false); r.stop != nil {
			b.Fatal("stopped")
		}
	}
}

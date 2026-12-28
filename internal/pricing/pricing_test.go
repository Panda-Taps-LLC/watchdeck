package pricing

import (
	"math"
	"testing"
)

// Every cell of the "Model pricing" and "Fast mode pricing" tables of
// Anthropic's pricing page as read on TableDate, in USD per million tokens:
// input, 5-minute cache write, 1-hour cache write, cache read, output.
//
// Read again on 2026-12-14 (DESIGN section 21) and 2026-12-27 (section 25,
// which added Opus 5.6 and Sonnet 5.6): every cell below equals the
// page except that its fast mode table no longer lists claude-opus-4-8. That
// row stays: usage from when it was offered was billed at it, and without a
// price a session's spend would count nothing for it.
func TestTableMatchesThePricingPage(t *testing.T) {
	rows := []struct {
		model, variant        string
		in, w5, w1, read, out float64
	}{
		{"claude-fable-5-2", "", 8, 10, 16, 0.20, 40},
		{"claude-mythos-5-2", "", 8, 10, 16, 0.20, 40},
		{"claude-fable-5-1", "", 10, 12.50, 20, 0.25, 50},
		{"claude-mythos-5-1", "", 10, 12.50, 20, 0.25, 50},
		{"claude-fable-5", "", 10, 12.50, 20, 1, 50},
		{"claude-mythos-5", "", 10, 12.50, 20, 1, 50},
		{"claude-opus-5-6", "", 4, 5, 8, 0.20, 20},
		{"claude-opus-5-5", "", 4, 5, 8, 0.20, 20},
		{"claude-opus-5", "", 5, 6.25, 10, 0.50, 25},
		{"claude-opus-4-8", "", 5, 6.25, 10, 0.50, 25},
		{"claude-opus-4-7", "", 5, 6.25, 10, 0.50, 25},
		{"claude-opus-4-6", "", 5, 6.25, 10, 0.50, 25},
		{"claude-opus-4-5", "", 5, 6.25, 10, 0.50, 25},
		{"claude-opus-4-1", "", 15, 18.75, 30, 1.50, 75},
		{"claude-opus-4", "", 15, 18.75, 30, 1.50, 75},
		{"claude-sonnet-5-6", "", 2, 2.50, 4, 0.10, 10},
		{"claude-sonnet-5-5", "", 2, 2.50, 4, 0.10, 10},
		{"claude-sonnet-5", "", 2, 2.50, 4, 0.20, 10},
		{"claude-sonnet-4-6", "", 3, 3.75, 6, 0.30, 15},
		{"claude-sonnet-4-5", "", 3, 3.75, 6, 0.30, 15},
		{"claude-sonnet-4", "", 3, 3.75, 6, 0.30, 15},
		{"claude-haiku-5-5", "", 0.10, 0.125, 0.20, 0.01, 0.50},
		{"claude-haiku-5-5", "long", 0.50, 0.625, 1, 0.05, 2.50},
		{"claude-haiku-4-5", "", 1, 1.25, 2, 0.10, 5},
		// a long prompt costs the same on every other model
		{"claude-opus-5-5", "long", 4, 5, 8, 0.20, 20},
		// fast mode: its own input and output prices, the caching multipliers on top
		{"claude-fable-5-2", "fast", 16, 20, 32, 0.40, 80},
		{"claude-mythos-5-2", "fast", 16, 20, 32, 0.40, 80},
		{"claude-opus-5-6", "fast", 8, 10, 16, 0.40, 40},
		{"claude-opus-5-5", "fast", 8, 10, 16, 0.40, 40},
		{"claude-opus-5", "fast", 10, 12.50, 20, 1, 50},
		{"claude-opus-4-8", "fast", 10, 12.50, 20, 1, 50},
	}
	for _, r := range rows {
		got, ok := Lookup(r.model, r.variant)
		if !ok {
			t.Errorf("%s %q: not in the table", r.model, r.variant)
			continue
		}
		want := Rates{Input: r.in, Output: r.out, CacheWrite5m: r.w5, CacheWrite1h: r.w1, CacheRead: r.read}
		if !near(got.Input, want.Input) || !near(got.Output, want.Output) || !near(got.CacheWrite5m, want.CacheWrite5m) || !near(got.CacheWrite1h, want.CacheWrite1h) || !near(got.CacheRead, want.CacheRead) {
			t.Errorf("%s %q: got %+v, want %+v", r.model, r.variant, got, want)
		}
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestLookupModelIDForms(t *testing.T) {
	for _, id := range []string{"claude-haiku-4-5-20251001", "claude-opus-4-5-20251101", "claude-sonnet-4-5-20250929", "claude-opus-4-1-20250805", "claude-opus-4-20250514", "claude-sonnet-4-20250514", "claude-opus-4-5@20251101", "claude-opus-5-5[1m]"} {
		if _, ok := Lookup(id, ""); !ok {
			t.Errorf("%s: not found", id)
		}
	}
	if a, _ := Lookup("claude-opus-4-20250514", ""); a.Input != 15 {
		t.Errorf("claude-opus-4-20250514 input %v, want 15 (not a 4.x successor's price)", a.Input)
	}
	// never a guess: an id the table does not name has no price
	for _, id := range []string{"", "<synthetic>", "unknown", "claude-opus-4-9", "claude-opus-6", "claude-haiku-5", "claude-3-opus-20240229", "claude-mythos-preview", "claude-opus-5-5-fast", "gpt-x", "claude-opus-4-2025051", "claude-opus-4-202505140", "claude-opus-5[x]y", "claude-opus-5[", "claude-opus-5[x]", "claude-opus-5[1m]x", "claude-opus-4-00000000", "claude-opus-4@19990101", "claude-opus-4-5-20251101-20251101"} {
		if r, ok := Lookup(id, ""); ok {
			t.Errorf("%q: priced as %+v", id, r)
		}
	}
	// fast mode only where the page lists it
	for _, id := range []string{"claude-sonnet-5-6", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5-1", "claude-opus-4-7"} {
		if _, ok := Lookup(id, "fast"); ok {
			t.Errorf("%s fast: priced, but the page lists no fast price", id)
		}
	}
	if _, ok := Lookup("claude-opus-5-5", "other"); ok {
		t.Error("an unknown variant was priced")
	}
}

// The capture of 2026-11-26 (Plan 10 A0): Claude Code itself reported
// 0.01375228 USD at list prices for these claude-haiku-5-5 tokens.
func TestCostMatchesClaudeCodeOwnFigure(t *testing.T) {
	r, ok := Lookup("claude-haiku-5-5", "")
	if !ok {
		t.Fatal("no price")
	}
	got := Cost(r, Tokens{Input: 18, Output: 1632, CacheRead: 268328, CacheWrite5m: 27792, CacheWrite1h: 33886})
	if math.Abs(got-0.01375228) > 1e-9 {
		t.Errorf("cost %.10f, want 0.01375228", got)
	}
}

func TestTableDate(t *testing.T) {
	if len(TableDate) != 10 || TableDate[4] != '-' || TableDate[7] != '-' {
		t.Errorf("TableDate %q is not YYYY-MM-DD", TableDate)
	}
}

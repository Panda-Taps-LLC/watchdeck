package sessionsapi

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/sessionindex"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

// The Sessions routes and tally.Cost price the same rows the same way: with
// every row priced, Cost is exactly the route's cost_usd rounded to a
// micro-dollar; otherwise the route shows no session cost and Cost names
// the models the route shows without one, in the same order.
func TestCostEqualsUsageOf(t *testing.T) {
	priced, floors := 0, 0
	check := func(name string, rows []sessionindex.ModelUsage) {
		t.Helper()
		u, models := usageOf(rows, false)
		micro, unpriced := tally.Cost(rows)
		var without []string
		for _, m := range models {
			if m.CostUSD == nil {
				without = append(without, m.Model)
			}
		}
		if !slices.Equal(unpriced, without) {
			t.Errorf("%s: Cost names %v, the route shows %v without a cost", name, unpriced, without)
		}
		if len(without) > 0 {
			floors++
			if u.CostUSD != nil {
				t.Errorf("%s: a session cost %v with unpriced models %v", name, *u.CostUSD, without)
			}
			return
		}
		priced++
		if u.CostUSD == nil || micro != tally.Micros(*u.CostUSD) {
			t.Errorf("%s: Cost %d, route %v", name, micro, u.CostUSD)
		}
	}
	// fixture A, the fork of fixture b1-fork-compact, and the capture of
	// 2026-12-13 whose own figure was 0.00462142 USD
	check("fixture A", []sessionindex.ModelUsage{{Model: "claude-opus-5-5", Input: 10, Output: 1149, CacheRead: 105447, CacheWrite5m: 29239, CacheWrite1h: 30884, Messages: 5}})
	check("b1 fork", []sessionindex.ModelUsage{{Model: "claude-haiku-5-5", Input: 5014, Output: 2033, CacheRead: 146518, CacheWrite5m: 294, CacheWrite1h: 27892, Messages: 7}})
	b0 := []sessionindex.ModelUsage{{Model: "claude-haiku-5-5", Input: 8, Output: 772, CacheRead: 86942, CacheWrite1h: 16826, Messages: 6}}
	check("b0", b0)
	if u, _ := usageOf(b0, false); u.CostUSD == nil || math.Abs(*u.CostUSD-0.00462142) > 1e-12 {
		t.Errorf("b0 through the route: %v", u.CostUSD)
	}
	check("an unknown model and a variant without a price", []sessionindex.ModelUsage{
		{Model: "claude-opus-5-5", Output: 1_000_000, Messages: 1},
		{Model: "claude-future-9", Input: 5, Messages: 1},
		{Model: "claude-sonnet-5-5", Variant: sessionindex.VariantFast, Input: 5, Messages: 1},
		{Model: "claude-sonnet-5-5", Input: 5, Messages: 1},
	})
	// many shapes: models interleaved, variants, odd token counts
	modelNames := []string{"claude-haiku-5-5", "claude-opus-5-5", "claude-sonnet-5-5", "claude-fable-5-2", "claude-opus-4-8", "claude-haiku-4-5", "claude-future-9"}
	variants := []string{"", "", sessionindex.VariantLong, sessionindex.VariantFast}
	rng := rand.New(rand.NewPCG(11, 2026))
	for i := 0; i < 400; i++ {
		rows := make([]sessionindex.ModelUsage, 1+rng.IntN(12))
		for j := range rows {
			rows[j] = sessionindex.ModelUsage{
				Model: modelNames[rng.IntN(len(modelNames)-i%2)], Variant: variants[rng.IntN(len(variants)-(i/2)%2)], // half the rounds have no unknown model, half no fast mode
				Input: rng.Int64N(3_000_000), Output: rng.Int64N(200_000), CacheRead: rng.Int64N(50_000_000),
				CacheWrite5m: rng.Int64N(900_000), CacheWrite1h: rng.Int64N(900_000), Messages: 1,
			}
		}
		check(fmt.Sprintf("random round %d", i), rows)
	}
	if priced < 100 || floors < 100 {
		t.Errorf("the rounds took one path too rarely: %d fully priced, %d with an unpriced row", priced, floors)
	}
}

package tally

import (
	"math"

	"github.com/Panda-Taps-LLC/watchdeck/internal/pricing"
)

// Micro is an amount in millionths of a US dollar. Caps, figures and
// records hold money as whole Micro, never as a float.
type Micro = int64

// MaxMicro is where a Micro amount stops.
const MaxMicro Micro = 1 << 62

// USD is the list price of one row in US dollars, by the table of
// internal/pricing. ok is false when the table has no price for the row's
// model, or none for its variant: a row is never priced by a guess.
func USD(r ModelUsage) (usd float64, ok bool) {
	rates, ok := pricing.Lookup(r.Model, r.Variant)
	if !ok {
		return 0, false
	}
	return pricing.Cost(rates, pricing.Tokens{Input: r.Input, Output: r.Output, CacheRead: r.CacheRead, CacheWrite5m: r.CacheWrite5m, CacheWrite1h: r.CacheWrite1h}), true
}

// Cost is the list price of rows, rounded to the nearest Micro, and the
// models that have a row without a price, in first-seen order. Such a row
// counts 0, so with any unpriced model the amount is a floor.
//
// The rows are summed model by model in first-seen order, each model's rows
// in row order. That is the order the Sessions routes add them in
// (sessionsapi), so with every row priced, Cost is exactly their cost_usd
// rounded to a Micro (TestCostEqualsUsageOf). The loop is quadratic in the
// number of rows; a Tally holds at most MaxRows.
func Cost(rows []ModelUsage) (Micro, []string) {
	var total float64
	var unpriced []string
	for i := range rows {
		model := rows[i].Model
		if seen(rows[:i], model) {
			continue
		}
		sum := 0.0
		for j := i; j < len(rows); j++ {
			if rows[j].Model != model {
				continue
			}
			usd, ok := USD(rows[j])
			if !ok {
				if len(unpriced) == 0 || unpriced[len(unpriced)-1] != model {
					unpriced = append(unpriced, model)
				}
				continue
			}
			sum += usd
		}
		total += sum
	}
	return Micros(total), unpriced
}

func seen(rows []ModelUsage, model string) bool {
	for i := range rows {
		if rows[i].Model == model {
			return true
		}
	}
	return false
}

// Micros rounds an amount in US dollars to the nearest Micro, within
// [0, MaxMicro]. Anything that is not a positive number is 0.
func Micros(usd float64) Micro {
	v := math.Round(usd * 1e6)
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= float64(MaxMicro) {
		return MaxMicro
	}
	return Micro(v)
}

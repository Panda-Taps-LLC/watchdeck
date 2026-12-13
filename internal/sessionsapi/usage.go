package sessionsapi

import (
	"github.com/Panda-Taps-LLC/watchdeck/internal/pricing"
	"github.com/Panda-Taps-LLC/watchdeck/internal/sessionindex"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

// Usage is a session's tokens and their estimated list price (DESIGN
// section 18). CostUSD is null when any model in the session has no price
// in the table: a sum over only some of the models is never shown as the
// session's cost. Partial means the index did not read every row, so both
// numbers are a floor.
type Usage struct {
	Tokens     int64    `json:"tokens"` // input, output, cache reads and cache writes together
	Input      int64    `json:"input"`
	Output     int64    `json:"output"`
	CacheRead  int64    `json:"cache_read"`
	CacheWrite int64    `json:"cache_write"`
	CostUSD    *float64 `json:"cost_usd"`
	Partial    bool     `json:"partial,omitempty"`
	PricesOf   string   `json:"prices_of"` // the day the price table was read
}

// ModelCost is one model's share, its fast-mode and long-prompt messages
// folded in. CostUSD is null when the table has no price for the model or
// for one of the ways it was used.
type ModelCost struct {
	Model      string   `json:"model"`
	Messages   int64    `json:"messages"`
	Tokens     int64    `json:"tokens"`
	Input      int64    `json:"input"`
	Output     int64    `json:"output"`
	CacheRead  int64    `json:"cache_read"`
	CacheWrite int64    `json:"cache_write"`
	CostUSD    *float64 `json:"cost_usd"`
}

// usageOf folds an index entry's per-model, per-variant counts into the
// session total and one row per model, in first-seen order. It returns nil
// when the entry has no usage. Each row is priced by tally.USD, the
// function tally.Cost sums in the same order, so a spend budget and these
// routes agree (TestCostEqualsUsageOf).
func usageOf(rows []sessionindex.ModelUsage, partial bool) (*Usage, []ModelCost) {
	if len(rows) == 0 {
		return nil, nil
	}
	var models []ModelCost
	unpriced := map[string]bool{}
	find := func(model string) *ModelCost {
		for i := range models {
			if models[i].Model == model {
				return &models[i]
			}
		}
		zero := 0.0
		models = append(models, ModelCost{Model: model, CostUSD: &zero})
		return &models[len(models)-1]
	}
	for _, r := range rows {
		m := find(r.Model)
		write := r.CacheWrite5m + r.CacheWrite1h
		m.Messages += r.Messages
		m.Input += r.Input
		m.Output += r.Output
		m.CacheRead += r.CacheRead
		m.CacheWrite += write
		m.Tokens += r.Input + r.Output + r.CacheRead + write
		usd, ok := tally.USD(r)
		if !ok {
			unpriced[r.Model] = true
			continue
		}
		*m.CostUSD += usd
	}
	u := &Usage{Partial: partial, PricesOf: pricing.TableDate}
	total := 0.0
	for i := range models {
		m := &models[i]
		if unpriced[m.Model] {
			m.CostUSD = nil
		} else {
			total += *m.CostUSD
		}
		u.Tokens += m.Tokens
		u.Input += m.Input
		u.Output += m.Output
		u.CacheRead += m.CacheRead
		u.CacheWrite += m.CacheWrite
	}
	if len(unpriced) == 0 {
		u.CostUSD = &total
	}
	return u, models
}

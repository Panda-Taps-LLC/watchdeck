package sessionsapi

import (
	"math"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/pricing"
	"github.com/Panda-Taps-LLC/watchdeck/internal/sessionindex"
)

func TestUsageOfFoldsVariantsAndPrices(t *testing.T) {
	if u, m := usageOf(nil, false); u != nil || m != nil {
		t.Fatalf("no usage: %+v %+v", u, m)
	}
	rows := []sessionindex.ModelUsage{
		{Model: "claude-haiku-5-5", Input: 1_000_000, Messages: 2},
		{Model: "claude-opus-5-5", Output: 1_000_000, Messages: 1},
		{Model: "claude-haiku-5-5", Variant: sessionindex.VariantLong, Input: 1_000_000, CacheWrite1h: 1_000_000, Messages: 1},
		{Model: "claude-opus-5-5", Variant: sessionindex.VariantFast, Input: 1_000_000, Messages: 1},
	}
	u, m := usageOf(rows, true)
	if len(m) != 2 || m[0].Model != "claude-haiku-5-5" || m[1].Model != "claude-opus-5-5" {
		t.Fatalf("models: %+v", m)
	}
	// haiku: 0.10 + (0.50 + 1.00) = 1.60; opus: 20 + 8 = 28
	if m[0].CostUSD == nil || math.Abs(*m[0].CostUSD-1.60) > 1e-9 || m[0].Messages != 3 || m[0].Tokens != 3_000_000 || m[0].CacheWrite != 1_000_000 {
		t.Errorf("haiku: %+v", m[0])
	}
	if m[1].CostUSD == nil || math.Abs(*m[1].CostUSD-28) > 1e-9 || m[1].Tokens != 2_000_000 {
		t.Errorf("opus: %+v", m[1])
	}
	if u.CostUSD == nil || math.Abs(*u.CostUSD-29.60) > 1e-9 || u.Tokens != 5_000_000 || !u.Partial || u.PricesOf != pricing.TableDate {
		t.Errorf("total: %+v", u)
	}
}

// One model without a price leaves the session without a cost; the other
// model keeps its own.
func TestUsageOfUnpricedModel(t *testing.T) {
	u, m := usageOf([]sessionindex.ModelUsage{
		{Model: "claude-opus-5-5", Output: 1_000_000, Messages: 1},
		{Model: "claude-future-9", Input: 5, Messages: 1},
		{Model: "claude-sonnet-5-5", Variant: sessionindex.VariantFast, Input: 5, Messages: 1}, // no fast price listed
		{Model: "claude-sonnet-5-5", Input: 5, Messages: 1},
	}, false)
	if u.CostUSD != nil {
		t.Errorf("session cost %v, want none", *u.CostUSD)
	}
	if u.Tokens != 1_000_015 {
		t.Errorf("tokens %d", u.Tokens)
	}
	if m[0].CostUSD == nil || *m[0].CostUSD != 20 || m[1].CostUSD != nil || m[2].CostUSD != nil {
		t.Errorf("models: %+v", m)
	}
}

// Fixture A through the routes: 166,729 tokens of claude-opus-5-5, five
// messages; 0.4373764 USD at the list prices of the table's date.
func TestRowAndDetailUsage(t *testing.T) {
	e := newEnv(t, envOpts{})
	var row *Row
	for _, r := range e.list(t, "").Sessions {
		if r.ID == sidA {
			row = &r
		}
	}
	if row == nil || row.Usage == nil {
		t.Fatalf("fixture A row: %+v", row)
	}
	if row.Usage.Tokens != 166729 || row.Usage.CostUSD == nil || math.Abs(*row.Usage.CostUSD-0.4373764) > 1e-9 || row.Usage.Partial {
		t.Errorf("row usage: %+v", row.Usage)
	}
	var d Detail
	e.getJSON(t, "/api/sessions/"+sidA, &d)
	if d.Usage == nil || len(d.UsageByModel) != 1 || d.UsageByModel[0].Model != "claude-opus-5-5" || d.UsageByModel[0].Messages != 5 || d.UsageByModel[0].Output != 1149 {
		t.Errorf("detail usage: %+v %+v", d.Usage, d.UsageByModel)
	}
	_, b := e.get(t, "/api/sessions/"+sidA)
	if !strings.Contains(string(b), `"prices_of":"`+pricing.TableDate+`"`) {
		t.Errorf("detail JSON lacks prices_of: %.200s", b)
	}
}

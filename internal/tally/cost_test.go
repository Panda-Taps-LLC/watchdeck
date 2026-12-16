package tally

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"slices"
	"testing"
)

// The tokens of the capture of 2026-12-13 (Claude Code 2.1.346, one session
// of claude-haiku-5-5, three turns), each message id once, and Claude
// Code's own figure for them in its last cost-state row: 0.00462142 USD.
func TestCostReproducesB0(t *testing.T) {
	rows := []ModelUsage{{Model: "claude-haiku-5-5", Input: 8, Output: 772, CacheRead: 86942, CacheWrite1h: 16826, Messages: 6}}
	usd, ok := USD(rows[0])
	if !ok || math.Abs(usd-0.00462142) > 1e-12 {
		t.Errorf("USD = %.10f %v, want 0.00462142", usd, ok)
	}
	micro, unpriced := Cost(rows)
	if micro != 4621 || unpriced != nil {
		t.Errorf("Cost = %d %v, want 4621 micro-dollars and every model priced", micro, unpriced)
	}
}

// costState is the last cost-state row of a transcript: Claude Code's own
// cumulative figure for the session.
type costState struct {
	Type         string  `json:"type"`
	TotalCostUSD float64 `json:"totalCostUSD"`
	ModelUsage   map[string]struct {
		Input   int64 `json:"inputTokens"`
		Output  int64 `json:"outputTokens"`
		Read    int64 `json:"cacheReadInputTokens"`
		Write5m int64 `json:"cacheCreationEphemeral5mInputTokens"`
		Write1h int64 `json:"cacheCreationEphemeral1hInputTokens"`
	} `json:"modelUsage"`
}

func lastCostState(t *testing.T, path string) costState {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var last costState
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var cs costState
		if json.Unmarshal(sc.Bytes(), &cs) == nil && cs.Type == "cost-state" {
			last = cs
		}
	}
	if last.Type == "" {
		t.Fatalf("%s has no cost-state row", path)
	}
	return last
}

// The price table gives Claude Code's own dollar figure for the tokens of
// its own cost-state rows, in both sessions of the fork-and-compaction
// fixture.
func TestCostMatchesFixtureCostState(t *testing.T) {
	for file, want := range map[string]float64{
		"11111111-1111-4111-8111-111111111111.jsonl": 0.00277701,
		"22222222-2222-4222-8222-222222222222.jsonl": 0.00859823,
	} {
		cs := lastCostState(t, fixtureB1(file))
		if cs.TotalCostUSD != want {
			t.Errorf("%s: cost-state says %v, the README %v", file, cs.TotalCostUSD, want)
		}
		var rows []ModelUsage
		for model, u := range cs.ModelUsage {
			rows = append(rows, ModelUsage{Model: model, Input: u.Input, Output: u.Output, CacheRead: u.Read, CacheWrite5m: u.Write5m, CacheWrite1h: u.Write1h})
		}
		micro, unpriced := Cost(rows)
		if micro != Micros(want) || unpriced != nil {
			t.Errorf("%s: Cost = %d %v, want %d", file, micro, unpriced, Micros(want))
		}
		if usd, _ := USD(rows[0]); math.Abs(usd-want) > 1e-12 {
			t.Errorf("%s: USD = %.10f, want %v", file, usd, want)
		}
	}
}

// A row without a price counts 0 and its model is named once; the priced
// rows still count, those of the same model included.
func TestCostUnpriced(t *testing.T) {
	rows := []ModelUsage{
		{Model: "claude-opus-5-5", Output: 1_000_000},                      // 20
		{Model: "claude-future-9", Input: 5},                               // not in the table
		{Model: "claude-sonnet-5-5", Variant: VariantFast, Input: 5},       // no fast price listed
		{Model: "claude-sonnet-5-5", Input: 1_000_000},                     // 2
		{Model: "claude-future-9", Variant: VariantLong, Input: 5},         // the same unknown model again
		{Model: "claude-opus-5-5", Variant: VariantFast, Input: 1_000_000}, // 8
	}
	micro, unpriced := Cost(rows)
	if micro != 30_000_000 || !slices.Equal(unpriced, []string{"claude-future-9", "claude-sonnet-5-5"}) {
		t.Errorf("Cost = %d %v", micro, unpriced)
	}
	if _, ok := USD(rows[1]); ok {
		t.Error("an unknown model was priced")
	}
	if micro, unpriced := Cost(nil); micro != 0 || unpriced != nil {
		t.Errorf("no rows: %d %v", micro, unpriced)
	}
}

func TestMicros(t *testing.T) {
	for usd, want := range map[float64]Micro{
		0:            0,
		-1:           0,
		0.0000004:    0,
		0.0000006:    1,
		0.00462142:   4621,
		5:            5_000_000,
		1e30:         MaxMicro,
		math.Inf(1):  MaxMicro,
		math.Inf(-1): 0,
	} {
		if got := Micros(usd); got != want {
			t.Errorf("Micros(%v) = %d, want %d", usd, got, want)
		}
	}
	if got := Micros(math.NaN()); got != 0 {
		t.Errorf("Micros(NaN) = %d", got)
	}
}

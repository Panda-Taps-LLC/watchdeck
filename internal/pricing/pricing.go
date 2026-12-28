// Package pricing holds Anthropic's API list prices for Claude models, so a
// session's tokens can be shown as an estimate in dollars (DESIGN section
// 18). The table is a copy of the "Model pricing" and "Fast mode pricing"
// tables of https://platform.claude.com/docs/en/about-claude/pricing as read
// on TableDate. It is an estimate of what the tokens cost at list price on
// the Claude API, never a bill: a subscription, another platform, the Batch
// API, a data residency multiplier and tool charges are not in it.
//
// The package is linked into the hook binary and must stay init-free: the
// table is a switch, not a map.
package pricing

// TableDate is the day the prices were read from the pricing page.
const TableDate = "2026-12-27"

// Variants of a model's usage that the page prices differently; they are
// the counting's (tally.VariantLong, tally.VariantFast).
const (
	variantLong = "long" // a prompt over 100,000 tokens
	variantFast = "fast" // fast mode
)

// Rates are prices in USD per million tokens.
type Rates struct {
	Input        float64
	Output       float64
	CacheWrite5m float64
	CacheWrite1h float64
	CacheRead    float64
}

// Tokens is what one model used.
type Tokens struct {
	Input, Output, CacheRead, CacheWrite5m, CacheWrite1h int64
}

// Cost is the list price of t at r, in USD.
func Cost(r Rates, t Tokens) float64 {
	return (float64(t.Input)*r.Input + float64(t.Output)*r.Output + float64(t.CacheRead)*r.CacheRead +
		float64(t.CacheWrite5m)*r.CacheWrite5m + float64(t.CacheWrite1h)*r.CacheWrite1h) / 1e6
}

// entry is one model's row: base input and output prices, the cache read
// multiplier, and the input and output prices of its other variants (0 when
// the page lists none).
type entry struct {
	in, out, read   float64
	fastIn, fastOut float64
	longIn, longOut float64
}

// Cache writes cost 1.25x (five minutes) and 2x (one hour) the input price
// on every model; a cache read costs read x the input price.
const (
	write5m = 1.25
	write1h = 2
)

// Lookup returns the rates for a model id and usage variant ("" for none),
// and false when the table does not name the model or prices no such
// variant for it: an unknown model is never priced by a guess. A dated id
// (claude-opus-4-5-20251101, claude-opus-4-5@20251101) and the long-context
// suffix (claude-opus-5-5[1m]) resolve to the model's row.
func Lookup(model, variant string) (Rates, bool) {
	e, ok := base(canonical(model))
	if !ok {
		return Rates{}, false
	}
	in, out := e.in, e.out
	switch variant {
	case "":
	case variantLong:
		if e.longIn != 0 {
			in, out = e.longIn, e.longOut
		}
	case variantFast:
		if e.fastIn == 0 {
			return Rates{}, false
		}
		in, out = e.fastIn, e.fastOut
	default:
		return Rates{}, false
	}
	return Rates{Input: in, Output: out, CacheWrite5m: in * write5m, CacheWrite1h: in * write1h, CacheRead: in * e.read}, true
}

// Canonical is the table's own name for a model id Lookup prices, without
// the date or long-context suffix; ok is false for an id it does not price.
// The name is one of the table's, whatever digits the suffix held.
func Canonical(id string) (name string, ok bool) {
	name = canonical(id)
	if _, ok = base(name); !ok {
		return "", false
	}
	return name, true
}

// canonical strips one trailing "[1m]" (the long-context form of an id) and
// one trailing date of this century ("-20YYMMDD" or "@20YYMMDD"). Anything
// else is left as it is, so it matches no row.
func canonical(id string) string {
	const ctx = "[1m]"
	if n := len(id); n > len(ctx) && id[n-len(ctx):] == ctx {
		id = id[:n-len(ctx)]
	}
	if n := len(id); n > 9 && (id[n-9] == '-' || id[n-9] == '@') && id[n-8] == '2' && id[n-7] == '0' && digits(id[n-8:]) {
		id = id[:n-9]
	}
	return id
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func base(id string) (entry, bool) {
	switch id {
	case "claude-fable-5-2", "claude-mythos-5-2":
		return entry{in: 8, out: 40, read: 0.025, fastIn: 16, fastOut: 80}, true
	case "claude-fable-5-1", "claude-mythos-5-1":
		return entry{in: 10, out: 50, read: 0.025}, true
	case "claude-fable-5", "claude-mythos-5":
		return entry{in: 10, out: 50, read: 0.1}, true
	case "claude-opus-5-6", "claude-opus-5-5":
		return entry{in: 4, out: 20, read: 0.05, fastIn: 8, fastOut: 40}, true
	case "claude-opus-5", "claude-opus-4-8":
		return entry{in: 5, out: 25, read: 0.1, fastIn: 10, fastOut: 50}, true
	case "claude-opus-4-7", "claude-opus-4-6", "claude-opus-4-5":
		return entry{in: 5, out: 25, read: 0.1}, true
	case "claude-opus-4-1", "claude-opus-4":
		return entry{in: 15, out: 75, read: 0.1}, true
	case "claude-sonnet-5-6", "claude-sonnet-5-5":
		return entry{in: 2, out: 10, read: 0.05}, true
	case "claude-sonnet-5":
		return entry{in: 2, out: 10, read: 0.1}, true
	case "claude-sonnet-4-6", "claude-sonnet-4-5", "claude-sonnet-4":
		return entry{in: 3, out: 15, read: 0.1}, true
	case "claude-haiku-5-5":
		return entry{in: 0.10, out: 0.50, read: 0.1, longIn: 0.50, longOut: 2.50}, true
	case "claude-haiku-4-5":
		return entry{in: 1, out: 5, read: 0.1}, true
	}
	return entry{}, false
}

// Package tally counts the tokens of Claude Code transcript rows, each API
// message once, and prices them at list price (DESIGN section 18). It is
// the one implementation of that counting: the session index
// (internal/sessionindex) and the spend budget both call it, each from its
// own read loop, so the Sessions page and a budget see the same numbers.
//
// What a caller does with one line of a transcript file:
//
//	if tally.Has(line) {                    // a byte test, before any decoding
//		cur, res := tally.Row(typ, &msg)    // typ and msg from the caller's own decode
//		switch res {
//		case tally.Count:
//			_, _, ok := rows.Add(&last, cur) // last is that file's own
//		case tally.Skip:                    // the totals are a floor
//		}
//	}
//
// and with one line of a model-calls record: Calls.Line, then Add the same
// way. Cost prices the rows.
//
// The rules, all from real captures (DESIGN section 18): every row of one
// message repeats its usage block, so a further row of the message being
// counted adds only what grew; rows of one message are contiguous in a
// file; a count without the cache split is a five-minute write; the variant
// of a message is settled by its first row. One token field is bounded by
// MaxTokens, a model row's sums stop at MaxTotal, and a Tally holds at most
// MaxRows rows.
//
// The package is a leaf (encoding/json, bytes, math, internal/pricing) and
// is linked into the hook binary: it does no init-time work.
package tally

import (
	"bytes"
	"encoding/json"
)

// ModelUsage is the tokens one model used, each API message counted once.
// CacheWrite5m and CacheWrite1h are cache writes by lifetime; a row without
// the split counts as a 5-minute write. The JSON shape is the session
// index's stored shape (sessionindex.ModelUsage is this type).
type ModelUsage struct {
	Model string `json:"model"`
	// Variant is "" or one of the Variant constants: messages that may be
	// priced differently are counted apart.
	Variant      string `json:"variant,omitempty"`
	Input        int64  `json:"input"`
	Output       int64  `json:"output"`
	CacheRead    int64  `json:"cache_read"`
	CacheWrite5m int64  `json:"cache_write_5m"`
	CacheWrite1h int64  `json:"cache_write_1h"`
	Messages     int64  `json:"messages"`
}

// Variants of a model's usage. A message sent in fast mode is VariantFast;
// else one whose prompt (input, cache reads and cache writes together) is
// over LongPromptTokens is VariantLong.
const (
	VariantLong = "long"
	VariantFast = "fast"

	LongPromptTokens = 100_000
)

// MaxTokens bounds one token count of one message (about 10^12), far above
// any real message. MaxTotal is where a model row's sum stops, so no number
// of messages can wrap it. MaxRows bounds the model and variant rows of one
// Tally.
const (
	MaxTokens = 1 << 40
	MaxTotal  = 1 << 60
	MaxRows   = 64
)

// MsgUsage is what has been counted so far for one message id: the largest
// value each field reached over its rows. A reader keeps one per file (the
// message its newest counted row belongs to) and stores it with its resume
// offset, so an append that continues the message is not counted twice.
type MsgUsage struct {
	ID           string `json:"id,omitempty"`
	Model        string `json:"model,omitempty"`
	Variant      string `json:"variant,omitempty"`
	Input        int64  `json:"input,omitempty"`
	Output       int64  `json:"output,omitempty"`
	CacheRead    int64  `json:"cache_read,omitempty"`
	CacheWrite5m int64  `json:"cache_write_5m,omitempty"`
	CacheWrite1h int64  `json:"cache_write_1h,omitempty"`
}

// Message is the part of a transcript row's "message" object the counting
// reads. Each field is kept raw: an id, model or usage block of an
// unexpected shape must cost that block, never the caller's whole row.
type Message struct {
	ID    json.RawMessage `json:"id"`
	Model json.RawMessage `json:"model"`
	Usage json.RawMessage `json:"usage"`
}

// Result says what Row or Calls.Line found in one row.
type Result uint8

const (
	// None: nothing to count and nothing lost.
	None Result = iota
	// Count: the returned MsgUsage is a usage block to pass to Add.
	Count
	// Skip: the row carries tokens that cannot be counted (an unexpected
	// shape, a number out of range, no message id, no model, an aborted
	// call). The totals are then a floor.
	Skip
	// BadLine: the line is not a JSON object (Calls.Line only; Row is given
	// a row its caller decoded). The totals are a floor.
	BadLine
)

var usageKey = []byte(`"usage"`)

// Has reports whether a transcript line can carry a usage block: a byte
// test for the key as Claude Code writes it. A caller decodes for usage
// only the lines that pass, so every caller agrees on a line whose key is
// spelled with an escape (it is not counted by any of them), and a reader
// that wants only the tokens need not decode the large rows in between.
func Has(line []byte) bool {
	return bytes.Contains(line, usageKey)
}

// Row applies the counting rule to one decoded transcript row of type typ.
// Only an "assistant" row counts. A row whose model is "<synthetic>" was
// written by Claude Code itself and counts nothing; one with tokens but no
// model, or with a usage block or message id that cannot be read, is a
// Skip.
func Row(typ string, m *Message) (MsgUsage, Result) {
	if typ != "assistant" || m == nil {
		return MsgUsage{}, None
	}
	model := str(m.Model)
	if model == "<synthetic>" || !hasJSON(m.Usage) {
		return MsgUsage{}, None
	}
	if model == "" {
		return MsgUsage{}, Skip // tokens with no model to count them under
	}
	cur, ok := decode(str(m.ID), model, m.Usage)
	if !ok {
		return MsgUsage{}, Skip
	}
	return cur, Count
}

// usage is a usage block. Every row of one API message repeats it. Each
// field is kept raw and read by tokens, so one odd value refuses the block
// and nothing else.
type usage struct {
	Input         json.RawMessage `json:"input_tokens"`
	Output        json.RawMessage `json:"output_tokens"`
	CacheRead     json.RawMessage `json:"cache_read_input_tokens"`
	CacheCreation json.RawMessage `json:"cache_creation_input_tokens"`
	Speed         json.RawMessage `json:"speed"`
	Split         json.RawMessage `json:"cache_creation"`
}

type split struct {
	M5 json.RawMessage `json:"ephemeral_5m_input_tokens"`
	H1 json.RawMessage `json:"ephemeral_1h_input_tokens"`
}

// hasJSON reports a raw value that is present and not null.
func hasJSON(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && string(raw) != "null"
}

// str is a raw JSON string's value, "" when absent or not a string.
func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// tokens reads one token count: absent or null is 0; anything but a whole
// number in [0, MaxTokens] is refused.
func tokens(raw json.RawMessage) (int64, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return 0, true
	}
	var n int64
	if json.Unmarshal(raw, &n) != nil || n < 0 || n > MaxTokens {
		return 0, false
	}
	return n, true
}

// decode reads a usage block for the message (or model call) id. ok is
// false when the id is empty or the block has a shape that cannot be
// counted.
func decode(id, model string, raw json.RawMessage) (cur MsgUsage, ok bool) {
	if id == "" {
		return cur, false
	}
	var u usage
	if json.Unmarshal(raw, &u) != nil {
		return cur, false
	}
	cur = MsgUsage{ID: id, Model: model}
	var oks [4]bool
	cur.Input, oks[0] = tokens(u.Input)
	cur.Output, oks[1] = tokens(u.Output)
	cur.CacheRead, oks[2] = tokens(u.CacheRead)
	cur.CacheWrite5m, oks[3] = tokens(u.CacheCreation)
	for _, o := range oks {
		if !o {
			return cur, false
		}
	}
	if s := bytes.TrimSpace(u.Split); len(s) > 0 && string(s) != "null" {
		var sp split
		if json.Unmarshal(s, &sp) != nil {
			return cur, false
		}
		m5, ok5 := tokens(sp.M5)
		h1, ok1 := tokens(sp.H1)
		if !ok5 || !ok1 {
			return cur, false
		}
		// a split smaller than the flat count leaves the rest a 5-minute write
		if rest := cur.CacheWrite5m - m5 - h1; rest > 0 {
			m5 += rest
		}
		cur.CacheWrite5m, cur.CacheWrite1h = m5, h1
	}
	if s := bytes.TrimSpace(u.Speed); len(s) > 0 && string(s) != "null" {
		var speed string
		if json.Unmarshal(s, &speed) != nil {
			return cur, false
		}
		if speed == "fast" {
			cur.Variant = VariantFast
		}
	}
	if cur.Variant == "" && cur.Input+cur.CacheRead+cur.CacheWrite5m+cur.CacheWrite1h > LongPromptTokens {
		cur.Variant = VariantLong
	}
	return cur, true
}

// Tally is the tokens counted so far, one row per model and variant in
// first-seen order, at most MaxRows rows.
type Tally []ModelUsage

// Add counts one usage block (from Row or Calls.Line) into t. last is the
// message being counted in the file the block came from; each file has its
// own, and Add updates it. The rows of one API message repeat its usage, so
// a block of the message already in last adds only what grew, field by
// field, and keeps the variant its first row settled; any other block
// starts a new message (newMsg).
//
// delta is what the block added to its row. For one cache lifetime it can
// be negative: cache writes are one quantity read two ways, and a later row
// may move tokens from the five-minute reading to the one-hour one. After
// Add, *last is the message's cumulative usage.
//
// ok is false when the totals are now a floor: t already holds MaxRows rows
// and the block belongs to none of them (nothing is counted, delta is zero
// and last is unchanged), or a sum reached MaxTotal. A nil last counts
// nothing.
func (t *Tally) Add(last *MsgUsage, cur MsgUsage) (delta MsgUsage, newMsg, ok bool) {
	if last == nil {
		return MsgUsage{}, false, true
	}
	prev := MsgUsage{ID: cur.ID, Model: cur.Model}
	newMsg = last.ID != cur.ID || last.Model != cur.Model
	if !newMsg {
		prev = *last
		cur.Variant = prev.Variant // settled by the message's first row
	}
	row := t.row(cur.Model, cur.Variant)
	if row == nil {
		return MsgUsage{}, false, false
	}
	grow := func(c, p int64) (delta, max int64) {
		if c > p {
			return c - p, c
		}
		return 0, p
	}
	d := MsgUsage{ID: cur.ID, Model: cur.Model, Variant: cur.Variant}
	d.Input, cur.Input = grow(cur.Input, prev.Input)
	d.Output, cur.Output = grow(cur.Output, prev.Output)
	d.CacheRead, cur.CacheRead = grow(cur.CacheRead, prev.CacheRead)
	// Cache writes are one quantity read two ways: a row that reports more
	// than the message's rows so far replaces their split, and so does one
	// that reports the same with at least as much in the one-hour lifetime
	// (a count without a split is read as five-minute, so a later row may
	// carry the split an earlier one lacked, and a later row without it
	// does not undo it); any other row changes nothing. The deltas can be
	// negative for one lifetime.
	if cs, ps := cur.CacheWrite5m+cur.CacheWrite1h, prev.CacheWrite5m+prev.CacheWrite1h; cs > ps || (cs == ps && cur.CacheWrite1h >= prev.CacheWrite1h) {
		d.CacheWrite5m, d.CacheWrite1h = cur.CacheWrite5m-prev.CacheWrite5m, cur.CacheWrite1h-prev.CacheWrite1h
	} else {
		cur.CacheWrite5m, cur.CacheWrite1h = prev.CacheWrite5m, prev.CacheWrite1h
	}
	*last = cur
	full := false
	add := func(sum *int64, n int64) {
		if n < 0 {
			*sum = max(*sum+n, 0)
			return
		}
		if *sum > MaxTotal-n {
			*sum, full = MaxTotal, true
			return
		}
		*sum += n
	}
	add(&row.Input, d.Input)
	add(&row.Output, d.Output)
	add(&row.CacheRead, d.CacheRead)
	add(&row.CacheWrite5m, d.CacheWrite5m)
	add(&row.CacheWrite1h, d.CacheWrite1h)
	if newMsg {
		row.Messages++
	}
	return d, newMsg, !full
}

// row is t's row for a model and variant, added when new; nil when t
// already holds MaxRows.
func (t *Tally) row(model, variant string) *ModelUsage {
	for i := range *t {
		if (*t)[i].Model == model && (*t)[i].Variant == variant {
			return &(*t)[i]
		}
	}
	if len(*t) >= MaxRows {
		return nil
	}
	*t = append(*t, ModelUsage{Model: model, Variant: variant})
	return &(*t)[len(*t)-1]
}

package tally

import (
	"encoding/json"
	"testing"
)

const modelTest = "claude-test-1"

func msg(id, model, usage string) *Message {
	m := &Message{Usage: json.RawMessage(usage)}
	if id != "" {
		m.ID = json.RawMessage(id)
	}
	if model != "" {
		m.Model = json.RawMessage(model)
	}
	return m
}

// count runs one assistant row through Row and Add, as a reader does.
func count(t *testing.T, rows *Tally, last *MsgUsage, id, usage string) (delta MsgUsage, newMsg, ok bool) {
	t.Helper()
	cur, res := Row("assistant", msg(`"`+id+`"`, `"`+modelTest+`"`, usage))
	if res != Count {
		t.Fatalf("Row(%s) = %d, want Count", usage, res)
	}
	return rows.Add(last, cur)
}

// The stored shape of the two types is the session index's: a change here
// is a change to meta.json.
func TestTypesKeepTheIndexJSON(t *testing.T) {
	b, _ := json.Marshal(ModelUsage{Model: "m", Variant: VariantLong, Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5, Messages: 6})
	if want := `{"model":"m","variant":"long","input":1,"output":2,"cache_read":3,"cache_write_5m":4,"cache_write_1h":5,"messages":6}`; string(b) != want {
		t.Errorf("ModelUsage: %s", b)
	}
	b, _ = json.Marshal(ModelUsage{Model: "m"})
	if want := `{"model":"m","input":0,"output":0,"cache_read":0,"cache_write_5m":0,"cache_write_1h":0,"messages":0}`; string(b) != want {
		t.Errorf("empty ModelUsage: %s", b)
	}
	b, _ = json.Marshal(MsgUsage{ID: "i", Model: "m", Variant: VariantFast, Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5})
	if want := `{"id":"i","model":"m","variant":"fast","input":1,"output":2,"cache_read":3,"cache_write_5m":4,"cache_write_1h":5}`; string(b) != want {
		t.Errorf("MsgUsage: %s", b)
	}
	if b, _ = json.Marshal(MsgUsage{}); string(b) != `{}` {
		t.Errorf("empty MsgUsage: %s", b)
	}
}

// escapedA is the JSON escape of the letter a, built here so no tool that
// handles this file can turn it back into the letter.
var escapedA = string(rune(92)) + "u0061"

// Has is a byte test for the key as written: a key spelled with an escape
// does not pass, for every caller alike.
func TestHas(t *testing.T) {
	for line, want := range map[string]bool{
		`{"type":"assistant","message":{"usage":{"input_tokens":1}}}`:                true,
		`{"type":"assistant","message":{"usage" : {"input_tokens":1}}}`:              true,
		`{"type":"assistant","message":{"us` + escapedA + `ge":{"input_tokens":1}}}`: false, // encoding/json reads this key as usage
		`{"type":"user","message":{"content":"the word usage"}}`:                     false,
		`{"type":"user","message":{"content":"a quoted \"usage\" word"}}`:            false,
		``: false,
	} {
		if got := Has([]byte(line)); got != want {
			t.Errorf("Has(%s) = %v, want %v", line, got, want)
		}
	}
}

func TestRowRules(t *testing.T) {
	const u = `{"input_tokens":4,"output_tokens":5}`
	cases := []struct {
		name string
		typ  string
		m    *Message
		want Result
	}{
		{"an assistant row", "assistant", msg(`"msg_1"`, `"`+modelTest+`"`, u), Count},
		{"a user row", "user", msg(`"msg_1"`, `"`+modelTest+`"`, u), None},
		{"no message", "assistant", nil, None},
		{"no usage", "assistant", msg(`"msg_1"`, `"`+modelTest+`"`, ``), None},
		{"null usage", "assistant", msg(`"msg_1"`, `"`+modelTest+`"`, `null`), None},
		{"synthetic", "assistant", msg(`"msg_1"`, `"<synthetic>"`, u), None},
		{"tokens without a model", "assistant", msg(`"msg_1"`, ``, u), Skip},
		{"a model of another type", "assistant", msg(`"msg_1"`, `5`, u), Skip},
		{"no id", "assistant", msg(``, `"`+modelTest+`"`, u), Skip},
		{"an empty id", "assistant", msg(`""`, `"`+modelTest+`"`, u), Skip},
		{"an id of another type", "assistant", msg(`5`, `"`+modelTest+`"`, u), Skip},
		{"a string for a count", "assistant", msg(`"msg_1"`, `"`+modelTest+`"`, `{"input_tokens":"7"}`), Skip},
		{"a fraction", "assistant", msg(`"msg_1"`, `"`+modelTest+`"`, `{"input_tokens":1.5}`), Skip},
		{"a negative count", "assistant", msg(`"msg_1"`, `"`+modelTest+`"`, `{"input_tokens":-3}`), Skip},
		{"a count over MaxTokens", "assistant", msg(`"msg_1"`, `"`+modelTest+`"`, `{"input_tokens":1099511627777}`), Skip},
		{"a split of another type", "assistant", msg(`"msg_1"`, `"`+modelTest+`"`, `{"input_tokens":1,"cache_creation":[]}`), Skip},
		{"a speed of another type", "assistant", msg(`"msg_1"`, `"`+modelTest+`"`, `{"input_tokens":1,"speed":{}}`), Skip},
		{"a usage array", "assistant", msg(`"msg_1"`, `"`+modelTest+`"`, `[]`), Skip},
	}
	for _, c := range cases {
		cur, got := Row(c.typ, c.m)
		if got != c.want {
			t.Errorf("%s: result %d, want %d", c.name, got, c.want)
		}
		if got != Count && cur != (MsgUsage{}) {
			t.Errorf("%s: a row that is not counted returned %+v", c.name, cur)
		}
	}
	cur, _ := Row("assistant", msg(`"msg_1"`, `"`+modelTest+`"`, `{"input_tokens":2,"output_tokens":3,"cache_read_input_tokens":4,"cache_creation_input_tokens":11,"cache_creation":{"ephemeral_5m_input_tokens":1,"ephemeral_1h_input_tokens":6}}`))
	// the split names 7 of the 11: the other 4 stay a five-minute write
	if want := (MsgUsage{ID: "msg_1", Model: modelTest, Input: 2, Output: 3, CacheRead: 4, CacheWrite5m: 5, CacheWrite1h: 6}); cur != want {
		t.Errorf("got %+v, want %+v", cur, want)
	}
	if cur, _ := Row("assistant", msg(`"m"`, `"`+modelTest+`"`, `{"input_tokens":1,"speed":"fast","cache_read_input_tokens":200000}`)); cur.Variant != VariantFast {
		t.Errorf("fast mode: %+v", cur)
	}
	if cur, _ := Row("assistant", msg(`"m"`, `"`+modelTest+`"`, `{"input_tokens":10,"cache_read_input_tokens":99990}`)); cur.Variant != "" {
		t.Errorf("exactly LongPromptTokens is not long: %+v", cur)
	}
	if cur, _ := Row("assistant", msg(`"m"`, `"`+modelTest+`"`, `{"input_tokens":10,"cache_read_input_tokens":99990,"cache_creation_input_tokens":1}`)); cur.Variant != VariantLong {
		t.Errorf("one over LongPromptTokens is long: %+v", cur)
	}
}

// A message written as several rows is counted once, by the largest value
// each field reached; Add reports what each row added and leaves the
// message's cumulative usage in last.
func TestAddCountsEachMessageOnce(t *testing.T) {
	var rows Tally
	var last MsgUsage
	d, newMsg, ok := count(t, &rows, &last, "msg_1", `{"input_tokens":2,"output_tokens":10,"cache_read_input_tokens":100}`)
	if !newMsg || !ok || d != (MsgUsage{ID: "msg_1", Model: modelTest, Input: 2, Output: 10, CacheRead: 100}) {
		t.Errorf("first row: delta %+v new %v ok %v", d, newMsg, ok)
	}
	d, newMsg, ok = count(t, &rows, &last, "msg_1", `{"input_tokens":2,"output_tokens":40,"cache_read_input_tokens":100}`)
	if newMsg || !ok || d != (MsgUsage{ID: "msg_1", Model: modelTest, Output: 30}) {
		t.Errorf("a later row of the same message: delta %+v new %v ok %v", d, newMsg, ok)
	}
	// a row that reports less changes nothing
	d, _, _ = count(t, &rows, &last, "msg_1", `{"input_tokens":1,"output_tokens":8}`)
	if d != (MsgUsage{ID: "msg_1", Model: modelTest}) {
		t.Errorf("a smaller row: delta %+v", d)
	}
	if want := (MsgUsage{ID: "msg_1", Model: modelTest, Input: 2, Output: 40, CacheRead: 100}); last != want {
		t.Errorf("last %+v, want %+v", last, want)
	}
	_, newMsg, _ = count(t, &rows, &last, "msg_2", `{"input_tokens":3,"output_tokens":5}`)
	if !newMsg {
		t.Error("a new id is a new message")
	}
	if want := (Tally{{Model: modelTest, Input: 5, Output: 45, CacheRead: 100, Messages: 2}}); len(rows) != 1 || rows[0] != want[0] {
		t.Errorf("rows %+v, want %+v", rows, want)
	}
	// the same id under another model is another message
	cur, _ := Row("assistant", msg(`"msg_2"`, `"claude-test-2"`, `{"output_tokens":1}`))
	if _, newMsg, _ := rows.Add(&last, cur); !newMsg || len(rows) != 2 {
		t.Errorf("another model: new %v rows %+v", newMsg, rows)
	}
	// a nil last counts nothing
	if d, newMsg, ok := rows.Add(nil, cur); d != (MsgUsage{}) || newMsg || !ok || rows[1].Messages != 1 {
		t.Errorf("nil last: %+v %v %v %+v", d, newMsg, ok, rows)
	}
}

// Cache writes are one quantity read two ways. A later row with the real
// split replaces the earlier reading, so one lifetime's delta is negative;
// a later row without the split does not undo it.
func TestAddCachePairRule(t *testing.T) {
	var rows Tally
	var last MsgUsage
	count(t, &rows, &last, "msg_1", `{"cache_creation_input_tokens":500,"cache_creation":{}}`)
	d, _, _ := count(t, &rows, &last, "msg_1", `{"cache_creation_input_tokens":500,"cache_creation":{"ephemeral_1h_input_tokens":500}}`)
	if d.CacheWrite5m != -500 || d.CacheWrite1h != 500 {
		t.Errorf("delta %+v, want -500 and +500", d)
	}
	d, _, _ = count(t, &rows, &last, "msg_1", `{"cache_creation_input_tokens":500}`)
	if d.CacheWrite5m != 0 || d.CacheWrite1h != 0 {
		t.Errorf("a later row without the split: delta %+v", d)
	}
	if rows[0].CacheWrite5m != 0 || rows[0].CacheWrite1h != 500 || last.CacheWrite1h != 500 || last.CacheWrite5m != 0 {
		t.Errorf("rows %+v last %+v", rows, last)
	}
}

// The variant of a message is the one its first row settled.
func TestAddVariantSettledByFirstRow(t *testing.T) {
	var rows Tally
	var last MsgUsage
	count(t, &rows, &last, "msg_1", `{"input_tokens":10,"cache_read_input_tokens":99990}`)
	count(t, &rows, &last, "msg_1", `{"input_tokens":10,"cache_read_input_tokens":99990,"cache_creation_input_tokens":5}`) // now over the threshold
	if len(rows) != 1 || rows[0].Variant != "" || rows[0].CacheWrite5m != 5 || last.Variant != "" {
		t.Errorf("rows %+v last %+v", rows, last)
	}
}

// A Tally holds MaxRows rows; a block for one more counts nothing, says so,
// and leaves last alone. Sums stop at MaxTotal instead of wrapping.
func TestAddBounds(t *testing.T) {
	var rows Tally
	var last MsgUsage
	for i := 0; i < MaxRows; i++ {
		cur := MsgUsage{ID: "m", Model: "claude-test-" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Input: 1}
		if _, _, ok := rows.Add(&last, cur); !ok {
			t.Fatalf("row %d refused", i)
		}
	}
	before := last
	d, newMsg, ok := rows.Add(&last, MsgUsage{ID: "x", Model: "claude-test-one-more", Input: 7})
	if ok || newMsg || d != (MsgUsage{}) || len(rows) != MaxRows || last != before {
		t.Errorf("one row too many: delta %+v new %v ok %v rows %d last %+v", d, newMsg, ok, len(rows), last)
	}
	// a block for a row that exists still counts
	if _, _, ok := rows.Add(&last, MsgUsage{ID: "y", Model: rows[0].Model, Input: 1}); !ok || rows[0].Input != 2 {
		t.Errorf("an existing row: ok %v %+v", ok, rows[0])
	}

	sat := Tally{{Model: modelTest, Input: MaxTotal - 5}}
	last = MsgUsage{}
	_, newMsg, ok = sat.Add(&last, MsgUsage{ID: "m1", Model: modelTest, Input: 100, Output: 7})
	if ok || !newMsg || sat[0].Input != MaxTotal || sat[0].Output != 7 || sat[0].Messages != 1 {
		t.Errorf("saturation: ok %v new %v %+v", ok, newMsg, sat[0])
	}
}

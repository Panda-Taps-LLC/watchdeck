package tally

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func inBounds(u MsgUsage) bool {
	for _, n := range []int64{u.Input, u.Output, u.CacheRead, u.CacheWrite5m, u.CacheWrite1h} {
		if n < 0 || n > MaxTokens {
			return false
		}
	}
	return u.ID != "" && u.Model != ""
}

// FuzzLines feeds arbitrary lines through both readers, as a transcript
// file and as a model-calls record. Whatever the bytes: nothing panics, a
// counted block has an id, a model and counts within bounds, a block that
// is not counted is empty, the pairing state and the rows stay bounded, no
// sum is negative or past MaxTotal, and the pairing state survives being
// stored. It is not in the CI fuzz list; `go test` runs its seeds.
func FuzzLines(f *testing.F) {
	for _, name := range []string{
		"11111111-1111-4111-8111-111111111111.jsonl",
		"22222222-2222-4222-8222-222222222222.jsonl",
		"22222222-2222-4222-8222-222222222222/subagents/model-calls/calls.jsonl.record",
	} {
		b, err := os.ReadFile(fixtureB1(name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Add([]byte(sentRow("a", "", modelTest) + "\n" + linkRow("b", "a") + "\n" + cameRow("c", "b", cameUsage) + "\n"))
	f.Add([]byte(`{"type":"assistant","message":{"id":"m","model":"x","usage":{"input_tokens":1099511627776,"cache_creation":{"ephemeral_1h_input_tokens":1099511627776}}}}`))
	f.Add([]byte("null\n[]\n{\"uuid\":5,\"attachment\":{\"type\":\"model_call\",\"came\":{\"usage\":{}}}}\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		var rows Tally
		var lastMain, lastCalls MsgUsage
		var c Calls
		check := func(cur MsgUsage, res Result, last *MsgUsage) {
			if res != Count {
				if cur != (MsgUsage{}) {
					t.Fatalf("result %d with a block %+v", res, cur)
				}
				return
			}
			if !inBounds(cur) {
				t.Fatalf("a counted block out of bounds: %+v", cur)
			}
			rows.Add(last, cur)
			if !inBounds(*last) && last.ID != "" {
				t.Fatalf("last out of bounds: %+v", *last)
			}
		}
		for _, line := range bytes.Split(data, []byte("\n")) {
			if Has(line) {
				var r struct {
					Type    string   `json:"type"`
					Message *Message `json:"message"`
				}
				if json.Unmarshal(line, &r) == nil {
					cur, res := Row(r.Type, r.Message)
					if res == BadLine {
						t.Fatal("Row returned BadLine")
					}
					check(cur, res, &lastMain)
				}
			}
			cur, res := c.Line(line)
			check(cur, res, &lastCalls)
			if len(c.Open) > MaxOpenCalls {
				t.Fatalf("%d open rows", len(c.Open))
			}
			stored, err := json.Marshal(c)
			var back Calls
			if err != nil || json.Unmarshal(stored, &back) != nil || len(back.Open) != len(c.Open) {
				t.Fatalf("the pairing state does not survive storage: %v %s", err, stored)
			}
		}
		if len(rows) > MaxRows {
			t.Fatalf("%d rows", len(rows))
		}
		for _, r := range rows {
			for _, n := range []int64{r.Input, r.Output, r.CacheRead, r.CacheWrite5m, r.CacheWrite1h, r.Messages} {
				if n < 0 || n > MaxTotal {
					t.Fatalf("a sum out of bounds: %+v", r)
				}
			}
		}
		if micro, _ := Cost(rows); micro < 0 || micro > MaxMicro {
			t.Fatalf("cost %d", micro)
		}
	})
}

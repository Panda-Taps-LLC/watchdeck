package tally

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixtureB1 is the reduced copy of the real fork-and-compaction capture
// (internal/transcript/testdata/b1-fork-compact/README.md).
func fixtureB1(parts ...string) string {
	return filepath.Join(append([]string{"..", "transcript", "testdata", "b1-fork-compact", "projects", "-Users-you-proj"}, parts...)...)
}

func sentRow(uuid, parent, model string) string {
	return fmt.Sprintf(`{"type":"attachment","uuid":%q,"parentUuid":%s,"attachment":{"type":"model_call","source":"compact","sent":{"model":%q,"max_tokens":128000}}}`, uuid, jsonOrNull(parent), model)
}

func linkRow(uuid, parent string) string {
	return fmt.Sprintf(`{"type":"user","uuid":%q,"parentUuid":%s,"message":{"role":"user","content":"x"}}`, uuid, jsonOrNull(parent))
}

// cameRow is a "came" row; came is the body of its came object.
func cameRow(uuid, parent, came string) string {
	return fmt.Sprintf(`{"type":"attachment","uuid":%q,"parentUuid":%s,"attachment":{"type":"model_call","source":"compact","came":{%s}}}`, uuid, jsonOrNull(parent), came)
}

func jsonOrNull(s string) string {
	if s == "" {
		return "null"
	}
	return `"` + s + `"`
}

const cameUsage = `"requestId":"req_1","isAborted":false,"usage":{"input_tokens":5,"output_tokens":6,"cache_read_input_tokens":7,"cache_creation_input_tokens":8,"cache_creation":{"ephemeral_5m_input_tokens":8,"ephemeral_1h_input_tokens":0}}`

// The real record: three rows, and the call's tokens under the model of
// the "sent" row two parent links up.
func TestCallsFixture(t *testing.T) {
	f, err := os.Open(fixtureB1("22222222-2222-4222-8222-222222222222", "subagents", "model-calls", "calls.jsonl.record"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var c Calls
	var rows Tally
	var last MsgUsage
	var results []Result
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		cur, res := c.Line(sc.Bytes())
		results = append(results, res)
		if res == Count {
			if _, newMsg, ok := rows.Add(&last, cur); !newMsg || !ok {
				t.Errorf("Add: new %v ok %v", newMsg, ok)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(results) != 3 || results[0] != None || results[1] != None || results[2] != Count {
		t.Fatalf("results %v, want None None Count", results)
	}
	want := ModelUsage{Model: "claude-haiku-5-5", Input: 5002, Output: 1519, CacheRead: 25606, CacheWrite5m: 294, Messages: 1}
	if len(rows) != 1 || rows[0] != want {
		t.Errorf("rows %+v, want %+v", rows, want)
	}
	if last.ID != "req_b1_07" {
		t.Errorf("the call is counted under its request id, got %q", last.ID)
	}
}

// The "came" row may be read in a later pass than its "sent" row: the state
// between the two is plain data and survives being stored.
func TestCallsPairingSurvivesStorage(t *testing.T) {
	var c Calls
	for _, l := range []string{sentRow("a", "", modelTest), linkRow("b", "a")} {
		if _, res := c.Line([]byte(l)); res != None {
			t.Fatalf("%s: result %d", l, res)
		}
	}
	stored, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var later Calls
	if err := json.Unmarshal(stored, &later); err != nil {
		t.Fatal(err)
	}
	cur, res := later.Line([]byte(cameRow("c", "b", cameUsage)))
	if want := (MsgUsage{ID: "req_1", Model: modelTest, Input: 5, Output: 6, CacheRead: 7, CacheWrite5m: 8}); res != Count || cur != want {
		t.Errorf("result %d, got %+v, want %+v", res, cur, want)
	}
	if b, _ := json.Marshal(Calls{}); string(b) != `{}` {
		t.Errorf("an empty state stores as %s", b)
	}
}

// What makes a "came" row a floor instead of a count, and what is no call
// at all.
func TestCallsSkips(t *testing.T) {
	pre := []string{sentRow("a", "", modelTest), linkRow("b", "a")}
	cases := []struct {
		name string
		line string
		want Result
	}{
		{"counted", cameRow("c", "b", cameUsage), Count},
		{"no usage", cameRow("c", "b", `"requestId":"req_1","isAborted":false`), Skip},
		{"null usage", cameRow("c", "b", `"requestId":"req_1","usage":null`), Skip},
		{"aborted", cameRow("c", "b", strings.Replace(cameUsage, `"isAborted":false`, `"isAborted":true`, 1)), Skip},
		{"aborted of another type", cameRow("c", "b", strings.Replace(cameUsage, `"isAborted":false`, `"isAborted":"no"`, 1)), Skip},
		{"isAborted absent", cameRow("c", "b", strings.Replace(cameUsage, `"isAborted":false,`, ``, 1)), Count},
		{"no request id", cameRow("c", "b", strings.Replace(cameUsage, `"requestId":"req_1",`, ``, 1)), Skip},
		{"a usage block that cannot be read", cameRow("c", "b", `"requestId":"req_1","usage":{"input_tokens":"5"}`), Skip},
		{"a parent that was never read", cameRow("c", "zz", cameUsage), Skip},
		{"no parent", cameRow("c", "", cameUsage), Skip},
		{"came of another type", `{"type":"attachment","uuid":"c","parentUuid":"b","attachment":{"type":"model_call","came":"x"}}`, Skip},
		{"another attachment type", `{"type":"attachment","uuid":"c","parentUuid":"b","attachment":{"type":"hook_success","came":{` + cameUsage + `}}}`, None},
		{"an attachment of another type", `{"type":"attachment","uuid":"c","parentUuid":"b","attachment":"x"}`, None},
		{"a row without an attachment", linkRow("c", "b"), None},
		{"not JSON", `{"type":"attachment",`, BadLine},
		{"not an object", `[1,2]`, BadLine},
	}
	for _, tc := range cases {
		var c Calls
		for _, l := range pre {
			c.Line([]byte(l))
		}
		cur, res := c.Line([]byte(tc.line))
		if res != tc.want {
			t.Errorf("%s: result %d, want %d", tc.name, res, tc.want)
		}
		if res != Count && cur != (MsgUsage{}) {
			t.Errorf("%s: a row that is not counted returned %+v", tc.name, cur)
		}
	}
	// a "sent" row without a model leads nowhere
	var c Calls
	c.Line([]byte(`{"type":"attachment","uuid":"a","attachment":{"type":"model_call","sent":{"max_tokens":1}}}`))
	c.Line([]byte(linkRow("b", "a")))
	if _, res := c.Line([]byte(cameRow("c", "b", cameUsage))); res != Skip {
		t.Errorf("no model on the sent row: result %d, want Skip", res)
	}
	// a row that carries both halves needs no chain
	c = Calls{}
	both := `{"type":"attachment","uuid":"a","attachment":{"type":"model_call","sent":{"model":"` + modelTest + `"},"came":{` + cameUsage + `}}}`
	if cur, res := c.Line([]byte(both)); res != Count || cur.Model != modelTest {
		t.Errorf("both halves in one row: result %d %+v", res, cur)
	}
}

// Two calls in one record: each "came" row finds its own "sent" row, the
// nearest one up its own chain.
func TestCallsTwoCallsTwoModels(t *testing.T) {
	var c Calls
	var rows Tally
	var last MsgUsage
	lines := []string{
		sentRow("a1", "", "claude-test-1"), linkRow("b1", "a1"),
		sentRow("a2", "", "claude-test-2"), linkRow("b2", "a2"),
		cameRow("c2", "b2", strings.Replace(cameUsage, "req_1", "req_2", 1)),
		cameRow("c1", "b1", cameUsage),
		cameRow("c1x", "b1", cameUsage), // the same request again: nothing grew
	}
	for _, l := range lines {
		if cur, res := c.Line([]byte(l)); res == Count {
			rows.Add(&last, cur)
		}
	}
	if len(rows) != 2 || rows[0].Model != "claude-test-2" || rows[1].Model != "claude-test-1" || rows[0].Messages != 1 || rows[1].Messages != 1 || rows[1].Input != 5 {
		t.Errorf("rows %+v", rows)
	}
}

// The known limit of one count per request id: a request is counted once
// while its "came" rows follow each other, and again, in full, when it
// comes back after another request's row. One count per id would give
// input 10 and two calls here. The total is too high, never too low, and
// nothing marks it.
func TestCallsRequestRepeatedAfterAnother(t *testing.T) {
	var c Calls
	var rows Tally
	var last MsgUsage
	lines := []string{
		sentRow("a1", "", modelTest), linkRow("b1", "a1"),
		sentRow("a2", "", modelTest), linkRow("b2", "a2"),
		cameRow("c1", "b1", cameUsage),
		cameRow("c1x", "b1", cameUsage), // straight after its first row: not counted again
		cameRow("c2", "b2", strings.Replace(cameUsage, "req_1", "req_2", 1)),
		cameRow("c1y", "b1", cameUsage), // after another request: counted again
	}
	for _, l := range lines {
		cur, res := c.Line([]byte(l))
		if res == Skip || res == BadLine {
			t.Fatalf("%s: result %d", l, res)
		}
		if res == Count {
			rows.Add(&last, cur)
		}
	}
	want := ModelUsage{Model: modelTest, Input: 15, Output: 18, CacheRead: 21, CacheWrite5m: 24, Messages: 3}
	if len(rows) != 1 || rows[0] != want {
		t.Errorf("rows %+v, want %+v", rows, want)
	}
}

// The state is bounded: the oldest rows are forgotten, a chain is followed
// for MaxCallChain links, and a loop ends.
func TestCallsBounds(t *testing.T) {
	var c Calls
	c.Line([]byte(sentRow("a", "", modelTest)))
	c.Line([]byte(linkRow("b", "a")))
	for i := 0; i < MaxOpenCalls; i++ {
		c.Line([]byte(linkRow(fmt.Sprintf("filler-%d", i), "")))
	}
	if len(c.Open) != MaxOpenCalls {
		t.Fatalf("open rows %d, want %d", len(c.Open), MaxOpenCalls)
	}
	if _, res := c.Line([]byte(cameRow("c", "b", cameUsage))); res != Skip {
		t.Errorf("a sent row pushed out of the state: result %d, want Skip", res)
	}

	chain := func(links int) Result {
		var c Calls
		c.Line([]byte(sentRow("s", "", modelTest)))
		parent := "s"
		for i := 0; i < links; i++ {
			id := fmt.Sprintf("l%d", i)
			c.Line([]byte(linkRow(id, parent)))
			parent = id
		}
		_, res := c.Line([]byte(cameRow("c", parent, cameUsage)))
		return res
	}
	if res := chain(MaxCallChain - 1); res != Count {
		t.Errorf("a chain of %d links: result %d, want Count", MaxCallChain, res)
	}
	if res := chain(MaxCallChain); res != Skip {
		t.Errorf("a chain one link too long: result %d, want Skip", res)
	}

	var loop Calls
	loop.Line([]byte(linkRow("x", "y")))
	loop.Line([]byte(linkRow("y", "x")))
	if _, res := loop.Line([]byte(cameRow("c", "x", cameUsage))); res != Skip {
		t.Errorf("a loop: result %d, want Skip", res)
	}

	// an oversized uuid or model is not kept
	var big Calls
	big.Line([]byte(sentRow(strings.Repeat("u", maxCallID+1), "", modelTest)))
	big.Line([]byte(sentRow("m", "", strings.Repeat("m", maxCallModel+1))))
	if len(big.Open) != 1 || big.Open[0].Model != "" {
		t.Errorf("oversized values kept: %+v", big.Open)
	}
}

// Clone shares no memory: lines read into the copy leave the original as it
// was, also when the copy is at its bound and shifts its rows.
func TestCallsCloneIsIndependent(t *testing.T) {
	var c Calls
	for i := 0; i < MaxOpenCalls; i++ {
		c.Line([]byte(linkRow(fmt.Sprintf("r%d", i), "")))
	}
	first := c.Open[0]
	cp := c.Clone()
	cp.Line([]byte(linkRow("new", "")))
	if c.Open[0] != first || len(c.Open) != MaxOpenCalls || cp.Open[len(cp.Open)-1].UUID != "new" || cp.Open[0] == first {
		t.Errorf("original first row %+v (was %+v), copy last %+v", c.Open[0], first, cp.Open[len(cp.Open)-1])
	}
}

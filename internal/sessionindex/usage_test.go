package sessionindex

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// usageRow is one assistant row of message id carrying a usage block. c5 and
// c1 are the 5-minute and 1-hour cache writes; split false leaves the
// cache_creation object out, as older rows do.
func usageRow(i int, model, id string, in, out, read, c5, c1 int64, split bool) string {
	u := map[string]any{"input_tokens": in, "output_tokens": out, "cache_read_input_tokens": read, "cache_creation_input_tokens": c5 + c1}
	if split {
		u["cache_creation"] = map[string]any{"ephemeral_5m_input_tokens": c5, "ephemeral_1h_input_tokens": c1}
	}
	return jsonLine(map[string]any{
		"type": "assistant", "timestamp": ts(i),
		"message": map[string]any{"id": id, "role": "assistant", "model": model, "usage": u, "content": []any{
			map[string]any{"type": "text", "text": "reply " + id},
		}},
	})
}

func usageOf(t *testing.T, en Entry, model string) ModelUsage {
	t.Helper()
	for _, u := range en.Usage {
		if u.Model == model {
			return u
		}
	}
	t.Fatalf("no usage for %s in %+v", model, en.Usage)
	return ModelUsage{}
}

// A message written as several rows is counted once, by the largest value
// each field reached; a second message and a second model are added.
func TestUsageCountsEachMessageOnce(t *testing.T) {
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1),
		userPrompt(0, "/p", "hello")+
			usageRow(1, modelTest, "msg_1", 2, 10, 100, 0, 50, true)+
			usageRow(2, modelTest, "msg_1", 2, 40, 100, 0, 50, true)+ // a later row of the same message, more output
			usageRow(3, modelTest, "msg_1", 2, 40, 100, 0, 50, true)+
			usageRow(4, modelTest, "msg_2", 3, 5, 150, 7, 0, false)+ // no split: all of it is a 5-minute write
			usageRow(5, "claude-test-2", "msg_3", 1, 1, 0, 0, 0, true)+
			usageRow(6, "<synthetic>", "msg_s", 9, 9, 9, 9, 9, true))
	ix, _ := e.update(t)
	en, _ := ix.Get(sid(1))
	if len(en.Usage) != 2 {
		t.Fatalf("usage: %+v", en.Usage)
	}
	want := ModelUsage{Model: modelTest, Input: 5, Output: 45, CacheRead: 250, CacheWrite5m: 7, CacheWrite1h: 50, Messages: 2}
	if got := usageOf(t, en, modelTest); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got := usageOf(t, en, "claude-test-2"); got != (ModelUsage{Model: "claude-test-2", Input: 1, Output: 1, Messages: 1}) {
		t.Errorf("second model: %+v", got)
	}
	if en.UsagePartial {
		t.Error("a fully read session is not partial")
	}
}

// An append that continues the last message of the earlier pass does not
// count it a second time, and one that starts a new message adds it.
func TestUsageAcrossAppend(t *testing.T) {
	e := newEnv(t)
	p := writeSession(t, e.projects, "-p", sid(1),
		userPrompt(0, "/p", "hello")+usageRow(1, modelTest, "msg_1", 2, 10, 100, 0, 50, true))
	e.update(t)
	appendFile(t, p, usageRow(2, modelTest, "msg_1", 2, 30, 100, 0, 50, true)+usageRow(3, modelTest, "msg_2", 1, 1, 1, 1, 1, true))
	bumpMtime(t, p, time.Second)
	ix, st := e.update(t)
	if st.Appended != 1 {
		t.Fatalf("stats: %+v", st)
	}
	en, _ := ix.Get(sid(1))
	want := ModelUsage{Model: modelTest, Input: 3, Output: 31, CacheRead: 101, CacheWrite5m: 1, CacheWrite1h: 51, Messages: 2}
	if got := usageOf(t, en, modelTest); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	// a fresh rebuild agrees with the incremental result
	ix2 := e.open(t)
	if _, err := ix2.Rebuild(); err != nil {
		t.Fatal(err)
	}
	en2, _ := ix2.Get(sid(1))
	if got := usageOf(t, en2, modelTest); got != want {
		t.Errorf("rebuild: got %+v, want %+v", got, want)
	}
}

// A subagent's tokens come from its own file, once, also when the file grows.
func TestUsageSubagentFiles(t *testing.T) {
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+usageRow(1, modelTest, "msg_1", 1, 1, 0, 0, 0, true))
	sub := filepath.Join(e.projects, "-p", sid(1), "subagents")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	sp := filepath.Join(sub, "agent-a1.jsonl")
	if err := os.WriteFile(sp, []byte(usageRow(2, modelTest, "msg_a", 10, 20, 0, 0, 0, true)), 0o600); err != nil {
		t.Fatal(err)
	}
	e.update(t)
	appendFile(t, sp, usageRow(3, modelTest, "msg_a", 10, 25, 0, 0, 0, true)+usageRow(4, modelTest, "msg_b", 1, 1, 0, 0, 0, true))
	bumpMtime(t, sp, time.Second)
	ix, _ := e.update(t)
	en, _ := ix.Get(sid(1))
	want := ModelUsage{Model: modelTest, Input: 12, Output: 27, Messages: 3}
	if got := usageOf(t, en, modelTest); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// Fixture A is a real capture: five messages over the main file and one
// subagent file, nine assistant rows. Counting every row would give 2879
// output tokens; the numbers here were summed independently per message id.
func TestUsageFixtureA(t *testing.T) {
	e := newEnv(t)
	src, err := filepath.Abs(filepath.Join("..", "transcript", "testdata", "e2e-canary", "projects"))
	if err != nil {
		t.Fatal(err)
	}
	copyTree(t, src, e.projects)
	ix, _ := e.update(t)
	en, _ := ix.Get(sessionA)
	u := usageOf(t, en, "claude-opus-5-5")
	if u != (ModelUsage{Model: "claude-opus-5-5", Input: 10, Output: 1149, CacheRead: 105447, CacheWrite5m: 29239, CacheWrite1h: 30884, Messages: 5}) {
		t.Errorf("fixture A usage: %+v", u)
	}
}

// A session read as head plus tail does not cover every message.
func TestUsagePartialOnTailRead(t *testing.T) {
	e := newEnv(t)
	body := userPrompt(0, "/p", "hello")
	for i := 0; i < 40; i++ {
		body += usageRow(i+1, modelTest, "msg_"+string(rune('a'+i%26))+string(rune('a'+i/26)), 1, 1, 0, 0, 0, true)
	}
	writeSession(t, e.projects, "-p", sid(1), body)
	ix, _ := e.update(t, func(o *Options) { o.MaxRead = 2048; o.HeadCap = 512 })
	en, _ := ix.Get(sid(1))
	if !en.TailRead || !en.UsagePartial {
		t.Fatalf("tail_read %v usage_partial %v", en.TailRead, en.UsagePartial)
	}
	if u := usageOf(t, en, modelTest); u.Messages == 0 || u.Messages >= 40 {
		t.Errorf("messages %d, want some but not all", u.Messages)
	}
}

// An index written before usage was counted (version 4) is rebuilt once.
func TestMetaVersionFiveRebuilds(t *testing.T) {
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+usageRow(1, modelTest, "msg_1", 1, 2, 3, 4, 5, true))
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	v4 := `{"version":4,"sessions":{"` + sid(1) + `":{"id":"` + sid(1) + `","harness":"claude-code","project_dir":"-p","path":"x"}}}`
	if err := os.WriteFile(filepath.Join(e.dir, "meta.json"), []byte(v4), 0o600); err != nil {
		t.Fatal(err)
	}
	ix := e.open(t)
	if n := len(ix.Entries()); n != 0 {
		t.Fatalf("a version-4 index loaded %d entries", n)
	}
	if st, err := ix.Update(); err != nil || st.Rebuilt != 1 {
		t.Fatalf("update: %v %+v", err, st)
	}
	en, _ := ix.Get(sid(1))
	if got := usageOf(t, en, modelTest); got != (ModelUsage{Model: modelTest, Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5, Messages: 1}) {
		t.Errorf("usage after the rebuild: %+v", got)
	}
}

// A message whose prompt is over LongPromptTokens, and one sent in fast
// mode, are kept apart from the model's other messages: both can be priced
// differently.
func TestUsageVariants(t *testing.T) {
	fast := func(i int, id string) string {
		return jsonLine(map[string]any{
			"type": "assistant", "timestamp": ts(i),
			"message": map[string]any{"id": id, "role": "assistant", "model": modelTest, "content": []any{map[string]any{"type": "text", "text": "x"}},
				"usage": map[string]any{"input_tokens": 200000, "output_tokens": 4, "speed": "fast"}},
		})
	}
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1),
		userPrompt(0, "/p", "hello")+
			usageRow(1, modelTest, "msg_1", 10, 1, 99990, 0, 0, true)+ // exactly the threshold: not long
			usageRow(2, modelTest, "msg_2", 10, 2, 99990, 1, 0, true)+ // one over
			usageRow(3, modelTest, "msg_2", 10, 3, 99990, 1, 0, true)+
			fast(4, "msg_3"))
	ix, _ := e.update(t)
	en, _ := ix.Get(sid(1))
	want := []ModelUsage{
		{Model: modelTest, Input: 10, Output: 1, CacheRead: 99990, Messages: 1},
		{Model: modelTest, Variant: VariantLong, Input: 10, Output: 3, CacheRead: 99990, CacheWrite5m: 1, Messages: 1},
		{Model: modelTest, Variant: VariantFast, Input: 200000, Output: 4, Messages: 1},
	}
	if len(en.Usage) != len(want) {
		t.Fatalf("usage: %+v", en.Usage)
	}
	for i := range want {
		if en.Usage[i] != want[i] {
			t.Errorf("row %d: got %+v, want %+v", i, en.Usage[i], want[i])
		}
	}
}

// rawAssistant is an assistant row whose message fields are given as raw JSON.
func rawAssistant(i int, id, usage string) string {
	return `{"type":"assistant","timestamp":"` + ts(i) + `","message":{"id":` + id + `,"role":"assistant","model":"` + modelTest + `","usage":` + usage + `,"content":[{"type":"text","text":"needleword"}]}}` + "\n"
}

// A usage block or message id of an unexpected shape never costs the row:
// its text is still indexed and its model recorded. It counts no tokens and
// marks the totals a floor. Out-of-range numbers are refused the same way,
// so no sum can overflow or go negative.
func TestUsageOddShapesKeepTheRow(t *testing.T) {
	odd := []string{
		`{"input_tokens":"7"}`, `{"input_tokens":1.5}`, `{"input_tokens":99999999999999999999}`,
		`{"input_tokens":-3,"output_tokens":5}`, `{"input_tokens":6000000000000000000}`,
		`{"input_tokens":1,"speed":{}}`, `{"input_tokens":1,"cache_creation":[]}`, `[]`, `"x"`,
	}
	for _, u := range odd {
		e := newEnv(t)
		writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+rawAssistant(1, `"msg_1"`, u)+usageRow(2, modelTest, "msg_2", 1, 2, 0, 0, 0, true))
		ix, _ := e.update(t)
		en, _ := ix.Get(sid(1))
		if en.SkippedLines != 0 || !contains(en.Models, modelTest) || countOccur(readText(t, e, sid(1)), "needleword") != 1 {
			t.Errorf("%s: the row was dropped: skipped %d models %v", u, en.SkippedLines, en.Models)
		}
		if got := usageOf(t, en, modelTest); got != (ModelUsage{Model: modelTest, Input: 1, Output: 2, Messages: 1}) || !en.UsagePartial || en.UsageSkipped != 1 {
			t.Errorf("%s: usage %+v partial %v skipped %d", u, got, en.UsagePartial, en.UsageSkipped)
		}
	}
	// a usage block without a usable message id cannot be counted once
	for _, id := range []string{`5`, `""`, `null`} {
		e := newEnv(t)
		writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+rawAssistant(1, id, `{"input_tokens":4}`))
		ix, _ := e.update(t)
		en, _ := ix.Get(sid(1))
		if len(en.Usage) != 0 || !en.UsagePartial || en.SkippedLines != 0 || !contains(en.Models, modelTest) {
			t.Errorf("id %s: usage %+v partial %v skipped lines %d", id, en.Usage, en.UsagePartial, en.SkippedLines)
		}
	}
}

// A transcript cannot grow the entry without bound by naming many models.
func TestUsageModelRowsCapped(t *testing.T) {
	e := newEnv(t)
	body := userPrompt(0, "/p", "hello")
	for i := 0; i < maxUsageRows+10; i++ {
		body += usageRow(i+1, "claude-test-"+string(rune('a'+i%26))+string(rune('a'+i/26)), "msg_"+string(rune('a'+i%26))+string(rune('a'+i/26)), 1, 1, 0, 0, 0, true)
	}
	writeSession(t, e.projects, "-p", sid(1), body)
	ix, _ := e.update(t)
	en, _ := ix.Get(sid(1))
	if len(en.Usage) != maxUsageRows || !en.UsagePartial {
		t.Errorf("rows %d partial %v", len(en.Usage), en.UsagePartial)
	}
}

// A model of an unexpected type keeps the row; a usage block without a
// model, or one whose cache split is smaller than its flat count, is not
// silently lost.
func TestUsageModelAndSplitEdges(t *testing.T) {
	row := func(model, usage string) string {
		return `{"type":"assistant","timestamp":"` + ts(1) + `","message":{"id":"msg_1","role":"assistant","model":` + model + `,"usage":` + usage + `,"content":[{"type":"text","text":"needleword"}]}}` + "\n"
	}
	for _, model := range []string{`5`, `null`, `{}`} {
		e := newEnv(t)
		writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+row(model, `{"input_tokens":4}`))
		ix, _ := e.update(t)
		en, _ := ix.Get(sid(1))
		if en.SkippedLines != 0 || countOccur(readText(t, e, sid(1)), "needleword") != 1 || len(en.Usage) != 0 || !en.UsagePartial {
			t.Errorf("model %s: skipped lines %d usage %+v partial %v", model, en.SkippedLines, en.Usage, en.UsagePartial)
		}
	}
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+
		row(`"`+modelTest+`"`, `{"cache_creation_input_tokens":500,"cache_creation":{}}`))
	ix, _ := e.update(t)
	en, _ := ix.Get(sid(1))
	if got := usageOf(t, en, modelTest); got.CacheWrite5m != 500 || got.CacheWrite1h != 0 {
		t.Errorf("an empty split lost the flat count: %+v", got)
	}
}

// Sums stop at maxTotal instead of wrapping.
func TestUsageSumsSaturate(t *testing.T) {
	b := &builder{e: &Entry{Usage: []ModelUsage{{Model: modelTest, Input: maxTotal - 5}}}, last: &MsgUsage{}}
	b.usage(&rowMessage{ID: []byte(`"m1"`), Model: []byte(`"` + modelTest + `"`), Usage: []byte(`{"input_tokens":100,"output_tokens":7}`)})
	u := b.e.Usage[0]
	if u.Input != maxTotal || u.Output != 7 || b.e.UsageSkipped != 1 {
		t.Errorf("got %+v skipped %d", u, b.e.UsageSkipped)
	}
}

// A later row of a message that carries the real cache split replaces the
// earlier row's reading of the flat count instead of adding to it.
func TestUsageSplitArrivingLater(t *testing.T) {
	row := func(i int, usage string) string {
		return `{"type":"assistant","timestamp":"` + ts(i) + `","message":{"id":"msg_1","role":"assistant","model":"` + modelTest + `","usage":` + usage + `,"content":[{"type":"text","text":"x"}]}}` + "\n"
	}
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+
		row(1, `{"cache_creation_input_tokens":500,"cache_creation":{}}`)+
		row(2, `{"cache_creation_input_tokens":500,"cache_creation":{"ephemeral_1h_input_tokens":500}}`))
	ix, _ := e.update(t)
	en, _ := ix.Get(sid(1))
	if got := usageOf(t, en, modelTest); got.CacheWrite5m != 0 || got.CacheWrite1h != 500 || got.Messages != 1 {
		t.Errorf("got %+v, want 500 one-hour and nothing else", got)
	}
	// the other order: a later row without the split does not undo it
	writeSession(t, e.projects, "-p", sid(2), userPrompt(0, "/p", "hello")+
		row(1, `{"cache_creation_input_tokens":500,"cache_creation":{"ephemeral_1h_input_tokens":500}}`)+
		row(2, `{"cache_creation_input_tokens":500}`))
	ix, _ = e.update(t)
	en, _ = ix.Get(sid(2))
	if got := usageOf(t, en, modelTest); got.CacheWrite5m != 0 || got.CacheWrite1h != 500 || got.Messages != 1 {
		t.Errorf("split first: got %+v, want 500 one-hour and nothing else", got)
	}
}

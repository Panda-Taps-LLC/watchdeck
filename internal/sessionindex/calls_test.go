package sessionindex

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/ostest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// The two sessions of fixture b1-fork-compact (a real fork and a manual
// compaction, ../transcript/testdata/b1-fork-compact/README.md).
const (
	sessionB1Parent = "11111111-1111-4111-8111-111111111111"
	sessionB1Fork   = "22222222-2222-4222-8222-222222222222"
)

func copyFixtureB1(t *testing.T, e env) {
	t.Helper()
	src, err := filepath.Abs(filepath.Join("..", "transcript", "testdata", "b1-fork-compact", "projects"))
	if err != nil {
		t.Fatal(err)
	}
	copyTree(t, src, e.projects)
}

// lastCostState is the usage of the last cost-state row of a transcript,
// Claude Code's own cumulative figure for the session, and its dollars.
func lastCostState(t *testing.T, path string) (ModelUsage, float64) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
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
	var last costState
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var cs costState
		if json.Unmarshal(sc.Bytes(), &cs) == nil && cs.Type == "cost-state" {
			last = cs
		}
	}
	if len(last.ModelUsage) != 1 {
		t.Fatalf("%s: last cost-state row has %d models", path, len(last.ModelUsage))
	}
	for model, u := range last.ModelUsage {
		return ModelUsage{Model: model, Input: u.Input, Output: u.Output, CacheRead: u.Read, CacheWrite5m: u.Write5m, CacheWrite1h: u.Write1h}, last.TotalCostUSD
	}
	return ModelUsage{}, 0
}

// The index's tokens for a session equal Claude Code's own figure in the
// session's last cost-state row, field by field: for the parent, and for
// the fork, whose figure includes the rows copied from the parent and the
// compaction's own model call, which is in no assistant row.
func TestIndexForkEqualsCostState(t *testing.T) {
	e := newEnv(t)
	copyFixtureB1(t, e)
	ix, st := e.update(t)
	if st.Sessions != 2 || st.Errors != 0 {
		t.Fatalf("stats: %+v", st)
	}
	want := map[string]ModelUsage{
		sessionB1Parent: {Model: "claude-haiku-5-5", Input: 4, Output: 144, CacheRead: 32961, CacheWrite1h: 11875, Messages: 2},
		sessionB1Fork:   {Model: "claude-haiku-5-5", Input: 5014, Output: 2033, CacheRead: 146518, CacheWrite5m: 294, CacheWrite1h: 27892, Messages: 7},
	}
	for id, w := range want {
		en, ok := ix.Get(id)
		if !ok || len(en.Usage) != 1 || en.Usage[0] != w {
			t.Errorf("%s: usage %+v, want %+v", id, en.Usage, w)
			continue
		}
		if en.UsagePartial || en.UsageSkipped != 0 || en.SkippedLines != 0 {
			t.Errorf("%s: partial %v skipped %d lines %d", id, en.UsagePartial, en.UsageSkipped, en.SkippedLines)
		}
		cs, usd := lastCostState(t, filepath.Join(e.projects, "-Users-you-proj", id+".jsonl"))
		got := en.Usage[0]
		got.Messages = 0 // cost-state has no message count
		if got != cs {
			t.Errorf("%s: index %+v, cost-state %+v", id, got, cs)
		}
		if micro, unpriced := tally.Cost(en.Usage); micro != tally.Micros(usd) || unpriced != nil {
			t.Errorf("%s: cost %d %v, cost-state %v USD", id, micro, unpriced, usd)
		}
	}
	fork, _ := ix.Get(sessionB1Fork)
	if fork.Calls == nil || fork.Calls.Name != transcript.ModelCallsFile || fork.Calls.Offset != fork.Calls.Size || fork.Calls.Last.ID != "req_b1_07" {
		t.Errorf("fork calls state: %+v", fork.Calls)
	}
	if fork.Subagents != 0 {
		t.Errorf("the model-calls record counted as a subagent: %d", fork.Subagents)
	}
	if parent, _ := ix.Get(sessionB1Parent); parent.Calls != nil {
		t.Errorf("parent calls state: %+v", parent.Calls)
	}
}

func callSent(i int, uuid, model string) string {
	return jsonLine(map[string]any{"type": "attachment", "timestamp": ts(i), "uuid": uuid, "parentUuid": nil,
		"attachment": map[string]any{"type": "model_call", "source": "compact", "sent": map[string]any{"model": model}}})
}

func callLink(i int, uuid, parent string) string {
	return jsonLine(map[string]any{"type": "user", "timestamp": ts(i), "uuid": uuid, "parentUuid": parent,
		"message": map[string]any{"role": "user", "content": "compactionpromptword"}})
}

func callCame(i int, uuid, parent, req string, in, out int64) string {
	return jsonLine(map[string]any{"type": "attachment", "timestamp": ts(i), "uuid": uuid, "parentUuid": parent,
		"attachment": map[string]any{"type": "model_call", "source": "compact", "came": map[string]any{
			"requestId": req, "isAborted": false, "usage": map[string]any{"input_tokens": in, "output_tokens": out}}}})
}

func writeCalls(t *testing.T, e env, projDir, id, content string) string {
	t.Helper()
	d := filepath.Join(e.projects, projDir, id, "subagents", transcript.ModelCallsDir)
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(d, transcript.ModelCallsFile)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A session's model-calls record is counted once per request id, under the
// model of the call's "sent" row, also when the record grows between
// updates with the main file unchanged and the "came" row arrives in a
// later pass than its "sent" row. A rebuild from the start agrees.
func TestIndexCountsCompactionCall(t *testing.T) {
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+usageRow(1, modelTest, "msg_1", 1, 2, 0, 0, 0, true))
	// a call that has been sent and has not come back yet
	cp := writeCalls(t, e, "-p", sid(1), callSent(2, "a1", "claude-test-2")+callLink(3, "b1", "a1"))
	ix, _ := e.update(t)
	en, _ := ix.Get(sid(1))
	if len(en.Usage) != 1 || en.UsagePartial || en.Calls == nil || len(en.Calls.Pairing.Open) != 2 {
		t.Fatalf("before the call came back: usage %+v partial %v calls %+v", en.Usage, en.UsagePartial, en.Calls)
	}
	if strings.Contains(readText(t, e, sid(1)), "compactionpromptword") {
		t.Error("the record's rows were written to the search text")
	}

	appendFile(t, cp, callCame(4, "c1", "b1", "req_1", 100, 20))
	bumpMtime(t, cp, time.Second)
	ix, st := e.update(t)
	if st.Appended != 1 || st.Rebuilt != 0 {
		t.Fatalf("a grown record with an unchanged main file: %+v", st)
	}
	en, _ = ix.Get(sid(1))
	wantCall := ModelUsage{Model: "claude-test-2", Input: 100, Output: 20, Messages: 1}
	if got := usageOf(t, en, "claude-test-2"); got != wantCall {
		t.Errorf("after the call came back: %+v, want %+v", got, wantCall)
	}
	if got := usageOf(t, en, modelTest); got != (ModelUsage{Model: modelTest, Input: 1, Output: 2, Messages: 1}) {
		t.Errorf("the session's own message changed: %+v", got)
	}
	if en.UsagePartial || en.Subagents != 0 {
		t.Errorf("partial %v subagents %d", en.UsagePartial, en.Subagents)
	}

	// nothing changed: nothing is read or counted again
	if _, st := e.update(t); st.Unchanged != 1 {
		t.Errorf("no change: %+v", st)
	}
	// a second call, and the first request's row repeated after it grew
	appendFile(t, cp, callCame(5, "c1b", "b1", "req_1", 100, 25)+
		callSent(6, "a2", "claude-test-2")+callLink(7, "b2", "a2")+callCame(8, "c2", "b2", "req_2", 7, 3))
	bumpMtime(t, cp, 2*time.Second)
	ix, _ = e.update(t)
	en, _ = ix.Get(sid(1))
	wantCall = ModelUsage{Model: "claude-test-2", Input: 107, Output: 28, Messages: 2}
	if got := usageOf(t, en, "claude-test-2"); got != wantCall {
		t.Errorf("two calls: %+v, want %+v", got, wantCall)
	}
	ix2 := e.open(t)
	if _, err := ix2.Rebuild(); err != nil {
		t.Fatal(err)
	}
	en2, _ := ix2.Get(sid(1))
	if got := usageOf(t, en2, "claude-test-2"); got != wantCall || en2.UsagePartial {
		t.Errorf("rebuild: %+v partial %v, want %+v", got, en2.UsagePartial, wantCall)
	}

	// the record is gone: the entry is rebuilt without it
	if err := os.Remove(cp); err != nil {
		t.Fatal(err)
	}
	ix, st = e.update(t)
	en, _ = ix.Get(sid(1))
	if st.Rebuilt != 1 || len(en.Usage) != 1 || en.Calls != nil {
		t.Errorf("after the record vanished: %+v usage %+v calls %+v", st, en.Usage, en.Calls)
	}
}

// A call that cannot be counted makes the session's totals a floor: a
// "came" row without usage, an aborted one, one whose "sent" row is not in
// the record, and a line that is not JSON.
func TestIndexCallThatCannotBeCounted(t *testing.T) {
	noUsage := jsonLine(map[string]any{"type": "attachment", "uuid": "c1", "parentUuid": "b1",
		"attachment": map[string]any{"type": "model_call", "came": map[string]any{"requestId": "req_1", "isAborted": false}}})
	aborted := jsonLine(map[string]any{"type": "attachment", "uuid": "c1", "parentUuid": "b1",
		"attachment": map[string]any{"type": "model_call", "came": map[string]any{"requestId": "req_1", "isAborted": true, "usage": map[string]any{"input_tokens": 5}}}})
	for name, c := range map[string]struct {
		record                     string
		skippedUsage, skippedLines int
	}{
		"no usage":    {callSent(2, "a1", modelTest) + callLink(3, "b1", "a1") + noUsage, 1, 0},
		"aborted":     {callSent(2, "a1", modelTest) + callLink(3, "b1", "a1") + aborted, 1, 0},
		"no sent row": {callLink(3, "b1", "a1") + callCame(4, "c1", "b1", "req_1", 5, 5), 1, 0},
		"not JSON":    {callSent(2, "a1", modelTest) + "{not json\n" + callLink(3, "b1", "a1") + callCame(4, "c1", "b1", "req_1", 5, 5), 0, 1},
	} {
		e := newEnv(t)
		writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+usageRow(1, modelTest, "msg_1", 1, 2, 0, 0, 0, true))
		writeCalls(t, e, "-p", sid(1), c.record)
		ix, _ := e.update(t)
		en, _ := ix.Get(sid(1))
		if !en.UsagePartial || en.UsageSkipped != c.skippedUsage || en.SkippedLines != c.skippedLines {
			t.Errorf("%s: partial %v skipped usage %d lines %d", name, en.UsagePartial, en.UsageSkipped, en.SkippedLines)
		}
		wantIn := int64(1)
		if name == "not JSON" {
			wantIn = 6 // the call after the bad line is still counted
		}
		if got := usageOf(t, en, modelTest); got.Input != wantIn {
			t.Errorf("%s: input %d, want %d", name, got.Input, wantIn)
		}
	}
}

// A record that is listed and cannot be read leaves the session in the
// index, marks its totals a floor, and is read on a later update.
func TestIndexUnreadableCallsRecord(t *testing.T) {
	if ostest.NoModes() {
		t.Skip("root reads any file")
	}
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+usageRow(1, modelTest, "msg_1", 1, 2, 0, 0, 0, true))
	cp := writeCalls(t, e, "-p", sid(1), callSent(2, "a1", modelTest)+callLink(3, "b1", "a1")+callCame(4, "c1", "b1", "req_1", 10, 0))
	if err := os.Chmod(cp, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(cp, 0o600) })
	for pass := 0; pass < 3; pass++ { // the entry does not come and go
		ix, st := e.update(t)
		en, ok := ix.Get(sid(1))
		if !ok || st.Errors != 0 || !en.UsagePartial || en.Calls != nil || usageOf(t, en, modelTest).Input != 1 {
			t.Fatalf("pass %d: ok %v stats %+v partial %v calls %+v usage %+v", pass, ok, st, en.UsagePartial, en.Calls, en.Usage)
		}
		// a retry that read nothing is no change to the index: a caller that
		// publishes on Appended must not publish on every refresh
		if want := (Stats{Sessions: 1, Rebuilt: 1}); pass == 0 && st != want {
			t.Errorf("pass 0: stats %+v, want %+v", st, want)
		}
		if want := (Stats{Sessions: 1, Unchanged: 1}); pass > 0 && st != want {
			t.Errorf("pass %d: stats %+v, want %+v", pass, st, want)
		}
	}
	if err := os.Chmod(cp, 0o600); err != nil {
		t.Fatal(err)
	}
	ix, st := e.update(t)
	en, _ := ix.Get(sid(1))
	if en.UsagePartial || usageOf(t, en, modelTest).Input != 11 || en.Calls == nil || st.Appended != 1 {
		t.Errorf("once readable: partial %v usage %+v calls %+v stats %+v", en.UsagePartial, en.Usage, en.Calls, st)
	}
}

// A record that was read, then grew and cannot be read: the update that
// finds it so changes the entry (its totals become a floor), the ones
// after it change nothing, and what was counted before stays.
func TestIndexCallsRecordTurnsUnreadable(t *testing.T) {
	if ostest.NoModes() {
		t.Skip("root reads any file")
	}
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+usageRow(1, modelTest, "msg_1", 1, 2, 0, 0, 0, true))
	cp := writeCalls(t, e, "-p", sid(1), callSent(2, "a1", modelTest)+callLink(3, "b1", "a1")+callCame(4, "c1", "b1", "req_1", 10, 0))
	e.update(t)
	appendFile(t, cp, callSent(5, "a2", modelTest)+callLink(6, "b2", "a2")+callCame(7, "c2", "b2", "req_2", 100, 0))
	bumpMtime(t, cp, time.Second)
	if err := os.Chmod(cp, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(cp, 0o600) })
	for pass, want := range []Stats{{Sessions: 1, Appended: 1}, {Sessions: 1, Unchanged: 1}, {Sessions: 1, Unchanged: 1}} {
		ix, st := e.update(t)
		en, _ := ix.Get(sid(1))
		if st != want || !en.UsagePartial || !en.CallsUnread || usageOf(t, en, modelTest).Input != 11 {
			t.Fatalf("pass %d: stats %+v, want %+v; partial %v unread %v usage %+v", pass, st, want, en.UsagePartial, en.CallsUnread, en.Usage)
		}
	}
	if err := os.Chmod(cp, 0o600); err != nil {
		t.Fatal(err)
	}
	ix, st := e.update(t)
	en, _ := ix.Get(sid(1))
	if st.Appended != 1 || en.UsagePartial || en.CallsUnread || usageOf(t, en, modelTest).Input != 111 {
		t.Errorf("once readable: stats %+v partial %v unread %v usage %+v", st, en.UsagePartial, en.CallsUnread, en.Usage)
	}
}

// padded is line with a top-level "pad" field of n bytes added: a row that
// is longer than a line cap and otherwise the same row.
func padded(t *testing.T, line string, n int) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatal(err)
	}
	m["pad"] = strings.Repeat("x", n)
	return jsonLine(m)
}

// A line of the record over Options.MaxLine is not read, so the session's
// totals are a floor: a "came" row loses its own tokens, a link row loses
// the way from the next "came" row to its model. The calls after it are
// still counted.
func TestIndexCallsLineOverMaxLine(t *testing.T) {
	const callModel = "claude-test-2"
	maxLine := func(o *Options) { o.MaxLine = 1024 }
	main := userPrompt(0, "/p", "hello") + usageRow(1, modelTest, "msg_1", 1, 2, 0, 0, 0, true)
	second := callSent(5, "a2", callModel) + callLink(6, "b2", "a2") + callCame(7, "c2", "b2", "req_2", 7, 3)

	t.Run("came row", func(t *testing.T) {
		e := newEnv(t)
		writeSession(t, e.projects, "-p", sid(1), main)
		writeCalls(t, e, "-p", sid(1), callSent(2, "a1", callModel)+callLink(3, "b1", "a1")+
			padded(t, callCame(4, "c1", "b1", "req_1", 100, 20), 4096)+second)
		ix, _ := e.update(t, maxLine)
		en, _ := ix.Get(sid(1))
		if !en.UsagePartial || en.SkippedLines != 1 || en.UsageSkipped != 0 {
			t.Errorf("partial %v skipped lines %d usage %d, want true 1 0", en.UsagePartial, en.SkippedLines, en.UsageSkipped)
		}
		if got, want := usageOf(t, en, callModel), (ModelUsage{Model: callModel, Input: 7, Output: 3, Messages: 1}); got != want {
			t.Errorf("calls: %+v, want %+v", got, want)
		}
		// the same record under the default cap is counted in full
		ix, _ = e.update(t, func(o *Options) { o.Dir = filepath.Join(e.root, "second", "index") })
		en, _ = ix.Get(sid(1))
		if got := usageOf(t, en, callModel); en.UsagePartial || got.Input != 107 || got.Messages != 2 {
			t.Errorf("under the default cap: partial %v calls %+v", en.UsagePartial, got)
		}
	})
	t.Run("link row", func(t *testing.T) {
		e := newEnv(t)
		writeSession(t, e.projects, "-p", sid(1), main)
		writeCalls(t, e, "-p", sid(1), callSent(2, "a1", callModel)+padded(t, callLink(3, "b1", "a1"), 4096)+
			callCame(4, "c1", "b1", "req_1", 100, 20)+second)
		ix, _ := e.update(t, maxLine)
		en, _ := ix.Get(sid(1))
		// one line not read, and one call whose model cannot be found
		if !en.UsagePartial || en.SkippedLines != 1 || en.UsageSkipped != 1 {
			t.Errorf("partial %v skipped lines %d usage %d, want true 1 1", en.UsagePartial, en.SkippedLines, en.UsageSkipped)
		}
		if got, want := usageOf(t, en, callModel), (ModelUsage{Model: callModel, Input: 7, Output: 3, Messages: 1}); got != want {
			t.Errorf("calls: %+v, want %+v", got, want)
		}
	})
}

// A record larger than Options.MaxRead is read from its tail, so the
// session's totals are a floor, and stay one after the record grows. The
// transcript itself was read in full: the entry is not marked truncated.
func TestIndexCallsRecordOverMaxRead(t *testing.T) {
	const callModel = "claude-test-2"
	call := func(n int) string {
		a, b, c := fmt.Sprintf("a%d", n), fmt.Sprintf("b%d", n), fmt.Sprintf("c%d", n)
		return callSent(10*n, a, callModel) + callLink(10*n+1, b, a) +
			padded(t, callCame(10*n+2, c, b, fmt.Sprintf("req_%d", n), 1<<n, 1), 1000)
	}
	e := newEnv(t)
	mainPath := writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+usageRow(1, modelTest, "msg_1", 1, 2, 0, 0, 0, true))
	record := ""
	for n := 1; n <= 6; n++ {
		record += call(n)
	}
	cp := writeCalls(t, e, "-p", sid(1), record)
	// the tail starts ten bytes before the end of the fourth call's "came"
	// row: what is read is exactly the fifth and the sixth call
	tail := int64(len(call(5)) + len(call(6)) + 10)
	if st, err := os.Stat(mainPath); err != nil || st.Size() >= tail {
		t.Fatalf("the main file must fit under the cap: %v", err)
	}
	opts := func(o *Options) { o.MaxRead = tail }
	check := func(when string, ix *Index, in, msgs int64) {
		t.Helper()
		en, _ := ix.Get(sid(1))
		if got, want := usageOf(t, en, callModel), (ModelUsage{Model: callModel, Input: in, Output: msgs, Messages: msgs}); got != want {
			t.Errorf("%s: calls %+v, want %+v", when, got, want)
		}
		if !en.UsagePartial || en.SkippedLines != 0 || en.UsageSkipped != 0 {
			t.Errorf("%s: partial %v skipped lines %d usage %d, want true 0 0", when, en.UsagePartial, en.SkippedLines, en.UsageSkipped)
		}
		if en.TailRead || en.Truncated {
			t.Errorf("%s: tail_read %v truncated %v for a transcript that was read in full", when, en.TailRead, en.Truncated)
		}
		if en.Calls == nil || !en.Calls.TailRead {
			t.Errorf("%s: the record's own state does not say it was read from its tail: %+v", when, en.Calls)
		}
	}
	ix, _ := e.update(t, opts)
	check("first read", ix, 1<<5+1<<6, 2)

	appendFile(t, cp, call(7))
	bumpMtime(t, cp, time.Second)
	ix, st := e.update(t, opts)
	if st.Appended != 1 {
		t.Errorf("a grown record: %+v", st)
	}
	check("after an append", ix, 1<<5+1<<6+1<<7, 3)
}

// A record that was rewritten is read again from its start: one that is
// shorter than what was read, and one whose mtime went back. Resuming
// either at the stored offset, with the stored request, would keep the old
// totals and add part of the new file to them.
func TestIndexCallsRecordRewritten(t *testing.T) {
	const callModel = "claude-test-2"
	first := callSent(2, "a1", callModel) + callLink(3, "b1", "a1") + callCame(4, "c1", "b1", "req_1", 100, 20) +
		callSent(5, "a2", callModel) + callLink(6, "b2", "a2") + callCame(7, "c2", "b2", "req_2", 7, 3)
	for name, c := range map[string]struct {
		rewrite string
		mtime   time.Duration
		want    ModelUsage
		lastID  string
	}{
		"shorter": {
			callSent(2, "x1", callModel) + callLink(3, "y1", "x1") + callCame(4, "z1", "y1", "req_9", 50, 5),
			time.Second, ModelUsage{Model: callModel, Input: 50, Output: 5, Messages: 1}, "req_9",
		},
		"mtime went back": {
			callSent(2, "x1", callModel) + callLink(3, "y1", "x1") + callCame(4, "z1", "y1", "req_7", 1000, 1) +
				callSent(5, "x2", callModel) + callLink(6, "y2", "x2") + callCame(7, "z2", "y2", "req_8", 2000, 2) +
				callSent(8, "x3", callModel) + callLink(9, "y3", "x3") + callCame(10, "z3", "y3", "req_9", 4000, 4),
			-10 * time.Second, ModelUsage{Model: callModel, Input: 7000, Output: 7, Messages: 3}, "req_9",
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+usageRow(1, modelTest, "msg_1", 1, 2, 0, 0, 0, true))
			cp := writeCalls(t, e, "-p", sid(1), first)
			ix, _ := e.update(t)
			en, _ := ix.Get(sid(1))
			if got := usageOf(t, en, callModel); got != (ModelUsage{Model: callModel, Input: 107, Output: 23, Messages: 2}) {
				t.Fatalf("before the rewrite: %+v", got)
			}
			before, err := os.Stat(cp)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cp, []byte(c.rewrite), 0o600); err != nil {
				t.Fatal(err)
			}
			m := before.ModTime().Add(c.mtime)
			if err := os.Chtimes(cp, m, m); err != nil {
				t.Fatal(err)
			}
			if shorter := int64(len(c.rewrite)) < before.Size(); shorter != (name == "shorter") {
				t.Fatalf("the rewrite is %d bytes, the record was %d", len(c.rewrite), before.Size())
			}
			ix, st := e.update(t)
			if want := (Stats{Sessions: 1, Rebuilt: 1}); st != want {
				t.Errorf("stats %+v, want %+v", st, want)
			}
			en, _ = ix.Get(sid(1))
			if got := usageOf(t, en, callModel); got != c.want {
				t.Errorf("calls %+v, want %+v", got, c.want)
			}
			if en.UsagePartial || en.Calls == nil || en.Calls.Offset != int64(len(c.rewrite)) || en.Calls.Last.ID != c.lastID {
				t.Errorf("partial %v calls %+v", en.UsagePartial, en.Calls)
			}
			if got := usageOf(t, en, modelTest); got != (ModelUsage{Model: modelTest, Input: 1, Output: 2, Messages: 1}) {
				t.Errorf("the session's own message: %+v", got)
			}
		})
	}
}

// Reading more of a record does not touch the state it resumes from. An
// append works on a copy of the entry and commits on success, and an Entry
// handed out by Get shares the state's rows, so the rows a read starts from
// must stay as they were; at the bound of tally.MaxOpenCalls a read drops
// the oldest row by moving the others down in place.
func TestReadCallsLeavesPreviousStateAlone(t *testing.T) {
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+usageRow(1, modelTest, "msg_1", 1, 2, 0, 0, 0, true))
	record := callSent(0, "u0", modelTest)
	for i := 1; i < tally.MaxOpenCalls; i++ {
		record += callLink(i, fmt.Sprintf("u%d", i), fmt.Sprintf("u%d", i-1))
	}
	cp := writeCalls(t, e, "-p", sid(1), record)
	ix, _ := e.update(t)
	en, _ := ix.Get(sid(1))
	prev := en.Calls
	if prev == nil || len(prev.Pairing.Open) != tally.MaxOpenCalls {
		t.Fatalf("the state is not at the bound: %+v", prev)
	}
	held := *prev
	held.Pairing = prev.Pairing.Clone()

	appendFile(t, cp, callSent(100, "v0", modelTest)+callLink(101, "v1", "v0")+callCame(102, "v2", "v1", "req_1", 5, 5))
	refs, err := transcript.DiscoverAll(e.projects)
	if err != nil || len(refs) != 1 || refs[0].Calls == nil {
		t.Fatalf("discover: %v %+v", err, refs)
	}
	ne := en
	ne.Usage = append([]ModelUsage(nil), en.Usage...)
	b := ix.newBuilder(&ne, &sink{})
	cs, err := b.readCalls(refs[0].Calls, prev)
	if err != nil {
		t.Fatal(err)
	}
	if open := cs.Pairing.Open; len(open) != tally.MaxOpenCalls || open[len(open)-1].UUID != "v2" || open[0].UUID != "u3" || cs.Last.ID != "req_1" {
		t.Fatalf("the new state: last %+v open %d rows, first %+v", cs.Last, len(open), open[0])
	}
	if !reflect.DeepEqual(*prev, held) {
		t.Errorf("the read changed the state it resumed from: first row %+v, was %+v; offset %d, was %d",
			prev.Pairing.Open[0], held.Pairing.Open[0], prev.Offset, held.Offset)
	}
	if got := usageOf(t, en, modelTest); got.Input != 1 {
		t.Errorf("the entry the copy was made from: %+v", got)
	}
}

// An index written before the model-calls record was counted (version 5)
// is rebuilt once, and the rebuilt entry has the compaction's tokens.
func TestMetaVersionSixRebuilds(t *testing.T) {
	if metaVersion != 6 {
		t.Fatalf("metaVersion %d, want 6", metaVersion)
	}
	e := newEnv(t)
	copyFixtureB1(t, e)
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// what version 5 stored for the fork: its assistant rows only
	v5 := fmt.Sprintf(`{"version":5,"sessions":{%q:{"id":%q,"harness":"claude-code","project_dir":"-Users-you-proj","path":"x","usage":[{"model":"claude-haiku-5-5","input":12,"output":514,"cache_read":120912,"cache_write_5m":0,"cache_write_1h":27892,"messages":6}]}}}`, sessionB1Fork, sessionB1Fork)
	if err := os.WriteFile(filepath.Join(e.dir, "meta.json"), []byte(v5), 0o600); err != nil {
		t.Fatal(err)
	}
	ix := e.open(t)
	if n := len(ix.Entries()); n != 0 {
		t.Fatalf("a version-5 index loaded %d entries", n)
	}
	if st, err := ix.Update(); err != nil || st.Rebuilt != 2 {
		t.Fatalf("update: %v %+v", err, st)
	}
	en, _ := ix.Get(sessionB1Fork)
	if got := usageOf(t, en, "claude-haiku-5-5"); got != (ModelUsage{Model: "claude-haiku-5-5", Input: 5014, Output: 2033, CacheRead: 146518, CacheWrite5m: 294, CacheWrite1h: 27892, Messages: 7}) {
		t.Errorf("usage after the rebuild: %+v", got)
	}
	b, err := os.ReadFile(filepath.Join(e.dir, "meta.json"))
	if err != nil || !strings.Contains(string(b), `"version":6`) {
		t.Errorf("meta.json after the rebuild: %v %.60s", err, b)
	}
}

// A line whose usage key is spelled with a JSON escape is read as usage by
// encoding/json and is not the key Claude Code writes. tally.Has does not
// pass it, so the index counts nothing for it, like every other reader of
// internal/tally, and keeps the row's text.
func TestIndexAgreesWithHasOnEscapedKey(t *testing.T) {
	escaped := `{"type":"assistant","timestamp":"` + ts(1) + `","message":{"id":"msg_1","role":"assistant","model":"` + modelTest + `","us` + string(rune(92)) + `u0061ge":{"input_tokens":4},"content":[{"type":"text","text":"needleword"}]}}` + "\n"
	var probe struct {
		Message struct {
			Usage json.RawMessage `json:"usage"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(escaped), &probe); err != nil || len(probe.Message.Usage) == 0 || tally.Has([]byte(escaped)) {
		t.Fatalf("the test row is not what it should be: %v %s", err, probe.Message.Usage)
	}
	e := newEnv(t)
	writeSession(t, e.projects, "-p", sid(1), userPrompt(0, "/p", "hello")+escaped+usageRow(2, modelTest, "msg_2", 1, 2, 0, 0, 0, true))
	ix, _ := e.update(t)
	en, _ := ix.Get(sid(1))
	if got := usageOf(t, en, modelTest); got != (ModelUsage{Model: modelTest, Input: 1, Output: 2, Messages: 1}) || en.UsagePartial {
		t.Errorf("usage %+v partial %v", got, en.UsagePartial)
	}
	if countOccur(readText(t, e, sid(1)), "needleword") != 1 || !contains(en.Models, modelTest) {
		t.Errorf("the row was dropped: models %v", en.Models)
	}
}

package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/spend"
)

// The wait for the issuing row (R48). Capture B2 (2026-12-15, Claude Code
// 2.1.347) showed the transcript row of the message that issued a tool
// call landing about 90 to 95 ms after a fast PreToolUse hook starts. So
// on a session's first tool call, and on a call whose session or day is
// already at or past a warning point, the stage folds again until it has
// read that row, up to 250 ms. Here a goroutine appends the row about
// 80 ms after the hook starts, as Claude Code does.

// lateRow is how long after the hook starts the tests' issuing row lands.
const lateRow = 80 * time.Millisecond

// longWait is the wait the tests give the stage (waitFx), far longer than
// lateRow, and quick the bound for a call that should not wait it out. A
// call that ends on its row or does not wait at all is a second apart from
// one that waits the whole wait, so a slow runner (the hook's own work is
// timed too; on ubuntu-24.04 it once added 238 ms) cannot fail the test.
// The built wait, 250 ms, is pinned by TestBudgetIssuingWaitBounds and
// waited out by TestBudgetWaitEndsWithoutTheRow.
const (
	longWait = 2 * time.Second
	quick    = time.Second
)

// promptRow is the user row of a prompt, which carries no usage.
func promptRow(session string) string {
	line, _ := json.Marshal(map[string]any{"type": "user", "timestamp": "2026-12-13T21:00:00.000Z", "sessionId": session,
		"message": map[string]any{"role": "user", "content": "go"}})
	return string(line) + "\n"
}

// issuingRow is the assistant row of message msg that issued the tool use
// toolUseID: 1000 input tokens and out output tokens of Haiku 5.5 (100
// micro-dollars and out/2), dated on the fixture's day.
func issuingRow(session, msg, toolUseID string, out int) string {
	line, _ := json.Marshal(map[string]any{
		"type": "assistant", "timestamp": "2026-12-13T21:00:01.000Z", "sessionId": session,
		"message": map[string]any{"id": msg, "role": "assistant", "model": "claude-haiku-5-5",
			"usage":   map[string]any{"input_tokens": 1000, "output_tokens": out, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0},
			"content": []any{map[string]any{"type": "tool_use", "id": toolUseID, "name": "Bash", "input": map[string]any{"command": "echo one"}}}},
	})
	return string(line) + "\n"
}

// appendFile appends content to path, making its dirs.
func appendFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// appendLater appends content to path (making its dirs) after d, as Claude
// Code writes a row while the hook runs. The test waits for it before it
// ends.
func appendLater(t *testing.T, path, content string, d time.Duration) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(d)
		if err := appendFile(path, content); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { <-done })
	return done
}

// waitFx is a budget fixture whose stage waits up to longWait for the
// issuing row (newBudgetFx cuts the wait to a millisecond for the tests
// that are not about it).
func waitFx(t *testing.T, budget string) *bfx {
	t.Helper()
	b := newBudgetFx(t)
	b.env.budgetWait = longWait
	b.writeUser(t, "version: 2\nbudget: "+budget+"\n")
	return b
}

// timed is one hook call and how long it took.
func (b *bfx) timed(t *testing.T, in Input) (string, time.Duration) {
	t.Helper()
	start := time.Now()
	out := b.run(t, in)
	took := time.Since(start)
	t.Logf("%s took %s", in.ToolUseID, took)
	return out, took
}

// whole is the session's figure counted from its start in a state dir of
// its own, once every row is on disk.
func (b *bfx) whole(t *testing.T, id string) spend.Figure {
	t.Helper()
	fig, err := spend.Fold(spend.Options{StateDir: t.TempDir(), ProjectsDir: b.projects, Now: b1Evening, Loc: time.UTC}, b.transcript(id))
	if err != nil {
		t.Fatal(err)
	}
	return fig
}

// stopped decodes a stop and fails the test on anything else.
func stopped(t *testing.T, out string) {
	t.Helper()
	o := decodeOutput(t, out)
	if o.Continue == nil || *o.Continue || o.HookSpecificOutput.PermissionDecision != Deny {
		t.Fatalf("not a stop: %s", out)
	}
}

// TestBudgetIssuingWaitBounds: the wait is 250 ms, polls a few ms apart,
// and fits well inside the stage's deadline and the hook's watchdog.
func TestBudgetIssuingWaitBounds(t *testing.T) {
	if issuingWait != 250*time.Millisecond || issuingPoll <= 0 || issuingPoll > 10*time.Millisecond || issuingWait >= budgetDeadline/2 {
		t.Fatalf("wait %s, poll %s, deadline %s", issuingWait, issuingPoll, budgetDeadline)
	}
	if (Env{}).issuingWaitFor() != issuingWait {
		t.Fatal("an Env without a test value does not wait the built wait")
	}
}

// TestBudgetWaitsForTheIssuingRowOnTheFirstCall: a session's first tool
// call, whose first message alone costs more than the cap, is stopped:
// the hook waits for that message's row and counts it. Without the wait
// it would let the call run (the real run of 2026-12-15).
func TestBudgetWaitsForTheIssuingRowOnTheFirstCall(t *testing.T) {
	b := waitFx(t, "{session: 0.001}")
	id := "44444444-4444-4444-8444-444444444441"
	b.session(t, id, promptRow(id))
	b.run(t, b.prompt(id))
	in := b.bash(id, "echo one")
	in.ToolUseID = "toolu_first_1"
	done := appendLater(t, b.transcript(id), issuingRow(id, "msg_w1_01", in.ToolUseID, 4000), lateRow)
	out, took := b.timed(t, in)
	<-done
	stopped(t, out)
	whole := b.whole(t, id)
	recs := b.budgetRecords(t)
	if len(recs) != 1 || recs[0].Event != activity.BudgetStop || recs[0].SpentMicro != whole.Session || whole.Session != 2100 || recs[0].Floor != "" {
		t.Fatalf("records %+v, the session has spent %d", recs, whole.Session)
	}
	if took < lateRow || took >= quick {
		t.Fatalf("the call took %s: it should end on the row, which came after %s", took, lateRow)
	}
}

// TestBudgetWaitsPastTheWarningPoint: a call in a session already past
// its warning point, whose issuing message crosses the cap, is stopped
// with that message counted, not warned and let through.
func TestBudgetWaitsPastTheWarningPoint(t *testing.T) {
	b := waitFx(t, "{session: 0.01}") // warns at 0.008
	id := "44444444-4444-4444-8444-444444444442"
	b.session(t, id, promptRow(id), usageRow(id, "msg_w2_01", "claude-haiku-5-5", 16800)) // 0.0085
	b.run(t, b.prompt(id))
	in := b.bash(id, "echo two")
	in.ToolUseID = "toolu_warn_2"
	done := appendLater(t, b.transcript(id), issuingRow(id, "msg_w2_02", in.ToolUseID, 4000), lateRow) // +0.0021
	out, took := b.timed(t, in)
	<-done
	stopped(t, out)
	recs := b.budgetRecords(t)
	if whole := b.whole(t, id); len(recs) != 1 || recs[0].Event != activity.BudgetStop || recs[0].SpentMicro != whole.Session || whole.Session != 10600 {
		t.Fatalf("records %+v, the session has spent %d", recs, whole.Session)
	}
	if took < lateRow || took >= quick {
		t.Fatalf("the call took %s", took)
	}
	// the day cap's warning point, with the day's figure: here the day is
	// this session alone (the fixture's two sessions are taken away)
	b2 := waitFx(t, "{day: 0.01}")
	for _, p := range []string{b2.transcript(b1Parent), b2.transcript(b1Fork), filepath.Join(b2.projects, b1Dir, b1Fork)} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	b2.session(t, id, promptRow(id), usageRow(id, "msg_w2_01", "claude-haiku-5-5", 16800))
	b2.run(t, b2.prompt(id))
	in = b2.bash(id, "echo two")
	in.ToolUseID = "toolu_warn_2"
	done = appendLater(t, b2.transcript(id), issuingRow(id, "msg_w2_02", in.ToolUseID, 4000), lateRow)
	out, took = b2.timed(t, in)
	<-done
	stopped(t, out)
	if recs := b2.budgetRecords(t); len(recs) != 1 || recs[0].Scope != activity.ScopeDay || recs[0].SpentMicro != 10600 {
		t.Fatalf("day cap: records %+v", recs)
	}
	if took < lateRow || took >= quick {
		t.Fatalf("day cap: the call took %s", took)
	}
}

// TestBudgetNoWaitBelowTheWarningPoint: a call in a session that has
// counted messages and is below every warning point does not wait: it
// judges what it has, as fast as before, though its issuing message lands
// late and crosses the cap. The next call counts it. Shadow mode never
// waits either.
func TestBudgetNoWaitBelowTheWarningPoint(t *testing.T) {
	b := waitFx(t, "{session: 0.01, day: 50}")
	id := "44444444-4444-4444-8444-444444444443"
	b.session(t, id, promptRow(id), usageRow(id, "msg_w3_01", "claude-haiku-5-5", 3800)) // 0.002
	b.run(t, b.prompt(id))
	in := b.bash(id, "echo three")
	in.ToolUseID = "toolu_below_3"
	out, took := b.timed(t, in)
	if out != "" || took >= quick {
		t.Fatalf("below the warning point: %q after %s", out, took)
	}
	// its issuing message lands after the call was judged
	if err := appendFile(b.transcript(id), issuingRow(id, "msg_w3_02", in.ToolUseID, 18000)); err != nil { // +0.0091
		t.Fatal(err)
	}
	// the next call, whose own row is on disk when it starts, is stopped on
	// the late row too
	next := b.bash(id, "echo four")
	next.ToolUseID = "toolu_below_4"
	if err := appendFile(b.transcript(id), issuingRow(id, "msg_w3_03", next.ToolUseID, 10)); err != nil {
		t.Fatal(err)
	}
	stopped(t, b.run(t, next))
	if recs := b.budgetRecords(t); len(recs) != 1 || recs[0].SpentMicro != b.whole(t, id).Session {
		t.Fatalf("records %+v", recs)
	}

	// shadow mode: a first call does not wait, and prints nothing
	s := waitFx(t, "{session: 0.001}")
	s.writeUser(t, "version: 2\nmode: shadow\nbudget: {session: 0.001}\n")
	sid := "44444444-4444-4444-8444-444444444444"
	s.session(t, sid, promptRow(sid))
	s.run(t, s.prompt(sid))
	in = s.bash(sid, "echo one")
	in.ToolUseID = "toolu_shadow_1"
	out, took = s.timed(t, in)
	if out != "" || took >= quick || len(s.budgetRecords(t)) != 0 {
		t.Fatalf("shadow mode: %q after %s, records %+v", out, took, s.budgetRecords(t))
	}
}

// never is a call whose issuing row never comes.
func (b *bfx) never(id string) Input {
	in := b.bash(id, "echo five")
	in.ToolUseID = "toolu_never_5"
	return in
}

// TestBudgetWaitEndsWithoutTheRow: a row that never comes ends the wait
// at 250 ms, or at the stage's deadline when that comes first, and the
// hook answers on what it has: the warning here, with no floor and no
// unknown record (the row is late, not missing). On a first call that
// is nothing at all.
func TestBudgetWaitEndsWithoutTheRow(t *testing.T) {
	warned := func(t *testing.T, b *bfx, out string) {
		t.Helper()
		if !strings.Contains(out, "this session has used about $0.0085 of its $0.01 spend budget") || strings.Contains(out, "continue") {
			t.Fatalf("not the warning: %s", out)
		}
		if recs := b.budgetRecords(t); len(recs) != 1 || recs[0].Event != activity.BudgetWarn || recs[0].Floor != "" {
			t.Fatalf("records %+v", recs)
		}
	}
	id := "44444444-4444-4444-8444-444444444445"
	b := waitFx(t, "{session: 0.01}")
	b.env.budgetWait = 0 // the wait as built
	b.session(t, id, promptRow(id), usageRow(id, "msg_w5_01", "claude-haiku-5-5", 16800))
	out, took := b.timed(t, b.never(id))
	// ended by the wait, well before the stage's deadline (1.5 s)
	if took < issuingWait || took >= issuingWait+900*time.Millisecond {
		t.Fatalf("the wait for a row that never comes took %s", took)
	}
	warned(t, b, out)

	// a deadline that did not end the wait would take longWait
	t.Run("deadline", func(t *testing.T) {
		defer func(d time.Duration) { budgetDeadline = d }(budgetDeadline)
		budgetDeadline = 100 * time.Millisecond
		b := waitFx(t, "{session: 0.01}")
		b.session(t, id, promptRow(id), usageRow(id, "msg_w5_01", "claude-haiku-5-5", 16800))
		out, took := b.timed(t, b.never(id))
		if took < budgetDeadline || took >= quick {
			t.Fatalf("the wait under a %s deadline took %s", budgetDeadline, took)
		}
		warned(t, b, out)
	})

	t.Run("first call", func(t *testing.T) {
		b := waitFx(t, "{session: 0.001}")
		b.env.budgetWait = 0 // the wait as built
		b.session(t, id, promptRow(id))
		out, took := b.timed(t, b.never(id))
		if out != "" || took < issuingWait || len(b.budgetRecords(t)) != 0 {
			t.Fatalf("a first call whose row never comes: %q after %s, records %+v", out, took, b.budgetRecords(t))
		}
	})
}

// TestBudgetWaitsForASubagentsIssuingRow: a subagent's call is issued by
// a row in the subagent's own file (here a file that does not exist yet
// when the hook starts); that row ends the wait, and the subagent is
// stopped with its message counted.
func TestBudgetWaitsForASubagentsIssuingRow(t *testing.T) {
	b := waitFx(t, "{session: 0.01}")
	id := "44444444-4444-4444-8444-444444444446"
	b.session(t, id, promptRow(id), usageRow(id, "msg_w6_01", "claude-haiku-5-5", 16800))
	in := b.bash(id, "echo six")
	in.ToolUseID, in.AgentID, in.AgentType = "toolu_sub_6", "a6", "Explore"
	agent := filepath.Join(b.projects, b1Dir, id, "subagents", "agent-a6.jsonl")
	done := appendLater(t, agent, promptRow(id)+issuingRow(id, "msg_w6_a1", in.ToolUseID, 4000), lateRow)
	out, took := b.timed(t, in)
	<-done
	stopped(t, out)
	recs := b.budgetRecords(t)
	if whole := b.whole(t, id); len(recs) != 1 || recs[0].SpentMicro != whole.Session || whole.Session != 10600 || recs[0].AgentID != "a6" {
		t.Fatalf("records %+v, the session has spent %d", recs, whole.Session)
	}
	if took < lateRow || took >= quick {
		t.Fatalf("the call took %s", took)
	}
}

// TestBudgetSiblingCallDoesNotWait: one message that issued two calls has
// two rows, written together. The first call waits for its row and reads
// both; the second finds its row read and does not wait.
func TestBudgetSiblingCallDoesNotWait(t *testing.T) {
	b := waitFx(t, "{session: 0.01}")
	id := "44444444-4444-4444-8444-444444444447"
	b.session(t, id, promptRow(id), usageRow(id, "msg_w7_01", "claude-haiku-5-5", 16800))
	b.run(t, b.prompt(id))
	first, second := b.bash(id, "echo a"), b.bash(id, "echo b")
	first.ToolUseID, second.ToolUseID = "toolu_sib_a", "toolu_sib_b"
	done := appendLater(t, b.transcript(id), issuingRow(id, "msg_w7_02", first.ToolUseID, 200)+issuingRow(id, "msg_w7_02", second.ToolUseID, 200), lateRow)
	out, took := b.timed(t, first)
	<-done
	if !strings.Contains(out, "systemMessage") || took < lateRow || took >= quick {
		t.Fatalf("the first call: %q after %s", out, took)
	}
	out, took = b.timed(t, second)
	if out != "" || took >= quick {
		t.Fatalf("the second call: %q after %s", out, took)
	}
}

// TestBudgetWaitFaultKeepsTheFigure: a fold that fails during the wait
// (here the transcript is taken away) ends the wait, and the stage judges
// the figure the fold before gave: the session is over its cap by its
// counted messages, so the call is stopped as it was before the wait
// existed. A fault in the stage's first fold is no opinion, with no wait.
func TestBudgetWaitFaultKeepsTheFigure(t *testing.T) {
	b := waitFx(t, "{session: 0.001}")
	id := "44444444-4444-4444-8444-444444444448"
	b.session(t, id, promptRow(id), usageRow(id, "msg_w8_01", "claude-haiku-5-5", 4000)) // 0.0021
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		time.Sleep(30 * time.Millisecond)
		if err := os.Remove(b.transcript(id)); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { <-gone })
	out, took := b.timed(t, b.never(id))
	<-gone
	stopped(t, out)
	if recs := b.budgetRecords(t); len(recs) != 1 || recs[0].Event != activity.BudgetStop || recs[0].SpentMicro != 2100 || recs[0].Floor != "" {
		t.Fatalf("records %+v", recs)
	}
	if took >= quick {
		t.Fatalf("the wait went on past the fault: %s", took)
	}

	// the transcript gone before the call: no opinion, no wait
	out, took = b.timed(t, b.never(id))
	if out != "" || took >= quick {
		t.Fatalf("a first fold that fails: %q after %s", out, took)
	}
}

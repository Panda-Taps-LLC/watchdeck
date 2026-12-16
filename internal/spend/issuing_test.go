package spend

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The issuing row (R48, capture B2 of 2026-12-15): a hook looks for the
// transcript row of the message that issued its tool call, by the call's
// tool use id, so it can wait for that row before it judges.

// toolRow is one assistant row of message id that issued the tool uses
// ids (one tool_use block each), with usage u.
func toolRow(ts time.Time, id, model string, u use, ids ...string) string {
	var content []any
	for _, t := range ids {
		content = append(content, map[string]any{"type": "tool_use", "id": t, "name": "Bash", "input": map[string]any{"command": "echo " + t}})
	}
	return jsonLine(map[string]any{
		"type": "assistant", "timestamp": ts.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"id": id, "role": "assistant", "model": modelA, "usage": u.block(), "content": content},
	})
}

// result is the user row that carries a tool use's result.
func result(ts time.Time, toolUseID string) string {
	return jsonLine(map[string]any{"type": "user", "timestamp": ts.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": toolUseID, "content": "ok"}}}})
}

func looking(id string) func(*Options) { return func(o *Options) { o.ToolUseID = id } }

// TestFoldFindsTheIssuingRow: Figure.ToolUseRead says whether a row of an
// assistant message holding Options.ToolUseID has been read: in this fold,
// or by an earlier fold when that message is still the newest one of its
// file that issued tool uses (its sibling calls). A tool result or a text
// that names the id is not that row. Looking changes no figure.
func TestFoldFindsTheIssuingRow(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 3, out: 40, read: 1000, write: 200}
	c.put(t, path, prompt(noon, "go"))
	if fig := e.fold(t, path, looking("toolu_1")); fig.ToolUseRead {
		t.Fatalf("before the row: %+v", fig)
	}
	c.put(t, path, toolRow(noon, "msg_1", modelA, u, "toolu_1"))
	fig := e.fold(t, path, looking("toolu_1"))
	if !fig.ToolUseRead || fig.Session != cost(t, modelA, u) {
		t.Fatalf("the row of msg_1 was appended: %+v", fig)
	}
	// nothing new: the row was read by the fold before
	if fig := e.fold(t, path, looking("toolu_1")); !fig.ToolUseRead {
		t.Fatalf("read by an earlier fold: %+v", fig)
	}
	if fig := e.fold(t, path, looking("toolu_9")); fig.ToolUseRead {
		t.Fatalf("an id no row holds: %+v", fig)
	}
	if fig := e.fold(t, path); fig.ToolUseRead {
		t.Fatalf("a fold that does not look: %+v", fig)
	}
	// one message, two calls, two rows written at once: the first call's
	// fold reads both, and the second call finds its row read already
	c.put(t, path, result(noon, "toolu_1")+toolRow(noon, "msg_2", modelA, u, "toolu_2a")+toolRow(noon, "msg_2", modelA, u, "toolu_2b"))
	if fig := e.fold(t, path, looking("toolu_2a")); !fig.ToolUseRead {
		t.Fatalf("the first sibling: %+v", fig)
	}
	if fig := e.fold(t, path, looking("toolu_2b")); !fig.ToolUseRead {
		t.Fatalf("the second sibling, read by the first one's fold: %+v", fig)
	}
	// a tool result, a text and a user row that name an id are not its row
	c.put(t, path, result(noon, "toolu_3")+
		jsonLine(map[string]any{"type": "assistant", "timestamp": noon.Format(time.RFC3339Nano), "message": map[string]any{"id": "msg_3", "role": "assistant", "model": modelA, "usage": u.block(),
			"content": []any{map[string]any{"type": "text", "text": `"tool_use" "toolu_3"`}, map[string]any{"type": "tool_result", "tool_use_id": "toolu_3", "id": "toolu_3"}}}})+
		jsonLine(map[string]any{"type": "user", "timestamp": noon.Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "usage": u.block(), "content": []any{map[string]any{"type": "tool_use", "id": "toolu_3"}}}}))
	if fig := e.fold(t, path, looking("toolu_3")); fig.ToolUseRead {
		t.Fatalf("an id named outside an assistant row's tool_use block: %+v", fig)
	}
	// the next message that issues a call is the newest: the ids of the one
	// before are not kept
	c.put(t, path, toolRow(noon, "msg_4", modelA, u, "toolu_4"))
	if fig := e.fold(t, path, looking("toolu_4")); !fig.ToolUseRead {
		t.Fatalf("msg_4: %+v", fig)
	}
	if fig := e.fold(t, path, looking("toolu_2b")); fig.ToolUseRead {
		t.Fatalf("an older message's call is still held: %+v", fig)
	}
	// looking for a call changes no figure, and a cold count that looks
	// finds the newest message's calls
	plain := e.cold(t, path)
	look := e.cold(t, path, looking("toolu_4"))
	if look.Session != plain.Session || look.Day != plain.Day || !sameRows(look.Rows, plain.Rows) || look.Floor != plain.Floor || !look.ToolUseRead {
		t.Fatalf("cold, looking %+v; not looking %+v", look, plain)
	}
	if plain.ToolUseRead {
		t.Fatalf("a fold that does not look: %+v", plain)
	}
}

// TestFoldIssuingRowInASubagentFile: a subagent's call is issued by a row
// in its own file; the fold of the session, by the main transcript's path,
// finds it there, also in a subagent file that did not exist at the fold
// before.
func TestFoldIssuingRowInASubagentFile(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 2, out: 30, read: 500}
	c.put(t, path, prompt(noon, "go")+toolRow(noon, "msg_1", modelA, u, "toolu_task"))
	if fig := e.fold(t, path, looking("toolu_a1")); fig.ToolUseRead {
		t.Fatalf("before the subagent's row: %+v", fig)
	}
	c.put(t, e.agent("-p", "s-1", "a1"), prompt(noon, "sub")+toolRow(noon, "msg_a1", modelA, u, "toolu_a1"))
	fig := e.fold(t, path, looking("toolu_a1"))
	if !fig.ToolUseRead || fig.Session != 2*cost(t, modelA, u) {
		t.Fatalf("the subagent's row: %+v", fig)
	}
	if fig := e.fold(t, path, looking("toolu_task")); !fig.ToolUseRead {
		t.Fatalf("the main file's newest call is still held: %+v", fig)
	}
}

// TestFoldIssuingRowOnlyInItsOwnSession: the sweep reads other sessions,
// and a row of theirs that holds the id (a fork's copy) is not this
// session's issuing row.
func TestFoldIssuingRowOnlyInItsOwnSession(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	u := use{in: 2, out: 30, read: 500}
	mine, other := e.session("-p", "s-1"), e.session("-p", "s-2")
	c.put(t, mine, prompt(noon, "go"))
	c.put(t, other, toolRow(noon, "msg_x", modelA, u, "toolu_x"))
	fig := e.fold(t, mine, withSweep, looking("toolu_x"))
	if fig.ToolUseRead || fig.Day != cost(t, modelA, u) {
		t.Fatalf("found in a swept session: %+v", fig)
	}
}

// TestFoldIssuingMemoryBounded: a session state keeps at most maxToolUses
// ids of one message and none longer than maxToolUseID; a call beyond them
// is still found in the fold that reads its row. A state that holds more
// is not used.
func TestFoldIssuingMemoryBounded(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 2, out: 30, read: 500}
	var ids []string
	for i := 0; i < maxToolUses+6; i++ {
		ids = append(ids, fmt.Sprintf("toolu_%03d", i))
	}
	long := "toolu_" + strings.Repeat("x", maxToolUseID)
	c.put(t, path, prompt(noon, "go")+toolRow(noon, "msg_1", modelA, u, append(ids, long)...))
	last := ids[len(ids)-1]
	if fig := e.fold(t, path, looking(last)); !fig.ToolUseRead {
		t.Fatalf("a call past the bound, in the fold that reads it: %+v", fig)
	}
	if fig := e.fold(t, path, looking(long)); fig.ToolUseRead {
		t.Fatalf("an id over the length bound was kept: %+v", fig)
	}
	if fig := e.fold(t, path, looking(ids[maxToolUses-1])); !fig.ToolUseRead {
		t.Fatalf("the last id within the bound: %+v", fig)
	}
	if fig := e.fold(t, path, looking(ids[maxToolUses])); fig.ToolUseRead {
		t.Fatalf("an id past the bound was kept: %+v", fig)
	}
	sp := e.stateFile(t, path)
	good, err := os.ReadFile(sp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(good), `"tool_uses":["toolu_000",`) {
		t.Fatalf("the state does not hold the calls as expected: %s", good)
	}
	for name, content := range map[string]string{
		"too many": strings.Replace(string(good), `"tool_uses":[`, `"tool_uses":["toolu_extra",`, 1),
		"too long": strings.Replace(string(good), `"tool_uses":[`, `"tool_uses":["`+long+`",`, 1),
		"empty":    strings.Replace(string(good), `"tool_uses":[`, `"tool_uses":["",`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(sp, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if n := countCold(func() { e.fold(t, path, looking(last)) }); n != 1 {
				t.Errorf("%d recounts, want 1", n)
			}
		})
	}
}

// TestFoldIssuingSiblingInASubagentFile: a subagent's file remembers the
// calls of its newest message that issued any, as the main file does. A
// later fold with nothing new to read still finds the row of either call
// of that message, from the state alone. Without this memory the second
// parallel call of a subagent message would wait the full 250 ms (R48
// re-check, 2026-12-15).
func TestFoldIssuingSiblingInASubagentFile(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 2, out: 30, read: 500}
	c.put(t, path, prompt(noon, "go")+toolRow(noon, "msg_1", modelA, u, "toolu_task"))
	c.put(t, e.agent("-p", "s-1", "a1"), prompt(noon, "sub")+toolRow(noon, "msg_a1", modelA, u, "toolu_a1", "toolu_a2"))
	if fig := e.fold(t, path, looking("toolu_a1")); !fig.ToolUseRead {
		t.Fatalf("the fold that reads the subagent's row: %+v", fig)
	}
	// nothing new below, and no recount: each answer comes from the state
	n := countCold(func() {
		for _, id := range []string{"toolu_a1", "toolu_a2", "toolu_task"} {
			if fig := e.fold(t, path, looking(id)); !fig.ToolUseRead {
				t.Errorf("%s, with nothing new to read: %+v", id, fig)
			}
		}
	})
	if n != 0 {
		t.Errorf("%d recounts, want 0", n)
	}
}

// TestFoldIssuingMemorySkipsALongID: one tool use id over maxToolUseID
// among short ones of the same message is found by the fold that reads
// its row, and it is not kept. The short ones are kept, and the state
// stays valid, so later folds go on from it. A kept long id would make
// the state invalid, and every later fold would count the session again
// from its start (R48 re-check, 2026-12-15).
func TestFoldIssuingMemorySkipsALongID(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 2, out: 30, read: 500}
	long := "toolu_" + strings.Repeat("y", maxToolUseID)
	c.put(t, path, prompt(noon, "go")+toolRow(noon, "msg_1", modelA, u, "toolu_a", long, "toolu_b"))
	if fig := e.fold(t, path, looking(long)); !fig.ToolUseRead {
		t.Fatalf("the long id, in the fold that reads its row: %+v", fig)
	}
	n := countCold(func() {
		for _, tc := range []struct {
			id   string
			want bool
		}{{"toolu_a", true}, {"toolu_b", true}, {long, false}} {
			if fig := e.fold(t, path, looking(tc.id)); fig.ToolUseRead != tc.want {
				t.Errorf("%.12s…, with nothing new to read: ToolUseRead %v, want %v", tc.id, fig.ToolUseRead, tc.want)
			}
		}
	})
	if n != 0 {
		t.Errorf("%d recounts, want 0: the state was not usable", n)
	}
	b, err := os.ReadFile(e.stateFile(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"tool_uses":["toolu_a","toolu_b"]`) {
		t.Errorf("the state does not hold the two short ids alone: %s", b)
	}
}

// TestFoldIssuingRowOnlyFromToolUseBlocks: in an assistant row that issued
// a call, a block of another type that carries an id (a server tool's
// block, a text block with an id field) is not a call of that row. A hook
// call with that id has not had its row read, in the fold that reads the
// row or in a later one.
func TestFoldIssuingRowOnlyFromToolUseBlocks(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	u := use{in: 2, out: 30, read: 500}
	row := jsonLine(map[string]any{"type": "assistant", "timestamp": noon.Format(time.RFC3339Nano), "message": map[string]any{
		"id": "msg_1", "role": "assistant", "model": modelA, "usage": u.block(), "content": []any{
			map[string]any{"type": "server_tool_use", "id": "toolu_y", "name": "web_search", "input": map[string]any{"query": "x"}},
			map[string]any{"type": "text", "id": "toolu_z", "text": "ok"},
			map[string]any{"type": "tool_use", "id": "toolu_x", "name": "Bash", "input": map[string]any{"command": "echo x"}},
		}}})
	c.put(t, path, prompt(noon, "go")+row)
	if fig := e.fold(t, path, looking("toolu_y")); fig.ToolUseRead || fig.Session != cost(t, modelA, u) {
		t.Fatalf("a server tool's block, in the fold that reads its row: %+v", fig)
	}
	for _, tc := range []struct {
		id   string
		want bool
	}{{"toolu_y", false}, {"toolu_z", false}, {"toolu_x", true}} {
		if fig := e.fold(t, path, looking(tc.id)); fig.ToolUseRead != tc.want {
			t.Errorf("%s, with nothing new to read: ToolUseRead %v, want %v", tc.id, fig.ToolUseRead, tc.want)
		}
	}
	// a cold count that looks for the text block's id does not find it
	// either
	if fig := e.cold(t, path, looking("toolu_z")); fig.ToolUseRead {
		t.Errorf("a text block's id, counted cold: %+v", fig)
	}
}

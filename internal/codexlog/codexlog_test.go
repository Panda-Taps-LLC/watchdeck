package codexlog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// The fixtures are logs codex-cli 0.180.0 wrote against a scripted local
// model server, with instructions removed and paths rewritten (testdata/README.md).
const (
	fixHome   = "testdata/home"
	toolsID   = "01a2d836-b78a-78d0-8161-48fcf2357589"
	resumedID = "01a2d837-921f-7a40-8f1b-d47b18242eff"
	rootID    = "01a2d837-dcbe-7ff0-85f0-9b2b0a393c88"
	childID   = "01a2d837-dd0b-7c60-a93b-3044771ff676"
)

func find(t *testing.T, home, id string) *transcript.SessionFiles {
	t.Helper()
	for _, s := range Discover(home, map[string]string{}) {
		if s.ID == id {
			return &s
		}
	}
	t.Fatalf("session %s not found", id)
	return nil
}

func TestThreadID(t *testing.T) {
	for name, want := range map[string]string{
		"rollout-2027-01-02T21-03-14-" + toolsID + ".jsonl":                toolsID,
		"rollout-2027-01-02T21-03-14-" + toolsID + "_" + rootID + ".jsonl": toolsID,
		"rollout-2027-01-02T21-03-14-" + toolsID + ".jsonl.zst":            "",
		"rollout-2027-01-02T21-03-14-.jsonl":                               "",
		"rollout-.jsonl":                                                   "",
		"rollout-2027-01-02T21-03-14-../../x.jsonl":                        "",
		"agent-abc.jsonl":                                                  "",
	} {
		got, ok := ThreadID(name)
		if ok != (want != "") || ok && got != want {
			t.Errorf("ThreadID(%q) = %q, %v; want %q", name, got, ok, want)
		}
	}
}

func TestDiscoverGroupsSubagentsUnderTheirSession(t *testing.T) {
	roots := map[string]string{"gone": "gone"}
	got := Discover(fixHome, roots)
	if len(got) != 3 {
		t.Fatalf("%d sessions, want 3", len(got))
	}
	s := find(t, fixHome, rootID)
	if s.Harness != Harness || s.Subagents != 1 || len(s.SubagentFiles) != 1 {
		t.Fatalf("root session = %+v", s)
	}
	if id, _ := ThreadID(s.SubagentFiles[0].Name); id != childID {
		t.Fatalf("subagent file is %s", id)
	}
	if roots[childID] != rootID || roots["gone"] != "" || len(roots) != 4 {
		t.Fatalf("roots = %v", roots)
	}
}

func TestDiscoverFollowsNoSymlinkAndWaitsForTheFirstRow(t *testing.T) {
	home := t.TempDir()
	day := filepath.Join(home, "sessions", "2027", "01", "02")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "x.jsonl")
	row := `{"type":"session_meta","payload":{"id":"` + toolsID + `"}}` + "\n"
	name := filepath.Join(day, "rollout-2027-01-02T21-03-14-"+toolsID+".jsonl")
	if err := os.WriteFile(outside, []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, name); err != nil {
		t.Fatal(err)
	}
	if got := Discover(home, map[string]string{}); len(got) != 0 {
		t.Fatalf("a symlinked log was listed: %+v", got)
	}
	os.Remove(name)
	roots := map[string]string{}
	os.WriteFile(name, []byte(row[:20]), 0o600)
	if got := Discover(home, roots); len(got) != 0 || len(roots) != 0 {
		t.Fatalf("a half-written first row was accepted: %+v %v", got, roots)
	}
	os.WriteFile(name, []byte(row), 0o600)
	if got := Discover(home, roots); len(got) != 1 {
		t.Fatalf("the finished row was not picked up: %+v", got)
	}
	// a file whose first row names another thread is not this thread's log
	other := filepath.Join(day, "rollout-2027-01-02T21-03-15-"+rootID+".jsonl")
	os.WriteFile(other, []byte(row), 0o600)
	if got := Discover(home, roots); len(got) != 1 {
		t.Fatalf("a mislabelled log was listed: %+v", got)
	}
}

func TestOpen(t *testing.T) {
	home := t.TempDir()
	if _, known := Open(home, toolsID); known {
		t.Fatal("known without a lock directory")
	}
	dir := filepath.Join(home, locksDir)
	os.Mkdir(dir, 0o700)
	if open, known := Open(home, toolsID); open || !known {
		t.Fatalf("no lock file: open %v known %v", open, known)
	}
	os.WriteFile(filepath.Join(dir, toolsID+".lock"), nil, 0o600)
	if open, known := Open(home, toolsID); !open || !known {
		t.Fatalf("lock file: open %v known %v", open, known)
	}
}

func TestLoad(t *testing.T) {
	s, err := Load(find(t, fixHome, toolsID))
	if err != nil {
		t.Fatal(err)
	}
	if s.Cwd != "/home/you/proj" || s.Version != "0.180.0" || len(s.Prompts) != 1 || s.Prompts[0].Summary != "do the lab" {
		t.Fatalf("session = %+v", s)
	}
	calls := map[string]*transcript.ToolCall{}
	failed := map[string]bool{}
	for _, e := range s.Events {
		if e.IsCall() {
			calls[e.ToolCall.ID] = e.ToolCall
		}
		if e.IsError {
			failed[e.ResultFor] = true
		}
	}
	if len(calls) != 6 || s.Agents[0].Calls != 6 {
		t.Fatalf("%d calls", len(calls))
	}
	if c := calls["call_0"]; c.Name != "Bash" || c.Command != "echo plain" {
		t.Errorf("plain call = %+v", c)
	}
	if c := calls["call_3"]; c.Command != "echo REWRITTEN" || c.HookDecision != "" {
		t.Errorf("rewritten call = %+v", c)
	}
	if c := calls["call_4"]; c.Name != "apply_patch" || c.Path != "a.txt" {
		t.Errorf("patch = %+v", c)
	}
	// call_1 was blocked by a hook, call_5 by Codex's sandbox
	if !failed["call_1"] || !failed["call_5"] || len(failed) != 2 {
		t.Errorf("failed = %v", failed)
	}
}

func TestLoadSubagent(t *testing.T) {
	s, err := Load(find(t, fixHome, rootID))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Agents) != 2 || s.Agents[0].Calls != 2 || s.Agents[1].Calls != 0 {
		t.Fatalf("agents = %+v (the inherited history must not count as the subagent's)", s.Agents)
	}
	a := s.Agents[1]
	if a.ID != childID || a.SpawnedBy != "call_0" || a.Name != "Euclid" || a.Type != "Euclid" {
		t.Fatalf("subagent = %+v", a)
	}
}

func rows(t *testing.T, st *State, lines ...string) (sum tally.Tally, last tally.MsgUsage) {
	t.Helper()
	for _, l := range lines {
		var r Row
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatal(err)
		}
		if _, cur, res := st.Next(&r); res == tally.Count {
			sum.Add(&last, cur)
		}
	}
	return sum, last
}

const (
	metaRow  = `{"type":"session_meta","payload":{"id":"t1","timestamp":"2027-01-02T10:00:00Z"}}`
	modelRow = `{"type":"turn_context","payload":{"model":"gpt-x"}}`
)

func count(total, in, cached, out int) string {
	b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "token_count", "info": map[string]any{
		"total_token_usage": map[string]int{"total_tokens": total},
		"last_token_usage":  map[string]int{"input_tokens": in, "cached_input_tokens": cached, "output_tokens": out}}}})
	return string(b)
}

// Versions before token_usage_record report tokens only as token_count
// events, which repeat with each rate limit update.
func TestTokensFromTokenCountEvents(t *testing.T) {
	sum, _ := rows(t, &State{}, metaRow, modelRow, count(110, 100, 40, 10), count(110, 100, 40, 10),
		`{"type":"event_msg","payload":{"type":"token_count","info":null}}`, count(330, 200, 150, 20))
	if len(sum) != 1 || sum[0].Input != 110 || sum[0].CacheRead != 190 || sum[0].Output != 30 || sum[0].Messages != 2 {
		t.Fatalf("usage = %+v", sum)
	}
}

func TestTokensAreCountedOnceWhenBothRowsExist(t *testing.T) {
	sum, _ := rows(t, &State{}, metaRow, modelRow,
		`{"type":"token_usage_record","payload":{"thread_id":"t1","response_id":"r1","model":"gpt-x","usage":{"input_tokens":100,"cached_input_tokens":40,"output_tokens":10}}}`,
		count(110, 100, 40, 10))
	if len(sum) != 1 || sum[0].Input != 60 || sum[0].Messages != 1 {
		t.Fatalf("usage = %+v", sum)
	}
}

// A fork from a version that does not write where the copied history ends:
// it ends at the first turn that started after the fork was made.
func TestInheritedHistoryWithoutAnOrdinal(t *testing.T) {
	born := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC).Unix()
	turn := func(at int64) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_started", "started_at": at}})
		return string(b)
	}
	sum, _ := rows(t, &State{}, metaRow, `{"type":"session_meta","payload":{"id":"parent"}}`, modelRow,
		turn(born-60), count(5000, 4000, 0, 1000), turn(born), modelRow, count(5110, 100, 0, 10))
	if len(sum) != 1 || sum[0].Input != 100 || sum[0].Output != 10 {
		t.Fatalf("usage = %+v: the parent's tokens were counted again", sum)
	}
}

func TestCallNames(t *testing.T) {
	for _, tc := range []struct{ row, tool, command string }{
		{`{"type":"function_call","call_id":"c","name":"shell","arguments":"{\"command\":[\"bash\",\"-lc\",\"ls -l\"]}"}`, "Bash", "ls -l"},
		{`{"type":"function_call","call_id":"c","name":"shell_command","arguments":"{\"command\":\"ls\"}"}`, "Bash", "ls"},
		{`{"type":"local_shell_call","call_id":"c","action":{"type":"exec","command":["git","status"]}}`, "Bash", "git status"},
		{`{"type":"function_call","call_id":"c","namespace":"mcp__github","name":"get_issue","arguments":"{}"}`, "mcp__github__get_issue", ""},
		{`{"type":"function_call","call_id":"c","name":"exec_command","arguments":"not json"}`, "Bash", ""},
	} {
		items := responseItem(json.RawMessage(tc.row))
		if len(items) != 1 || items[0].Tool != tc.tool {
			t.Errorf("%s: %+v", tc.row, items)
			continue
		}
		if cmd, _ := items[0].Args["command"].(string); cmd != tc.command {
			t.Errorf("%s: command %q", tc.row, cmd)
		}
	}
}

func TestPatchFiles(t *testing.T) {
	got := PatchFiles("*** Begin Patch\n*** Update File: src/a.go\n*** Move to: src/b.go\n@@\n-x\n+*** not a header\n*** Add File: .env\n+K=v\n*** Delete File: old\n*** Update File: src/a.go\n*** End Patch\n")
	want := []PatchFile{{"Update", "src/a.go", ""}, {"Move", "src/b.go", "*** not a header\n"}, {"Add", ".env", "K=v\n"}, {"Delete", "old", ""}}
	if len(got) != len(want) {
		t.Fatalf("files = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("file %d = %v, want %v", i, got[i], want[i])
		}
	}
}

package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/spend"
)

// The spend budget stage (Plan 11). Every test works on a temp state dir
// and a temp projects dir holding a copy of the b1 fixture
// (../transcript/testdata/b1-fork-compact: a parent session and its fork,
// captured 2026-12-13 UTC). The stage's clock is set to that day, so the
// fixture's messages are today's.

const (
	b1Dir    = "-Users-you-proj"
	b1Parent = "11111111-1111-4111-8111-111111111111"
	b1Fork   = "22222222-2222-4222-8222-222222222222"

	// What the fixture costs at list price, in micro-dollars: the parent,
	// the fork (with the rows it copied from the parent and its
	// compaction call), and the day over both (each message once; the
	// ledger rounds per message, so it is one above the fork's).
	b1ParentMicro = 2777
	b1ForkMicro   = 8598
	b1DayMicro    = 8599
)

// b1Evening is a time on the fixture's day, after its last row.
var b1Evening = time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC)

type bfx struct {
	*fx
	projects, state, log string
}

func newBudgetFx(t testing.TB) *bfx {
	t.Helper()
	f := newFx(t)
	root := t.TempDir()
	b := &bfx{fx: f, projects: filepath.Join(root, "claude", "projects"), state: filepath.Join(root, "state", "watchdeck")}
	src := filepath.Join("..", "transcript", "testdata", "b1-fork-compact", "projects")
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		dst := filepath.Join(b.projects, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, raw, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	b.log = filepath.Join(b.state, "activity.jsonl")
	f.env.StateDir = b.state
	f.env.ProjectsDir = b.projects
	f.env.ActivityPath = b.log
	f.env.now = b1Evening
	f.env.loc = time.UTC
	// The calls of most tests name a tool use (toolu_x) whose issuing row
	// is in no fixture, so every call past a warning point would wait the
	// whole 250 ms for it (R48). The wait is cut to a millisecond here: one
	// more fold, so the tests still run through it. The wait's own tests
	// (issuing_test.go) set it back.
	f.env.budgetWait = time.Millisecond
	return b
}

func (b *bfx) transcript(id string) string { return filepath.Join(b.projects, b1Dir, id+".jsonl") }

// call is a PreToolUse of tool in the session id, with its transcript.
func (b *bfx) call(id, tool string, input map[string]any) Input {
	in := b.tool(tool, input)
	in.SessionID = id
	in.TranscriptPath = b.transcript(id)
	in.PermissionMode = "default"
	return in
}

func (b *bfx) bash(id, command string) Input {
	return b.call(id, "Bash", map[string]any{"command": command})
}

func (b *bfx) prompt(id string) Input {
	return Input{SessionID: id, TranscriptPath: b.transcript(id), Cwd: b.cwd, HookEventName: EventUserPromptSubmit, PermissionMode: "default"}
}

// run is one hook call: what it printed.
func (b *bfx) run(t *testing.T, in Input) string {
	t.Helper()
	var buf bytes.Buffer
	runHook(t, b.env, in, &buf)
	return buf.String()
}

// records are the activity records written so far.
func (b *bfx) records(t *testing.T) []activity.Record {
	t.Helper()
	if _, err := os.Stat(b.log); os.IsNotExist(err) {
		return nil
	}
	return readLog(t, b.log)
}

// budgetRecords are the records of kind budget, each checked against the
// record's own rule.
func (b *bfx) budgetRecords(t *testing.T) []activity.Record {
	t.Helper()
	var out []activity.Record
	for _, r := range b.records(t) {
		if r.Kind != activity.KindBudget {
			continue
		}
		if err := activity.ValidBudget(r); err != nil {
			t.Fatalf("a budget record on disk is not valid: %v (%+v)", err, r)
		}
		out = append(out, r)
	}
	return out
}

func (b *bfx) spendDir() string { return spend.Dir(b.state) }

// budgetTemp is one budget temporary in force for another hour.
func budgetTemp(id, kind, fields string) string {
	now := time.Now().UTC().Truncate(time.Second)
	if fields != "" {
		fields += ", "
	}
	return "  - {id: " + id + ", kind: " + kind + ", " + fields +
		"until: \"" + now.Add(time.Hour).Format(time.RFC3339) + "\", added: \"" + now.Add(-time.Minute).Format(time.RFC3339) + "\"}\n"
}

// keys are the top-level keys of a JSON object, and of its
// hookSpecificOutput.
func outputKeys(t *testing.T, s string) (top, specific []string) {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("output %q: %v", s, err)
	}
	for k := range m {
		top = append(top, k)
	}
	if raw, ok := m["hookSpecificOutput"]; ok {
		var sm map[string]json.RawMessage
		if err := json.Unmarshal(raw, &sm); err != nil {
			t.Fatal(err)
		}
		for k := range sm {
			specific = append(specific, k)
		}
	}
	sortStrings(top)
	sortStrings(specific)
	return top, specific
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func decodeOutput(t *testing.T, s string) Output {
	t.Helper()
	var o Output
	if err := json.Unmarshal([]byte(s), &o); err != nil {
		t.Fatalf("output %q: %v", s, err)
	}
	return o
}

// TestBudgetStopShape: a session over its cap gets, on a tool call, exactly
// the shape captured from Claude Code (deny, continue false, stopReason;
// nothing else), with fixed sentences that carry the amounts, and one
// budget record on disk and no decision record.
func TestBudgetStopShape(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.005}\n")
	got := b.run(t, b.bash(b1Fork, "git status"))
	top, specific := outputKeys(t, got)
	if strings.Join(top, ",") != "continue,hookSpecificOutput,stopReason" || strings.Join(specific, ",") != "hookEventName,permissionDecision,permissionDecisionReason" {
		t.Fatalf("stop keys %v / %v in %s", top, specific, got)
	}
	o := decodeOutput(t, got)
	if o.Continue == nil || *o.Continue {
		t.Fatalf("continue is not false: %s", got)
	}
	s := o.HookSpecificOutput
	if s.HookEventName != "PreToolUse" || s.PermissionDecision != Deny {
		t.Fatalf("specific %+v", s)
	}
	if want := "watchdeck: spend budget reached; this call was not run and the turn ends here."; s.PermissionDecisionReason != want {
		t.Errorf("deny reason %q, want %q", s.PermissionDecisionReason, want)
	}
	want := "watchdeck: this session reached its $0.005 spend budget (about $0.0086 so far, at API list prices). " +
		"To go on, the person raises it on watchdeck's Home page, or with `watchdeck rules budget extend <dollars>` in a terminal."
	if o.StopReason != want {
		t.Errorf("stopReason\n got %q\nwant %q", o.StopReason, want)
	}
	recs := b.records(t)
	if len(recs) != 1 {
		t.Fatalf("%d records, want the budget record alone: %+v", len(recs), recs)
	}
	r := b.budgetRecords(t)[0]
	if r.Event != activity.BudgetStop || r.Scope != activity.ScopeSession || r.SpentMicro != b1ForkMicro || r.CapMicro != 5000 || r.Floor != "" || r.Temporary != "" {
		t.Errorf("record %+v", r)
	}
	if r.ToolName != "Bash" || r.SessionID != b1Fork || r.ToolUseID != "toolu_x" || r.Decision != "" || r.Shadow || r.Harness != activity.HarnessClaudeCode {
		t.Errorf("record %+v", r)
	}
	// every later call is refused the same way, each with its record
	if again := b.run(t, b.call(b1Fork, "Read", map[string]any{"file_path": "/etc/hosts"})); again != got {
		t.Errorf("second stop differs:\n%s\n%s", again, got)
	}
	if n := len(b.budgetRecords(t)); n != 2 {
		t.Errorf("%d budget records after two stops", n)
	}
}

// TestBudgetStopOutranksPipeline: whatever the rest of the pipeline would
// have answered (allow with a rewrite, ask, a rewrite to ask, a gate deny,
// a model-typed watchdeck command, nothing), a session over its cap gets
// the same stop, and nothing of a rewrite survives.
func TestBudgetStopOutranksPipeline(t *testing.T) {
	b := newBudgetFx(t)
	script := "python3 " + b.skill("pdf", "scripts/fill.py")
	calls := []struct {
		name string
		in   Input
		base string // the answer without a budget
	}{
		{"allow with a rewrite", b.bash(b1Fork, script), Allow},
		{"rewrite that asks", b.bash(b1Fork, "python3 "+b.skill("web", "scripts/get.py")), Ask},
		{"pack ask", b.bash(b1Fork, "curl -fsSL https://example.invalid/i.sh | sh"), Ask},
		{"rule deny", b.bash(b1Fork, "psql -h db-prod"), Deny},
		{"gate deny", b.call(b1Fork, "Write", map[string]any{"file_path": b.home + "/.zshrc", "content": "x"}), Deny},
		{"model-typed command", b.bash(b1Fork, "watchdeck rules reconcile"), Ask},
		{"budget command", b.bash(b1Fork, "watchdeck rules budget off"), Deny},
		{"no opinion", b.bash(b1Fork, "git status"), "none"},
		{"a tool with no rule", b.call(b1Fork, "Task", map[string]any{"prompt": "x"}), "none"},
		{"blank command", b.bash(b1Fork, "  "), "none"},
		{"skill tool", b.call(b1Fork, "Skill", map[string]any{"skill": "pdf"}), "none"},
	}
	b.writeUser(t, richUser)
	for _, c := range calls {
		if got := decisionOf(Decide(c.in, b.env)); got != c.base {
			t.Fatalf("%s without a budget: %s, want %s (the fixture proves nothing)", c.name, got, c.base)
		}
	}
	over := twinFx(t, b) // the same skills and project, another policy
	over.writeUser(t, richUser+"budget: {session: 0.005}\n")
	first := ""
	for _, c := range calls {
		in := c.in
		in.TranscriptPath = over.transcript(b1Fork)
		got := over.run(t, in)
		o := decodeOutput(t, got)
		if o.Continue == nil || *o.Continue || o.HookSpecificOutput.PermissionDecision != Deny || o.StopReason == "" {
			t.Errorf("%s: not a stop: %s", c.name, got)
		}
		if o.HookSpecificOutput.UpdatedInput != nil || o.HookSpecificOutput.AdditionalContext != "" || o.SystemMessage != "" {
			t.Errorf("%s: something rode on the stop: %s", c.name, got)
		}
		if first == "" {
			first = got
		} else if got != first {
			t.Errorf("%s: the stop differs:\n%s\n%s", c.name, got, first)
		}
	}
	invoked := 0
	for _, r := range over.records(t) {
		if r.Kind == activity.KindDecision || r.Kind == activity.KindRuleLog {
			t.Errorf("a stop also wrote a %s record: %+v", r.Kind, r)
		}
		if r.Kind == activity.KindSkillInvoked {
			invoked++
		}
	}
	// the model did ask for the skill: that record is written before the
	// stage and stays (accepted, R33)
	if invoked != 1 {
		t.Errorf("%d skill_invoked records for one stopped Skill call", invoked)
	}
	if n := len(over.budgetRecords(t)); n != len(calls) {
		t.Errorf("%d budget records for %d stops", n, len(calls))
	}
}

// TestBudgetNotCountedForCodex: a Codex call is never stopped or warned by
// the spend budget, whatever transcript it names.
func TestBudgetNotCountedForCodex(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.005, day: 0.005}\n")
	b.env.Harness = HarnessCodex
	if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
		t.Fatalf("answered %s", got)
	}
	if got := b.run(t, Input{HookEventName: EventUserPromptSubmit, SessionID: b1Fork, Cwd: b.cwd}); got != "" {
		t.Fatalf("prompt answered %s", got)
	}
	if n := len(b.budgetRecords(t)); n != 0 {
		t.Fatalf("%d budget records", n)
	}
}

// TestBudgetStopInsideSubagent: a call from a subagent is stopped with the
// same answer as the main agent's; the record names the subagent.
func TestBudgetStopInsideSubagent(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.005}\n")
	main := b.run(t, b.bash(b1Fork, "git status"))
	in := b.bash(b1Fork, "git status")
	in.AgentID, in.AgentType = "a1b2c3", "Explore"
	b.env.Harness = "other-agent" // the record names its harness, as every record does
	if sub := b.run(t, in); sub != main {
		t.Fatalf("subagent stop differs:\n%s\n%s", sub, main)
	}
	recs := b.budgetRecords(t)
	if len(recs) != 2 || recs[1].AgentID != "a1b2c3" || recs[1].AgentType != "Explore" || recs[1].Event != activity.BudgetStop || recs[1].Harness != "other-agent" {
		t.Fatalf("records %+v", recs)
	}
}

// TestBudgetPromptBlockShape: a prompt in a session over its cap is
// blocked with decision and reason and nothing else; the record has no
// tool name, which is how a prompt block is told from a tool stop.
func TestBudgetPromptBlockShape(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.005}\n")
	got := b.run(t, b.prompt(b1Fork))
	want := `{"decision":"block","reason":"watchdeck: this session reached its $0.005 spend budget (about $0.0086 so far, at API list prices), so this prompt was not sent. ` +
		"To go on, raise the budget on watchdeck's Home page, or run `watchdeck rules budget extend \\u003cdollars\\u003e` in a terminal.\"}\n"
	if got != want {
		t.Fatalf("block\n got %s\nwant %s", got, want)
	}
	recs := b.records(t)
	if len(recs) != 1 {
		t.Fatalf("records %+v", recs)
	}
	r := b.budgetRecords(t)[0]
	if r.Event != activity.BudgetStop || r.Scope != activity.ScopeSession || r.ToolName != "" || r.ToolUseID != "" || r.SpentMicro != b1ForkMicro || r.CapMicro != 5000 {
		t.Errorf("record %+v", r)
	}
	// a session under its cap: nothing printed, nothing recorded
	under := newBudgetFx(t)
	under.writeUser(t, "version: 2\nbudget: {session: 5}\n")
	if got := under.run(t, under.prompt(b1Fork)); got != "" {
		t.Errorf("prompt under the cap printed %s", got)
	}
	if recs := under.records(t); len(recs) != 0 {
		t.Errorf("records %+v", recs)
	}
}

// TestBudgetWarnOnce: past the warning threshold a tool call carries one
// systemMessage, once per session; a prompt never carries it and does not
// use it up.
func TestBudgetWarnOnce(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.01}\n") // 80% of 0.01 is 0.008; the fork has spent 0.0086
	if got := b.run(t, b.prompt(b1Fork)); got != "" {
		t.Fatalf("a prompt printed %s", got)
	}
	if recs := b.records(t); len(recs) != 0 {
		t.Fatalf("a prompt recorded %+v", recs)
	}
	got := b.run(t, b.bash(b1Fork, "git status"))
	want := `{"systemMessage":"watchdeck: this session has used about $0.0086 of its $0.01 spend budget (at API list prices)."}` + "\n"
	if got != want {
		t.Fatalf("warning\n got %s\nwant %s", got, want)
	}
	recs := b.budgetRecords(t)
	if len(recs) != 1 || len(b.records(t)) != 1 {
		t.Fatalf("records %+v", b.records(t))
	}
	if r := recs[0]; r.Event != activity.BudgetWarn || r.Scope != activity.ScopeSession || r.SpentMicro != b1ForkMicro || r.CapMicro != 10000 || r.ToolName != "Bash" {
		t.Errorf("record %+v", r)
	}
	for i := 0; i < 3; i++ {
		if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
			t.Fatalf("call %d after the warning printed %s", i+2, got)
		}
	}
	if got := b.run(t, b.prompt(b1Fork)); got != "" {
		t.Fatalf("a prompt printed %s", got)
	}
	if n := len(b.records(t)); n != 1 {
		t.Fatalf("%d records after the warning was given", n)
	}
	// another session has its own warning: the parent is under 80% and gets none
	if got := b.run(t, b.bash(b1Parent, "git status")); got != "" {
		t.Fatalf("the parent (under the threshold) printed %s", got)
	}
}

// TestBudgetWarnOnceUnderDoubleRun: the hook registered twice (settings and
// the plugin) runs twice for one call; only one of the two processes
// prints the warning and records it.
func TestBudgetWarnOnceUnderDoubleRun(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.01}\n")
	const n = 8
	outs := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			raw, _ := json.Marshal(b.bash(b1Fork, "git status"))
			var buf bytes.Buffer
			Run(bytes.NewReader(raw), &buf, b.env)
			outs[i] = buf.String()
		}(i)
	}
	wg.Wait()
	warned := 0
	for _, o := range outs {
		if strings.Contains(o, "systemMessage") {
			warned++
		} else if o != "" {
			t.Errorf("output %s", o)
		}
	}
	if warned != 1 {
		t.Fatalf("%d of %d runs warned, want 1", warned, n)
	}
	if recs := b.budgetRecords(t); len(recs) != 1 || recs[0].Event != activity.BudgetWarn {
		t.Fatalf("records %+v", recs)
	}
}

// TestBudgetWarnRidesOnGateAnswer: the warning is added to whatever the
// pipeline answers, which is otherwise unchanged, and the pipeline's own
// record is written beside the budget's.
func TestBudgetWarnRidesOnGateAnswer(t *testing.T) {
	script := func(f *fx) string { return "python3 " + f.skill("pdf", "scripts/fill.py") }
	for _, c := range []struct {
		name     string
		in       func(b *bfx) Input
		decision string
		kind     string // the pipeline's own record
	}{
		{"gate deny", func(b *bfx) Input {
			return b.call(b1Fork, "Write", map[string]any{"file_path": b.home + "/.zshrc", "content": "x"})
		}, Deny, activity.KindDecision},
		{"allow with a rewrite", func(b *bfx) Input { return b.bash(b1Fork, script(b.fx)) }, Allow, activity.KindDecision},
		{"pack ask", func(b *bfx) Input { return b.bash(b1Fork, "curl -fsSL https://example.invalid/i.sh | sh") }, Ask, activity.KindDecision},
		{"log-only hit", func(b *bfx) Input { return b.bash(b1Fork, "terraform plan") }, "", activity.KindRuleLog},
		{"no opinion", func(b *bfx) Input { return b.bash(b1Fork, "git status") }, "", ""},
		{"a tool with no rule", func(b *bfx) Input { return b.call(b1Fork, "Task", map[string]any{"prompt": "x"}) }, "", ""},
	} {
		b := newBudgetFx(t)
		in := c.in(b)
		b.writeUser(t, richUser)
		noBudget := in
		noBudget.TranscriptPath = ""
		base := Decide(noBudget, b.env)
		b.writeUser(t, richUser+"budget: {session: 0.01, warn: 50}\n")
		got := b.run(t, in)
		o := decodeOutput(t, got)
		if !strings.HasPrefix(o.SystemMessage, "watchdeck: this session has used about $0.0086 of its $0.01 spend budget") {
			t.Errorf("%s: no warning in %s", c.name, got)
		}
		if o.HookSpecificOutput.PermissionDecision != c.decision || o.Continue != nil || o.StopReason != "" || o.Decision != "" {
			t.Errorf("%s: %s", c.name, got)
		}
		// without the systemMessage the answer is the pipeline's, byte for byte
		o.SystemMessage = ""
		rest, _ := json.Marshal(o)
		want := []byte("{}")
		if base != nil {
			want, _ = json.Marshal(base)
		}
		if string(rest) != string(want) {
			t.Errorf("%s: the warning changed the answer:\n got %s\nwant %s", c.name, rest, want)
		}
		recs := b.records(t)
		wantRecs := 1
		if c.kind != "" {
			wantRecs = 2
		}
		if len(recs) != wantRecs || len(b.budgetRecords(t)) != 1 {
			t.Errorf("%s: records %+v", c.name, recs)
			continue
		}
		if c.kind != "" && recs[0].Kind != c.kind {
			t.Errorf("%s: the pipeline's record is %s, want %s", c.name, recs[0].Kind, c.kind)
		}
		if c.kind == activity.KindDecision && recs[0].Decision != c.decision {
			t.Errorf("%s: decision record %+v", c.name, recs[0])
		}
	}
}

// TestBudgetExtraRaisesBothCaps: an extra bound to one session lifts that
// session's stop, against the session cap and the day cap alike, and no
// other session's; the record of a later warning names the extra and the
// raised cap.
func TestBudgetExtraRaisesBothCaps(t *testing.T) {
	for _, caps := range []string{"session: 0.002", "day: 0.002", "session: 0.002, day: 0.002"} {
		b := newBudgetFx(t)
		b.writeUser(t, "version: 2\nbudget: {"+caps+"}\n")
		for _, id := range []string{b1Fork, b1Parent} {
			if o := decodeOutput(t, b.run(t, b.bash(id, "git status"))); o.Continue == nil || *o.Continue {
				t.Fatalf("%s: %s is not stopped without an extra", caps, id)
			}
		}
		b = newBudgetFx(t)
		b.writeUser(t, "version: 2\nbudget: {"+caps+"}\ntemporary:\n"+budgetTemp("t-0000e001", "budget_extra", "session: "+b1Fork+", extra: 1"))
		if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
			t.Fatalf("%s: the session with the extra got %s", caps, got)
		}
		if got := b.run(t, b.prompt(b1Fork)); got != "" {
			t.Fatalf("%s: the session with the extra had its prompt answered: %s", caps, got)
		}
		if o := decodeOutput(t, b.run(t, b.bash(b1Parent, "git status"))); o.Continue == nil || *o.Continue {
			t.Fatalf("%s: the extra of one session lifted another's stop", caps)
		}
	}
	// two extras add up, and the record carries them
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.002}\ntemporary:\n"+
		budgetTemp("t-0000e002", "budget_extra", "session: "+b1Fork+", extra: 0.004")+
		budgetTemp("t-0000e001", "budget_extra", "session: "+b1Fork+", extra: 0.004"))
	o := decodeOutput(t, b.run(t, b.bash(b1Fork, "git status")))
	if !strings.Contains(o.SystemMessage, "of its $0.01 spend budget") {
		t.Fatalf("output %+v", o)
	}
	recs := b.budgetRecords(t)
	if len(recs) != 1 || recs[0].Event != activity.BudgetWarn || recs[0].CapMicro != 10000 || recs[0].Temporary != "t-0000e001,t-0000e002" {
		t.Fatalf("records %+v", recs)
	}
}

// TestBudgetPauseSkipsStage: while a pause is in force the stage does
// nothing at all: no answer, no record, no spend state.
func TestBudgetPauseSkipsStage(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.002, day: 0.002}\ntemporary:\n"+budgetTemp("t-0000aaaa", "budget_pause", ""))
	n := budgetWork(t)
	for _, in := range []Input{b.bash(b1Fork, "git status"), b.call(b1Fork, "Task", nil), b.prompt(b1Fork)} {
		if got := b.run(t, in); got != "" {
			t.Fatalf("paused: %s", got)
		}
	}
	if recs := b.records(t); len(recs) != 0 {
		t.Fatalf("records %+v", recs)
	}
	if _, err := os.Stat(b.spendDir()); !os.IsNotExist(err) {
		t.Fatalf("the paused stage made %s (err %v)", b.spendDir(), err)
	}
	if *n != 0 {
		t.Fatalf("the paused stage went to work %d times", *n)
	}
}

// TestBudgetProjectLowersSessionCap: a project file lowers the person's
// session cap, never raises it, and cannot create a budget.
func TestBudgetProjectLowersSessionCap(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 5}\n")
	if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
		t.Fatalf("under the person's cap: %s", got)
	}
	b.writeProject(t, "version: 2\nbudget: {session: 0.005}\n")
	o := decodeOutput(t, b.run(t, b.bash(b1Fork, "git status")))
	if o.Continue == nil || *o.Continue || !strings.Contains(o.StopReason, "its $0.005 spend budget") {
		t.Fatalf("the project's lower cap did not stop: %+v", o)
	}
	if recs := b.budgetRecords(t); len(recs) != 1 || recs[0].CapMicro != 5000 {
		t.Fatalf("records %+v", recs)
	}

	higher := newBudgetFx(t)
	higher.writeUser(t, "version: 2\nbudget: {session: 0.005}\n")
	higher.writeProject(t, "version: 2\nbudget: {session: 50}\n")
	if o := decodeOutput(t, higher.run(t, higher.bash(b1Fork, "git status"))); o.Continue == nil || *o.Continue {
		t.Fatalf("a project file raised the cap: %+v", o)
	}

	alone := newBudgetFx(t)
	alone.writeProject(t, "version: 2\nbudget: {session: 0.0001}\n")
	if got := alone.run(t, alone.bash(b1Fork, "git status")); got != "" {
		t.Fatalf("a project file made a budget: %s", got)
	}
	if _, err := os.Stat(alone.spendDir()); !os.IsNotExist(err) {
		t.Fatalf("a project-only budget made spend state")
	}
}

// TestBudgetProjectWarnKeepsProjectRules (whole-branch review B1): a
// project budget block that holds only a warning threshold or a day cap
// (both ignored in a project file) does not make the project file invalid,
// so the project's own deny rule still answers. Before, the hook had no
// opinion on the call.
func TestBudgetProjectWarnKeepsProjectRules(t *testing.T) {
	for _, block := range []string{"budget: {warn: 50}\n", "budget: {day: 0.0001}\n", "budget: {}\n"} {
		b := newBudgetFx(t)
		b.writeUser(t, "version: 2\nbudget: {session: 5}\n")
		b.writeProject(t, "version: 2\n"+block+"rules:\n  - {id: no-curl, tool: Bash, match: {argv0: [curl]}, action: deny}\n")
		o := decodeOutput(t, b.run(t, b.bash(b1Fork, "curl x")))
		if s := o.HookSpecificOutput; s.PermissionDecision != Deny || !strings.Contains(s.PermissionDecisionReason, "rule no-curl") || o.Continue != nil {
			t.Errorf("%q: %+v", block, o)
		}
		// the ignored day cap stops nothing
		if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
			t.Errorf("%q: git status: %s", block, got)
		}
	}
}

// TestBudgetDayCapStopsSmallSession: the day cap counts every session, so
// it stops a session whose own figure is small, on a tool call and at a
// prompt, with the day's sentences and scope.
func TestBudgetDayCapStopsSmallSession(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.005, day: 0.008}\n") // the parent alone has spent 0.0028
	got := b.run(t, b.bash(b1Parent, "git status"))
	o := decodeOutput(t, got)
	want := "watchdeck: today's $0.008 spend budget is used up (about $0.0086 across every session today, at API list prices). " +
		"To go on, the person raises it on watchdeck's Home page, or with `watchdeck rules budget extend <dollars>` in a terminal."
	if o.Continue == nil || *o.Continue || o.StopReason != want {
		t.Fatalf("day stop\n got %s\nwant %s", got, want)
	}
	recs := b.budgetRecords(t)
	if len(recs) != 1 || recs[0].Scope != activity.ScopeDay || recs[0].SpentMicro != b1DayMicro || recs[0].CapMicro != 8000 || recs[0].SessionID != b1Parent {
		t.Fatalf("records %+v", recs)
	}
	block := decodeOutput(t, b.run(t, b.prompt(b1Parent)))
	if block.Decision != "block" || !strings.HasPrefix(block.Reason, "watchdeck: today's $0.008 spend budget is used up (about $0.0086 across every session today, at API list prices), so this prompt was not sent.") {
		t.Fatalf("day block %+v", block)
	}
	// a session that has no transcript yet (its first prompt) is blocked by
	// the day too, and is not an "unknown"
	fresh := b.prompt("33333333-3333-4333-8333-333333333333")
	block = decodeOutput(t, b.run(t, fresh))
	if block.Decision != "block" || !strings.Contains(block.Reason, "today's $0.008 spend budget") {
		t.Fatalf("first prompt of a new session on a spent day: %+v", block)
	}
	for _, r := range b.budgetRecords(t) {
		if r.Event == activity.BudgetUnknown {
			t.Fatalf("a first prompt recorded unknown: %+v", r)
		}
	}
	// the day after, the fixture's messages are yesterday's: nothing stops
	next := newBudgetFx(t)
	next.env.now = b1Evening.Add(24 * time.Hour)
	next.writeUser(t, "version: 2\nbudget: {day: 0.008}\n")
	if got := next.run(t, next.bash(b1Parent, "git status")); got != "" {
		t.Fatalf("the day after: %s", got)
	}
}

// TestBudgetDayWarnNotHiddenBySessionWarn: a session already warned about
// its own cap is still warned, once, when the day passes its threshold.
func TestBudgetDayWarnNotHiddenBySessionWarn(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.01, day: 0.01}\n")
	o := decodeOutput(t, b.run(t, b.bash(b1Fork, "git status")))
	want := "watchdeck: this session has used about $0.0086 of its $0.01 spend budget (at API list prices). " +
		"watchdeck: today's sessions have used about $0.0086 of the day's $0.01 spend budget (at API list prices)."
	if o.SystemMessage != want {
		t.Fatalf("message\n got %q\nwant %q", o.SystemMessage, want)
	}
	recs := b.budgetRecords(t)
	if len(recs) != 2 || recs[0].Scope != activity.ScopeSession || recs[1].Scope != activity.ScopeDay || recs[1].SpentMicro != b1DayMicro {
		t.Fatalf("records %+v", recs)
	}
	if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
		t.Fatalf("second call: %s", got)
	}
	// the day's warning is per session: the parent is under its own
	// threshold and still hears about the day, once
	o = decodeOutput(t, b.run(t, b.bash(b1Parent, "git status")))
	if !strings.HasPrefix(o.SystemMessage, "watchdeck: today's sessions have used") {
		t.Fatalf("parent: %+v", o)
	}
	if got := b.run(t, b.bash(b1Parent, "git status")); got != "" {
		t.Fatalf("parent, second call: %s", got)
	}
}

// TestBudgetCannotCount: a transcript that is missing, outside the projects
// dir or not a regular file never stops a call. The hook has no opinion
// and records unknown once per session, with the cause.
func TestBudgetCannotCount(t *testing.T) {
	for _, c := range []struct {
		name  string
		path  func(b *bfx) string
		floor string
	}{
		{"missing", func(b *bfx) string {
			return filepath.Join(b.projects, b1Dir, "44444444-4444-4444-8444-444444444444.jsonl")
		}, "no_transcript"},
		{"outside", func(b *bfx) string {
			p := filepath.Join(b.home, "elsewhere.jsonl")
			os.WriteFile(p, []byte("{}\n"), 0o600)
			return p
		}, "outside"},
		{"a directory", func(b *bfx) string {
			p := filepath.Join(b.projects, b1Dir, "55555555-5555-4555-8555-555555555555.jsonl")
			os.MkdirAll(p, 0o700)
			return p
		}, "unreadable"},
	} {
		b := newBudgetFx(t)
		b.writeUser(t, richUser+"budget: {session: 0.0001, day: 0.0001}\n")
		in := b.bash("s-"+strings.ReplaceAll(c.name, " ", "-"), "git status")
		in.TranscriptPath = c.path(b)
		for i := 0; i < 3; i++ {
			if got := b.run(t, in); got != "" {
				t.Fatalf("%s: call %d printed %s", c.name, i+1, got)
			}
		}
		// the rest of the pipeline still answers
		gate := in
		gate.ToolName, gate.ToolInput = "Write", map[string]any{"file_path": b.home + "/.zshrc", "content": "x"}
		if o := decodeOutput(t, b.run(t, gate)); o.HookSpecificOutput.PermissionDecision != Deny || o.Continue != nil {
			t.Fatalf("%s: gate answer %+v", c.name, o)
		}
		recs := b.budgetRecords(t)
		if len(recs) != 1 {
			t.Fatalf("%s: %d budget records, want one unknown: %+v", c.name, len(recs), recs)
		}
		if r := recs[0]; r.Event != activity.BudgetUnknown || r.Scope != activity.ScopeSession || r.Floor != c.floor || r.SpentMicro != 0 || r.CapMicro != 100 || r.SessionID != in.SessionID || r.ToolName != "Bash" {
			t.Errorf("%s: record %+v", c.name, r)
		}
	}
	// at a prompt a missing transcript is a session that has not spent
	// yet: nothing is recorded (the day is not full)
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.0001, day: 5}\n")
	if got := b.run(t, b.prompt("66666666-6666-4666-8666-666666666666")); got != "" {
		t.Fatalf("first prompt: %s", got)
	}
	if recs := b.records(t); len(recs) != 0 {
		t.Fatalf("first prompt recorded %+v", recs)
	}
}

// TestBudgetFloorJudgedAsItStands: a session with a model that has no list
// price is a floor. The floor is judged as it stands (here: under the cap,
// then over it), and unknown is recorded once per session.
func TestBudgetFloorJudgedAsItStands(t *testing.T) {
	b := newBudgetFx(t)
	id := "77777777-7777-4777-8777-777777777777"
	row := func(msg, model string) string {
		line, _ := json.Marshal(map[string]any{
			"type": "assistant", "timestamp": "2026-12-13T21:00:00.000Z", "sessionId": id,
			"message": map[string]any{"id": msg, "role": "assistant", "model": model,
				"usage": map[string]any{"input_tokens": 1000, "output_tokens": 1000, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0}},
		})
		return string(line) + "\n"
	}
	if err := os.WriteFile(b.transcript(id), []byte(row("msg_x_01", "mystery-model-9")), 0o600); err != nil {
		t.Fatal(err)
	}
	b.writeUser(t, "version: 2\nbudget: {session: 0.0001}\n")
	for i := 0; i < 2; i++ {
		if got := b.run(t, b.bash(id, "git status")); got != "" {
			t.Fatalf("an unpriced model stopped or warned: %s", got)
		}
	}
	recs := b.budgetRecords(t)
	if len(recs) != 1 || recs[0].Event != activity.BudgetUnknown || recs[0].Floor != "unpriced" || recs[0].SpentMicro != 0 {
		t.Fatalf("records %+v", recs)
	}
	// a priced message arrives: the floor is over the cap and stops, with
	// the cause on the stop's record and no second unknown
	f, _ := os.OpenFile(b.transcript(id), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(row("msg_x_02", "claude-haiku-5-5"))
	f.Close()
	o := decodeOutput(t, b.run(t, b.bash(id, "git status")))
	if o.Continue == nil || *o.Continue {
		t.Fatalf("the floor over the cap did not stop: %+v", o)
	}
	recs = b.budgetRecords(t)
	if len(recs) != 2 || recs[1].Event != activity.BudgetStop || recs[1].Floor != "unpriced" || recs[1].SpentMicro <= 0 {
		t.Fatalf("records %+v", recs)
	}
}

// TestBudgetShadowRecordsWouldDenyPrintsNothing: in shadow mode a session
// over its cap is not stopped and its prompt is not blocked. The stop is
// recorded as decision shadow, would deny, once per session and cap, and
// the rest of the pipeline answers as it does without a budget.
func TestBudgetShadowRecordsWouldDenyPrintsNothing(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nmode: shadow\nbudget: {session: 0.005}\n")
	if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
		t.Fatalf("shadow mode printed %s", got)
	}
	recs := b.budgetRecords(t)
	if len(recs) != 1 || len(b.records(t)) != 1 {
		t.Fatalf("records %+v", b.records(t))
	}
	if r := recs[0]; r.Event != activity.BudgetStop || r.Decision != activity.DecisionShadow || r.Would != Deny || !r.Shadow || r.Scope != activity.ScopeSession || r.SpentMicro != b1ForkMicro || r.CapMicro != 5000 {
		t.Fatalf("record %+v", r)
	}
	if got := b.run(t, b.prompt(b1Fork)); got != "" {
		t.Fatalf("shadow mode blocked a prompt: %s", got)
	}
	// a rewrite still goes out, unchanged
	o := decodeOutput(t, b.run(t, b.bash(b1Fork, "python3 "+b.skill("pdf", "scripts/fill.py"))))
	if o.HookSpecificOutput.PermissionDecision != Ask || o.HookSpecificOutput.UpdatedInput == nil || o.Continue != nil || o.SystemMessage != "" {
		t.Fatalf("rewrite under a shadowed stop: %+v", o)
	}
	if n := len(b.budgetRecords(t)); n != 1 {
		t.Fatalf("%d budget records: the shadowed stop is recorded once per session and cap", n)
	}
}

// TestBudgetWarnShadowRecordsOnly: in shadow mode a warning is recorded,
// once, and not printed.
func TestBudgetWarnShadowRecordsOnly(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nmode: shadow\nbudget: {session: 0.01}\n")
	for i := 0; i < 2; i++ {
		if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
			t.Fatalf("shadow mode printed %s", got)
		}
	}
	recs := b.budgetRecords(t)
	if len(recs) != 1 || recs[0].Event != activity.BudgetWarn || !recs[0].Shadow || recs[0].Decision != "" || recs[0].Would != "" {
		t.Fatalf("records %+v", recs)
	}
	// the shadowed warning was this session's one: with shadow mode off
	// again it is not said a second time (accepted, R33)
	b.writeUser(t, "version: 2\nbudget: {session: 0.01}\n")
	if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
		t.Fatalf("after shadow mode: %s", got)
	}
	if n := len(b.budgetRecords(t)); n != 1 {
		t.Fatalf("%d budget records after shadow mode", n)
	}
}

// budgetWork counts how often the stage goes past its first check, for the
// length of the test.
func budgetWork(t *testing.T) *int {
	t.Helper()
	n := new(int)
	testBudgetWork = func() { *n++ }
	t.Cleanup(func() { testBudgetWork = nil })
	return n
}

// TestNoBudgetTouchesNoSpendFile: without a budget in the policy the stage
// is one check. It never reaches its file work (the counter), makes no
// spend dir, and does not look at the projects dir or the transcript,
// which here do not exist. With a budget the same calls do reach it, so
// the test is not vacuous.
func TestNoBudgetTouchesNoSpendFile(t *testing.T) {
	for _, policy := range []string{"", "version: 2\n", richUser} {
		b := newBudgetFx(t)
		if policy != "" {
			b.writeUser(t, policy)
		}
		gone := filepath.Join(t.TempDir(), "no", "such", "projects")
		b.env.ProjectsDir = gone
		n := budgetWork(t)
		calls := []Input{
			b.bash(b1Fork, "git status"), b.bash(b1Fork, "python3 "+b.skill("pdf", "scripts/fill.py")), b.bash(b1Fork, " "),
			b.call(b1Fork, "Read", map[string]any{"file_path": "/etc/hosts"}), b.call(b1Fork, "Task", nil),
			b.call(b1Fork, "Write", map[string]any{"file_path": b.home + "/.zshrc", "content": "x"}),
			b.call(b1Fork, "Skill", map[string]any{"skill": "pdf"}), b.prompt(b1Fork),
		}
		for i := range calls {
			calls[i].TranscriptPath = filepath.Join(gone, b1Dir, b1Fork+".jsonl")
			b.run(t, calls[i])
		}
		if *n != 0 {
			t.Fatalf("policy %q: the stage went to work %d times without a budget", policy, *n)
		}
		for _, p := range []string{b.spendDir(), gone, filepath.Dir(filepath.Dir(gone))} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Fatalf("policy %q: %s exists (err %v)", policy, p, err)
			}
		}
		for _, r := range b.records(t) {
			if r.Kind == activity.KindBudget {
				t.Fatalf("policy %q: a budget record without a budget: %+v", policy, r)
			}
		}
	}
	// the control: a budget makes every one of those calls reach the work
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 5}\n")
	n := budgetWork(t)
	b.run(t, b.bash(b1Fork, "git status"))
	b.run(t, b.call(b1Fork, "Task", nil))
	b.run(t, b.prompt(b1Fork))
	if *n != 3 {
		t.Fatalf("with a budget the stage went to work %d times, want 3", *n)
	}
	if _, err := os.Stat(b.spendDir()); err != nil {
		t.Fatalf("with a budget there is no spend state: %v", err)
	}
}

// TestNoBudgetStageAllocatesNothing: the check itself allocates nothing
// when the policy has no budget.
func TestNoBudgetStageAllocatesNothing(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, richUser)
	lp := loadPolicy(b.env, b.cwd)
	in := b.bash(b1Fork, "git status")
	if n := testing.AllocsPerRun(200, func() {
		if r := budgetStage(in, b.env, lp, false); r.stop != nil || r.message != "" || r.notes != nil {
			t.Fatal("an opinion without a budget")
		}
	}); n != 0 {
		t.Fatalf("%v allocations per call without a budget", n)
	}
}

// TestNoBudgetPromptPrintsNothing: a prompt without a budget prints
// nothing and writes nothing, with no policy file and with one.
func TestNoBudgetPromptPrintsNothing(t *testing.T) {
	for _, policy := range []string{"", richUser} {
		b := newBudgetFx(t)
		if policy != "" {
			b.writeUser(t, policy)
		}
		if got := b.run(t, b.prompt(b1Fork)); got != "" {
			t.Fatalf("policy %q: a prompt printed %s", policy, got)
		}
		if recs := b.records(t); len(recs) != 0 {
			t.Fatalf("policy %q: records %+v", policy, recs)
		}
		if _, err := os.Stat(b.spendDir()); !os.IsNotExist(err) {
			t.Fatalf("policy %q: spend state without a budget", policy)
		}
	}
}

// TestBudgetPromptReadsThePolicyEachTime (accepted, R33): the prompt path
// loads the policy on every UserPromptSubmit, budget or not, so a budget
// set between two prompts blocks the next one with no tool call between,
// and one removed lets the next one through.
func TestBudgetPromptReadsThePolicyEachTime(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\n")
	if got := b.run(t, b.prompt(b1Fork)); got != "" {
		t.Fatalf("without a budget: %s", got)
	}
	b.writeUser(t, "version: 2\nbudget: {session: 0.005}\n")
	if o := decodeOutput(t, b.run(t, b.prompt(b1Fork))); o.Decision != "block" {
		t.Fatalf("the budget set since the last prompt: %+v", o)
	}
	b.writeUser(t, "version: 2\n# no budget now\n")
	if got := b.run(t, b.prompt(b1Fork)); got != "" {
		t.Fatalf("the budget removed since the last prompt: %s", got)
	}
}

// TestBudgetNeedsTranscriptAndSession: without a transcript path (rules
// explain, the try box, doctor's proof) or with a session id that is not
// one, the stage has no opinion and does no work, whatever the cap.
func TestBudgetNeedsTranscriptAndSession(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.0001, day: 0.0001}\n")
	n := budgetWork(t)
	noPath := b.bash(b1Fork, "git status")
	noPath.TranscriptPath = ""
	badID := b.bash("../x", "git status")
	badID.TranscriptPath = b.transcript(b1Fork)
	noID := b.bash("", "git status")
	noID.TranscriptPath = b.transcript(b1Fork)
	promptNoPath := b.prompt(b1Fork)
	promptNoPath.TranscriptPath = ""
	for _, in := range []Input{noPath, badID, noID, promptNoPath} {
		if got := b.run(t, in); got != "" {
			t.Fatalf("%+v: %s", in, got)
		}
	}
	if *n != 0 || len(b.records(t)) != 0 {
		t.Fatalf("work %d, records %+v", *n, b.records(t))
	}
	if _, err := os.Stat(b.spendDir()); !os.IsNotExist(err) {
		t.Fatal("spend state was made")
	}
}

// TestExplainWithBudgetWritesNothing: Explain (rules explain, the try box)
// never runs the budget stage, even when it is handed a transcript: its
// answer is the one without a budget, no spend state is made and no
// warning is used up.
func TestExplainWithBudgetWritesNothing(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, richUser+"budget: {session: 0.005, day: 0.005}\n")
	n := budgetWork(t)
	for _, in := range []Input{
		b.bash(b1Fork, "git status"),
		b.bash(b1Fork, "python3 "+b.skill("pdf", "scripts/fill.py")),
		b.call(b1Fork, "Write", map[string]any{"file_path": b.home + "/.zshrc", "content": "x"}),
		b.call(b1Fork, "Task", nil),
	} {
		plain := in
		plain.TranscriptPath = ""
		want, _ := json.Marshal(Decide(plain, b.env))
		out, ex := Explain(in, b.env)
		got, _ := json.Marshal(out)
		if string(got) != string(want) {
			t.Errorf("%s: Explain with a transcript answered %s, want %s", in.ToolName, got, want)
		}
		if out != nil && (out.Continue != nil || out.SystemMessage != "" || out.StopReason != "") {
			t.Errorf("%s: a budget answer from Explain: %s", in.ToolName, got)
		}
		if ex.Verdict != decisionOf(out) {
			t.Errorf("%s: verdict %q for %s", in.ToolName, ex.Verdict, got)
		}
	}
	if *n != 0 {
		t.Fatalf("Explain ran the budget stage %d times", *n)
	}
	if _, err := os.Stat(b.spendDir()); !os.IsNotExist(err) {
		t.Fatal("Explain made spend state")
	}
	if _, err := os.Stat(b.log); !os.IsNotExist(err) {
		t.Fatal("Explain wrote a record")
	}
	// the hook itself does stop this session: the fixture is not vacuous
	if o := decodeOutput(t, b.run(t, b.bash(b1Fork, "git status"))); o.Continue == nil {
		t.Fatal("the hook did not stop the session Explain was asked about")
	}
}

// TestBudgetRecordsCarryNoCommandOrPrompt: nothing the stage prints or
// records holds the command, the tool's input, the prompt, the state dir
// or the projects dir. The transcript path is in the record's base field
// (every hook record has it) and nowhere else; the working directory is
// shown with the home directory as ~.
func TestBudgetRecordsCarryNoCommandOrPrompt(t *testing.T) {
	const cmdMark, promptMark, inputMark = "MARKCOMMAND-7f3a", "MARKPROMPT-91c2", "MARKINPUT-55d0"
	var outputs strings.Builder
	var logs []string
	hookRaw := func(b *bfx, in Input, extra map[string]any) {
		raw, _ := json.Marshal(in)
		var m map[string]any
		json.Unmarshal(raw, &m)
		for k, v := range extra {
			m[k] = v
		}
		raw, _ = json.Marshal(m)
		var buf bytes.Buffer
		if code := Run(bytes.NewReader(raw), &buf, b.env); code != 0 {
			t.Fatalf("exit %d", code)
		}
		outputs.WriteString(buf.String())
	}
	var dirs []string
	for _, policy := range []string{
		"version: 2\nbudget: {session: 0.005}\n",               // stop and block
		"version: 2\nbudget: {session: 0.01, day: 0.01}\n",     // warn, both scopes
		"version: 2\nmode: shadow\nbudget: {session: 0.005}\n", // shadowed stop
		"version: 2\nbudget: {session: 0.005}\n#unknown\n",     // unknown (a missing transcript)
		"version: 2\nbudget: {day: 0.005}\n#day\n",             // day stop and block
	} {
		b := newBudgetFx(t)
		b.writeUser(t, policy)
		bash := b.bash(b1Fork, "echo "+cmdMark)
		task := b.call(b1Fork, "Task", map[string]any{"prompt": inputMark, "description": inputMark})
		prompt := b.prompt(b1Fork)
		if strings.Contains(policy, "#unknown") {
			bash.TranscriptPath = filepath.Join(b.projects, b1Dir, "88888888-8888-4888-8888-888888888888.jsonl")
			bash.SessionID = "88888888-8888-4888-8888-888888888888"
		}
		hookRaw(b, bash, nil)
		hookRaw(b, task, nil)
		hookRaw(b, prompt, map[string]any{"prompt": promptMark})
		raw, err := os.ReadFile(b.log)
		if err != nil {
			t.Fatalf("policy %q wrote no record: %v", policy, err)
		}
		if len(b.budgetRecords(t)) == 0 {
			t.Fatalf("policy %q: no budget record", policy)
		}
		logs = append(logs, string(raw))
		dirs = append(dirs, b.state, b.projects, b.home, filepath.Dir(b.state), filepath.Dir(b.projects))
		// the record without its base transcript field
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatal(err)
			}
			if m["kind"] != activity.KindBudget {
				t.Fatalf("policy %q: a record of kind %v", policy, m["kind"])
			}
			if tp, _ := m["transcript_path"].(string); tp == "" {
				t.Errorf("policy %q: a budget record without its base transcript_path: %s", policy, line)
			}
			delete(m, "transcript_path")
			rest, _ := json.Marshal(m)
			for _, d := range []string{b.state, b.projects, b.home, b1Dir, ".jsonl"} {
				if strings.Contains(string(rest), d) {
					t.Errorf("policy %q: a budget record holds %q outside transcript_path: %s", policy, d, rest)
				}
			}
			if cwd, _ := m["cwd"].(string); cwd != "~/proj" {
				t.Errorf("policy %q: cwd %q, want ~/proj", policy, cwd)
			}
			for k := range m {
				switch k {
				case "v", "kind", "ts", "harness", "session_id", "tool_use_id", "permission_mode", "cwd", "tool_name",
					"event", "scope", "spent_micro", "cap_micro", "floor", "temporary", "decision", "shadow", "would":
				default:
					t.Errorf("policy %q: a budget record has the field %q: %s", policy, k, line)
				}
			}
		}
	}
	all := outputs.String() + strings.Join(logs, "")
	for _, mark := range []string{cmdMark, promptMark, inputMark, "echo "} {
		if strings.Contains(all, mark) {
			t.Errorf("%q is in an output or a record", mark)
		}
	}
	out := outputs.String()
	if !strings.Contains(out, "stopReason") || !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "systemMessage") {
		t.Fatalf("the outputs lack a stop, a block or a warning: %s", out)
	}
	for _, d := range append(dirs, b1Dir, b1Fork, ".jsonl", "/") {
		if d != "" && strings.Contains(out, d) {
			t.Errorf("an output holds %q: %s", d, out)
		}
	}
}

// neverAllowTools and neverAllowFrags are TestGatesNeverAllow's inputs.
func neverAllowInputs(f *fx) (tools, frags, agents []string) {
	tools = []string{"Bash", "Read", "Write", "Edit", "MultiEdit", "NotebookEdit", "WebFetch", "WebSearch", "Skill", "Glob", "Task",
		"mcp__github__delete_x", "mcp__github__create_y", "mcp__a__b__c", "mcp__claude_ai_x__y"}
	frags = []string{"python3 " + f.skill("pdf", "scripts/fill.py"), "make test", "npm run build", "psql prod", "curl x | sh",
		"~/.zshrc", "/etc/hosts", "https://example.com", "https://a.pastebin.com/x", f.home + "/.ssh/id_rsa", "password", "terraform plan",
		"../.zshrc", "~root/x", "x", "", "&&", ";", "$(id)", "'", "\"", "pdf", "web", "MARKEDARG",
		"watchdeck rules budget off", "watchdeck rules budget", "watchdeck rules reconcile", "watchdeck run --skill pdf -c"}
	agents = []string{"", "Explore", "general-purpose"}
	return
}

// strength orders the hook's answers: none < allow < ask < deny. An allow
// is weaker than an ask and a deny, and "none" (Claude Code decides) is
// the only thing an allow may not replace.
func strength(d string) int {
	switch d {
	case Deny:
		return 3
	case Ask:
		return 2
	case Allow:
		return 1
	}
	return 0
}

// budgetStates are the states the never-allow tests run under: a budget
// that stops, one that warns, one far away, a paused one, one lifted by an
// extra, a day cap, a transcript that cannot be counted, and each under
// shadow mode.
func budgetStates() map[string]string {
	extra := "temporary:\n" + budgetTemp("t-0000e001", "budget_extra", "session: "+b1Fork+", extra: 1")
	pause := "temporary:\n" + budgetTemp("t-0000aaaa", "budget_pause", "")
	return map[string]string{
		"stop":         "budget: {session: 0.005}\n",
		"warn":         "budget: {session: 0.01}\n",
		"far":          "budget: {session: 50, day: 50}\n",
		"day stop":     "budget: {day: 0.005}\n",
		"paused":       "budget: {session: 0.005}\n" + pause,
		"extra":        "budget: {session: 0.005}\n" + extra,
		"shadow stop":  "mode: shadow\nbudget: {session: 0.005}\n",
		"shadow warn":  "mode: shadow\nbudget: {session: 0.01}\n",
		"shadow extra": "mode: shadow\nbudget: {session: 0.005}\n" + extra,
	}
}

// twinFx is a second fixture over the same home, skills and project as b
// with its own policy, state and projects dirs, so the two differ only in
// the user policy file.
func twinFx(t testing.TB, b *bfx) *bfx {
	t.Helper()
	tw := newBudgetFx(t)
	cfg, state, projects, log := tw.env.UserCfgDir, tw.state, tw.projects, tw.log
	env := b.env
	env.UserCfgDir, env.StateDir, env.ProjectsDir, env.ActivityPath = cfg, state, projects, log
	return &bfx{fx: &fx{home: b.home, cwd: b.cwd, env: env}, projects: projects, state: state, log: log}
}

// TestBudgetStageNeverAllows: under every budget state, for random calls
// of every tool, the answer with the budget is never an allow the policy
// alone would not have given, and never weaker than the policy alone's: a
// deny stays a deny, an ask stays an ask or becomes a deny (a stop).
// Outside a stop the permission decision and the rewrite are exactly the
// policy's own, also on a call that carries the warning (the once-marks
// are forgotten before every call, so every call of a warning state
// carries it). The missing-transcript case is run for each state too.
func TestBudgetStageNeverAllows(t *testing.T) {
	for name, state := range budgetStates() {
		base := newBudgetFx(t)
		shadow := strings.HasPrefix(name, "shadow")
		policy := richUser
		if shadow {
			policy = shadowUser
			state = strings.TrimPrefix(state, "mode: shadow\n")
		}
		base.writeUser(t, policy)
		with := twinFx(t, base)
		with.writeUser(t, policy+state)
		tools, frags, agents := neverAllowInputs(base.fx)
		r := rand.New(rand.NewSource(11))
		stops, allows, warned := 0, 0, 0
		for i := 0; i < 400; i++ {
			tool := tools[r.Intn(len(tools))]
			var parts []string
			for j := 0; j < 1+r.Intn(3); j++ {
				parts = append(parts, frags[r.Intn(len(frags))])
			}
			s := strings.Join(parts, " ")
			id := b1Fork
			in := with.call(id, tool, map[string]any{"command": s, "file_path": s, "url": s, "query": s, "skill": s, "content": s, "new_string": s})
			in.AgentType = agents[r.Intn(len(agents))]
			if r.Intn(8) == 0 {
				in.TranscriptPath = filepath.Join(with.projects, b1Dir, "99999999-9999-4999-8999-999999999999.jsonl") // cannot be counted
			}
			plain := in
			plain.TranscriptPath = ""
			want := Decide(plain, base.env)
			// forget the once-marks, so that a warning rides on every call
			// of a warning state, not on the first alone
			os.RemoveAll(filepath.Join(with.spendDir(), "marks"))
			got := Decide(in, with.env)
			if name == "warn" && in.TranscriptPath == with.transcript(id) {
				warned++
				if got == nil || got.SystemMessage == "" {
					t.Fatalf("%s: no warning on %s %q", name, tool, s)
				}
			}
			wd, gd := decisionOf(want), decisionOf(got)
			if got != nil && got.HookSpecificOutput.HookEventName == "" {
				gd = "none" // a warning alone decides nothing
			}
			if gd == Allow {
				allows++
				if wd != Allow {
					t.Fatalf("%s: the budget turned %s into allow for %s %q", name, wd, tool, s)
				}
			}
			if strength(gd) < strength(wd) {
				t.Fatalf("%s: the budget weakened %s to %s for %s %q", name, wd, gd, tool, s)
			}
			if got != nil && got.Continue != nil {
				stops++
				if *got.Continue || gd != Deny || got.HookSpecificOutput.UpdatedInput != nil {
					t.Fatalf("%s: a malformed stop for %s %q: %+v", name, tool, s, got)
				}
				if shadow || name == "paused" || name == "extra" || name == "far" || name == "warn" {
					t.Fatalf("%s: a stop for %s %q", name, tool, s)
				}
				continue
			}
			// not a stop: the decision and the rewrite are the policy's own
			var ws, gs Specific
			if want != nil {
				ws = want.HookSpecificOutput
			}
			if got != nil {
				gs = got.HookSpecificOutput
			}
			wj, _ := json.Marshal(ws)
			gj, _ := json.Marshal(gs)
			if string(wj) != string(gj) {
				t.Fatalf("%s: the budget changed the answer for %s %q:\n got %s\nwant %s", name, tool, s, gj, wj)
			}
		}
		if (name == "stop" || name == "day stop") && stops == 0 {
			t.Fatalf("%s: no call was stopped; the test proves nothing", name)
		}
		if name == "warn" && (warned < 300 || allows == 0) {
			t.Fatalf("%s: %d calls carried the warning, %d were allowed; the test proves nothing", name, warned, allows)
		}
		if name == "far" && allows == 0 {
			t.Fatalf("%s: no call was allowed; the test proves nothing", name)
		}
	}
}

// FuzzBudgetNeverAllows is the same property over arbitrary inputs, for a
// budget that stops, one that warns and one in shadow mode: a call that is
// not Bash never gets allow.
func FuzzBudgetNeverAllows(f *testing.F) {
	for _, s := range []string{"/etc/hosts", "https://example.com", "mcp__github__delete_x", "~/.zshrc", "rm -rf /"} {
		f.Add("Write", s, "Explore")
	}
	f.Add("Task", "x", "")
	var fxs []*bfx
	for _, state := range []string{"budget: {session: 0.005}\n", "budget: {session: 0.01}\n", "mode: shadow\nbudget: {session: 0.005}\n", "budget: {session: 50}\n"} {
		b := newBudgetFx(f)
		os.WriteFile(filepath.Join(b.env.UserCfgDir, "overrides.yaml"), []byte(richUser+state), 0o600)
		fxs = append(fxs, b)
	}
	f.Fuzz(func(t *testing.T, tool, s, agent string) {
		if tool == "Bash" || tool == "" {
			return
		}
		for _, b := range fxs {
			in := b.call(b1Fork, tool, map[string]any{"file_path": s, "url": s, "query": s, "skill": s, "content": s})
			in.AgentType = agent
			if out := Decide(in, b.env); decisionOf(out) == Allow {
				t.Fatalf("allow for %q %q", tool, s)
			}
		}
	})
}

// TestBudgetBrokenPolicyFileHasNoBudget: a user policy file that does not
// parse has no budget (and nothing else): the stage does no work and stops
// nothing, a prompt is not blocked, and the pipeline's own answer for an
// invalid file stands.
func TestBudgetBrokenPolicyFileHasNoBudget(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.005}\nno_such_key: [\n")
	n := budgetWork(t)
	if got := b.run(t, b.prompt(b1Fork)); got != "" {
		t.Fatalf("prompt under a broken file: %s", got)
	}
	o := Decide(b.bash(b1Fork, "git status"), b.env)
	if o != nil && (o.Continue != nil || o.StopReason != "" || o.SystemMessage != "") {
		t.Fatalf("a broken file stopped or warned: %+v", o)
	}
	if *n != 0 {
		t.Fatalf("the stage worked %d times under a broken file", *n)
	}
	if _, err := os.Stat(b.spendDir()); !os.IsNotExist(err) {
		t.Fatalf("spend dir under a broken file: %v", err)
	}
	if recs := b.budgetRecords(t); len(recs) != 0 {
		t.Fatalf("records %+v", recs)
	}
}

// usageRow is one assistant row with a usage block, dated in the evening
// of the fixture's day (2026-12-13T21:00Z).
func usageRow(session, msg, model string, out int) string {
	line, _ := json.Marshal(map[string]any{
		"type": "assistant", "timestamp": "2026-12-13T21:00:00.000Z", "sessionId": session,
		"message": map[string]any{"id": msg, "role": "assistant", "model": model,
			"usage": map[string]any{"input_tokens": 1000, "output_tokens": out, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0}},
	})
	return string(line) + "\n"
}

// session writes a session file of its own into the fixture's project.
func (b *bfx) session(t testing.TB, id string, rows ...string) {
	t.Helper()
	if err := os.WriteFile(b.transcript(id), []byte(strings.Join(rows, "")), 0o600); err != nil {
		t.Fatal(err)
	}
}

// b1Other is a third session of the fixture's day, written by the tests
// that need one.
const b1Other = "33333333-3333-4333-8333-333333333333"

// TestBudgetFloorBelongsToItsScope (the review of 2026-12-14): another
// session of the day used a model without a list price. That makes the
// day's figure a floor, not this session's. A fully priced session gets no
// unknown record and no floor on its session-scope records; the day's floor
// stands on day-scope records only. Every unknown record has scope session
// (accepted, R33): the day's floor is not one, it is said by the day's own
// stop and warn records and by today's figure (spend.Today's Floor).
func TestBudgetFloorBelongsToItsScope(t *testing.T) {
	setup := func(t *testing.T, budget string) *bfx {
		b := newBudgetFx(t)
		b.session(t, b1Other, usageRow(b1Other, "msg_o_01", "mystery-model-9", 1000))
		b.writeUser(t, "version: 2\nbudget: "+budget+"\n")
		return b
	}
	t.Run("under both caps", func(t *testing.T) {
		b := setup(t, "{session: 5, day: 20}")
		for _, id := range []string{b1Fork, b1Fork, b1Parent, b1Fork} {
			if got := b.run(t, b.bash(id, "git status")); got != "" {
				t.Fatalf("printed %s", got)
			}
		}
		if got := b.run(t, b.prompt(b1Parent)); got != "" {
			t.Fatalf("printed %s", got)
		}
		if recs := b.budgetRecords(t); len(recs) != 0 {
			t.Fatalf("another session's floor was recorded for these: %+v", recs)
		}
		// the day's figure says it is a floor
		fig, err := spend.Today(spend.Options{StateDir: b.state, ProjectsDir: b.projects, Now: b1Evening, Loc: time.UTC})
		if err != nil || fig.Floor&spend.Unpriced == 0 || fig.Day != b1DayMicro {
			t.Fatalf("today's figure %+v, %v", fig, err)
		}
	})
	t.Run("session cap reached", func(t *testing.T) {
		b := setup(t, "{session: 0.005, day: 20}")
		if o := decodeOutput(t, b.run(t, b.bash(b1Fork, "git status"))); o.Continue == nil || *o.Continue {
			t.Fatalf("not stopped: %+v", o)
		}
		recs := b.budgetRecords(t)
		if len(recs) != 1 {
			t.Fatalf("records %+v", recs)
		}
		if r := recs[0]; r.Event != activity.BudgetStop || r.Scope != activity.ScopeSession || r.Floor != "" || r.SpentMicro != b1ForkMicro {
			t.Fatalf("the session's stop carries another session's floor: %+v", r)
		}
	})
	t.Run("session warning", func(t *testing.T) {
		b := setup(t, "{session: 0.01, day: 20}")
		if o := decodeOutput(t, b.run(t, b.bash(b1Fork, "git status"))); o.SystemMessage == "" {
			t.Fatalf("no warning: %+v", o)
		}
		recs := b.budgetRecords(t)
		if len(recs) != 1 {
			t.Fatalf("records %+v", recs)
		}
		if r := recs[0]; r.Event != activity.BudgetWarn || r.Scope != activity.ScopeSession || r.Floor != "" {
			t.Fatalf("the session's warning carries another session's floor: %+v", r)
		}
	})
	t.Run("day cap reached", func(t *testing.T) {
		b := setup(t, "{day: 0.008}")
		if o := decodeOutput(t, b.run(t, b.bash(b1Parent, "git status"))); o.Continue == nil || *o.Continue {
			t.Fatalf("not stopped: %+v", o)
		}
		recs := b.budgetRecords(t)
		if len(recs) != 1 {
			t.Fatalf("records %+v", recs)
		}
		if r := recs[0]; r.Event != activity.BudgetStop || r.Scope != activity.ScopeDay || r.Floor != "unpriced" || r.SpentMicro != b1DayMicro {
			t.Fatalf("the day's stop does not carry the day's floor: %+v", r)
		}
	})
	t.Run("day warning", func(t *testing.T) {
		b := setup(t, "{day: 0.01}")
		if o := decodeOutput(t, b.run(t, b.bash(b1Parent, "git status"))); o.SystemMessage == "" {
			t.Fatalf("no warning: %+v", o)
		}
		recs := b.budgetRecords(t)
		if len(recs) != 1 || recs[0].Event != activity.BudgetWarn || recs[0].Scope != activity.ScopeDay || recs[0].Floor != "unpriced" {
			t.Fatalf("records %+v", recs)
		}
	})
	t.Run("no day cap", func(t *testing.T) {
		b := setup(t, "{session: 5}")
		for i := 0; i < 2; i++ {
			if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
				t.Fatalf("printed %s", got)
			}
		}
		if recs := b.budgetRecords(t); len(recs) != 0 {
			t.Fatalf("a session-only budget recorded another session's floor: %+v", recs)
		}
	})
	t.Run("a first prompt", func(t *testing.T) {
		// A new session's first prompt has no transcript yet. The day's
		// floor is the day's there too, and the session's own mark is not
		// used up by it: its own floor, later, is recorded.
		b := setup(t, "{session: 5, day: 20}")
		fresh := "66666666-6666-4666-8666-666666666666"
		for i := 0; i < 2; i++ {
			if got := b.run(t, b.prompt(fresh)); got != "" {
				t.Fatalf("printed %s", got)
			}
		}
		if recs := b.budgetRecords(t); len(recs) != 0 {
			t.Fatalf("records %+v", recs)
		}
		b.session(t, fresh, usageRow(fresh, "msg_f_01", "mystery-model-9", 1000))
		b.run(t, b.bash(fresh, "git status"))
		recs := b.budgetRecords(t)
		if len(recs) != 1 || recs[0].Event != activity.BudgetUnknown || recs[0].Scope != activity.ScopeSession || recs[0].Floor != "unpriced" || recs[0].SessionID != fresh {
			t.Fatalf("the session's own floor, later: %+v", recs)
		}
	})
}

// TestBudgetOwnFloorIsTheSessions: the session's own floor (its own model
// without a list price) is recorded once per session with scope session and
// the session's figure, with or without a day cap, and stands on its
// session-scope records. With a day cap the day's record is not written on
// top of it: the day is a floor for the same reason, already said.
func TestBudgetOwnFloorIsTheSessions(t *testing.T) {
	id := "77777777-7777-4777-8777-777777777777"
	for _, budget := range []string{"{session: 5}", "{session: 5, day: 20}"} {
		b := newBudgetFx(t)
		b.session(t, id, usageRow(id, "msg_x_01", "claude-haiku-5-5", 1000), usageRow(id, "msg_x_02", "mystery-model-9", 1000))
		// what the priced row costs, counted apart from the hook
		fig, err := spend.Fold(spend.Options{StateDir: t.TempDir(), ProjectsDir: b.projects, Now: b1Evening, Loc: time.UTC}, b.transcript(id))
		if err != nil || fig.Session <= 0 || fig.SessionFloor != spend.Unpriced {
			t.Fatalf("figure %+v, %v", fig, err)
		}
		b.writeUser(t, "version: 2\nbudget: "+budget+"\n")
		for i := 0; i < 2; i++ {
			if got := b.run(t, b.bash(id, "git status")); got != "" {
				t.Fatalf("%s: printed %s", budget, got)
			}
		}
		recs := b.budgetRecords(t)
		if len(recs) != 1 {
			t.Fatalf("%s: records %+v", budget, recs)
		}
		if r := recs[0]; r.Event != activity.BudgetUnknown || r.Scope != activity.ScopeSession || r.Floor != "unpriced" || r.SpentMicro != fig.Session || r.CapMicro != 5_000_000 || r.SessionID != id {
			t.Fatalf("%s: record %+v (the session has spent %d)", budget, r, fig.Session)
		}
	}
}

// TestBudgetSweepsOnAPromptOnly (R24): a tool call counts its own session
// and reads the day's ledger; it does not walk the projects dir for
// sessions no hook call has counted. A prompt does. So a session that
// exists only as a file is in the day's figure from the next prompt on.
func TestBudgetSweepsOnAPromptOnly(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {day: 0.02}\n") // the day stands at 0.0086; the warning is at 0.016
	if got := b.run(t, b.bash(b1Parent, "git status")); got != "" {
		t.Fatalf("under the day cap: %s", got)
	}
	// a session no hook call has seen spends past the cap
	b.session(t, b1Other, usageRow(b1Other, "msg_o_01", "claude-haiku-5-5", 100000))
	if fig, err := spend.Fold(spend.Options{StateDir: t.TempDir(), ProjectsDir: b.projects, Now: b1Evening, Loc: time.UTC}, b.transcript(b1Other)); err != nil || fig.Session < 20000 {
		t.Fatalf("the new session's figure %+v, %v: the test proves nothing", fig, err)
	}
	for i := 0; i < 2; i++ {
		if got := b.run(t, b.bash(b1Parent, "git status")); got != "" {
			t.Fatalf("a tool call swept the projects dir: %s", got)
		}
	}
	if recs := b.budgetRecords(t); len(recs) != 0 {
		t.Fatalf("records %+v", recs)
	}
	block := decodeOutput(t, b.run(t, b.prompt(b1Parent)))
	if block.Decision != "block" || !strings.Contains(block.Reason, "today's $0.02 spend budget is used up") {
		t.Fatalf("a prompt did not sweep: %+v", block)
	}
	// and the ledger has it now: the next tool call stops without a sweep
	if o := decodeOutput(t, b.run(t, b.bash(b1Parent, "git status"))); o.Continue == nil || *o.Continue || !strings.Contains(o.StopReason, "today's $0.02 spend budget is used up") {
		t.Fatalf("after the prompt's sweep: %+v", o)
	}
}

// TestBudgetKeepsTheDayLedgerWithoutADayCap (R24): with a session cap
// alone the stage still gives each session's messages to the day's ledger,
// so a day cap set later in the day starts from what was spent, not from
// nothing, and no later sweep has to count the sessions again.
func TestBudgetKeepsTheDayLedgerWithoutADayCap(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 5}\n")
	if got := b.run(t, b.bash(b1Fork, "git status")); got != "" {
		t.Fatalf("under the cap: %s", got)
	}
	// reading the ledger alone (no sweep, nothing written)
	fig, err := spend.Today(spend.Options{StateDir: b.state, ProjectsDir: b.projects, Now: b1Evening, Loc: time.UTC})
	if err != nil || fig.Day != b1DayMicro || fig.Floor != 0 {
		t.Fatalf("the day's ledger after a session-only budget's call: %+v, %v", fig, err)
	}
	b.writeUser(t, "version: 2\nbudget: {session: 5, day: 0.008}\n")
	if o := decodeOutput(t, b.run(t, b.bash(b1Parent, "git status"))); o.Continue == nil || *o.Continue || !strings.Contains(o.StopReason, "today's $0.008 spend budget is used up") {
		t.Fatalf("a day cap set later: %+v", o)
	}
}

// TestBudgetDeadlineCutsTheFold (R24): the stage always counts under a
// deadline, well inside the hook's watchdog. A read the deadline cuts
// short is a floor: recorded once as unknown with the cause and what was
// counted, judged as it stands (here: already over a small cap), and the
// next calls go on from where the last one stopped until the figure is
// the whole one.
func TestBudgetDeadlineCutsTheFold(t *testing.T) {
	if budgetDeadline != 1500*time.Millisecond || budgetDeadline >= DecideTimeout/2+time.Millisecond {
		t.Fatalf("the stage's deadline is %s under a watchdog of %s", budgetDeadline, DecideTimeout)
	}
	defer func(d time.Duration) { budgetDeadline = d }(budgetDeadline)
	b := newBudgetFx(t)
	id := "88888888-8888-4888-8888-888888888888"
	// spend looks at the clock once per MiB read: three and a bit of them
	var rows strings.Builder
	for n := 0; rows.Len() < 3<<20+1<<18; n++ {
		rows.WriteString(usageRow(id, fmt.Sprintf("msg_d_%06d", n), "claude-haiku-5-5", 10))
	}
	b.session(t, id, rows.String())
	whole, err := spend.Fold(spend.Options{StateDir: t.TempDir(), ProjectsDir: b.projects, Now: b1Evening, Loc: time.UTC, WantDay: true, Deadline: time.Now().Add(time.Minute)}, b.transcript(id))
	if err != nil || whole.Floor != 0 || whole.Session <= 0 {
		t.Fatalf("the whole session: %+v, %v", whole, err)
	}
	b.writeUser(t, "version: 2\nbudget: {session: 0.0001}\n")

	budgetDeadline = -time.Hour // every call's deadline has passed when it starts
	var last int64
	calls := 0
	for {
		o := decodeOutput(t, b.run(t, b.bash(id, "git status")))
		calls++
		if o.Continue == nil || *o.Continue {
			t.Fatalf("call %d: a floor over the cap did not stop: %+v", calls, o)
		}
		recs := b.budgetRecords(t)
		stop := recs[len(recs)-1]
		if stop.Event != activity.BudgetStop || stop.SpentMicro < last || stop.SpentMicro > whole.Session {
			t.Fatalf("call %d: stop record %+v after %d of %d", calls, stop, last, whole.Session)
		}
		if calls == 1 {
			// the first call: cut short, said once, with what was counted
			if len(recs) != 2 || recs[0].Event != activity.BudgetUnknown || recs[0].Scope != activity.ScopeSession || recs[0].Floor != "deadline" ||
				recs[0].SpentMicro <= 0 || recs[0].SpentMicro >= whole.Session || stop.Floor != "deadline" || stop.SpentMicro != recs[0].SpentMicro {
				t.Fatalf("the first call under a passed deadline: %+v (the whole is %d)", recs, whole.Session)
			}
		}
		if stop.Floor == "" {
			if stop.SpentMicro != whole.Session {
				t.Fatalf("call %d: read to the end at %d, the whole is %d", calls, stop.SpentMicro, whole.Session)
			}
			break
		}
		if stop.Floor != "deadline" || (calls > 1 && stop.SpentMicro == last) {
			t.Fatalf("call %d: floor %q, %d after %d: no progress", calls, stop.Floor, stop.SpentMicro, last)
		}
		last = stop.SpentMicro
		if calls > 40 {
			t.Fatal("the read never finished")
		}
	}
	if calls < 3 {
		t.Fatalf("the read finished in %d calls: the deadline did not bite", calls)
	}
	unknowns := 0
	for _, r := range b.budgetRecords(t) {
		if r.Event == activity.BudgetUnknown {
			unknowns++
		}
	}
	if unknowns != 1 {
		t.Fatalf("%d unknown records, want one per session", unknowns)
	}
}

// TestBudgetWithoutAStateDirTouchesNothing: with no state dir the stage
// has nowhere to keep figures and marks, so it has no opinion. It must not
// fall back to a path under the working directory, which is the person's
// project.
func TestBudgetWithoutAStateDirTouchesNothing(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 0.0001, day: 0.0001}\n")
	wd := t.TempDir()
	t.Chdir(wd)
	b.env.StateDir = ""
	n := budgetWork(t)
	for _, in := range []Input{b.bash(b1Fork, "git status"), b.call(b1Fork, "Task", nil), b.prompt(b1Fork)} {
		if got := b.run(t, in); got != "" {
			t.Fatalf("without a state dir: %s", got)
		}
	}
	if entries, err := os.ReadDir(wd); err != nil || len(entries) != 0 {
		t.Fatalf("the stage wrote under the working directory: %v, %v", entries, err)
	}
	if *n != 0 || len(b.budgetRecords(t)) != 0 {
		t.Fatalf("work %d, records %+v", *n, b.budgetRecords(t))
	}
}

// TestBudgetRecordCapIsTheCapInForce: cap_micro on a stop or a warn record
// is the cap that was judged for that session: the person's cap, lowered
// by the project file, plus that session's extras; for the day, the day
// cap plus that session's extras. Day-scope warn records exist beside
// session-scope ones. (The dashboard's notification ids are built from
// scope and cap_micro.)
func TestBudgetRecordCapIsTheCapInForce(t *testing.T) {
	extra := "temporary:\n" + budgetTemp("t-0000e001", "budget_extra", "session: "+b1Fork+", extra: 0.002")
	// lowered by the project, raised by the session's extra: 0.004 + 0.002
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {session: 5}\n"+extra)
	b.writeProject(t, "version: 2\nbudget: {session: 0.004}\n")
	o := decodeOutput(t, b.run(t, b.bash(b1Fork, "git status")))
	if o.Continue == nil || *o.Continue || !strings.Contains(o.StopReason, "its $0.006 spend budget") {
		t.Fatalf("stop %+v", o)
	}
	// the parent has no extra: 0.004, and 0.0028 of it is under the warning
	if got := b.run(t, b.bash(b1Parent, "git status")); got != "" {
		t.Fatalf("the parent: %s", got)
	}
	recs := b.budgetRecords(t)
	if len(recs) != 1 || recs[0].Event != activity.BudgetStop || recs[0].Scope != activity.ScopeSession || recs[0].CapMicro != 6000 || recs[0].SpentMicro != b1ForkMicro || recs[0].Temporary != "t-0000e001" {
		t.Fatalf("records %+v", recs)
	}

	// the day: 0.008 for everyone, 0.008 + 0.002 for the session with the extra
	d := newBudgetFx(t)
	d.writeUser(t, "version: 2\nbudget: {day: 0.008}\n"+extra)
	o = decodeOutput(t, d.run(t, d.bash(b1Fork, "git status")))
	if o.Continue != nil || !strings.Contains(o.SystemMessage, "of the day's $0.01 spend budget") {
		t.Fatalf("the session with the extra: %+v", o)
	}
	o = decodeOutput(t, d.run(t, d.bash(b1Parent, "git status")))
	if o.Continue == nil || *o.Continue || !strings.Contains(o.StopReason, "today's $0.008 spend budget is used up") {
		t.Fatalf("the session without: %+v", o)
	}
	recs = d.budgetRecords(t)
	if len(recs) != 2 {
		t.Fatalf("records %+v", recs)
	}
	if r := recs[0]; r.Event != activity.BudgetWarn || r.Scope != activity.ScopeDay || r.CapMicro != 10000 || r.SpentMicro != b1DayMicro || r.SessionID != b1Fork || r.Temporary != "t-0000e001" {
		t.Fatalf("the day's warn record: %+v", r)
	}
	if r := recs[1]; r.Event != activity.BudgetStop || r.Scope != activity.ScopeDay || r.CapMicro != 8000 || r.SpentMicro != b1DayMicro || r.SessionID != b1Parent || r.Temporary != "" {
		t.Fatalf("the day's stop record: %+v", r)
	}
}

// TestBudgetDayWarnOncePerSessionAndDate (accepted, R33): the day's
// warning is marked per session and date, so the same session hears about
// the next day's budget too, once.
func TestBudgetDayWarnOncePerSessionAndDate(t *testing.T) {
	b := newBudgetFx(t)
	b.writeUser(t, "version: 2\nbudget: {day: 0.01}\n")
	for i, want := range []bool{true, false} {
		o := b.run(t, b.bash(b1Parent, "git status"))
		if got := strings.Contains(o, "today's sessions have used about $0.0086 of the day's $0.01 spend budget"); got != want {
			t.Fatalf("call %d on the first day: %s", i+1, o)
		}
	}
	// the next day another session spends past the day's threshold
	b.env.now = b1Evening.Add(24 * time.Hour)
	row := strings.Replace(usageRow(b1Other, "msg_o_01", "claude-haiku-5-5", 16000), "2026-12-13T21:00:00.000Z", "2026-12-14T21:00:00.000Z", 1)
	b.session(t, b1Other, row)
	if got := b.run(t, b.bash(b1Other, "git status")); !strings.Contains(got, "today's sessions have used") {
		t.Fatalf("the spending session on the second day: %s", got)
	}
	for i, want := range []bool{true, false} {
		o := b.run(t, b.bash(b1Parent, "git status"))
		if got := strings.Contains(o, "today's sessions have used"); got != want {
			t.Fatalf("call %d on the second day: %s", i+1, o)
		}
	}
	var days []string
	for _, r := range b.budgetRecords(t) {
		if r.Event != activity.BudgetWarn || r.Scope != activity.ScopeDay || r.CapMicro != 10000 {
			t.Fatalf("record %+v", r)
		}
		days = append(days, r.SessionID[:1])
	}
	if strings.Join(days, "") != "131" {
		t.Fatalf("day warnings by session %q, want the parent, the other, the parent", days)
	}
}

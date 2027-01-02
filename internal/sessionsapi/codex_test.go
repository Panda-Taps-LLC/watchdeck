package sessionsapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/lifecycle"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
)

const (
	cxTools = "01a2d836-b78a-78d0-8161-48fcf2357589"
	cxRoot  = "01a2d837-dcbe-7ff0-85f0-9b2b0a393c88"
)

func TestCatalogListsCodexSessions(t *testing.T) {
	root, home, p := newFixture(t)
	copyTree(t, repoPath(t, "internal", "codexlog", "testdata", "home"), p.CodexDir)
	old := time.Now().Add(-48 * time.Hour)
	ageTree(t, p.CodexDir, old)
	e := serve(t, root, home, p, envOpts{})
	row := func() Row {
		t.Helper()
		e.cat.Refresh(true)
		for _, r := range e.list(t, "").Sessions {
			if r.ID == cxTools {
				return r
			}
			if want := "claude-code"; len(r.ID) > 0 && r.ID[0] != '0' && r.Harness != want {
				t.Errorf("%s: harness %q, want %q", r.ID, r.Harness, want)
			}
		}
		t.Fatal("the Codex session is not listed")
		return Row{}
	}
	r := row()
	if r.Harness != "codex" || r.Title != "do the lab" || r.State != StateUnknown {
		t.Fatalf("row = %+v", r)
	}
	// Codex's lock file says whether the session is open.
	locks := filepath.Join(p.CodexDir, "thread-writer-locks")
	if err := os.Mkdir(locks, 0o700); err != nil {
		t.Fatal(err)
	}
	if r := row(); r.State != StateEnded {
		t.Errorf("no lock: %s", r.State)
	}
	if err := os.WriteFile(filepath.Join(locks, cxTools+".lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := row(); r.State != StateIdle {
		t.Errorf("lock, turn done: %s", r.State)
	}
	log, err := filepath.Glob(filepath.Join(p.CodexDir, "sessions", "*", "*", "*", "*"+cxTools+".jsonl"))
	if err != nil || len(log) != 1 {
		t.Fatal(log, err)
	}
	b, err := os.ReadFile(log[0])
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, `{"timestamp":"2027-01-02T22:00:00Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t9"}}`+"\n"...)
	if err := os.WriteFile(log[0], b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(log[0], old, old); err != nil {
		t.Fatal(err)
	}
	if r := row(); r.State != StateLive || r.Waiting != nil {
		t.Errorf("lock, turn open: %s, waiting %+v", r.State, r.Waiting)
	}
	done := time.Now().UTC().Format(time.RFC3339Nano)
	b = append(b, `{"timestamp":"`+done+`","type":"event_msg","payload":{"type":"task_complete","turn_id":"t9"}}`+"\n"...)
	if err := os.WriteFile(log[0], b, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := row(); r.Waiting == nil || r.Waiting.Kind != lifecycle.WaitInstruction || r.Waiting.Since != done {
		t.Errorf("lock, turn just done: %s, waiting %+v", r.State, r.Waiting)
	}
}

func TestCatalogWithoutTranscriptsReadsNoCodexLog(t *testing.T) {
	root, home, p := newFixture(t)
	copyTree(t, repoPath(t, "internal", "codexlog", "testdata", "home"), p.CodexDir)
	e := serve(t, root, home, p, envOpts{noTranscripts: true})
	for _, r := range e.list(t, "").Sessions {
		if r.Harness == "codex" {
			t.Fatalf("listed %+v", r)
		}
	}
}

// A secret in a Codex session is listed, and offers no rule: rules do not
// reach Codex.
func TestCodexLeakOffersNoRule(t *testing.T) {
	root, home, p := newFixture(t)
	day := filepath.Join(p.CodexDir, "sessions", "2027", "01", "02")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	log := `{"timestamp":"2027-01-02T10:00:00Z","type":"session_meta","payload":{"id":"t1","cwd":"/p"}}
{"timestamp":"2027-01-02T10:00:03Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"c2","name":"apply_patch","input":"*** Begin Patch\n*** Add File: app.env\n+K=AKIA` + strings.Repeat("Q", 16) + `\n*** End Patch"}}
`
	if err := os.WriteFile(filepath.Join(day, "rollout-2027-01-02T10-00-00-t1.jsonl"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	e := serve(t, root, home, p, envOpts{})
	leaks := e.cat.Leaks(time.Time{})
	if len(leaks) != 1 || leaks[0].Harness != "codex" {
		t.Fatalf("leaks = %+v", leaks)
	}
	items, err := rulebook.Open(rulebook.InboxInput{Paths: p, Leaks: leaks})
	if err != nil || len(items) != 1 || items[0].Harness != "codex" || len(rulebook.Suggest(items[0])) != 0 {
		t.Fatalf("items = %+v, %v", items, err)
	}
}

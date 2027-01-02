package lifecycle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func waitOf(t *testing.T, s Store) *Wait {
	t.Helper()
	ss, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ss {
		if x.SessionID == sid {
			return x.Waiting
		}
	}
	return nil
}

func TestWaitAndResume(t *testing.T) {
	c := newClock()
	s := store(t, c)
	if _, err := s.Start(sid, "", "/p", "startup"); err != nil {
		t.Fatal(err)
	}
	if w := waitOf(t, s); w != nil {
		t.Fatalf("a fresh session waits: %+v", w)
	}
	me := Asker{SessionID: sid}
	if err := s.Wait(me, "", "/p", WaitPermission, "Bash"); err != nil {
		t.Fatal(err)
	}
	since := c.t.UTC().Format(time.RFC3339Nano)
	c.add(20 * time.Minute)
	if w := waitOf(t, s); w == nil || *w != (Wait{Kind: WaitPermission, Since: since, Tool: "Bash"}) {
		t.Fatalf("wait = %+v", w)
	}
	if !s.Prompted(sid) {
		t.Fatal("Prompted = false")
	}
	// The end of a turn replaces it and names no tool.
	if err := s.Wait(me, "", "/p", WaitInstruction, "Bash"); err != nil {
		t.Fatal(err)
	}
	if w := waitOf(t, s); w == nil || w.Kind != WaitInstruction || w.Tool != "" || s.Prompted(sid) {
		t.Fatalf("wait = %+v", w)
	}
	// A compaction keeps it; a new start, like the end, does not.
	_, _ = s.Start(sid, "", "/p", "compact")
	if waitOf(t, s) == nil {
		t.Fatal("a compaction ended the wait")
	}
	_, _ = s.Start(sid, "", "/p", "resume")
	if w := waitOf(t, s); w != nil {
		t.Fatalf("still waits after a resume: %+v", w)
	}
	_ = s.Wait(me, "", "/p", WaitInstruction, "")
	_ = s.Wait(Asker{sid, "a1"}, "", "/p", WaitPermission, "Write")
	_ = s.End(sid, "", "/p", "other")
	if ents, _ := os.ReadDir(s.waitDir()); len(ents) != 0 {
		t.Fatalf("the end left %v", ents)
	}
}

// TestWaitExpires: a killed session stops counting, and its file goes at a
// later start.
func TestWaitExpires(t *testing.T) {
	c := newClock()
	s := store(t, c)
	_ = s.Wait(Asker{SessionID: sid}, "", "/p", WaitInstruction, "")
	c.add(WaitMax - time.Minute)
	if len(s.Waits()) != 1 {
		t.Fatal("gone too early")
	}
	c.add(2 * time.Minute)
	if w := s.Waits(); len(w) != 0 {
		t.Fatalf("still waits: %v", w)
	}
	_, _ = s.Start("other", "", "/p", "startup")
	if ents, _ := os.ReadDir(s.waitDir()); len(ents) != 0 {
		t.Fatalf("not pruned: %v", ents)
	}
}

// TestAnsweredPromptEnds: a prompt ends when its asker's own transcript was
// written over a second after it began; the end of a turn does not.
func TestAnsweredPromptEnds(t *testing.T) {
	c := newClock()
	s := store(t, c)
	dir := t.TempDir()
	tp := filepath.Join(dir, sid+".jsonl")
	sub := filepath.Join(dir, sid, "subagents", "agent-a1.jsonl")
	write := func(p string, at time.Time) {
		t.Helper()
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, at, at)
	}
	began := c.t
	_ = s.Wait(Asker{SessionID: sid}, tp, "/p", WaitPermission, "Bash")
	write(tp, began.Add(200*time.Millisecond))
	c.add(time.Minute)
	if len(s.Waits()) != 1 {
		t.Fatal("the call's own late row ended the wait")
	}
	write(tp, began.Add(9*time.Second))
	if w := s.Waits(); len(w) != 0 {
		t.Fatalf("answered, still waits: %v", w)
	}

	began = c.t
	_ = s.Wait(Asker{sid, "a1"}, tp, "/p", WaitPermission, "Write")
	c.add(time.Minute)
	write(tp, began.Add(9*time.Second))
	if w := s.Waits()[sid]; !w.Agent {
		t.Fatalf("the main transcript ended a subagent's wait: %+v", w)
	}
	write(sub, began.Add(9*time.Second))
	if w := s.Waits(); len(w) != 0 {
		t.Fatalf("the subagent was answered, still waits: %v", w)
	}

	began = c.t
	_ = s.Wait(Asker{SessionID: sid}, tp, "/p", WaitInstruction, "")
	c.add(time.Minute)
	write(tp, began.Add(9*time.Second))
	if len(s.Waits()) != 1 {
		t.Fatal("a late row ended the wait for an instruction")
	}
}

func TestWaitsOfOneSession(t *testing.T) {
	c := newClock()
	s := store(t, c)
	_ = s.Wait(Asker{SessionID: sid}, "", "/p", WaitInstruction, "")
	c.add(time.Minute)
	_ = s.Wait(Asker{sid, "a1"}, "", "/p", WaitPermission, "Write")
	c.add(time.Minute)
	_ = s.Wait(Asker{sid, "a2"}, "", "/p", WaitPermission, "Bash")
	if w := s.Waits()[sid]; w.Tool != "Write" || !w.Agent {
		t.Fatalf("want the older prompt first: %+v", w)
	}
	s.Resume(Asker{sid, "a1"})
	if w := s.Waits()[sid]; w.Tool != "Bash" {
		t.Fatalf("a2 still asks: %+v", w)
	}
	s.ResumeAgents(sid, []string{"a2"})
	if w := s.Waits()[sid]; w.Tool != "Bash" {
		t.Fatalf("a2 was named as running: %+v", w)
	}
	s.ResumeAgents(sid, nil)
	if w := s.Waits()[sid]; w.Kind != WaitInstruction {
		t.Fatalf("only the turn's end is left: %+v", w)
	}
}

// TestWaitRefusals: bad ids, a symlinked dir and junk in it are never
// followed, written or reported; an off store writes nothing.
func TestWaitRefusals(t *testing.T) {
	s := store(t, newClock())
	for _, a := range []Asker{{"", ""}, {"../x", ""}, {sid, "../x"}, {sid, "a~b"}, {".x", ""}} {
		if err := s.Wait(a, "", "", WaitInstruction, ""); err == nil {
			t.Errorf("%+v accepted", a)
		}
		s.Resume(a)
	}
	if err := (Store{}).Wait(Asker{SessionID: sid}, "", "", WaitInstruction, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(Asker{SessionID: sid}, "", "", WaitPermission, strings.Repeat("x", maxTool+1)); err != nil || s.Waits()[sid].Tool != "" {
		t.Fatalf("an overlong tool name was kept (%v)", err)
	}
	s.Resume(Asker{SessionID: sid})
	for name, body := range map[string]string{"junk": "no", "kind": `{"kind":"x","since":"2026-01-01T00:00:00Z"}`, "time": `{"kind":"error"}`, "bad id": `{}`} {
		_ = os.WriteFile(filepath.Join(s.waitDir(), name), []byte(body), 0o600)
	}
	if w := s.Waits(); len(w) != 0 {
		t.Fatalf("junk reported: %v", w)
	}
	_ = os.RemoveAll(s.waitDir())
	target := t.TempDir()
	keep := filepath.Join(target, sid)
	_ = os.WriteFile(keep, []byte("x"), 0o600)
	if err := os.Symlink(target, s.waitDir()); err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(Asker{SessionID: sid}, "", "", WaitInstruction, ""); err == nil {
		t.Fatal("wrote through a symlink")
	}
	s.Resume(Asker{SessionID: sid})
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("removed a file through a symlink")
	}
}

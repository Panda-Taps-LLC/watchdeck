package transcript

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoverAllFixtures(t *testing.T) {
	projects := filepath.Join(t.TempDir(), "projects")
	copyTree(t, fixtureProjects(t, "e2e-canary"), projects)
	copyTree(t, fixtureProjects(t, "synthetic-subagents"), projects)
	got, err := DiscoverAll(projects)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("sessions: %+v", got)
	}
	byID := map[string]SessionFiles{}
	for _, s := range got {
		byID[s.ID] = s
	}
	a, b := byID[sessionA], byID[sessionB]
	if a.Subagents != 1 || len(a.SubagentFiles) != 1 || a.SubagentFiles[0].Name != "agent-"+subagentA+".jsonl" || a.Source != "all" {
		t.Errorf("A: %+v", a)
	}
	if b.Subagents != 2 || b.CwdGuess != "/Users/you/proj/b" {
		t.Errorf("B: %+v", b)
	}
	if a.Main.Size == 0 || a.Main.Resolved == "" || a.Main.Path != mainPath(projects, "-Users-you-proj", sessionA) {
		t.Errorf("A main: %+v", a.Main)
	}
}

func TestDiscoverAllRefusesOutsideAndDedupes(t *testing.T) {
	root := t.TempDir()
	projects := filepath.Join(root, "projects")
	outside := filepath.Join(root, "outside")
	for _, d := range []string{filepath.Join(projects, "-real"), outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string) {
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(outside, "out-1.jsonl"))
	write(filepath.Join(projects, "-real", "s-1.jsonl"))
	// a project dir symlinked outside, a session file symlinked outside, a
	// second name for an inside session, an invalid id, a non-jsonl file
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Symlink(outside, filepath.Join(projects, "-linked")))
	must(os.Symlink(filepath.Join(outside, "out-1.jsonl"), filepath.Join(projects, "-real", "s-2.jsonl")))
	must(os.Symlink(filepath.Join(projects, "-real", "s-1.jsonl"), filepath.Join(projects, "-real", "s-3.jsonl")))
	write(filepath.Join(projects, "-real", "bad id.jsonl"))
	write(filepath.Join(projects, "-real", "notes.txt"))
	got, err := DiscoverAll(projects)
	if err != nil {
		t.Fatal(err)
	}
	// s-3 is a second name for s-1: one session, with s-1's id.
	if len(got) != 1 {
		t.Fatalf("got %d: %+v", len(got), got)
	}
	if got[0].Main.Resolved == "" || filepath.Base(got[0].Main.Resolved) != "s-1.jsonl" || got[0].ID != "s-1" {
		t.Errorf("survivor: %+v", got[0].Main)
	}
	if s, err := DiscoverAll(filepath.Join(root, "missing")); err != nil || s != nil {
		t.Errorf("missing dir: %v %v", s, err)
	}
	if _, err := DiscoverAll(""); err != ErrNoProjectsDir {
		t.Errorf("empty: %v", err)
	}
}

// A session's model-calls record (the compaction's own model call, fixture
// b1-fork-compact) is found beside its subagent files; a session without one
// has none, and the record is not a subagent.
func TestDiscoverAllFindsModelCalls(t *testing.T) {
	projects := filepath.Join(t.TempDir(), "projects")
	copyTree(t, fixtureProjects(t, "b1-fork-compact"), projects)
	got, err := DiscoverAll(projects)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]SessionFiles{}
	for _, s := range got {
		byID[s.ID] = s
	}
	parent, fork := byID["11111111-1111-4111-8111-111111111111"], byID["22222222-2222-4222-8222-222222222222"]
	if len(got) != 2 || parent.Calls != nil || parent.Subagents != 0 {
		t.Fatalf("parent: %d sessions, calls %+v, subagents %d", len(got), parent.Calls, parent.Subagents)
	}
	want := filepath.Join(projects, "-Users-you-proj", fork.ID, "subagents", ModelCallsDir, ModelCallsFile)
	if fork.Calls == nil || fork.Calls.Path != want || fork.Calls.Name != ModelCallsFile || fork.Calls.Size == 0 || fork.Calls.Resolved == "" || fork.Calls.ModTime.IsZero() {
		t.Fatalf("fork calls: %+v, want path %s", fork.Calls, want)
	}
	if fork.Subagents != 0 || len(fork.SubagentFiles) != 0 {
		t.Errorf("the record counted as a subagent: %+v", fork.SubagentFiles)
	}
}

// A model-calls record that leads outside the projects dir, or is not a
// regular file, is not offered.
func TestModelCallsOutsideRefused(t *testing.T) {
	root := t.TempDir()
	projects := filepath.Join(root, "projects")
	outside := filepath.Join(root, "outside")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(outside, 0o700))
	must(os.WriteFile(filepath.Join(outside, ModelCallsFile), []byte("{}\n"), 0o600))
	session := func(id string) string {
		must(os.MkdirAll(filepath.Join(projects, "-p", id, "subagents"), 0o700))
		must(os.WriteFile(filepath.Join(projects, "-p", id+".jsonl"), []byte("{}\n"), 0o600))
		return filepath.Join(projects, "-p", id, "subagents")
	}
	// the record itself is a symlink out
	sub := session("s-1")
	must(os.Mkdir(filepath.Join(sub, ModelCallsDir), 0o700))
	must(os.Symlink(filepath.Join(outside, ModelCallsFile), filepath.Join(sub, ModelCallsDir, ModelCallsFile)))
	// its dir is a symlink out
	must(os.Symlink(outside, filepath.Join(session("s-2"), ModelCallsDir)))
	// the record is a directory
	must(os.MkdirAll(filepath.Join(session("s-3"), ModelCallsDir, ModelCallsFile), 0o700))
	// a real one, for contrast
	sub = session("s-4")
	must(os.Mkdir(filepath.Join(sub, ModelCallsDir), 0o700))
	must(os.WriteFile(filepath.Join(sub, ModelCallsDir, ModelCallsFile), []byte("{}\n"), 0o600))

	got, err := DiscoverAll(projects)
	if err != nil || len(got) != 4 {
		t.Fatalf("sessions: %v %+v", err, got)
	}
	for _, s := range got {
		if has := s.Calls != nil; has != (s.ID == "s-4") {
			t.Errorf("%s: calls %+v", s.ID, s.Calls)
		}
	}
}

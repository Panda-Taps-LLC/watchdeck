package transcript

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSessionFilesForFixtures: one session's files from its transcript
// path are what DiscoverAll lists for it, for every committed fixture.
func TestSessionFilesForFixtures(t *testing.T) {
	projects := filepath.Join(t.TempDir(), "projects")
	for _, name := range []string{"e2e-canary", "e2e-deny", "synthetic-subagents", "b1-fork-compact"} {
		copyTree(t, fixtureProjects(t, name), projects)
	}
	all, err := DiscoverAll(projects)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 5 {
		t.Fatalf("DiscoverAll found %d sessions, want 5", len(all))
	}
	for _, want := range all {
		got, err := SessionFilesFor(projects, want.Path)
		if err != nil {
			t.Fatalf("%s: %v", want.ID, err)
		}
		if got.ID != want.ID || got.Main != want.Main || got.Subagents != want.Subagents || got.Size != want.Size || !got.ModTime.Equal(want.ModTime) {
			t.Errorf("%s: main\n got %+v\nwant %+v", want.ID, got, want)
		}
		if len(got.SubagentFiles) != len(want.SubagentFiles) {
			t.Fatalf("%s: %d subagent files, want %d", want.ID, len(got.SubagentFiles), len(want.SubagentFiles))
		}
		for i := range want.SubagentFiles {
			if got.SubagentFiles[i].Name != want.SubagentFiles[i].Name || got.SubagentFiles[i].Resolved != want.SubagentFiles[i].Resolved || got.SubagentFiles[i].Size != want.SubagentFiles[i].Size {
				t.Errorf("%s: subagent file %d: got %+v want %+v", want.ID, i, got.SubagentFiles[i], want.SubagentFiles[i])
			}
		}
		if (got.Calls == nil) != (want.Calls == nil) || (got.Calls != nil && (got.Calls.Resolved != want.Calls.Resolved || got.Calls.Size != want.Calls.Size)) {
			t.Errorf("%s: calls: got %+v want %+v", want.ID, got.Calls, want.Calls)
		}
		if got.Source != "path" {
			t.Errorf("%s: source %q", want.ID, got.Source)
		}
	}
}

// TestSessionFilesForRefusals: a path that is not a regular session file
// under the projects dir is refused before anything is listed, and each
// refusal can be told apart.
func TestSessionFilesForRefusals(t *testing.T) {
	root := t.TempDir()
	projects := filepath.Join(root, "projects")
	outside := filepath.Join(root, "outside")
	for _, d := range []string{filepath.Join(projects, "-p"), filepath.Join(projects, "-p", "deep"), outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string) string {
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write(filepath.Join(projects, "-p", "s-1.jsonl"))
	out := write(filepath.Join(outside, "s-2.jsonl"))
	write(filepath.Join(projects, "-p", "deep", "s-3.jsonl"))
	write(filepath.Join(projects, "top.jsonl"))
	write(filepath.Join(projects, "-p", "bad id.jsonl"))
	if err := os.Symlink(out, filepath.Join(projects, "-p", "s-4.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(good, filepath.Join(projects, "-p", "s-5.jsonl")); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(projects, "-p", "s-6.jsonl")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if err := os.Mkdir(filepath.Join(projects, "-p", "s-7.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name, path string
		is         error
	}{
		{"missing", filepath.Join(projects, "-p", "s-0.jsonl"), fs.ErrNotExist},
		{"outside", out, ErrOutsideProjects},
		{"symlink to outside", filepath.Join(projects, "-p", "s-4.jsonl"), ErrOutsideProjects},
		{"too deep", filepath.Join(projects, "-p", "deep", "s-3.jsonl"), ErrOutsideProjects},
		{"directly in the projects dir", filepath.Join(projects, "top.jsonl"), ErrOutsideProjects},
		{"dot dot out", filepath.Join(projects, "-p", "..", "..", "outside", "s-2.jsonl"), ErrOutsideProjects},
		{"bad id", filepath.Join(projects, "-p", "bad id.jsonl"), ErrBadID},
		{"not jsonl", filepath.Join(projects, "-p", "s-1.txt"), ErrBadID},
		{"empty", "", ErrBadID},
		{"nul byte", filepath.Join(projects, "-p", "s-1\x00.jsonl"), ErrBadID},
		{"long id", filepath.Join(projects, "-p", strings.Repeat("a", 97)+".jsonl"), ErrBadID},
		{"fifo", fifo, ErrNotRegular},
		{"directory", filepath.Join(projects, "-p", "s-7.jsonl"), ErrNotRegular},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			done := make(chan error, 1)
			go func() {
				_, err := SessionFilesFor(projects, c.path)
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, c.is) {
					t.Errorf("error %v, want %v", err, c.is)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("SessionFilesFor blocked")
			}
		})
	}

	// a second name for a session inside the projects dir is that session
	sf, err := SessionFilesFor(projects, filepath.Join(projects, "-p", "s-5.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if sf.ID != "s-1" || filepath.Base(sf.Main.Resolved) != "s-1.jsonl" {
		t.Errorf("second name: %+v", sf)
	}

	if _, err := SessionFilesFor("", good); !errors.Is(err, ErrNoProjectsDir) {
		t.Errorf("no projects dir: %v", err)
	}
	if _, err := SessionFilesFor(filepath.Join(root, "nowhere"), good); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing projects dir: %v", err)
	}
}

// TestSessionFilesForSubagentsOutsideRefused: a subagents dir or a
// model-calls record that leads outside the projects dir is not listed.
func TestSessionFilesForSubagentsOutsideRefused(t *testing.T) {
	root := t.TempDir()
	projects := filepath.Join(root, "projects")
	outside := filepath.Join(root, "outside")
	sub := filepath.Join(projects, "-p", "s-1", "subagents")
	for _, d := range []string{sub, filepath.Join(outside, ModelCallsDir)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	main := filepath.Join(projects, "-p", "s-1.jsonl")
	for _, p := range []string{main, filepath.Join(sub, "agent-a1.jsonl"), filepath.Join(outside, "agent-a2.jsonl"), filepath.Join(outside, ModelCallsDir, ModelCallsFile)} {
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(outside, "agent-a2.jsonl"), filepath.Join(sub, "agent-a2.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, ModelCallsDir), filepath.Join(sub, ModelCallsDir)); err != nil {
		t.Fatal(err)
	}
	sf, err := SessionFilesFor(projects, main)
	if err != nil {
		t.Fatal(err)
	}
	if len(sf.SubagentFiles) != 1 || sf.SubagentFiles[0].Name != "agent-a1.jsonl" || sf.Calls != nil {
		t.Errorf("listed %+v calls %+v, want only agent-a1.jsonl", sf.SubagentFiles, sf.Calls)
	}
}

// TestModifiedSince: the sessions whose main file changed at or after a
// time, with their files, found from directory listings and Stat alone.
func TestModifiedSince(t *testing.T) {
	projects := filepath.Join(t.TempDir(), "projects")
	for _, name := range []string{"e2e-canary", "e2e-deny", "synthetic-subagents", "b1-fork-compact"} {
		copyTree(t, fixtureProjects(t, name), projects)
	}
	all, err := DiscoverAll(projects)
	if err != nil {
		t.Fatal(err)
	}
	cut := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	old, recent := cut.Add(-time.Hour), cut.Add(time.Hour)
	want := map[string]bool{}
	for i, s := range all {
		mt := old
		if i%2 == 0 {
			mt = recent
			want[s.ID] = true
		}
		if i == 0 {
			mt = cut // exactly at the time counts
		}
		if err := os.Chtimes(s.Main.Resolved, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ModifiedSince(projects, cut)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d sessions, want %d", len(got), len(want))
	}
	full, err := DiscoverAll(projects)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]SessionFiles{}
	for _, s := range full {
		byID[s.ID] = s
	}
	for i, s := range got {
		if !want[s.ID] {
			t.Errorf("listed %s, which was not modified since", s.ID)
		}
		d := byID[s.ID]
		if s.Main != d.Main || len(s.SubagentFiles) != len(d.SubagentFiles) || (s.Calls == nil) != (d.Calls == nil) || s.Subagents != d.Subagents {
			t.Errorf("%s differs from DiscoverAll:\n got %+v\nwant %+v", s.ID, s, d)
		}
		if i > 0 && got[i-1].ModTime.Before(s.ModTime) {
			t.Errorf("not newest first at %d", i)
		}
	}
	if all, err := ModifiedSince(projects, time.Time{}); err != nil || len(all) != len(full) {
		t.Errorf("zero time: %d sessions, err %v; want %d", len(all), err, len(full))
	}
	if none, err := ModifiedSince(filepath.Join(projects, "missing"), cut); err != nil || none != nil {
		t.Errorf("missing projects dir: %v %v", none, err)
	}
	if _, err := ModifiedSince("", cut); !errors.Is(err, ErrNoProjectsDir) {
		t.Errorf("no projects dir: %v", err)
	}
}

// TestModifiedSinceRefusesOutsideAndDedupes: the checks of DiscoverAll hold
// for the stat-only listing too.
func TestModifiedSinceRefusesOutsideAndDedupes(t *testing.T) {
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
	write(filepath.Join(projects, "-real", "bad id.jsonl"))
	write(filepath.Join(projects, "-real", "notes.txt"))
	write(filepath.Join(projects, "top.jsonl"))
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Symlink(outside, filepath.Join(projects, "-linked")))
	must(os.Symlink(filepath.Join(outside, "out-1.jsonl"), filepath.Join(projects, "-real", "s-2.jsonl")))
	must(os.Symlink(filepath.Join(projects, "-real", "s-1.jsonl"), filepath.Join(projects, "-real", "s-3.jsonl")))
	must(os.Symlink(filepath.Join(projects, "-real"), filepath.Join(projects, "-alias")))
	must(os.Mkdir(filepath.Join(projects, "-real", "s-4.jsonl"), 0o700))
	if err := syscall.Mkfifo(filepath.Join(projects, "-real", "s-5.jsonl"), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}

	got, err := ModifiedSince(projects, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "s-1" {
		t.Fatalf("got %+v, want the one session s-1", got)
	}
	all, err := DiscoverAll(projects)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Main.Resolved != got[0].Main.Resolved {
		t.Errorf("DiscoverAll disagrees: %+v", all)
	}
}

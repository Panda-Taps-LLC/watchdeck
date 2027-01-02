package skilldiff

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
	"github.com/Panda-Taps-LLC/watchdeck/internal/ostest"
)

// TestOutsideLinksSameDirAsGit (R1 b): a directory that is the .git the
// walk skipped under another spelling (a file system may fold more than
// letter case) is named by what it is, not by its name. The walk keeps
// the device and inode of every .git it skips; no volume here gives .git a
// second spelling that is not a case variant, so the check is then given
// one directly.
func TestOutsideLinksSameDirAsGit(t *testing.T) {
	f := newFixture(t)
	f.write("alias/payload.sh", "echo hi\n")
	real, err := filepath.EvalSymlinks(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := osfile.ID(filepath.Join(real, "alias"))
	if !ok {
		t.Fatal("no file id")
	}
	// The walk keeps every .git it skips, nested ones too.
	f.write(".git/HEAD", "ref: refs/heads/main\n")
	f.write("node_modules/dep/.git/HEAD", "ref: refs/heads/main\n")
	r := reader{real: real, st: State{Entries: map[string]Entry{}}, gits: map[osfile.FileID]bool{}}
	if err := r.walk(); err != nil {
		t.Fatal(err)
	}
	for _, g := range []string{".git", "node_modules/dep/.git"} {
		if gid, _ := osfile.ID(filepath.Join(real, filepath.FromSlash(g))); !r.gits[gid] || len(r.gits) != 2 {
			t.Errorf("the walk kept %d .git directories, not %s", len(r.gits), g)
		}
	}
	for _, c := range []struct {
		gits map[osfile.FileID]bool
		want bool
	}{{nil, false}, {map[osfile.FileID]bool{id: true}, true}} {
		lc := linkCheck{real: real, gits: c.gits}
		lc.setTrail(f.dir)
		if got, err := lc.leaves("scripts/run.sh", "../alias/payload.sh"); err != nil || got != c.want {
			t.Errorf("gits %v: leaves = %v, %v; want %v", c.gits, got, err, c.want)
		}
	}
}

// TestLinkStepsBound: following links is bounded per skill. A skill whose
// links take more steps than the bound is too large to compare whole.
func TestLinkStepsBound(t *testing.T) {
	defer func(n int) { maxLinkSteps = n }(maxLinkSteps)
	maxLinkSteps = 20
	f := newFixture(t)
	f.link("scripts/long.py", strings.Repeat("./", 30)+"run.py")
	st := f.read()
	if want := "its links take more than 20 steps to follow"; st.Over != want {
		t.Errorf("over = %q, want %q", st.Over, want)
	}
	if r := Compare(nil, f.skill(), st, manifest.Default()); r.Status != TooLarge {
		t.Errorf("status = %s, want %s", r.Status, TooLarge)
	}
	maxLinkSteps = 1000
	if st := f.read(); st.Over != "" || len(st.Outside) != 0 {
		t.Errorf("under the bound: over %q, outside %q", st.Over, st.Outside)
	}
}

// TestOutsideLinksUnreadablePart: a part that exists but cannot be looked
// at (a directory without search permission) stops the lookup, and the link
// is named, since diff cannot tell where it leads.
func TestOutsideLinksUnreadablePart(t *testing.T) {
	if ostest.NoModes() {
		t.Skip("root looks into any directory")
	}
	f := newFixture(t)
	locked := filepath.Join(f.dir, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	f.link("scripts/in.sh", "../locked/x")
	if err := os.Chmod(locked, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	st := f.read()
	if want := []string{"scripts/in.sh"}; !reflect.DeepEqual(st.Outside, want) {
		t.Errorf("outside = %q, want %q", st.Outside, want)
	}
}

// TestOutsideLinksThroughFoundPath: when the skill's directory as found is
// itself a link (an installer's ~/.claude/skills/tool -> a store), a link
// whose target goes through that path counts as inside, since diff reads
// where it leads; one to a sibling of the found path is named.
func TestOutsideLinksThroughFoundPath(t *testing.T) {
	f := newFixture(t)
	store := filepath.Join(f.root, "store", "tool")
	if err := os.MkdirAll(filepath.Dir(store), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.dir, store); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store, f.dir); err != nil {
		t.Fatal(err)
	}
	if sk := f.skill(); sk.Root != f.dir {
		t.Fatalf("found at %s, want %s", sk.Root, f.dir)
	}
	f.link("scripts/found.py", filepath.Join(f.dir, "scripts", "run.py"))
	f.link("scripts/other.py", filepath.Join(f.home, ".claude", "skills", "other", "x.py"))
	f.link("scripts/store.py", filepath.Join(f.root, "store", "other", "x.py"))
	st := f.read()
	if want := []string{"scripts/other.py", "scripts/store.py"}; !reflect.DeepEqual(st.Outside, want) {
		t.Errorf("outside = %q, want %q", st.Outside, want)
	}
}

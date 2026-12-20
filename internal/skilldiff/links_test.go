package skilldiff

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
)

// TestOutsideLinksSameDirAsGit (R1 b): a directory that is the .git the
// walk skipped under another spelling (a file system may fold more than
// letter case) is named by what it is, not by its name. No volume here
// gives .git a second spelling that is not a case variant, so the check
// is given one directly.
func TestOutsideLinksSameDirAsGit(t *testing.T) {
	f := newFixture(t)
	f.write("alias/payload.sh", "echo hi\n")
	real, err := filepath.EvalSymlinks(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(filepath.Join(real, "alias"))
	if err != nil {
		t.Fatal(err)
	}
	id, ok := idOf(fi)
	if !ok {
		t.Fatal("no file id")
	}
	for _, c := range []struct {
		gits map[fileID]bool
		want bool
	}{{nil, false}, {map[fileID]bool{id: true}, true}} {
		lc := linkCheck{real: real, homes: [2]string{real, f.dir}, gits: c.gits}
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
	if os.Geteuid() == 0 {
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

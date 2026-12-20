package runner

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
)

// TestDropWritableUserExec: a program the user's override added to a
// skill's exec list (allow --exec) is dropped when the sandboxed script
// could change what it runs: the path as spelled, one of its parent
// directories once resolved, any link on the way, or the program it
// resolves to lies under a place the script may write. A program outside
// those places, and a manifest's own entry, stay. Runs on every OS; the
// Seatbelt run is TestRunExecUserEntryWritableRefused.
func TestDropWritableUserExec(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	proj := filepath.Join(root, "proj")   // the run's working directory
	tmp := filepath.Join(root, "tmp")     // the run's temp dir
	grant := filepath.Join(root, "grant") // a write grant
	out := filepath.Join(root, "outside", "bin")
	for _, d := range []string{filepath.Join(home, "bin"), filepath.Join(proj, ".venv", "bin"), filepath.Join(proj, "sub"), tmp, grant, out} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := func(p string) string {
		t.Helper()
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	link := func(target, p string) string {
		t.Helper()
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	prog := file(filepath.Join(out, "real"))
	file(filepath.Join(home, "bin", "ok"))
	inCWD := file(filepath.Join(proj, "tool"))
	manifestOwn := file(filepath.Join(proj, "own"))
	file(filepath.Join(proj, "sub", "x"))

	keep := []string{
		prog,                                // outside every writable place
		"~/bin/ok",                          // under home, which the run may not write
		filepath.Join(out, "missing"),       // absent, and nowhere the script could create it
		link(prog, filepath.Join(out, "a")), // a link outside to a program outside
	}
	drop := []string{
		inCWD,                        // in the working directory: the script can replace it
		filepath.Join(proj, "later"), // absent there: the script can create it
		link(prog, filepath.Join(proj, ".venv", "bin", "python3")),                    // a venv's link in the project, to a program outside
		link(inCWD, filepath.Join(out, "py")),                                         // a link outside to a program in the project
		link("../../proj/tool", filepath.Join(out, "rel")),                            // the same, relative
		filepath.Join(link(filepath.Join(proj, "sub"), filepath.Join(out, "d")), "x"), // a parent that resolves into the project
		link(link(prog, filepath.Join(grant, "hop")), filepath.Join(out, "chain")),    // a link on the way lies in a write grant
		file(filepath.Join(tmp, "t")),                                                 // the run's temp dir
		link(filepath.Join(out, "loop"), filepath.Join(out, "loop")),                  // a loop: what it runs cannot be told
	}

	eff := manifest.Default()
	eff.ExecAny = false
	eff.Exec = append([]string{manifestOwn, "/bin/sh"}, append(append([]string{}, keep...), drop...)...)
	eff.ExecUser = append(append([]string{}, keep...), drop...)
	places := []string{proj, tmp, grant}

	got, gone := dropWritableUserExec(eff, home, places)
	if !reflect.DeepEqual(gone, drop) {
		t.Errorf("dropped:\n got %q\nwant %q", gone, drop)
	}
	if want := append([]string{manifestOwn, "/bin/sh"}, keep...); !reflect.DeepEqual(got.Exec, want) {
		t.Errorf("Exec:\n got %q\nwant %q", got.Exec, want)
	}
	if !reflect.DeepEqual(got.ExecUser, keep) {
		t.Errorf("ExecUser:\n got %q\nwant %q", got.ExecUser, keep)
	}
	// The input is not changed.
	if len(eff.Exec) != 2+len(keep)+len(drop) || len(eff.ExecUser) != len(keep)+len(drop) {
		t.Error("dropWritableUserExec changed its input")
	}

	// The profile's list is built from what is left: the kept link names
	// the program it resolves to, ~ is expanded, a dropped entry's program
	// is gone unless a kept entry names it too.
	list := execAllowList(got.Exec, home)
	for _, want := range []string{prog, filepath.Join(home, "bin", "ok"), manifestOwn} {
		if !slices.Contains(list, want) {
			t.Errorf("ExecAllow %q lacks %s", list, want)
		}
	}
	if slices.Contains(list, inCWD) || slices.Contains(list, filepath.Join(tmp, "t")) {
		t.Errorf("ExecAllow %q keeps a dropped program", list)
	}

	// With exec unrestricted, or nothing marked, nothing is looked at.
	anyEff := manifest.Default()
	anyEff.ExecUser = []string{inCWD}
	if _, gone := dropWritableUserExec(anyEff, home, places); gone != nil {
		t.Errorf("exec any: dropped %q", gone)
	}
}

// TestExecWritableUnreadableLink: a symlink on the way that Lstat sees but
// Readlink cannot read (it was removed or replaced in between) counts as
// writable, so a user entry through it is dropped: what it runs cannot be
// told. The same link, read, leads outside every place and is kept.
func TestExecWritableUnreadableLink(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prog := filepath.Join(root, "real")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(prog, link); err != nil {
		t.Fatal(err)
	}
	places := []string{filepath.Join(root, "proj")}
	if ExecWritable(link, places) {
		t.Fatalf("a readable link outside every place counts as writable")
	}
	old := execReadlink
	execReadlink = func(string) (string, error) { return "", os.ErrNotExist }
	t.Cleanup(func() { execReadlink = old })
	if !ExecWritable(link, places) {
		t.Error("a link that cannot be read is kept")
	}
	eff := manifest.Default()
	eff.ExecAny = false
	eff.Exec = []string{link}
	eff.ExecUser = []string{link}
	if _, gone := dropWritableUserExec(eff, root, places); !slices.Equal(gone, []string{link}) {
		t.Errorf("dropped %q, want the unreadable link", gone)
	}
}

// TestRunWritablePlaces: the places a run's script may write, in every
// spelling the comparison needs: the working directory as given and as
// resolved, the run's temp dir and TMPDIR, /tmp and /private/tmp, the
// per-user temp trees under /var/folders and its /private form, and each
// write grant. ExecWritable matches a spelled path under any of them, case
// folded like the protected-path check.
func TestRunWritablePlaces(t *testing.T) {
	places := runWritablePlaces("/Users/me/link/proj", "/Users/me/real/proj", "/private/var/folders/ab/cd/T",
		map[string]string{"TMPDIR": "/var/folders/ab/cd/T/"}, []string{"/data/out"})
	for _, want := range []string{"/Users/me/link/proj", "/Users/me/real/proj", "/private/var/folders/ab/cd/T", "/var/folders/ab/cd/T",
		"/tmp", "/private/tmp", "/var/folders", "/private/var/folders", "/data/out"} {
		if !slices.Contains(places, want) {
			t.Errorf("places %q lack %s", places, want)
		}
	}
	for p, want := range map[string]bool{
		"/tmp/tool":                                    true,
		"/private/tmp/x/y":                             true,
		"/var/folders/zz/yy/T/x":                       true,
		"/private/var/folders/zz/C/x":                  true,
		"/Users/me/link/proj/.venv/bin/python3":        true,
		"/Users/me/REAL/proj/tool":                     true,
		"/data/out/bin/x":                              true,
		"/usr/bin/true":                                false,
		"/Users/me/.pyenv/versions/3.12.1/bin/python3": false,
		"/Users/me/real/projector":                     false,
	} {
		if got := ExecWritable(p, places); got != want {
			t.Errorf("ExecWritable(%q) = %v, want %v", p, got, want)
		}
	}
	// No TMPDIR: the run's temp dir still counts; nothing empty sneaks in.
	for _, p := range runWritablePlaces("/w", "/w", "/t", nil, nil) {
		if p == "" || !strings.HasPrefix(p, "/") {
			t.Errorf("place %q is not absolute", p)
		}
	}
}

// TestWorkdirRefused: run refuses to start in a working directory its
// backend's profile compiler rejects. Seatbelt (macOS, profile.Compile)
// rejects / and every directory above home; bwrap (Linux,
// profile.BwrapArgs) rejects only /, so a Linux run from above home goes
// ahead with that directory writable. Home itself and a directory under it
// are fine on both. Both compilers are pure, so both systems' rows run on
// every OS. allow --exec asks this before it leaves the current directory
// out of its warning (TestAllowExecHomeIsNotHere).
func TestWorkdirRefused(t *testing.T) {
	for _, c := range []struct {
		goos, dir, home string
		want            bool
	}{
		{"darwin", "/", "/Users/me", true},
		{"darwin", "/Users", "/Users/me", true},
		{"darwin", "/Users/me", "/Users/me", false},
		{"darwin", "/Users/me/proj", "/Users/me", false},
		{"darwin", "/Users/meow", "/Users/me", false},
		{"darwin", "/opt/work", "/Users/me", false},
		{"linux", "/", "/home/me", true},
		{"linux", "/home", "/home/me", false},
		{"linux", "/home/me", "/home/me", false},
		{"linux", "/home/me/proj", "/home/me", false},
		{"linux", "/opt/work", "/home/me", false},
	} {
		if got := WorkdirRefused(c.goos, c.dir, c.home); got != c.want {
			t.Errorf("%s: a run from %s with home %s refused %v, want %v", c.goos, c.dir, c.home, got, c.want)
		}
	}
}

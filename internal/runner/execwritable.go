package runner

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/profile"
)

// maxExecLinks bounds the symlinks ExecWritable follows for one path, like
// the kernel's own limit; past it the path counts as writable.
const maxExecLinks = 40

// execReadlink reads a link for ExecWritable; tests replace it to see a
// link that Lstat found but that cannot be read.
var execReadlink = os.Readlink

// tempTrees are the temp places of every run, whatever TMPDIR says: the
// profile always allows writes to /private/tmp, and on macOS the per-user
// temp dirs live under /var/folders. Each in both spellings.
func tempTrees() []string {
	return []string{"/tmp", "/private/tmp", "/var/folders", "/private/var/folders"}
}

// runWritablePlaces lists the places a sandboxed script of one run may
// write, in every spelling a comparison needs: the working directory as
// given and as resolved, the run's temp dir (with and without /private),
// TMPDIR, the temp trees, and each resolved write grant. Each entry is
// cleaned and absolute, and its resolved form is listed beside it.
func runWritablePlaces(cwd, realCWD, realTMP string, environ map[string]string, writes []string) []string {
	var out []string
	add := func(p string) {
		if p == "" || !filepath.IsAbs(p) {
			return
		}
		p = filepath.Clean(p)
		for _, x := range []string{p, resolveExisting(p)} {
			if !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
	}
	add(cwd)
	add(realCWD)
	add(realTMP)
	if rest, ok := strings.CutPrefix(filepath.Clean(realTMP), "/private/"); ok {
		add("/" + rest)
	}
	add(environ["TMPDIR"])
	for _, d := range tempTrees() {
		add(d)
	}
	for _, w := range writes {
		add(w)
	}
	return out
}

// HerePlaces is what `watchdeck allow --exec` checks when it writes an
// entry: the current directory and the temp dirs. It cannot know a later
// run's working directory or write grants; run checks those itself
// (dropWritableUserExec).
func HerePlaces(cwd string, environ map[string]string) []string {
	return runWritablePlaces(cwd, realPath(cwd), userTempDir(environ), environ, []string{os.TempDir()})
}

// WorkdirRefused reports whether run refuses to start in dir on goos
// because the backend's profile compiler rejects dir as a working
// directory, which a run may write. dir and home are resolved, as run
// passes them. Seatbelt (macOS, profile.Compile) rejects / and every
// directory above home, since an allow there would undo the home deny;
// bwrap (Linux, profile.BwrapArgs) rejects only /, so a Linux run from
// above home goes ahead with that directory writable. It asks the
// compiler itself with nothing else in the policy, so the answer follows
// the compiler (TestWorkdirRefused).
func WorkdirRefused(goos, dir, home string) bool {
	r := profile.Resolved{CWD: dir, Tmp: dir, Home: home, ExecAny: true, DenyAllWrites: true}
	var err error
	if goos == "linux" { // the same choice as compile
		_, _, err = profile.BwrapArgs(r)
	} else {
		_, err = profile.Compile(r)
	}
	return err != nil
}

// ExecWritable reports whether a script that may write under places could
// change what the program at p runs: p as spelled lies under one of them,
// or a directory on its way does once resolved, or a symlink on the way
// does, or the program it finally resolves to does. p is walked one
// component at a time, as the kernel resolves it, following every link;
// an absent component makes the rest literal (the script could create it
// there). A path that is not absolute, a link that cannot be read and a
// chain longer than maxExecLinks count as writable: what they run cannot be
// told. Comparisons are case-folded (underAny), so on a case-insensitive
// filesystem another spelling of a place is still that place.
func ExecWritable(p string, places []string) bool {
	if !filepath.IsAbs(p) {
		return true
	}
	p = filepath.Clean(p)
	if underAny(p, places) {
		return true
	}
	resolved := "/"
	rest := splitPath(p)
	links := 0
	for len(rest) > 0 {
		c := rest[0]
		rest = rest[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, c)
		if underAny(next, places) {
			return true
		}
		fi, err := os.Lstat(next)
		if err != nil {
			return underAny(filepath.Join(append([]string{next}, rest...)...), places)
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			resolved = next
			continue
		}
		if links++; links > maxExecLinks {
			return true
		}
		target, err := execReadlink(next)
		if err != nil {
			return true
		}
		if filepath.IsAbs(target) {
			resolved = "/"
		}
		rest = append(splitPath(target), rest...)
	}
	return underAny(resolved, places)
}

// splitPath splits p into its components; empty ones are kept and skipped
// by the walk.
func splitPath(p string) []string {
	return strings.Split(strings.TrimPrefix(p, "/"), "/")
}

// expandHome spells an entry under ~ (normPath writes ${HOME} as ~) with
// home.
func expandHome(e, home string) string {
	if e == "~" || strings.HasPrefix(e, "~/") {
		return home + strings.TrimPrefix(e, "~")
	}
	return e
}

// dropWritableUserExec returns eff without the exec entries that came from
// the user's override (eff.ExecUser, `watchdeck allow --exec`) and that the
// sandboxed script could change (ExecWritable against places), and the
// entries it dropped, in list order. A program in the project, in a temp
// dir or in a write grant, or a link that leads there, could be replaced or
// repointed by the script, now or before the next run, and the allow would
// then cover whatever it put there. A manifest's own entries are the skill
// author's request and are not checked (DESIGN section 23, Known limits).
// eff is not changed.
func dropWritableUserExec(eff manifest.Effective, home string, places []string) (manifest.Effective, []string) {
	if eff.ExecAny || len(eff.ExecUser) == 0 {
		return eff, nil
	}
	var gone []string
	kept := []string{}
	for _, e := range eff.Exec {
		if slices.Contains(eff.ExecUser, e) && ExecWritable(expandHome(e, home), places) {
			gone = append(gone, e)
			continue
		}
		kept = append(kept, e)
	}
	if gone == nil {
		return eff, nil
	}
	var user []string
	for _, e := range eff.ExecUser {
		if !slices.Contains(gone, e) {
			user = append(user, e)
		}
	}
	eff.Exec, eff.ExecUser = kept, user
	return eff, gone
}

// execAllowList is the profile's exec list for a restricted Exec: each
// entry expanded against home and resolved through its symlinks (Seatbelt
// matches the program a path resolves to), duplicates removed, sorted.
func execAllowList(exec []string, home string) []string {
	var out []string
	for _, e := range exec {
		if x := realPath(expandHome(e, home)); !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

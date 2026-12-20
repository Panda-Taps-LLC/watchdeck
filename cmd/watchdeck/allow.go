package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
	"github.com/Panda-Taps-LLC/watchdeck/internal/runner"
)

const allowUsage = `usage: watchdeck allow <skill|*> [--network none|localhost|all] [--write PATH]... [--remove-write PATH]... [--exec PATH]... [--remove-exec PATH]... [--caches|--no-caches] [--auto|--no-auto] [--reset] [--show] [--for DURATION]

Edits the grant for a skill ("*" = every skill) in the user overrides file
(~/.config/watchdeck/overrides.yaml). --network all|localhost, --write,
--exec, --caches and --auto widen; --network none, --remove-write,
--remove-exec, --no-caches, --no-auto take back; --reset deletes the skill's
whole block. Only the user file can grant beyond the project; a project
.watchdeck.yaml is clipped.
--exec PATH adds one program (an absolute path, or one under ~/) to the
exec list of a skill whose PERMISSIONS.yaml restricts exec; it changes
nothing for a skill that may run anything. Name the real program: watchdeck
run ignores one that is in, or leads into, a place the sandboxed script may
write (the run's working directory, a temp dir, a write grant), and allow
warns when it is under the current directory (unless that is home, /, or
on macOS a directory above home, where no run starts) or a temp dir. Inside
a venv, command -v python3 prints the venv's link in the project; list what
it points to (realpath "$(command -v python3)").
A framework build of Python, such as Homebrew's, is a launcher that starts
Resources/Python.app/Contents/MacOS/Python under the same Versions/3.X
directory, so list that too (without it the run fails with a posix_spawn
error). A pyenv or asdf shim is a shell script that runs the tool's own
helpers and coreutils: list the real interpreter (pyenv which python3, asdf
which python3) and call it by that path; the shim itself would need all of
those listed too. A mise shim is a link to mise, which then starts the real
program: list mise which python3 the same way. Enforced on macOS only.
--show prints the file. --for 1h (at most 8h) widens the grant for that
long only: it is written as a timed entry that ends by itself (watchdeck
rules pause --list shows it, rules resume ends it early), never with
--auto, and only with flags that widen. The result is re-parsed strictly and written
atomically, so the file can never be left invalid. The file is written as
policy file v2; the previous file is kept beside it as overrides.yaml.bak-<ts>.
`

// cmdAllow maps the flags onto a manifest.Edit and applies it through
// policy.Update (the file's lock, then policy.Apply and policy.Save). The
// dashboard takes the same path, so the two never disagree about what a
// grant means.
func cmdAllow(args []string) int {
	fs := flag.NewFlagSet("allow", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, allowUsage)
	}
	network := fs.String("network", "", "none | localhost | all")
	var writes, removeWrites multiFlag
	fs.Var(&writes, "write", "extra writable path (repeatable)")
	fs.Var(&removeWrites, "remove-write", "take a writable path back (repeatable)")
	var execs, removeExecs multiFlag
	fs.Var(&execs, "exec", "extra program for a skill's exec list: absolute or under ~/ (repeatable)")
	fs.Var(&removeExecs, "remove-exec", "take a program back (repeatable)")
	caches := fs.Bool("caches", false, "allow interpreter cache dirs (~/Library/Caches, ~/.cache, ~/.npm/_cacache)")
	noCaches := fs.Bool("no-caches", false, "take the cache dirs back")
	auto := fs.Bool("auto", false, "run this skill's scripts without asking")
	noAuto := fs.Bool("no-auto", false, "ask again for this skill")
	reset := fs.Bool("reset", false, "delete the skill's whole override block")
	show := fs.Bool("show", false, "print the overrides file and exit")
	forDur := fs.String("for", "", "widen for this long only (at most 8h)")
	pos, flagArgs := splitAllowArgs(args)
	if err := fs.Parse(flagArgs); err != nil {
		return 3 // unknown flag, bad value or -h; the flag package has printed why
	}
	hp, _, err := hostPaths()
	if err != nil {
		fmt.Fprintln(os.Stderr, "watchdeck allow:", err)
		return 2
	}
	path := hp.OverridesFile()
	if *show {
		b, err := os.ReadFile(path)
		if err != nil {
			fmt.Printf("%s: none\n", path)
			return 0
		}
		fmt.Print(string(b))
		return 0
	}
	if len(pos) != 1 || fs.NArg() > 0 {
		fmt.Fprint(os.Stderr, allowUsage)
		return 3
	}
	skill := pos[0]
	if !manifest.ValidSkillName(skill) {
		fmt.Fprintf(os.Stderr, "watchdeck allow: invalid skill name %q (%s)\n", skill, manifest.SkillNameRule)
		return 3
	}
	if *caches && *noCaches {
		fmt.Fprintln(os.Stderr, "watchdeck allow: --caches and --no-caches are exclusive")
		return 3
	}
	if *auto && *noAuto {
		fmt.Fprintln(os.Stderr, "watchdeck allow: --auto and --no-auto are exclusive")
		return 3
	}

	var e manifest.Edit
	if *network != "" {
		n, err := manifest.ParseNetwork(*network)
		if err != nil {
			fmt.Fprintln(os.Stderr, "watchdeck allow:", err)
			return 3
		}
		e.Network = &n
	}
	e.AddWrite = []string(writes)
	e.RemoveWrite = []string(removeWrites)
	for _, p := range execs {
		// The parser's own rule, said here with the flag's name; the value
		// is the person's own typing, so it may be repeated.
		if !manifest.ValidExecPath(p) {
			fmt.Fprintf(os.Stderr, "watchdeck allow: --exec %q: name the program by an absolute path or one under ~/ (the real one: realpath \"$(command -v NAME)\", or pyenv, asdf or mise which NAME behind a shim)\n", p)
			return 3
		}
	}
	for _, w := range execHereWarnings(execs, hp.Home, runtime.GOOS) {
		fmt.Fprintln(os.Stderr, w)
	}
	e.AddExec = []string(execs)
	e.RemoveExec = []string(removeExecs)
	if *caches || *noCaches {
		v := *caches
		e.Caches = &v
	}
	if *auto || *noAuto {
		v := *auto
		e.AutoAllow = &v
	}
	e.Reset = *reset
	if *forDur != "" {
		return allowFor(skill, *forDur, e, hp)
	}
	// Compare grants on real paths too, so /Users/me/.ssh (or a symlink to
	// it) is refused like ~/.ssh.
	e.Home = hp.Home
	if e.Empty() {
		fmt.Fprint(os.Stderr, allowUsage)
		return 3
	}

	// One locked load, change and save (policy.Update), so a write by
	// another watchdeck (a budget extra from the dashboard, say) between
	// this command's load and its save is never lost. Saved as policy file
	// v2; the previous file is kept as .bak-<ts>.
	var over manifest.Overrides
	refused := false
	_, changed, err := policy.Update(path, func(f *policy.File) (bool, error) {
		ch, err := policy.Apply(f, policy.Edit{Kind: policy.KindSkill, Name: skill, Grant: e})
		if err != nil {
			refused = true
			return false, err
		}
		over = f.SkillOverrides()
		return ch, nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "watchdeck allow:", err)
		if refused {
			return 3 // the edit itself; a file, lock or write error is 2
		}
		return 2
	}
	if changed {
		fmt.Printf("updated %s\n", path)
	} else {
		fmt.Printf("%s: no change\n", path)
	}
	eff, _ := manifest.Grant(skill, over, manifest.Overrides{})
	fmt.Printf("  %s: %s", skill, eff.Summary())
	if eff.AutoAllow {
		fmt.Print(" auto_allow")
	}
	fmt.Println()
	return 0
}

// execHereWarnings returns one warning per --exec program that is in, or
// leads into, the current directory or a temp dir (runner.ExecWritable
// over runner.HerePlaces). The entry is still written: a run in another
// directory may keep it, and only run knows its own working directory and
// write grants (it drops what its script could change). The current
// directory does not count when it is home, compared as run compares it: a
// terminal usually starts in home, and a run from home warns about that
// itself. Nor does it count when no run on goos starts there
// (runner.WorkdirRefused): / everywhere, and on macOS every directory above
// home, which the Seatbelt profile refuses. bwrap refuses only /, so on
// Linux a directory above home counts. The value is the person's own
// typing, quoted.
func execHereWarnings(execs []string, home, goos string) []string {
	if len(execs) == 0 {
		return nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	} else if rc, rh := resolvedPath(cwd), resolvedPath(home); rc == rh || runner.WorkdirRefused(goos, rc, rh) {
		cwd = ""
	}
	places := runner.HerePlaces(cwd, paths.EnvMap(os.Environ()))
	var out []string
	for _, p := range execs {
		abs := p
		for _, root := range []string{"~/", "${HOME}/"} {
			if rest, ok := strings.CutPrefix(p, root); ok {
				abs = filepath.Join(home, rest)
			}
		}
		if runner.ExecWritable(abs, places) {
			out = append(out, fmt.Sprintf("watchdeck allow: warning: --exec %q is in, or leads into, the current directory or a temp dir. A run whose working directory holds it, and every run for a temp dir, ignores it, because the sandboxed script could change it; list the real program. Inside a venv, command -v python3 prints the venv's link, and realpath \"$(command -v python3)\" prints the program it points to; a framework build of Python, such as Homebrew's, also starts Resources/Python.app/Contents/MacOS/Python under its Versions/3.X directory, so list that too.", p))
		}
	}
	return out
}

// resolvedPath is p with its symlinks resolved, or p cleaned when that fails.
func resolvedPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// allowTakesValue reports whether an allow flag is followed by a separate
// value, so the positional skill name can be told apart from one.
func allowTakesValue(arg string) bool {
	name := strings.TrimLeft(arg, "-")
	if strings.Contains(name, "=") {
		return false // --network=all carries its value
	}
	switch name {
	case "network", "write", "remove-write", "exec", "remove-exec", "for":
		return true
	}
	return false
}

// splitAllowArgs separates positional arguments (the skill name, which may
// come before or after the flags) from the flags and their values. Only the
// first positional is removed; a second one stays in flagArgs so flag.Parse
// stops there and the caller reports a usage error.
func splitAllowArgs(args []string) (pos, flagArgs []string) {
	dropped := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			if !dropped {
				dropped = true
				continue
			}
		}
		flagArgs = append(flagArgs, a)
		if allowTakesValue(a) && i+1 < len(args) {
			flagArgs = append(flagArgs, args[i+1])
			i++
		}
	}
	return pos, flagArgs
}

// allowFor is allow --for: the widening flags of e become a timed grant
// (rulebook.GrantFor; --exec included). Anything that narrows, auto_allow and "*" are
// usage errors (exit 3); nothing is written then.
func allowFor(skill, spec string, e manifest.Edit, hp paths.Paths) int {
	d, err := time.ParseDuration(spec)
	if err != nil || d <= 0 || d > rulebook.MaxGrantFor {
		fmt.Fprintln(os.Stderr, "watchdeck allow: --for takes a duration up to 8h, such as 1h")
		return 3
	}
	switch {
	case skill == "*":
		fmt.Fprintln(os.Stderr, "watchdeck allow: --for widens one skill, not *")
		return 3
	case e.AutoAllow != nil || e.ClearAutoAllow:
		fmt.Fprintln(os.Stderr, "watchdeck allow: --for never sets auto_allow (a timed grant still asks)")
		return 3
	case e.Reset || len(e.RemoveWrite) > 0 || len(e.RemoveExec) > 0 || e.ClearNetwork || (e.Caches != nil && !*e.Caches) || (e.Network != nil && *e.Network == manifest.NetNone):
		fmt.Fprintln(os.Stderr, "watchdeck allow: --for only widens (--network localhost|all, --write, --exec, --caches)")
		return 3
	}
	var edits []rulebook.UngrantedEdit
	if e.Network != nil {
		edits = append(edits, rulebook.UngrantedEdit{Skill: skill, Field: "network", Value: e.Network.String()})
	}
	for _, w := range e.AddWrite {
		edits = append(edits, rulebook.UngrantedEdit{Skill: skill, Field: "write", Value: w})
	}
	for _, x := range e.AddExec {
		edits = append(edits, rulebook.UngrantedEdit{Skill: skill, Field: "exec", Value: x})
	}
	if e.Caches != nil && *e.Caches {
		edits = append(edits, rulebook.UngrantedEdit{Skill: skill, Field: "caches", Value: "true"})
	}
	if len(edits) == 0 {
		fmt.Fprint(os.Stderr, allowUsage)
		return 3
	}
	t, err := rulebook.GrantFor(rulebook.Input{Paths: hp}, skill, edits, d)
	if err != nil {
		fmt.Fprintln(os.Stderr, "watchdeck allow:", err)
		return 3
	}
	for _, v := range rulebook.ListTemporaries(rulebook.Input{Paths: hp}) {
		if v.ID == t.ID {
			fmt.Printf("%s until %s (%s; end it early with: %s rules resume %s)\n", v.Sentence, localTime(v.Until), t.ID, paths.BinaryName, t.ID)
			return 0
		}
	}
	fmt.Printf("granted %s for %s (%s)\n", skill, d, t.ID)
	return 0
}

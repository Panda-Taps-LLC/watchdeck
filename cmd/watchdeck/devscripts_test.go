package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Tests of the developer scripts that take pictures of a fixture home
// (screenshots.sh, walk.sh, demo-gif.sh). They run a copy of the script in
// a temp tree next to stand-ins for what it calls, so no browser, build or
// dashboard is involved; each stand-in only records how it was called.

// devScriptsTools skips when the shells the scripts need are missing.
func devScriptsTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found: %v", tool, err)
		}
	}
}

// fakeRepo copies the named scripts from this repo into root/scripts,
// keeping their mode, makes root/docs/images, and returns root.
func fakeRepo(t *testing.T, names ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"scripts", filepath.Join("docs", "images")} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(pkgDir, "..", "..", "scripts", n))
		if err != nil {
			t.Fatal(err)
		}
		writeExec(t, filepath.Join(root, "scripts", n), string(b))
	}
	return root
}

// writeExec writes an executable file, making its directory.
func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

type devRun struct {
	code   int
	output string // stdout and stderr together
}

// runDevScript runs `bash root/scripts/<name> args...` from root with
// exactly env (plus nothing inherited) and returns its exit code and output.
func runDevScript(t *testing.T, root string, env []string, name string, args ...string) devRun {
	t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join(root, "scripts", name)}, args...)...)
	cmd.Dir = root
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		code = ee.ExitCode()
	case err != nil:
		t.Fatalf("%s %v: %v", name, args, err)
	}
	return devRun{code, out.String()}
}

// readLog returns a stand-in's log, "" when it was never called.
func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestScreenshotsRefusesWordsAfterOutdir: screenshots.sh reads --only
// before OUTDIR only, so a word after OUTDIR (an --only in the wrong
// place) is refused with exit 2 before anything is taken, instead of
// being dropped and every image in docs/images retaken. An unknown
// option is refused the same way. --only before OUTDIR still takes
// only the named shot.
func TestScreenshotsRefusesWordsAfterOutdir(t *testing.T) {
	devScriptsTools(t)
	root := fakeRepo(t, "screenshots.sh")
	walkLog := filepath.Join(root, "walk.log")
	writeExec(t, filepath.Join(root, "scripts", "walk.sh"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >>'"+walkLog+"'\n")
	scratch := t.TempDir()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + scratch, "TMPDIR=" + scratch,
		"XDG_CONFIG_HOME=" + scratch + "/config", "XDG_STATE_HOME=" + scratch + "/state", "WATCHDECK_ACTIVITY=" + scratch + "/activity.jsonl"}
	shots := filepath.Join(scratch, "shots")

	for _, args := range [][]string{
		{shots, "--only", "home-budget"},
		{shots, "extra"},
		{"--bogus"},
		{"--only", "home-budget", shots, "--only", "rules"},
	} {
		r := runDevScript(t, root, env, "screenshots.sh", args...)
		if r.code != 2 {
			t.Errorf("screenshots.sh %q: exit %d, want 2\n%s", args, r.code, r.output)
		}
		if got := readLog(t, walkLog); got != "" {
			t.Errorf("screenshots.sh %q ran the walk: %s", args, got)
		}
		os.Remove(walkLog)
	}

	// --only before OUTDIR: one shot, asked of the walk (the stand-in takes
	// none, so the copy step reports it missing and exits 1)
	r := runDevScript(t, root, env, "screenshots.sh", "--only", "home-budget", shots)
	walked := readLog(t, walkLog)
	if r.code != 1 || strings.Count(walked, "--shot ") != 1 || !strings.Contains(walked, "--shot home-budget=#/#home-budget") {
		t.Errorf("--only home-budget OUTDIR: exit %d, walk called with %q\n%s", r.code, walked, r.output)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "docs", "images")); len(entries) != 0 {
		t.Errorf("docs/images written: %v", entries)
	}
}

// fixtureEnvVars are the locations the binary reads from its environment
// (paths.Resolve), each of which a fixture's env file must point inside
// the fixture before a script starts the binary there.
var fixtureEnvVars = []string{"HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "COPILOT_HOME", "WATCHDECK_ACTIVITY"}

// fixtureEnvIn is a fixture env with HOME at dir/home, as fixture-home.sh
// prints it.
func fixtureEnvIn(dir string) map[string]string {
	h := filepath.Join(dir, "home")
	return map[string]string{
		"HOME":               h,
		"XDG_CONFIG_HOME":    filepath.Join(h, ".config"),
		"XDG_CACHE_HOME":     filepath.Join(h, ".cache"),
		"XDG_STATE_HOME":     filepath.Join(h, ".local", "state"),
		"CLAUDE_CONFIG_DIR":  filepath.Join(h, ".claude"),
		"CODEX_HOME":         filepath.Join(h, ".codex"),
		"COPILOT_HOME":       filepath.Join(h, ".copilot"),
		"WATCHDECK_ACTIVITY": filepath.Join(h, ".local", "state", "watchdeck", "activity.jsonl"),
	}
}

func envList(m map[string]string) []string {
	out := []string{"PATH=" + os.Getenv("PATH")}
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}

// TestFixtureEnvCheck: fixture-env-check.sh FIXTUREDIR exits 0 only when
// every location the binary reads from its environment is set, absolute
// and, symlinks resolved, inside FIXTUREDIR; otherwise it names the
// variable and exits 2. An env file that a failed fixture build left empty
// leaves the person's own HOME in place, which is refused.
func TestFixtureEnvCheck(t *testing.T) {
	devScriptsTools(t)
	script := filepath.Join(pkgDir, "..", "..", "scripts", "fixture-env-check.sh")
	base := t.TempDir()
	fx := filepath.Join(base, "fx")
	real := filepath.Join(base, "real") // the person's own dirs
	good := fixtureEnvIn(fx)
	for _, d := range []string{good["XDG_CONFIG_HOME"], good["XDG_CACHE_HOME"], filepath.Dir(good["WATCHDECK_ACTIVITY"]), good["CLAUDE_CONFIG_DIR"], filepath.Join(real, ".claude")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// the fixture named through a symlinked parent, as /var/tmp is /private/var/tmp on macOS
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	check := func(env map[string]string, args ...string) devRun {
		t.Helper()
		cmd := exec.Command("bash", append([]string{script}, args...)...)
		cmd.Env = envList(env)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		var ee *exec.ExitError
		switch {
		case err == nil:
			return devRun{0, out.String()}
		case errors.As(err, &ee):
			return devRun{ee.ExitCode(), out.String()}
		}
		t.Fatalf("fixture-env-check.sh: %v", err)
		return devRun{}
	}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for kk, vv := range good {
			m[kk] = vv
		}
		if v == "" {
			delete(m, k)
		} else {
			m[k] = v
		}
		return m
	}

	if r := check(good, fx); r.code != 0 {
		t.Errorf("a fixture env: exit %d, want 0\n%s", r.code, r.output)
	}
	if r := check(good, filepath.Join(link, "fx")); r.code != 0 {
		t.Errorf("a fixture named through a symlink: exit %d, want 0\n%s", r.code, r.output)
	}
	if r := check(fixtureEnvIn(filepath.Join(link, "fx")), fx); r.code != 0 {
		t.Errorf("an env named through a symlink: exit %d, want 0\n%s", r.code, r.output)
	}
	// a symlink inside the fixture that leads out of it
	escape := filepath.Join(fx, "home", "escape")
	if err := os.Symlink(filepath.Join(real, ".claude"), escape); err != nil {
		t.Fatal(err)
	}
	for _, k := range fixtureEnvVars {
		for name, v := range map[string]string{
			"unset":             "",
			"outside":           filepath.Join(real, "x"),
			"a sibling":         fx + "2/home",
			"dot-dot":           filepath.Join(fx, "home", "..", "..", "real"),
			"relative":          "home/.config",
			"a symlink outside": escape,
		} {
			r := check(with(k, v), fx)
			if r.code != 2 || !strings.Contains(r.output, k) {
				t.Errorf("%s %s (%q): exit %d, want 2 naming it\n%s", k, name, v, r.code, r.output)
			}
		}
	}
	if r := check(with("WATCHDECK_ACTIVITY", "off"), fx); r.code != 2 {
		t.Errorf("WATCHDECK_ACTIVITY=off: exit %d, want 2", r.code)
	}
	// the env a failed build leaves: the person's own
	person := map[string]string{"HOME": real}
	if r := check(person, fx); r.code != 2 || !strings.Contains(r.output, "HOME") {
		t.Errorf("the person's own env: exit %d, want 2\n%s", r.code, r.output)
	}
	for _, args := range [][]string{{}, {filepath.Join(base, "missing")}, {fx, "extra"}} {
		if r := check(good, args...); r.code != 2 {
			t.Errorf("args %q: exit %d, want 2\n%s", args, r.code, r.output)
		}
	}
}

// TestFixtureHomeEnvFile: fixture-home.sh --env FILE writes the env lines
// to FILE (0600) only when the whole build succeeded, and nothing to
// stdout. A build that fails, early (OUTDIR not empty) or late (the binary
// step), leaves no FILE, so a script that sources it cannot start the
// binary with an empty env. An existing FILE is refused and left as it is.
func TestFixtureHomeEnvFile(t *testing.T) {
	fixtureTools(t)
	script := filepath.Join(pkgDir, "..", "..", "scripts", "fixture-home.sh")
	run := func(extraEnv []string, args ...string) (devRun, string) {
		t.Helper()
		cmd := exec.Command("bash", append([]string{script}, args...)...)
		cmd.Env = append(os.Environ(), extraEnv...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		var ee *exec.ExitError
		switch {
		case err == nil:
			return devRun{0, stderr.String()}, stdout.String()
		case errors.As(err, &ee):
			return devRun{ee.ExitCode(), stderr.String()}, stdout.String()
		}
		t.Fatalf("fixture-home.sh: %v", err)
		return devRun{}, ""
	}

	out := fixtureOutDir(t)
	envf := filepath.Join(filepath.Dir(out), "fx.env")
	r, stdout := run(nil, out, "--env", envf)
	if r.code != 0 {
		t.Fatalf("--env: exit %d\n%s", r.code, r.output)
	}
	if stdout != "" {
		t.Errorf("--env: stdout %q, want nothing (the lines go to the file)", stdout)
	}
	fi, err := os.Stat(envf)
	if err != nil {
		t.Fatalf("--env: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("--env file mode %v, want 0600", fi.Mode().Perm())
	}
	b, _ := os.ReadFile(envf)
	outReal, err := filepath.EvalSymlinks(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range fixtureEnvVars {
		if !strings.Contains(string(b), "export "+k+"='"+outReal+"/") {
			t.Errorf("--env file has no %s inside %s:\n%s", k, outReal, b)
		}
	}
	// the same file again: refused, kept
	r, _ = run(nil, fixtureOutDir(t), "--env", envf)
	if b2, _ := os.ReadFile(envf); r.code != 3 || !bytes.Equal(b, b2) {
		t.Errorf("--env over an existing file: exit %d, file changed %v\n%s", r.code, !bytes.Equal(b, b2), r.output)
	}

	// early failure: OUTDIR not empty
	envf2 := filepath.Join(filepath.Dir(out), "early.env")
	if r, _ := run(nil, out, "--env", envf2); r.code == 0 {
		t.Errorf("a non-empty OUTDIR: exit 0")
	}
	// late failure: the binary step fails after the home is built
	stub := filepath.Join(t.TempDir(), "fails")
	writeExec(t, stub, "#!/bin/sh\nexit 1\n")
	envf3 := filepath.Join(filepath.Dir(out), "late.env")
	if r, _ := run([]string{"WATCHDECK_BIN=" + stub}, fixtureOutDir(t), "--env", envf3); r.code == 0 {
		t.Errorf("a failing binary step: exit 0")
	}
	for _, f := range []string{envf2, envf3} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s written by a build that failed (%v)", filepath.Base(f), err)
		}
	}
}

// fixtureScriptHarness is a copy of scripts/ with stand-ins: go (writes the
// stand-in binary), node, ffmpeg and ffprobe (record and exit 0), the
// binary (records each call with its HOME; `ui ... --detach` publishes a
// port), and fixture-home.sh (records its arguments and builds the env file
// STUB_FIXTURE asks for). HOME and the XDG dirs are the person's stand-in,
// which already holds a live session marker, as a real state dir does.
type fixtureScriptHarness struct {
	root, real              string
	binLog, fixLog, nodeLog string
	env                     []string
}

func newFixtureScriptHarness(t *testing.T, script string) fixtureScriptHarness {
	t.Helper()
	root := fakeRepo(t, script, "fixture-env-check.sh")
	if err := os.MkdirAll(filepath.Join(root, "scripts", "walk", "node_modules", "playwright"), 0o755); err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	h := fixtureScriptHarness{
		root: root, real: filepath.Join(scratch, "real"),
		binLog: filepath.Join(scratch, "bin.log"), fixLog: filepath.Join(scratch, "fixture.log"), nodeLog: filepath.Join(scratch, "node.log"),
	}
	stubs := filepath.Join(scratch, "stubs")
	stubBin := filepath.Join(scratch, "stub-binary")
	writeExec(t, stubBin, `#!/bin/sh
printf '%s HOME=%s\n' "$*" "$HOME" >>"$STUB_BIN_LOG"
case " $* " in
*" --detach "*) mkdir -p "$XDG_STATE_HOME/watchdeck" && printf '{"port": 4242}\n' >"$XDG_STATE_HOME/watchdeck/ui.json" && : >"$XDG_STATE_HOME/watchdeck/ui.token" ;;
esac
exit 0
`)
	writeExec(t, filepath.Join(stubs, "go"), `#!/bin/sh
out=""
while [ $# -gt 0 ]; do [ "$1" = -o ] && out=$2; shift; done
[ -n "$out" ] && cp "$STUB_BIN" "$out" && chmod 755 "$out"
`)
	for _, n := range []string{"node", "ffmpeg", "ffprobe"} {
		writeExec(t, filepath.Join(stubs, n), "#!/bin/sh\nprintf '"+n+" %s\\n' \"$*\" >>\"$STUB_NODE_LOG\"\n")
	}
	writeExec(t, filepath.Join(root, "scripts", "fixture-home.sh"), `#!/bin/bash
# stand-in for fixture-home.sh: records its arguments, then builds the env STUB_FIXTURE names
set -eu
printf '%s\n' "$*" >>"$STUB_FIXTURE_LOG"
envf="" out="" installed=0
while [ $# -gt 0 ]; do
  case "$1" in
    --env) envf=$2; shift 2 ;;
    --many|--live|--seed|--now|--installed-at) shift 2 ;;
    --installed) installed=1; shift ;;
    *) out=$1; shift ;;
  esac
done
case "$STUB_FIXTURE" in fail) exit 3 ;; empty) [ -z "$envf" ] || : >"$envf"; exit 0 ;; esac
mkdir -p "$out"
out=$(cd "$out" && pwd -P)
if [ "$STUB_FIXTURE" = outside ]; then h=$HOME; else h="$out/home"; fi
mkdir -p "$h/.local/state/watchdeck/live" "$h/.claude/projects" "$h/.config" "$h/.cache"
: >"$h/.local/state/watchdeck/live/a9896c55-0b77-4f85-a0e0-9be2948b8aa6"
if [ "$installed" = 1 ]; then mkdir -p "$out/bin" && cp "$STUB_BIN" "$out/bin/watchdeck"; fi
text="export HOME='$h'
export XDG_CONFIG_HOME='$h/.config'
export XDG_CACHE_HOME='$h/.cache'
export XDG_STATE_HOME='$h/.local/state'
export WATCHDECK_ACTIVITY='$h/.local/state/watchdeck/activity.jsonl'"
[ "$STUB_FIXTURE" = partial ] || text="$text
export CLAUDE_CONFIG_DIR='$h/.claude'
export CODEX_HOME='$h/.codex'
export COPILOT_HOME='$h/.copilot'"
if [ -n "$envf" ]; then printf '%s\n' "$text" >"$envf"; else printf '%s\n' "$text"; fi
`)
	// the person's own dirs, with a session open
	for _, d := range []string{".config", ".cache", ".claude/projects", ".local/state/watchdeck/live"} {
		if err := os.MkdirAll(filepath.Join(h.real, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(h.real, ".local/state/watchdeck/live/0bed0bed-0000-4000-8000-000000000001"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h.env = []string{
		"PATH=" + stubs + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + h.real, "XDG_CONFIG_HOME=" + h.real + "/.config", "XDG_CACHE_HOME=" + h.real + "/.cache",
		"XDG_STATE_HOME=" + h.real + "/.local/state", "CLAUDE_CONFIG_DIR=" + h.real + "/.claude", "CODEX_HOME=" + h.real + "/.codex", "COPILOT_HOME=" + h.real + "/.copilot",
		"WATCHDECK_ACTIVITY=" + h.real + "/.local/state/watchdeck/activity.jsonl",
		"TMPDIR=" + scratch, "PLAYWRIGHT_BROWSERS_PATH=" + filepath.Join(scratch, "pw"),
		"STUB_BIN=" + stubBin, "STUB_BIN_LOG=" + h.binLog, "STUB_FIXTURE_LOG=" + h.fixLog, "STUB_NODE_LOG=" + h.nodeLog,
	}
	return h
}

// uiCalls is every recorded call of the binary that touched a dashboard.
func (h fixtureScriptHarness) uiCalls(t *testing.T) []string {
	var calls []string
	for _, l := range strings.Split(readLog(t, h.binLog), "\n") {
		if strings.HasPrefix(l, "ui ") {
			calls = append(calls, l)
		}
	}
	return calls
}

// TestWalkRefusesEnvOutsideFixture: walk.sh starts and stops the dashboard
// only when the fixture's env points every location inside the fixture.
// A fixture build that printed nothing, an env that points at the
// person's own home, and one that leaves CLAUDE_CONFIG_DIR as the person
// had it all exit 2 with no call of the binary's ui; a failed build exits
// non-zero the same way. A good env starts, walks and stops it.
func TestWalkRefusesEnvOutsideFixture(t *testing.T) {
	devScriptsTools(t)
	for _, mode := range []string{"empty", "outside", "partial", "fail"} {
		h := newFixtureScriptHarness(t, "walk.sh")
		r := runDevScript(t, h.root, append(h.env, "STUB_FIXTURE="+mode), "walk.sh")
		if r.code == 0 || (mode != "fail" && (r.code != 2 || !strings.Contains(r.output, "fixture-env-check:"))) {
			t.Errorf("%s: exit %d, want 2 from the env check (3 for fail)\n%s", mode, r.code, r.output)
		}
		if calls := h.uiCalls(t); len(calls) != 0 {
			t.Errorf("%s: the binary's ui ran: %q", mode, calls)
		}
	}
	h := newFixtureScriptHarness(t, "walk.sh")
	r := runDevScript(t, h.root, append(h.env, "STUB_FIXTURE=inside"), "walk.sh")
	calls := h.uiCalls(t)
	if r.code != 0 || len(calls) != 2 || !strings.HasPrefix(calls[0], "ui --no-open --idle 1 --detach") || !strings.HasPrefix(calls[1], "ui --stop") {
		t.Errorf("inside: exit %d, ui calls %q, want the start and the stop\n%s", r.code, calls, r.output)
	}
	for _, c := range calls {
		if strings.Contains(c, "HOME="+h.real) {
			t.Errorf("inside: the binary ran with the person's HOME: %q", c)
		}
	}
	if !strings.Contains(readLog(t, h.nodeLog), "walk.mjs --port 4242") {
		t.Errorf("inside: the walk did not run: %q", readLog(t, h.nodeLog))
	}
}

// TestDemoGifRefusesEnvOutsideFixture: demo-gif.sh, the other script that
// sources a fixture's env, starts and stops the dashboard only under the
// same check.
func TestDemoGifRefusesEnvOutsideFixture(t *testing.T) {
	devScriptsTools(t)
	for _, mode := range []string{"empty", "outside", "partial", "fail"} {
		h := newFixtureScriptHarness(t, "demo-gif.sh")
		out := filepath.Join(t.TempDir(), "demo.gif")
		r := runDevScript(t, h.root, append(h.env, "STUB_FIXTURE="+mode), "demo-gif.sh", out)
		if r.code == 0 || (mode != "fail" && (r.code != 2 || !strings.Contains(r.output, "fixture-env-check:"))) {
			t.Errorf("%s: exit %d, want 2 from the env check (3 for fail)\n%s", mode, r.code, r.output)
		}
		if calls := h.uiCalls(t); len(calls) != 0 {
			t.Errorf("%s: the binary's ui ran: %q", mode, calls)
		}
	}
	// inside: the dashboard starts, then the stand-ins record nothing to
	// join (no right.skip), the script fails there, and the stop still runs
	h := newFixtureScriptHarness(t, "demo-gif.sh")
	r := runDevScript(t, h.root, append(h.env, "STUB_FIXTURE=inside"), "demo-gif.sh", filepath.Join(t.TempDir(), "demo.gif"))
	calls := h.uiCalls(t)
	if len(calls) != 2 || !strings.HasPrefix(calls[0], "ui --no-open --idle 1 --detach") || !strings.HasPrefix(calls[1], "ui --stop") {
		t.Errorf("inside: exit %d, ui calls %q, want the start and the stop\n%s", r.code, calls, r.output)
	}
}

// TestReportImageRefusesEnvOutsideFixture: report-image.sh runs the report
// only in a fixture's env, and makes no picture of text that names this
// machine's home.
func TestReportImageRefusesEnvOutsideFixture(t *testing.T) {
	devScriptsTools(t)
	for _, mode := range []string{"empty", "outside", "partial", "fail"} {
		h := newFixtureScriptHarness(t, "report-image.sh")
		r := runDevScript(t, h.root, append(h.env, "STUB_FIXTURE="+mode), "report-image.sh", filepath.Join(t.TempDir(), "r.png"))
		if r.code == 0 || (mode != "fail" && (r.code != 2 || !strings.Contains(r.output, "fixture-env-check:"))) {
			t.Errorf("%s: exit %d, want 2 from the env check (3 for fail)\n%s", mode, r.code, r.output)
		}
		if log := readLog(t, h.binLog); log != "" {
			t.Errorf("%s: the report ran: %q", mode, log)
		}
	}
	for _, c := range []struct {
		line string
		code int
	}{{"Read from /Users/you; nothing was sent or saved.", 0}, {"Read from " + "$REAL" + "/p; nothing was sent or saved.", 1}} {
		h := newFixtureScriptHarness(t, "report-image.sh")
		line := strings.Replace(c.line, "$REAL", h.real, 1)
		stub := filepath.Join(t.TempDir(), "stub")
		writeExec(t, stub, "#!/bin/sh\nprintf '%s HOME=%s\\n' \"$*\" \"$HOME\" >>\"$STUB_BIN_LOG\"\nprintf '%s\\n\\nNext: more\\n' '"+line+"'\n")
		out := filepath.Join(t.TempDir(), "r.png")
		if err := os.WriteFile(out, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		r := runDevScript(t, h.root, append(h.env, "STUB_FIXTURE=inside", "STUB_BIN="+stub), "report-image.sh", out)
		rendered := strings.Contains(readLog(t, h.nodeLog), "report.mjs")
		if r.code != c.code || rendered != (c.code == 0) || strings.Contains(r.output, "Next: more") {
			t.Errorf("%q: exit %d, rendered %v, want exit %d\n%s", line, r.code, rendered, c.code, r.output)
		}
		if log := readLog(t, h.binLog); !strings.HasPrefix(log, "report --now ") || strings.Contains(log, "HOME="+h.real+"\n") {
			t.Errorf("the report ran as %q", log)
		}
	}
}

// fixtureAStart is fixture A's start (its sessions.jsonl record): the plain
// walk's installed_at, so the inbox reads A's own records of 2026-10-13
// whatever the date.
const fixtureAStart = "2026-10-13T02:18:30Z"

// TestWalkPinsInboxWithoutLive: without --live the only skill request in
// the fixture is fixture A's own, recorded on 2026-10-13, which a 7-day
// inbox window drops as the calendar moves on. walk.sh then has the
// fixture record installed_at at A's start, so Home's "Let it through" row
// does not depend on today's date. With --live the live copies carry A's
// records near --now, and the window is left as it is (the screenshots'
// fixture is unchanged).
func TestWalkPinsInboxWithoutLive(t *testing.T) {
	devScriptsTools(t)
	for _, c := range []struct {
		args []string
		pin  bool
	}{
		{nil, true},
		{[]string{"--many", "3", "--seed", "2"}, true},
		{[]string{"--live", "1"}, false},
		{[]string{"--many", "400", "--live", "3", "--installed", "--seed", "7"}, false},
	} {
		h := newFixtureScriptHarness(t, "walk.sh")
		r := runDevScript(t, h.root, append(h.env, "STUB_FIXTURE=inside"), "walk.sh", c.args...)
		got := strings.TrimSpace(readLog(t, h.fixLog))
		pinned := strings.Contains(" "+got+" ", " --installed-at "+fixtureAStart+" ")
		if r.code != 0 || pinned != c.pin {
			t.Errorf("walk.sh %q: exit %d, fixture-home.sh called with %q; want installed_at pinned %v\n%s", c.args, r.code, got, c.pin, r.output)
		}
	}
}

// TestFixtureHomeInstalledAt: --installed-at T records T as installed_at
// in the fixture's config.yaml (0600), as setup would, and the inbox then
// reads from T: fixture A's skill request of 2026-10-13 is listed whatever
// today's date. A value that is not an ISO 8601 UTC time exits 3.
func TestFixtureHomeInstalledAt(t *testing.T) {
	fixtureTools(t)
	bin := testBinary(t)
	env := buildFixtureHome(t, fixtureOutDir(t), "--installed-at", fixtureAStart)
	cfg := filepath.Join(env["XDG_CONFIG_HOME"], "watchdeck", "config.yaml")
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(b)) != `installed_at: "`+fixtureAStart+`"` {
		t.Errorf("config.yaml:\n%s", b)
	}
	if fi, err := os.Stat(cfg); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("config.yaml mode: %v %v", fi.Mode().Perm(), err)
	}
	var items []struct {
		Kind      string `json:"kind"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(fixtureRun(t, bin, env, "inbox", "--json"), &items); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range items {
		found = found || (it.Kind == "skill_request" && it.SessionID == fixtureSessionA)
	}
	if !found {
		t.Errorf("no skill request of fixture A in the inbox: %+v", items)
	}

	script := filepath.Join(pkgDir, "..", "..", "scripts", "fixture-home.sh")
	for _, v := range []string{"", "yesterday", "2026-10-13T02:18:30", "2026-13-01T00:00:00Z"} {
		cmd := exec.Command("bash", script, fixtureOutDir(t), "--installed-at", v)
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 3 {
			t.Errorf("--installed-at %q: %v, want exit 3\n%s", v, err, out)
		}
	}
}

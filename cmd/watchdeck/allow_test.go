package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/ostest"
)

// TestAllowRewritesV1AsV2WithBackup: `watchdeck allow` over a v1
// overrides file keeps the old bytes in overrides.yaml.bak-<ts>, writes
// policy file v2 (0600), and the hook's reader (manifest.LoadOverrides)
// sees the old grants plus the new one.
func TestAllowRewritesV1AsV2WithBackup(t *testing.T) {
	e := newTestEnv(t)
	dir := filepath.Join(e.cfg, "watchdeck")
	path := filepath.Join(dir, "overrides.yaml")
	v1 := "version: 1\nskills:\n  pdf:\n    network: localhost\n"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := cmdAllow([]string{"docx", "--network", "all"}); code != 0 {
		t.Fatalf("allow exit %d", code)
	}
	baks, _ := filepath.Glob(path + ".bak-v1-*") // the v1 → v2 conversion backup
	if len(baks) != 1 {
		t.Fatalf("backups = %v", baks)
	}
	if b, _ := os.ReadFile(baks[0]); string(b) != v1 {
		t.Errorf("backup = %q", b)
	}
	text, _ := os.ReadFile(path)
	if !strings.Contains(string(text), "\nversion: 2\n") {
		t.Fatalf("not v2:\n%s", text)
	}
	if fi, _ := os.Stat(path); !ostest.ModeIs(fi, 0o600) {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	user, _, err := manifest.LoadOverrides(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if n := user.Skills["pdf"].Network; n == nil || *n != manifest.NetLocalhost {
		t.Errorf("pdf lost: %+v", user.Skills)
	}
	if n := user.Skills["docx"].Network; n == nil || *n != manifest.NetAll {
		t.Errorf("docx not granted: %+v", user.Skills)
	}
	// A no-op edit writes nothing and takes no backup.
	if code := cmdAllow([]string{"docx", "--network", "all"}); code != 0 {
		t.Fatalf("allow exit %d", code)
	}
	if baks2, _ := filepath.Glob(path + ".bak-*"); len(baks2) != 1 {
		t.Errorf("no-op took a backup: %v", baks2)
	}
	// An invalid edit is exit 3 with manifest.Apply's message and leaves the file.
	if code := cmdAllow([]string{"docx", "--write", "~/.ssh"}); code != 3 {
		t.Errorf("deny path exit %d", code)
	}
	if after, _ := os.ReadFile(path); string(after) != string(text) {
		t.Error("refused edit changed the file")
	}
}

// TestAllowExec: allow --exec adds programs to a skill's block in the v2
// file, --remove-exec takes one back, and a name that is not an absolute
// path or one under ~/ is a usage error that writes nothing.
func TestAllowExec(t *testing.T) {
	e := newTestEnv(t)
	dir := filepath.Join(e.cfg, "watchdeck")
	path := filepath.Join(dir, "overrides.yaml")
	if code := cmdAllow([]string{"pdf", "--exec", "/usr/bin/env", "--exec", "~/.pyenv/shims/python3"}); code != 0 {
		t.Fatalf("allow --exec exit %d", code)
	}
	text, _ := os.ReadFile(path)
	if !strings.Contains(string(text), `exec: ["/usr/bin/env", "~/.pyenv/shims/python3"]`) {
		t.Fatalf("file lacks the exec list:\n%s", text)
	}
	user, _, err := manifest.LoadOverrides(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	eff, _ := manifest.Grant("pdf", user, manifest.Overrides{})
	if got := strings.Join(eff.ExecExtra, ","); got != "/usr/bin/env,~/.pyenv/shims/python3" {
		t.Errorf("ExecExtra = %q", got)
	}
	if other, _ := manifest.Grant("docx", user, manifest.Overrides{}); len(other.ExecExtra) != 0 {
		t.Errorf("another skill got the programs: %q", other.ExecExtra)
	}
	if code := cmdAllow([]string{"--remove-exec", "/usr/bin/env", "pdf"}); code != 0 {
		t.Fatalf("allow --remove-exec exit %d", code)
	}
	user, _, _ = manifest.LoadOverrides(dir, "")
	if got := user.Skills["pdf"].Exec; len(got) != 1 || got[0] != "~/.pyenv/shims/python3" {
		t.Errorf("after remove: %q", got)
	}
	before, _ := os.ReadFile(path)
	for _, bad := range []string{"python3", "./tool", "${CWD}/tool", "~", "/"} {
		if code := cmdAllow([]string{"pdf", "--exec", bad}); code != 3 {
			t.Errorf("allow --exec %q exit %d, want 3", bad, code)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("a refused --exec changed the file:\n%s", after)
	}
}

// TestAllowExecFor: --exec with --for is a timed grant; --remove-exec with
// --for is refused (a timed grant only widens).
func TestAllowExecFor(t *testing.T) {
	e := newTestEnv(t)
	dir := filepath.Join(e.cfg, "watchdeck")
	if code := cmdAllow([]string{"pdf", "--exec", "/opt/shim", "--for", "1h"}); code != 0 {
		t.Fatalf("allow --exec --for exit %d", code)
	}
	text, _ := os.ReadFile(filepath.Join(dir, "overrides.yaml"))
	if !strings.Contains(string(text), "temporary:") || !strings.Contains(string(text), `exec: ["/opt/shim"]`) || strings.Contains(string(text), "subjects:") {
		t.Fatalf("not a timed grant only:\n%s", text)
	}
	user, _, err := manifest.LoadOverrides(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if eff, _ := manifest.Grant("pdf", user, manifest.Overrides{}); strings.Join(eff.ExecExtra, ",") != "/opt/shim" {
		t.Errorf("ExecExtra = %q", eff.ExecExtra)
	}
	if code := cmdAllow([]string{"pdf", "--remove-exec", "/opt/shim", "--for", "1h"}); code != 3 {
		t.Errorf("--remove-exec --for exit %d, want 3", code)
	}
}

// stderrOf runs fn with os.Stderr going to a pipe and returns what it wrote.
func stderrOf(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	defer func() { os.Stderr = old }()
	fn()
	w.Close()
	os.Stderr = old
	return <-done
}

// TestAllowExecWarnsHere: allow --exec writes the entry and warns when the
// program is in, or leads into, the current directory or a temp dir (a run
// whose script may write there ignores it). A venv's python3 in the project
// is the case the warning is for, and its text says how to find the real
// program. A program elsewhere gets no warning. The same holds with --for.
func TestAllowExecWarnsHere(t *testing.T) {
	e := newTestEnv(t)
	venv := filepath.Join(e.proj, ".venv", "bin")
	if err := os.MkdirAll(venv, 0o755); err != nil {
		t.Fatal(err)
	}
	py := filepath.Join(venv, "python3")
	if err := os.Symlink("/usr/bin/env", py); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "py") // a temp dir either way
	if err := os.Symlink(py, link); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"pdf", "--exec", py},
		{"pdf", "--exec", "/tmp/tool"},
		{"pdf", "--exec", link},
		{"pdf", "--exec", py, "--for", "1h"},
	} {
		var code int
		errb := stderrOf(t, func() { code = cmdAllow(args) })
		if code != 0 {
			t.Errorf("%q: exit %d", args, code)
		}
		if !strings.Contains(errb, "warning: --exec \""+args[2]+"\" is in, or leads into, the current directory or a temp dir") ||
			!strings.Contains(errb, `realpath "$(command -v python3)"`) ||
			!strings.Contains(errb, "Resources/Python.app/Contents/MacOS/Python") {
			t.Errorf("%q: no warning: %q", args, errb)
		}
	}
	user, _, err := manifest.LoadOverrides(filepath.Join(e.cfg, "watchdeck"), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := user.Skills["pdf"].Exec; len(got) != 3 {
		t.Errorf("the warned entries were not written: %q", got)
	}
	errb := stderrOf(t, func() { cmdAllow([]string{"pdf", "--exec", "/usr/bin/env"}) })
	if strings.Contains(errb, "warning") {
		t.Errorf("a program outside warned: %q", errb)
	}
}

// TestAllowExecHomeIsNotHere: run from the home directory, allow --exec
// does not count the current directory: a terminal usually starts in home,
// every program under ~ (what `pyenv which python3` prints, say) would
// warn there, and a run from home warns about its own working directory.
// Nor does it count a directory no run starts in (runner.WorkdirRefused):
// / on both systems, and on macOS every directory above home, which the
// Seatbelt profile refuses. bwrap refuses only /, so on Linux a directory
// above home counts: a run from there may write under it and drops the
// program. From a project under home, a program in that project still
// warns and one elsewhere under home does not.
func TestAllowExecHomeIsNotHere(t *testing.T) {
	newTestEnv(t)
	// Home outside every temp dir, so only the current directory can warn.
	home, err := os.MkdirTemp("/var/tmp", "watchdeck-allow-home-")
	if err != nil {
		t.Skipf("no /var/tmp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	proj := filepath.Join(home, "proj")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	py := filepath.Join(home, ".pyenv", "versions", "3.12.1", "bin", "python3")
	for _, c := range []struct {
		dir, exec string
		warn      bool
	}{
		{home, py, false},
		{home, "~/bin/py", false},
		{filepath.Dir(home), py, runtime.GOOS == "linux"},
		{"/", py, false},
		{proj, py, false},
		{proj, filepath.Join(proj, "tool"), true},
		{proj, "~/proj/tool", true},
	} {
		t.Chdir(c.dir)
		var code int
		errb := stderrOf(t, func() { code = cmdAllow([]string{"pdf", "--exec", c.exec}) })
		if code != 0 {
			t.Errorf("from %s, --exec %s: exit %d: %q", c.dir, c.exec, code, errb)
		}
		if got := strings.Contains(errb, "warning"); got != c.warn {
			t.Errorf("from %s, --exec %s: warned %v, want %v: %q", c.dir, c.exec, got, c.warn, errb)
		}
	}
	// Each system's rule on every OS: from above home, a Linux run goes
	// ahead, so the directory counts; a macOS run is refused, so it does
	// not. From /, no run starts on either.
	for _, c := range []struct {
		dir, goos string
		want      int
	}{
		{filepath.Dir(home), "darwin", 0},
		{filepath.Dir(home), "linux", 1},
		{"/", "darwin", 0},
		{"/", "linux", 0},
	} {
		t.Chdir(c.dir)
		if got := execHereWarnings([]string{py}, home, c.goos); len(got) != c.want {
			t.Errorf("%s, from %s: %d warnings, want %d: %q", c.goos, c.dir, len(got), c.want, got)
		}
	}
}

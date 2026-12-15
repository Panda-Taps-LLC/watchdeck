package main

import (
	"bytes"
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

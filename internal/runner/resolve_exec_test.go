package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestResolveDropsUserExecInWriteGrant: Resolve hands the run's write
// grants to the drop, so a program the user added with `allow --exec` that
// lies under a write grant (one spelled by the user, or a cache dir that
// `caches: true` adds) is dropped with a warning and is gone from the
// effective policy and the profile's list, while a program elsewhere under
// home stays. Runs on every OS: Resolve compiles a Seatbelt profile on
// macOS and a bwrap argv on Linux, and the drop happens before either. The
// Seatbelt run is TestRunExecUserEntryWritableRefused.
func TestResolveDropsUserExecInWriteGrant(t *testing.T) {
	// Home must not lie under a temp dir: every run may write there, so
	// every program under home would be dropped for that reason alone.
	// /var/tmp is never a place a run may write.
	home, err := os.MkdirTemp("/var/tmp", "watchdeck-resolve-")
	if err != nil {
		t.Skipf("no /var/tmp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	if home, err = filepath.EvalSymlinks(home); err != nil {
		t.Fatal(err)
	}
	stubAccountHome(t, home, nil)
	skill := filepath.Join(home, ".claude", "skills", "tool-x")
	cfg := filepath.Join(t.TempDir(), "cfg")
	for _, d := range []string{skill, cfg, filepath.Join(home, "out"), filepath.Join(home, ".cache", "bin"), filepath.Join(home, "bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for p, body := range map[string]string{
		filepath.Join(skill, "SKILL.md"):         "---\nname: tool-x\ndescription: Test fixture.\n---\n",
		filepath.Join(skill, "PERMISSIONS.yaml"): "version: 1\nexec: [\"/bin/sh\"]\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := Env{Home: home, Cwd: t.TempDir(), CacheDir: t.TempDir(), UserCfgDir: cfg,
		Environ: map[string]string{"HOME": home, "TMPDIR": os.TempDir(), "XDG_STATE_HOME": t.TempDir()}}

	for _, c := range []struct {
		name, grant, dropped string
	}{
		{"write grant", "write: [\"~/out\"]", "~/out/tool"},
		{"caches", "caches: true", "~/.cache/bin/tool"},
	} {
		t.Run(c.name, func(t *testing.T) {
			over := "version: 1\nskills:\n  tool-x:\n    " + c.grant + "\n    exec: [\"" + c.dropped + "\", \"~/bin/keep\"]\n"
			if err := os.WriteFile(filepath.Join(cfg, "overrides.yaml"), []byte(over), 0o600); err != nil {
				t.Fatal(err)
			}
			pol, err := Resolve([]string{"tool-x"}, env, false)
			if err != nil {
				t.Fatal(err)
			}
			warned := false
			for _, w := range pol.Warnings {
				if strings.HasPrefix(w, "exec "+c.dropped+" ignored: it is in, or leads into, a place the sandboxed script may write") {
					warned = true
				}
			}
			if !warned {
				t.Errorf("no warning for %s: %q", c.dropped, pol.Warnings)
			}
			if want := []string{"/bin/sh", "~/bin/keep"}; !slices.Equal(pol.Effective.Exec, want) {
				t.Errorf("Effective.Exec = %q, want %q", pol.Effective.Exec, want)
			}
			if !slices.Equal(pol.Effective.ExecUser, []string{"~/bin/keep"}) {
				t.Errorf("Effective.ExecUser = %q", pol.Effective.ExecUser)
			}
			gone := filepath.Join(home, strings.TrimPrefix(c.dropped, "~/"))
			if slices.Contains(pol.Resolved.ExecAllow, gone) || !slices.Contains(pol.Resolved.ExecAllow, filepath.Join(home, "bin", "keep")) {
				t.Errorf("ExecAllow = %q", pol.Resolved.ExecAllow)
			}
		})
	}
}

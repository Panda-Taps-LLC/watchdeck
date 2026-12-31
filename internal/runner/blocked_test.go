package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	uidMapErr   = "bwrap: setting up uid map: Permission denied\n"
	loopbackErr = "bwrap: loopback: Failed RTM_NEWADDR: Operation not permitted\n"
)

// fakeRoot is a file system with the restriction set to v and files present.
func fakeRoot(t *testing.T, v string, files ...string) string {
	t.Helper()
	root := t.TempDir()
	put := func(name, body string) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if v != "" {
		put(usernsSetting, v+"\n")
	}
	for _, f := range files {
		put(f, "")
	}
	return root
}

func TestBwrapBlockedByUbuntu(t *testing.T) {
	const load = "sudo apparmor_parser -r /etc/apparmor.d/"
	extract := []string{
		`cd "$(mktemp -d)" && apt download apparmor-profiles && dpkg-deb -x apparmor-profiles_*.deb .`,
		"sudo install -m 644 usr/share/apparmor/extra-profiles/bwrap-userns-restrict /etc/apparmor.d/",
		load + "bwrap-userns-restrict",
	}
	const bin = "usr/bin/bwrap"
	for name, c := range map[string]struct {
		stderr string
		files  []string
		want   []string
	}{
		"24.04":                   {uidMapErr, []string{bin}, extract},
		"loopback":                {loopbackErr, []string{bin}, extract},
		"bwrap from elsewhere":    {uidMapErr, nil, append([]string{"sudo apt install bubblewrap"}, extract...)},
		"rule there, not loaded":  {uidMapErr, []string{bin, "etc/apparmor.d/bwrap-userns-restrict"}, []string{load + "bwrap-userns-restrict"}},
		"Claude Code's, unloaded": {uidMapErr, []string{bin, "etc/apparmor.d/bwrap"}, []string{load + "bwrap"}},
		"rule switched off": {uidMapErr, []string{bin, "etc/apparmor.d/bwrap-userns-restrict", "etc/apparmor.d/disable/bwrap-userns-restrict"},
			[]string{"sudo rm /etc/apparmor.d/disable/bwrap-userns-restrict", load + "bwrap-userns-restrict"}},
	} {
		t.Run(name, func(t *testing.T) {
			detail, fix := bwrapBlocked(c.stderr, fakeRoot(t, "1", c.files...))
			if !strings.Contains(detail, "Ubuntu's AppArmor restriction") || !strings.Contains(detail, strings.TrimSpace(c.stderr)) {
				t.Errorf("detail: %q", detail)
			}
			if !slices.Equal(fix, c.want) {
				t.Errorf("fix:\n got %q\nwant %q", fix, c.want)
			}
		})
	}
}

// Without the restriction, or on another error, no Ubuntu advice is given.
func TestBwrapBlockedOtherwise(t *testing.T) {
	for name, c := range map[string]struct{ stderr, setting string }{
		"no such setting": {uidMapErr, ""},
		"setting off":     {uidMapErr, "0"},
		"container":       {"bwrap: Can't mount proc on /newroot/proc: Operation not permitted\n", "1"},
		"namespace limit": {"bwrap: Creating new namespace failed: No space left on device\n", "1"},
	} {
		t.Run(name, func(t *testing.T) {
			detail, fix := bwrapBlocked(c.stderr, fakeRoot(t, c.setting))
			if fix != nil || strings.Contains(detail, "AppArmor") || !strings.HasSuffix(detail, strings.TrimSpace(c.stderr)) {
				t.Errorf("detail %q, fix %q", detail, fix)
			}
		})
	}
	if detail, fix := bwrapBlocked("Traceback: no\n", fakeRoot(t, "1")); detail != "" || fix != nil {
		t.Errorf("not bwrap's error: %q %q", detail, fix)
	}
}

func TestBlockedIsNotOK(t *testing.T) {
	if (SelfTest{Blocked: true, WriteAllowed: true, WriteDenied: true}).OK() {
		t.Error("a blocked self-test is OK")
	}
}

func TestNoBackendNamesThePackage(t *testing.T) {
	if s := noBackend("linux"); !strings.Contains(s, "apt install bubblewrap") {
		t.Error(s)
	}
}

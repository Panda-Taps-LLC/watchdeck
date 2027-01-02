package runner

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// NoBackend says that no sandbox program was found, and what to install.
func NoBackend() string { return noBackend(runtime.GOOS) }

func noBackend(goos string) string {
	switch goos {
	case "linux":
		return "bubblewrap (bwrap), the program that sandboxes skill scripts on Linux, is not installed. Ubuntu and Debian: sudo apt install bubblewrap; Fedora: sudo dnf install bubblewrap"
	case "darwin":
		return "/usr/bin/sandbox-exec, the macOS program that sandboxes skill scripts, was not found"
	}
	if goos == "windows" {
		return "skill scripts are not sandboxed on Windows: it has no sandbox that watchdeck can use"
	}
	return "no sandbox backend on this machine (sandbox-exec on macOS, bwrap on Linux)"
}

// GuideUbuntu is the guide's section on the Ubuntu restriction.
const GuideUbuntu = "https://github.com/Panda-Taps-LLC/watchdeck/blob/main/docs/GUIDE.md#ubuntu-blocks-bubblewrap"

// Where Ubuntu keeps the setting and the AppArmor profiles, relative to /.
const (
	usernsSetting  = "proc/sys/kernel/apparmor_restrict_unprivileged_userns"
	apparmorDir    = "etc/apparmor.d"
	bwrapProfile   = "bwrap-userns-restrict" // Ubuntu's own: in the apparmor package since 25.04, an optional extra on 24.04
	claudesProfile = "bwrap"                 // the one Claude Code's sandbox docs have people write
)

// bwrapBlocked explains a self-test that bwrap ended before the canary ran.
// stderr is what the run printed and root is "/" (tests pass another).
// detail is "" when bwrap itself reported nothing. fix holds the commands
// that let bwrap start; it is empty when the cause is not Ubuntu's AppArmor
// restriction. Nothing here runs a command or changes the system.
func bwrapBlocked(stderr, root string) (detail string, fix []string) {
	line := ""
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(l, "bwrap: ") {
			line = trimLine(l)
			break
		}
	}
	if line == "" {
		return "", nil
	}
	b, _ := os.ReadFile(filepath.Join(root, usernsSetting))
	if strings.TrimSpace(string(b)) != "1" || !usernsRefused(line) {
		return "bubblewrap is installed but could not start: " + line, nil
	}
	detail = "Ubuntu's AppArmor restriction on user namespaces stops bubblewrap, the program that sandboxes skill scripts (" + line + ")"
	has := func(elem ...string) bool {
		_, err := os.Lstat(filepath.Join(append([]string{root}, elem...)...))
		return err == nil
	}
	// The profiles attach to /usr/bin/bwrap, which is also the one Run
	// prefers; a bwrap from elsewhere stays blocked whatever is loaded.
	if !has("usr/bin/bwrap") {
		fix = append(fix, "sudo apt install bubblewrap")
	}
	// A profile that is there but not in effect only needs loading. Never
	// add a second one: both attach to the same program.
	for _, name := range []string{bwrapProfile, claudesProfile} {
		if !has(apparmorDir, name) {
			continue
		}
		if has(apparmorDir, "disable", name) {
			fix = append(fix, "sudo rm /etc/apparmor.d/disable/"+name)
		}
		return detail, append(fix, "sudo apparmor_parser -r /etc/apparmor.d/"+name)
	}
	// Only the one file: installing apparmor-profiles would also load its
	// profiles for ping, dnsmasq, php-fpm, Samba and others.
	return detail, append(fix,
		`cd "$(mktemp -d)" && apt download apparmor-profiles && dpkg-deb -x apparmor-profiles_*.deb .`,
		"sudo install -m 644 usr/share/apparmor/extra-profiles/"+bwrapProfile+" /etc/apparmor.d/",
		"sudo apparmor_parser -r /etc/apparmor.d/"+bwrapProfile,
	)
}

// usernsRefused reports whether a bwrap error is one a refused user
// namespace gives: the namespace itself, or the first privileged step in it.
func usernsRefused(line string) bool {
	return containsAny(line, "Permission denied", "Operation not permitted", "No permissions") &&
		containsAny(line, "uid map", "gid map", "setgroups", "RTM_NEWADDR", "RTM_NEWLINK", "new namespace")
}

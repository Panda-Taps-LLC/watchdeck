package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/hook"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/settings"
)

const codexTrust = "Codex runs the hook only after you trust it, and again after it changes: start codex and type /hooks."

func codexHooksFile(hp paths.Paths) string { return filepath.Join(hp.CodexDir, "hooks.json") }

func codexPresent(hp paths.Paths) bool {
	fi, err := os.Stat(hp.CodexDir)
	return err == nil && fi.IsDir()
}

// enforceCodex is `watchdeck enforce <sub> --codex`.
func enforceCodex(sub string) int {
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "watchdeck enforce:", err)
		return 2
	}
	hp, _, err := hostPaths()
	if err != nil {
		return fail(err)
	}
	path := codexHooksFile(hp)
	switch sub {
	case "install":
		bin, err := installBinary()
		if err != nil {
			return fail(err)
		}
		ch, err := settings.CodexInstall(path, bin)
		if err != nil {
			return fail(err)
		}
		if !ch.Changed() {
			fmt.Printf("%s: already installed, nothing changed\n%s\n", path, codexTrust)
			return 0
		}
		printChange(path, ch)
		fmt.Println(codexTrust)
		fmt.Println("In Codex, watchdeck checks commands, file edits and MCP tools against its own rules. Not there: your Claude Code rules, the skill sandbox, budgets.")
		return 0
	case "uninstall":
		ch, err := settings.CodexUninstall(path, true)
		if err != nil {
			return fail(err)
		}
		if !ch.Changed() {
			fmt.Printf("%s: nothing to remove\n", path)
			return 0
		}
		printChange(path, ch)
		return 0
	case "status":
		st, err := settings.CodexInspect(path)
		if err != nil {
			return fail(err)
		}
		fmt.Println(path)
		if st.Count == 0 {
			fmt.Println("  hook:      false")
			return 0
		}
		fmt.Printf("  hook:      true  (%s)\n", st.Command)
		if t, ok := codexSeen(hp); ok {
			fmt.Printf("  last ran:  %s\n", t.Local().Format("2006-01-02 15:04"))
		} else {
			fmt.Printf("  last ran:  never. %s\n", codexTrust)
		}
		return 0
	}
	fmt.Fprint(os.Stderr, enforceUsage)
	return 3
}

func printChange(path string, ch settings.Change) {
	fmt.Printf("%s:\n", path)
	for _, a := range ch.Added {
		fmt.Printf("  + %s\n", a)
	}
	for _, u := range ch.Updated {
		fmt.Printf("  ~ %s\n", u)
	}
	for _, r := range ch.Removed {
		fmt.Printf("  - %s\n", r)
	}
	if ch.Backup != "" {
		fmt.Printf("  backup: %s\n", ch.Backup)
	}
}

// codexSeen is when Codex last ran the hook.
func codexSeen(hp paths.Paths) (time.Time, bool) {
	fi, err := os.Lstat(filepath.Join(hp.StateDir, hook.CodexSeenFile))
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

// codexHint is setup's last word when Codex CLI is on this machine and
// its hook is not installed; "" otherwise.
func codexHint(hp paths.Paths) string {
	if !codexPresent(hp) {
		return ""
	}
	if st, err := settings.CodexInspect(codexHooksFile(hp)); err != nil || st.Count > 0 {
		return ""
	}
	return "Codex CLI is on this machine too. watchdeck does not check it yet; to add its rules there: watchdeck enforce install --codex"
}

// doctorCodex checks the Codex hook: nothing without Codex, a pass that
// says so when the person has not installed it.
func doctorCodex(add func(name, status, format string, a ...any), hp paths.Paths, now time.Time) {
	if !codexPresent(hp) {
		return
	}
	const name = "codex hook"
	path := codexHooksFile(hp)
	st, err := settings.CodexInspect(path)
	switch {
	case err != nil:
		add(name, statusWarn, "%v", err)
		return
	case st.Count == 0:
		add(name, statusPass, "not installed: watchdeck reads Codex sessions and checks nothing in them (to add its rules: watchdeck enforce install --codex)")
		return
	case st.Count > 1:
		add(name, statusFail, "%d entries in %s: each call is checked more than once; run watchdeck enforce uninstall --codex, then install", st.Count, displayHome(path, hp.Home))
		return
	}
	if bin := settings.CodexBinary(st.Command); !isExecutable(bin) {
		add(name, statusFail, "%s names %s, which is not an executable file, so Codex runs every call unchecked; run watchdeck enforce install --codex", displayHome(path, hp.Home), displayHome(bin, hp.Home))
		return
	}
	seen, ok := codexSeen(hp)
	fi, ferr := os.Stat(path)
	switch {
	case !ok:
		add(name, statusWarn, "installed, but Codex has never run it. %s", codexTrust)
	case ferr == nil && seen.Before(fi.ModTime()):
		add(name, statusWarn, "%s changed after Codex last ran the hook (%s ago). %s", displayHome(path, hp.Home), ago(now.Sub(seen)), codexTrust)
	default:
		add(name, statusPass, "Codex last ran it %s ago", ago(now.Sub(seen)))
	}
}

// planCodex adds the step that removes the hook from Codex's hooks file.
func planCodex(p *uninstallPlan, hp paths.Paths) {
	path := codexHooksFile(hp)
	ch, err := settings.CodexUninstall(path, false)
	if err != nil {
		p.note("could not read %s (%v); if it has a watchdeck hook, remove it by hand", displayHome(path, hp.Home), err)
		p.keep("the Codex hook, if any")
		return
	}
	if !ch.Changed() {
		return
	}
	p.add(uninstallStep{
		label: "edit " + displayHome(path, hp.Home) + "\n      - " + strings.Join(ch.Removed, "\n      - "),
		what:  "the Codex hook",
		apply: func() (string, error) {
			if _, err := settings.CodexUninstall(path, true); err != nil {
				return "", err
			}
			return "removed the hook from " + displayHome(path, hp.Home), nil
		},
	})
}

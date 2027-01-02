//go:build windows

// Package ostest holds what tests need from the system and Windows does not
// have. Only tests import it.
package ostest

import (
	"errors"
	"os"
	"testing"
)

// Mkfifo returns errors.ErrUnsupported: no directory entry on Windows is a
// FIFO, so a test of what a planted one does is skipped.
func Mkfifo(string) error { return errors.ErrUnsupported }

// Umask does nothing: Windows has no umask.
func Umask(int) int { return 0 }

// Kill ends a process at once.
func Kill(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// LeadsGroup is true: Windows does not say which process leads a group.
func LeadsGroup(int) bool { return true }

// ModeIs is true: Windows has no permission bits. internal/osfile's own
// tests check who can read what watchdeck writes.
func ModeIs(os.FileInfo, os.FileMode) bool { return true }

// NoModes reports that permission bits do not stop this process, so a test
// that takes access away with them is skipped.
func NoModes() bool { return true }

// PosixPaths skips a test whose fixture was recorded on macOS or Linux and
// that needs its /Users/… paths to be absolute, which they are not here.
// Sessions recorded on Windows have tests of their own.
func PosixPaths(t testing.TB) {
	t.Helper()
	t.Skip("the fixture's paths are not absolute on Windows")
}

// NoBits reports that files have no permission bits, the executable one
// included.
func NoBits() bool { return true }

// NotOnWindowsYet skips a test of something watchdeck refuses to do on
// Windows: rules, budgets, skill grants, the hook and its setup. The command
// line and the dashboard say so (cmd/watchdeck/windows.go).
func NotOnWindowsYet(t testing.TB) {
	t.Helper()
	t.Skip("watchdeck refuses this on Windows")
}

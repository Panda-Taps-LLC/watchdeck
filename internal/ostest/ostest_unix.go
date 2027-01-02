//go:build unix

// Package ostest holds what tests need from the system and Windows does not
// have. Only tests import it.
package ostest

import (
	"os"
	"syscall"
	"testing"
)

// Mkfifo makes a FIFO, mode 0600. On Windows it returns
// errors.ErrUnsupported: no directory entry there is one, so a test of what
// a planted FIFO does is skipped.
func Mkfifo(path string) error { return syscall.Mkfifo(path, 0o600) }

// Umask sets the process's umask and returns the old one.
func Umask(mask int) int { return syscall.Umask(mask) }

// Kill ends a process at once.
func Kill(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// LeadsGroup reports whether pid leads a process group.
func LeadsGroup(pid int) bool {
	g, err := syscall.Getpgid(pid)
	return err == nil && g == pid
}

// ModeIs reports whether fi has exactly these permission bits. On Windows,
// which has none, it is true: internal/osfile's own tests check there who can
// read what watchdeck writes.
func ModeIs(fi os.FileInfo, perm os.FileMode) bool { return fi.Mode().Perm() == perm }

// NoModes reports whether permission bits do not stop this process: it is
// root, or this is Windows. A test that takes access away is then skipped.
func NoModes() bool { return os.Geteuid() == 0 }

// PosixPaths skips a test on Windows when its fixture was recorded on macOS
// or Linux and the test needs its /Users/… paths to be absolute.
func PosixPaths(testing.TB) {}

// NoBits is false: files have permission bits.
func NoBits() bool { return false }

// NotOnWindowsYet does nothing here.
func NotOnWindowsYet(testing.TB) {}

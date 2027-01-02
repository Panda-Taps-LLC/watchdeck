// Package osfile holds the file and process operations whose safety depends
// on the operating system: opening without following a symlink, telling
// whether a file is private to this user, locking between processes,
// replacing a file, and starting a process that outlives its parent.
//
// On macOS and Linux each function is the plain system call the callers used
// before. On Windows each one is the nearest real equivalent, never a stub
// that always succeeds:
//
//   - O_NOFOLLOW: the file is opened as the link itself
//     (FILE_FLAG_OPEN_REPARSE_POINT) and a symlink or junction is refused.
//   - Mode 0600 and 0700: Windows has no such bits (Go reports 0666 for
//     every writable file), so the access list is read. A file is private
//     when its owner is this user or Administrators and nobody else is
//     granted anything, apart from SYSTEM, which like root can read it
//     whatever the list says.
//   - flock: LockFileEx, on one byte far past the end of the file, because a
//     Windows lock also stops other processes from reading what it covers.
//
// The hook links this package, so it has no init work.
package osfile

import (
	"errors"
	"os"
	"time"
)

// ErrSymlink is the error of OpenNoFollow for a symlink (or, on Windows, a
// junction) at the last element of the path.
var ErrSymlink = errors.New("is a symbolic link")

// FileID names a file on this machine, whatever path leads to it.
type FileID struct{ Dev, Ino uint64 }

// MkdirPrivate creates dir and its missing parents for this user alone
// (0700). A directory that exists is left as it is, as os.MkdirAll leaves
// it; MakePrivate tightens one.
func MkdirPrivate(dir string) error { return mkdirPrivate(dir) }

// LockWithin takes the lock on f (TryLock), trying again every retry until
// wait has passed. ok is false when another process still holds it then.
func LockWithin(f *os.File, wait, retry time.Duration) (ok bool, err error) {
	end := time.Now().Add(wait)
	for {
		if ok, err = TryLock(f); ok || err != nil {
			return ok, err
		}
		if !time.Now().Before(end) {
			return false, nil
		}
		time.Sleep(retry)
	}
}

//go:build unix

package osfile

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"syscall"
)

// NonBlock is the OpenNoFollow and os.OpenFile flag with which opening a
// FIFO or a device returns at once.
const NonBlock = syscall.O_NONBLOCK

// OpenNoFollow is os.OpenFile that refuses a symlink at the last element of
// path (O_NOFOLLOW). The error then satisfies errors.Is(err, syscall.ELOOP).
func OpenNoFollow(path string, flag int, perm fs.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag|syscall.O_NOFOLLOW, perm)
}

// OwnerOnly reports whether fi, the FileInfo of path, grants nothing to the
// group or to others.
func OwnerOnly(_ string, fi fs.FileInfo) bool { return fi.Mode().Perm()&0o077 == 0 }

// PrivateDir reports whether fi, the FileInfo of dir, has mode 0700.
func PrivateDir(_ string, fi fs.FileInfo) bool { return fi.Mode().Perm() == 0o700 }

// Mine reports whether fi, the FileInfo of path, belongs to this user.
func Mine(_ string, fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// MakePrivate gives the directory dir mode 0700.
func MakePrivate(dir string) error { return os.Chmod(dir, 0o700) }

func mkdirPrivate(dir string) error { return os.MkdirAll(dir, 0o700) }

// Executable reports whether fi, the FileInfo of path, is a regular file
// that can be run: one with an execute bit.
func Executable(_ string, fi fs.FileInfo) bool {
	return fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

// Rename is os.Rename: newpath is replaced in one step.
func Rename(oldpath, newpath string) error { return os.Rename(oldpath, newpath) }

// TryLock takes an exclusive lock on f (flock) if it is free. The system
// drops the lock when the process exits, however it exits.
func TryLock(f *os.File) (ok bool, err error) { return flock(f, syscall.LOCK_EX|syscall.LOCK_NB) }

// Lock takes the same lock and waits for it as long as it takes.
func Lock(f *os.File) error {
	_, err := flock(f, syscall.LOCK_EX)
	return err
}

// Unlock drops the lock on f.
func Unlock(f *os.File) { _, _ = flock(f, syscall.LOCK_UN) }

func flock(f *os.File, how int) (bool, error) {
	for {
		err := syscall.Flock(int(f.Fd()), how)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN):
			return false, nil
		}
		return false, err
	}
}

// Detached makes a child outlive this process and its terminal: a session
// of its own (Setsid).
func Detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// ID names the file or directory at path (a link itself, not where it
// points) by its device and inode.
//
// It is read here and now. os.SameFile on Windows reads it from the path at
// the time of the comparison, which a rename in between makes wrong.
func ID(path string) (FileID, bool) {
	fi, err := os.Lstat(path)
	if err != nil {
		return FileID{}, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return FileID{}, false
	}
	return FileID{uint64(st.Dev), uint64(st.Ino)}, true
}

// PassPipe lets the child cmd write to w and returns the number the child
// opens it by (os.NewFile).
func PassPipe(cmd *exec.Cmd, w *os.File) (uintptr, error) {
	cmd.ExtraFiles = append(cmd.ExtraFiles, w)
	return uintptr(2 + len(cmd.ExtraFiles)), nil // after stdin, stdout and stderr
}

// SyncDir flushes a directory, so that a rename into it is durable.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

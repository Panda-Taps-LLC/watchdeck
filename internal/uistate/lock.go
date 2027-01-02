package uistate

import (
	"os"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
)

// Lock is a held ui.lock.
type Lock struct{ f *os.File }

// TryLock takes ui.lock when it is free (osfile.TryLock). ErrLocked means
// another process holds it: a server is running (or starting). The lock is
// released by Release or when the process exits, however it exits.
func TryLock(p paths.Paths) (*Lock, error) {
	if err := EnsureDir(p); err != nil {
		return nil, err
	}
	f, err := osfile.OpenNoFollow(Path(p, LockFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	ok, err := osfile.TryLock(f)
	if err != nil || !ok {
		f.Close()
		if err == nil {
			err = ErrLocked
		}
		return nil, err
	}
	return &Lock{f: f}, nil
}

// Release drops the lock. It is safe on a nil Lock and more than once.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	osfile.Unlock(l.f)
	l.f.Close()
	l.f = nil
}

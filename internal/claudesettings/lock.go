package claudesettings

import (
	"os"
	"path/filepath"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
)

// lock is a held <stateDir>/claude-settings.lock.
type lock struct{ f *os.File }

// lockRetry is how often takeLock tries again while another process holds
// the lock.
const lockRetry = 50 * time.Millisecond

// takeLock creates stateDir 0700 when needed, opens the lock file 0600
// without following a symlink and takes an exclusive lock (osfile.TryLock), trying again
// every 50 ms until deadline has passed, then returns ErrLockTimeout. The kernel releases the lock when
// the process exits, however it exits.
func takeLock(stateDir string, deadline time.Duration) (*lock, error) {
	if err := osfile.MkdirPrivate(stateDir); err != nil {
		return nil, err
	}
	f, err := osfile.OpenNoFollow(filepath.Join(stateDir, LockFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	ok, err := osfile.LockWithin(f, deadline, lockRetry)
	if err != nil || !ok {
		f.Close()
		if err == nil {
			err = ErrLockTimeout
		}
		return nil, err
	}
	return &lock{f: f}, nil
}

// release drops the lock. It is safe on a nil lock and more than once.
func (l *lock) release() {
	if l == nil || l.f == nil {
		return
	}
	osfile.Unlock(l.f)
	l.f.Close()
	l.f = nil
}

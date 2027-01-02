package policy

import (
	"os"
	"path/filepath"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
)

// fileLock is a held lock file (LockPath).
type fileLock struct{ f *os.File }

// lockRetry is how often takeFileLock tries again while another process
// holds the lock.
const lockRetry = 50 * time.Millisecond

// takeFileLock creates the policy file's directory when needed (0755, as
// Save does), opens LockPath(path) 0600 without following a symlink and
// takes an exclusive lock (osfile.TryLock), trying again every 50 ms until deadline has
// passed, then returns ErrPolicyBusy. The kernel releases the lock when the process exits, however it
// exits; the file itself stays.
func takeFileLock(path string, deadline time.Duration) (*fileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := osfile.OpenNoFollow(LockPath(path), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	ok, err := osfile.LockWithin(f, deadline, lockRetry)
	if err != nil || !ok {
		f.Close()
		if err == nil {
			err = ErrPolicyBusy
		}
		return nil, err
	}
	return &fileLock{f: f}, nil
}

// release drops the lock. It is safe on a nil lock and more than once.
func (l *fileLock) release() {
	if l == nil || l.f == nil {
		return
	}
	osfile.Unlock(l.f)
	l.f.Close()
	l.f = nil
}

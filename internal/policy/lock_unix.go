//go:build unix

package policy

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// lockWorks says whether takeFileLock really excludes another process.
const lockWorks = true

// fileLock is a held lock file (LockPath).
type fileLock struct{ f *os.File }

// lockRetry is how often takeFileLock tries again while another process
// holds the lock.
const lockRetry = 50 * time.Millisecond

// takeFileLock creates the policy file's directory when needed (0755, as
// Save does), opens LockPath(path) 0600 without following a symlink and
// takes flock(LOCK_EX|LOCK_NB), trying again every 50 ms until deadline has
// passed, then returns ErrPolicyBusy. An interrupted flock is retried at
// once. The kernel releases the lock when the process exits, however it
// exits; the file itself stays.
func takeFileLock(path string, deadline time.Duration) (*fileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(LockPath(path), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	end := time.Now().Add(deadline)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &fileLock{f: f}, nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			f.Close()
			return nil, err
		}
		if !time.Now().Before(end) {
			f.Close()
			return nil, ErrPolicyBusy
		}
		time.Sleep(lockRetry)
	}
}

// release drops the lock. It is safe on a nil lock and more than once.
func (l *fileLock) release() {
	if l == nil || l.f == nil {
		return
	}
	syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	l.f.Close()
	l.f = nil
}

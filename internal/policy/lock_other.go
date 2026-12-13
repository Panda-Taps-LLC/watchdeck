//go:build !unix

package policy

import "time"

// lockWorks says whether takeFileLock really excludes another process.
const lockWorks = false

// fileLock does nothing here: on Windows there is no cross-process lock, so
// two watchdeck processes writing the policy file at once can lose one
// change. watchdeck ships for macOS and Linux.
type fileLock struct{}

// takeFileLock returns a lock that holds nothing.
func takeFileLock(string, time.Duration) (*fileLock, error) { return &fileLock{}, nil }

// release does nothing.
func (l *fileLock) release() {}

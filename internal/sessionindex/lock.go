package sessionindex

import (
	"os"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
)

// lock takes an exclusive lock on path (created 0600), blocking until any
// other Update in another process has finished.
func lock(path string) (func(), error) {
	f, err := osfile.OpenNoFollow(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := osfile.Lock(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		osfile.Unlock(f)
		f.Close()
	}, nil
}

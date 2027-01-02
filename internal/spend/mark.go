package spend

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
)

const (
	marksDir = "marks"
	// keep is how long Prune leaves a file that nothing has written to.
	keep = 8 * 24 * time.Hour
)

// Mark records that something happened once, and reports whether this call
// is the one that recorded it. The mark is an empty file named by the
// sha256 of key, made with O_CREATE|O_EXCL, so of any number of processes
// that call Mark with one key exactly one gets true. A caller that warns
// once per session and cap puts the session id and the cap's scope in the
// key.
//
// It is false, too, when the mark cannot be made (a state dir that is a
// symlink or cannot be written): a warning that cannot be remembered is
// not given on every call. Deleting a mark, or Prune after eight days,
// lets the next call win it again.
func Mark(stateDir, key string) (first bool) {
	dir := filepath.Join(Dir(stateDir), marksDir)
	if ensureDir(Dir(stateDir)) != nil || ensureDir(dir) != nil {
		return false
	}
	sum := sha256.Sum256([]byte(key))
	f, err := osfile.OpenNoFollow(filepath.Join(dir, hex.EncodeToString(sum[:])), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// Prune removes what the package wrote and has not touched for eight days:
// session states, day ledgers, marks and stray temp files. Everything it
// removes is rebuilt from the transcripts when needed (a pruned mark lets
// its event happen once more). It looks only inside Dir(stateDir), only at
// names the package makes, and never follows a link. The hook does not call
// it; the dashboard does, now and then. A missing dir is not an error.
func Prune(stateDir string, now time.Time) error {
	dir := Dir(stateDir)
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		if os.IsNotExist(err) {
			return nil
		}
		if err == nil {
			err = errNotDir
		}
		return err
	}
	first := pruneDir(dir, now, func(name string) bool {
		switch {
		case strings.HasPrefix(name, tmpPrefix):
			return true
		case strings.HasPrefix(name, ledgerPrefix) && strings.HasSuffix(name, ledgerSuffix):
			return true
		case strings.HasSuffix(name, ".json"):
			return isHex64(strings.TrimSuffix(name, ".json"))
		}
		return false
	})
	marks := filepath.Join(dir, marksDir)
	if st, err := os.Lstat(marks); err == nil && st.IsDir() {
		if err := pruneDir(marks, now, isHex64); first == nil {
			first = err
		}
	}
	return first
}

// pruneDir removes the regular files of dir that ours accepts and that
// were last written more than keep ago. It returns the first error.
func pruneDir(dir string, now time.Time, ours func(name string) bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var first error
	for _, e := range entries {
		if !e.Type().IsRegular() || !ours(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) <= keep {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !os.IsNotExist(err) && first == nil {
			first = err
		}
	}
	return first
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

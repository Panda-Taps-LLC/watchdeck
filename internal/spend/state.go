package spend

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
	"github.com/Panda-Taps-LLC/watchdeck/internal/safeio"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

const (
	stateVersion = 1
	// maxState caps a session state file, read and written. A state that
	// would be larger (thousands of subagent files) is not written, and the
	// session is then counted from its start on every call.
	maxState = 1 << 20
	// tailLen is how many bytes before a file's offset are fingerprinted.
	tailLen = 256

	kindMain  = "main"
	kindAgent = "agent"
	kindCalls = "calls"

	// maxToolUses bounds the tool uses of one message a file's state keeps
	// (fileState.ToolUses), maxToolUseID the length of one id and of the
	// message id. A call past them is found only by the fold that reads its
	// row.
	maxToolUses  = 64
	maxToolUseID = 256
)

// state is one session's state file: a function of a prefix of the
// session's files (each file up to its offset), plus when it was read and
// which ledger has its messages.
type state struct {
	V int `json:"v"`
	// Path is the resolved main file; the file's name is its sha256.
	Path string `json:"path"`
	// ReadAt is the time of the call that last read anything: every row in
	// the counted prefix was on disk by then.
	ReadAt time.Time `json:"read_at"`
	// Files are the main file, then the subagent files by name, then the
	// model-calls record: the order they are read in.
	Files []fileState `json:"files"`
	// Rows are the tokens per model and variant over the prefix.
	Rows         []tally.ModelUsage `json:"rows,omitempty"`
	SkippedLines int                `json:"skipped_lines,omitempty"`
	SkippedUsage int                `json:"skipped_usage,omitempty"`
	// Day names the ledger that holds every message of its day in the
	// prefix; zero when none does.
	Day dayRef `json:"day,omitzero"`
}

// dayRef names one ledger: its day (the date and the zone offset of its
// midnight) and the nonce of the file.
type dayRef struct {
	Date  string `json:"date,omitempty"`
	Nonce string `json:"nonce,omitempty"`
}

// fileState is the resume state of one file of a session.
type fileState struct {
	Name   string    `json:"name"`
	Kind   string    `json:"kind"`
	Size   int64     `json:"size"`
	Mtime  time.Time `json:"mtime"`
	Offset int64     `json:"offset"` // after the last complete line read
	// More is set when a deadline stopped the read before the end, so a
	// file of the same size and mtime is still read again.
	More bool `json:"more,omitempty"`
	// Last is the message the newest counted row belongs to (tally's
	// per-file MsgUsage), FirstTS the time that settles its day: its first
	// row's timestamp, or the row before's when it had none, or zero.
	Last    tally.MsgUsage `json:"last,omitzero"`
	FirstTS time.Time      `json:"last_first_ts,omitzero"`
	// PrevTS is the newest timestamp of a row decoded so far, which a
	// message without one takes.
	PrevTS time.Time `json:"prev_ts,omitzero"`
	// Tail is a fingerprint of the tailLen bytes before Offset: a file
	// rewritten under the same name does not continue the old count.
	Tail string `json:"tail,omitempty"`
	// ToolMsg is the newest message of the file that issued tool uses, as
	// far as a fold that looked for a call (Options.ToolUseID) read, and
	// ToolUses the ids of its tool uses (kinds main and agent): at most
	// maxToolUses, each at most maxToolUseID bytes. A hook call of the same
	// message finds its row read already, after another call read it.
	ToolMsg  string   `json:"tool_msg,omitempty"`
	ToolUses []string `json:"tool_uses,omitempty"`
	// Pairing is the model-calls record's pairing state (kind calls).
	Pairing tally.Calls `json:"pairing,omitzero"`
}

// stateName is the state file of a session: the hex sha256 of its resolved
// main path. A session id alone would make two project dirs that hold the
// same id share one file.
func stateName(resolved string) string {
	sum := sha256.Sum256([]byte(resolved))
	return hex.EncodeToString(sum[:]) + ".json"
}

// loadState reads the state of the session whose resolved main path is
// given; nil when there is none or it cannot be used as it is (not a plain
// file, too large, not JSON, another version or path, values out of
// range).
func (r *run) loadState(resolved string) *state {
	if !r.dirOK {
		return nil
	}
	b, err := safeio.ReadRegular(filepath.Join(r.dir, stateName(resolved)), maxState, true)
	if err != nil {
		return nil
	}
	var st state
	if json.Unmarshal(b, &st) != nil || !st.valid(resolved) {
		return nil
	}
	return &st
}

func (st *state) valid(resolved string) bool {
	if st.V != stateVersion || st.Path != resolved || len(st.Files) == 0 || st.Files[0].Kind != kindMain ||
		len(st.Rows) > tally.MaxRows || st.SkippedLines < 0 || st.SkippedUsage < 0 {
		return false
	}
	for i := range st.Files {
		f := &st.Files[i]
		if f.Offset < 0 || f.Size < 0 || len(f.Pairing.Open) > tally.MaxOpenCalls ||
			len(f.ToolMsg) > maxToolUseID || len(f.ToolUses) > maxToolUses {
			return false
		}
		for _, id := range f.ToolUses {
			if id == "" || len(id) > maxToolUseID {
				return false
			}
		}
		switch f.Kind {
		case kindMain:
			if i != 0 {
				return false
			}
		case kindAgent:
			if i > 1 && st.Files[i-1].Kind == kindAgent && st.Files[i-1].Name >= f.Name {
				return false // by name, each once
			}
		case kindCalls:
			if i != len(st.Files)-1 {
				return false
			}
		default:
			return false
		}
	}
	for i := range st.Rows {
		row := &st.Rows[i]
		for _, n := range [...]int64{row.Input, row.Output, row.CacheRead, row.CacheWrite5m, row.CacheWrite1h, row.Messages} {
			if n < 0 || n > tally.MaxTotal {
				return false
			}
		}
	}
	return true
}

// issued reports whether the newest message that issued tool uses, in the
// main file or a subagent file, issued the tool use id (fileState.ToolUses).
func (st *state) issued(id string) bool {
	for i := range st.Files {
		if f := &st.Files[i]; f.Kind != kindCalls && slices.Contains(f.ToolUses, id) {
			return true
		}
	}
	return false
}

// saveState writes a session's state through a temp file and a rename. A
// failure is not reported: the state is a cache, and the next call counts
// what this one could not record.
func (r *run) saveState(st *state) {
	if !r.dirOK {
		return
	}
	b, err := json.Marshal(st)
	if err != nil || len(b) > maxState {
		return
	}
	writeAtomic(filepath.Join(r.dir, stateName(st.Path)), b)
}

func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), tmpPrefix+"*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // a no-op once it is renamed into place
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return osfile.Rename(name, path)
}

// tmpPrefix starts the name of every temp file the package makes.
const tmpPrefix = ".tmp-"

var errNotDir = errors.New("spend: not a directory")

// ensureDir makes dir a directory of mode 0700 that is not a symlink:
// it is created when missing and tightened when looser.
func ensureDir(dir string) error {
	st, err := os.Lstat(dir)
	if err != nil {
		if err := osfile.MkdirPrivate(dir); err != nil {
			return err
		}
		if st, err = os.Lstat(dir); err != nil {
			return err
		}
	}
	if !st.IsDir() {
		return errNotDir // a symlink too: Lstat does not follow it
	}
	if !osfile.PrivateDir(dir, st) {
		return osfile.MakePrivate(dir)
	}
	return nil
}

// openRegular opens a file for reading without blocking and without
// following a link at its last element, and refuses anything but a regular
// file: a FIFO or a link planted where a transcript was listed cannot hold
// the hook or lead it elsewhere.
func openRegular(path string) (*os.File, os.FileInfo, error) {
	f, err := osfile.OpenNoFollow(path, os.O_RDONLY|osfile.NonBlock, 0)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, nil, safeio.ErrNotRegular
	}
	return f, fi, nil
}

// behind reports that a stored state cannot be continued for the files now
// listed: a file shrank, went back in time, is shorter than its offset or
// is no longer there. The session is then counted again from its start.
func behind(st *state, sf *transcript.SessionFiles) bool {
	stale := func(f *fileState, ref *transcript.FileRef) bool {
		return ref == nil || ref.Size < f.Size || ref.ModTime.Before(f.Mtime) || f.Offset > ref.Size
	}
	agents := make(map[string]*transcript.FileRef, len(sf.SubagentFiles))
	for i := range sf.SubagentFiles {
		agents[sf.SubagentFiles[i].Name] = &sf.SubagentFiles[i]
	}
	for i := range st.Files {
		f := &st.Files[i]
		var ref *transcript.FileRef
		switch f.Kind {
		case kindMain:
			ref = &sf.Main
		case kindAgent:
			ref = agents[f.Name]
		case kindCalls:
			ref = sf.Calls
		}
		if stale(f, ref) {
			return true
		}
	}
	return false
}

// same reports that a file is the one its state was read from, to its end.
func (f *fileState) same(ref *transcript.FileRef) bool {
	return !f.More && f.Size == ref.Size && f.Mtime.Equal(ref.ModTime)
}

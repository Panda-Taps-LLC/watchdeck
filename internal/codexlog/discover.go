// Package codexlog finds and reads the session logs Codex CLI writes
// ("rollouts"), read-only. It is to Codex what internal/transcript is to
// Claude Code, and returns the same types, so the session index and the
// agent map need no second model.
//
// On-disk layout (checked 2027-01-02 against codex-cli 0.180.0, run against a
// scripted local model server; DESIGN section 35):
//
//	<codex home>/sessions/YYYY/MM/DD/rollout-<local time>-<thread id>.jsonl
//	<codex home>/thread-writer-locks/<thread id>.lock   while the thread is open
//
// One file is one thread. A subagent is a thread of its own: its first row
// names its own id and, as session_id, the id of the thread it descends
// from. Discover groups the files by that id, so a session is its root
// thread and the subagents are its files.
//
// A rollout may also be <name>.jsonl.zst (Codex can compress old ones; the
// feature is off by default in 0.180.0). Those are not read: the standard
// library has no zstd reader.
//
// The package writes nothing, takes no lock (holding one, even for a moment,
// could make Codex refuse to open that thread) and does no init-time work.
package codexlog

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// Harness is the name every record and session of Codex CLI carries.
const Harness = "codex"

const (
	sessionsDir = "sessions"
	locksDir    = "thread-writer-locks"
	namePrefix  = "rollout-"
	nameSuffix  = ".jsonl"
	stampLen    = len("2027-01-02T21-03-14")
)

// maxMeta bounds the first row of a rollout. It holds Codex's base
// instructions (about 20 KB in 0.180.0) and the dynamic tools.
const maxMeta = transcript.DefaultMaxLine

// ThreadID is the thread id a rollout's file name carries:
// rollout-<time>-<thread id>.jsonl, or rollout-<time>-<thread id>_<rollout
// id>.jsonl. ok is false for any other name.
func ThreadID(name string) (id string, ok bool) {
	s, ok := strings.CutPrefix(name, namePrefix)
	if !ok {
		return "", false
	}
	if s, ok = strings.CutSuffix(s, nameSuffix); !ok {
		return "", false
	}
	if len(s) < stampLen+2 || s[stampLen] != '-' {
		return "", false
	}
	id, _, _ = strings.Cut(s[stampLen+1:], "_")
	return id, transcript.ValidID(id)
}

// Discover lists every Codex session under home (paths.Paths.CodexDir),
// newest first. roots remembers which session a thread belongs to (thread id
// to root thread id): a file whose thread is not in it has its first row
// read, and roots is brought up to date, so a caller that keeps the map
// opens each file once. Threads that are gone leave the map.
//
// A date dir and a rollout must be a real directory and a regular file:
// symlinks are not followed. A missing home yields no sessions.
func Discover(home string, roots map[string]string) []transcript.SessionFiles {
	if home == "" {
		return nil
	}
	byRoot := map[string]*transcript.SessionFiles{}
	seen := map[string]bool{}
	var order []string
	walk(filepath.Join(home, sessionsDir), 3, func(f transcript.FileRef) {
		id, ok := ThreadID(f.Name)
		if !ok {
			return
		}
		root := roots[id]
		if root == "" {
			if root, ok = readRoot(f.Path, id); !ok {
				return // no readable first row yet: looked at again next time
			}
			roots[id] = root
		}
		seen[id] = true
		s := byRoot[root]
		if s == nil {
			s = &transcript.SessionFiles{Harness: Harness}
			s.ID = root
			byRoot[root] = s
			order = append(order, root)
		}
		if id != root {
			s.SubagentFiles = append(s.SubagentFiles, f)
			return
		}
		if s.Path != "" && !f.ModTime.After(s.ModTime) {
			return // a second file for one thread: the newest wins
		}
		s.Main, s.Path, s.Size, s.ModTime, s.Source = f, f.Path, f.Size, f.ModTime, "all"
	})
	for id := range roots {
		if !seen[id] {
			delete(roots, id)
		}
	}
	out := make([]transcript.SessionFiles, 0, len(byRoot))
	for _, id := range order {
		s := byRoot[id]
		if s.Path == "" {
			continue // subagents whose root thread was deleted or archived
		}
		sort.Slice(s.SubagentFiles, func(i, j int) bool { return s.SubagentFiles[i].Name < s.SubagentFiles[j].Name })
		s.Subagents = len(s.SubagentFiles)
		out = append(out, *s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].ModTime.Equal(out[j].ModTime) {
			return out[i].ModTime.After(out[j].ModTime)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// walk calls f for every regular file exactly depth directories below dir.
func walk(dir string, depth int, f func(transcript.FileRef)) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if depth > 0 {
			if e.IsDir() { // false for a symlink
				walk(p, depth-1, f)
			}
			continue
		}
		if !e.Type().IsRegular() {
			continue
		}
		if st, err := e.Info(); err == nil && st.Mode().IsRegular() {
			f(transcript.FileRef{Name: e.Name(), Path: p, Resolved: p, Size: st.Size(), ModTime: st.ModTime()})
		}
	}
}

// readRoot reads a rollout's first row and returns the id of the session's
// root thread. A row without a usable session_id (older versions) is its
// own root unless it names a parent thread. ok is false when the first row
// is not complete yet or is not this thread's session_meta.
func readRoot(path, id string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	line, err := bufio.NewReaderSize(io.LimitReader(f, int64(maxMeta)), 64<<10).ReadBytes('\n')
	if err != nil {
		return "", false
	}
	var r Row
	var m Meta
	if json.Unmarshal(line, &r) != nil || r.Type != TypeMeta || json.Unmarshal(r.Payload, &m) != nil || m.ID != id {
		return "", false
	}
	for _, c := range []string{m.SessionID, m.ParentID} {
		if transcript.ValidID(c) {
			return c, true
		}
	}
	return id, true
}

// LocksDir is where Codex keeps one file per open thread.
func LocksDir(home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(home, locksDir)
}

// Open reports whether Codex has the thread open. known is false when this
// Codex home has no lock directory (an older version) and nothing can be
// said. Only the file's presence is checked, its lock is never tried; a
// Codex that was killed leaves the file until the next Codex starts.
func Open(home, id string) (open, known bool) {
	if home == "" || !transcript.ValidID(id) {
		return false, false
	}
	dir := LocksDir(home)
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return false, false
	}
	_, err := os.Lstat(filepath.Join(dir, id+".lock"))
	return err == nil, true
}

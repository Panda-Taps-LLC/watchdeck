// Package agentstat finds the sessions of coding agents watchdeck shows only
// as working, waiting or done: GitHub Copilot CLI and opencode (DESIGN
// section 38). It reads what a session is called, where it runs and what it
// is doing now; it keeps no text of the conversation, and the sessions are
// not in the index, so they cannot be searched and have no map.
//
//   - Copilot CLI writes session-state/<id>/events.jsonl, and holds
//     inuse.<pid>.lock beside it while a process has the session open.
//   - opencode keeps its sessions in a database and a question on screen in
//     memory only, so its state comes from a plugin the person installs
//     (Plugin), which writes one small file per session to watchdeck's
//     state dir.
//
// The package writes nothing in either agent's directories except the
// plugin file, on request, and does no init-time work.
package agentstat

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/lifecycle"
)

// Harness names, as rows carry them.
const (
	Copilot  = "copilot"
	Opencode = "opencode"
)

// Session is one session of one of these agents.
type Session struct {
	ID, Harness               string
	Cwd, Title, Branch, Model string
	First, Last               time.Time
	Open                      bool // its process is running
	Working                   bool // a turn runs, a prompt on screen included
	Wait                      *lifecycle.Wait
}

// State is the session's state in the dashboard's words.
func (s *Session) State() string {
	switch {
	case !s.Open:
		return lifecycle.Ended
	case s.Working:
		return lifecycle.Live
	}
	return lifecycle.Idle
}

// Options says where to look. An empty directory is not read.
type Options struct {
	CopilotDir  string // paths.Paths.CopilotDir
	OpencodeDir string // StatusDir(stateDir)
	// NoTranscripts leaves out Copilot CLI, whose state is in its
	// transcripts, and the titles of the rest.
	NoTranscripts bool
	Now           func() time.Time // nil: time.Now
}

// Reader lists the sessions and remembers what it read, so that a file is
// read again only after it changed. Safe for concurrent use.
type Reader struct {
	o     Options
	alive func(pid int) bool

	mu    sync.Mutex
	files map[string]cached
	open  []string // the keys of the sessions open at the last List
}

type cached struct {
	size  int64
	mtime time.Time
	v     any
}

// New returns a Reader.
func New(o Options) *Reader {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Reader{o: o, alive: alive, files: map[string]cached{}}
}

// List returns every session, in no particular order.
func (r *Reader) List() []Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	was := r.files
	r.files = make(map[string]cached, len(was))
	r.open = r.open[:0]
	var out []Session
	add := func(key string, s Session, ok bool) {
		if s.Open {
			r.open = append(r.open, key)
		}
		if ok {
			out = append(out, s)
		}
	}
	for _, id := range r.copilotIDs() {
		s, ok := r.copilot(id, was)
		add(Copilot+"/"+id, s, ok)
	}
	for _, id := range r.opencodeIDs() {
		s, ok := r.opencode(id, was)
		add(Opencode+"/"+id, s, ok)
	}
	return out
}

// Sig changes when a session appears, or one that was open at the last List
// changes state. It costs a few stats per open session, so a caller may
// poll it.
func (r *Reader) Sig() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, d := range []string{r.copilotSessions(), r.o.OpencodeDir} {
		if fi, err := os.Stat(d); d != "" && err == nil {
			b.WriteString(fi.ModTime().Format(time.RFC3339Nano))
		}
		b.WriteByte('|')
	}
	keys := append([]string(nil), r.open...)
	sort.Strings(keys)
	for _, k := range keys {
		agent, id, _ := strings.Cut(k, "/")
		var s Session
		var ok bool
		if agent == Copilot {
			s, ok = r.copilot(id, r.files)
		} else {
			s, ok = r.opencode(id, r.files)
		}
		b.WriteString(k + " ")
		if ok {
			b.WriteString(s.State())
		}
		if s.Wait != nil {
			b.WriteString(" " + s.Wait.Kind + " " + s.Wait.Since)
		}
		b.WriteByte('|')
	}
	return b.String()
}

// read returns parse's result for the regular file at path, from was when
// the file did not change. Symlinks are refused.
func (r *Reader) read(path string, was map[string]cached, parse func(f *os.File, size int64) any) (v any, mtime time.Time, ok bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, time.Time{}, false
	}
	c, hit := was[path]
	if !hit || c.size != fi.Size() || !c.mtime.Equal(fi.ModTime()) {
		f, err := os.Open(path)
		if err != nil {
			return nil, time.Time{}, false
		}
		defer f.Close()
		c = cached{size: fi.Size(), mtime: fi.ModTime(), v: parse(f, fi.Size())}
	}
	r.files[path] = c
	return c.v, c.mtime, true
}

// wait is w unless it is too old to be believed (lifecycle.WaitMax).
func (r *Reader) wait(w *lifecycle.Wait) *lifecycle.Wait {
	if w == nil {
		return nil
	}
	since, err := time.Parse(time.RFC3339Nano, w.Since)
	if err != nil || r.o.Now().Sub(since) >= lifecycle.WaitMax {
		return nil
	}
	c := *w
	return &c
}

// asked reports whether kind is a prompt on screen.
func asked(kind string) bool {
	return kind == lifecycle.WaitPermission || kind == lifecycle.WaitQuestion || kind == lifecycle.WaitPlan
}

// StatusDir is where the opencode plugin writes, under watchdeck's state dir.
func StatusDir(stateDir string) string {
	if stateDir == "" {
		return ""
	}
	return filepath.Join(stateDir, "agents", Opencode)
}

func cut(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	for i := range s {
		if i >= n {
			return s[:i] + "…"
		}
	}
	return s
}

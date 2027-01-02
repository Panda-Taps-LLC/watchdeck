package lifecycle

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Waits: which sessions have stopped until the person does something.
//
// waiting/<session_id>, beside the live dir, holds the main conversation's
// wait; waiting/<session_id>~<agent_id> a subagent's (~ is in no valid id).
// One small file per asker, so two hooks of one session never rewrite each
// other's wait. The hook writes one when Claude Code asks for a permission
// or ends a turn, and removes it at that asker's next event. No event says
// that a permission was given, so the reader also ends such a wait once the
// asker's transcript was written after it began: Claude Code adds a row
// when the call starts and nothing while the prompt is open (Claude Code
// 2.1.358, DESIGN section 37).

// Wait kinds.
const (
	WaitPermission  = "permission"  // a tool call needs a yes or no
	WaitQuestion    = "question"    // the model asked the person a question
	WaitPlan        = "plan"        // a plan waits for approval
	WaitInstruction = "instruction" // the turn ended; the next prompt is the person's
	WaitError       = "error"       // the turn ended on an API error
)

// WaitMax is the age at which a wait is no longer reported: a session whose
// process was killed never says that it ended.
const WaitMax = 12 * time.Hour

const (
	waitDirName = "waiting"
	waitSep     = "~"
	// waitSettle is how long after a wait began a transcript write still
	// belongs to the call that asked: its rows are flushed about 0.2 s late.
	waitSettle = time.Second
	maxTool    = 200
)

// Wait is one session's wait, as the reader sees it. Tool is the tool's
// name alone, never its input, and only on a permission.
type Wait struct {
	Kind  string `json:"kind"`
	Since string `json:"since"` // RFC3339Nano, UTC
	Tool  string `json:"tool,omitempty"`
	Agent bool   `json:"agent,omitempty"` // a subagent is asking
}

// waitFile is the content of one file in the waiting dir.
type waitFile struct {
	Wait
	Transcript string `json:"transcript_path,omitempty"` // the asker's own
	Cwd        string `json:"cwd,omitempty"`
}

// Asker names who waits: the session's main conversation, or with AgentID a
// subagent of it.
type Asker struct {
	SessionID, AgentID string
}

func (a Asker) valid() bool {
	return ValidID(a.SessionID) && (a.AgentID == "" || ValidID(a.AgentID))
}

func (a Asker) file() string {
	if a.AgentID == "" {
		return a.SessionID
	}
	return a.SessionID + waitSep + a.AgentID
}

func (s Store) waitDir() string { return filepath.Join(filepath.Dir(s.Live), waitDirName) }

// asked reports whether kind is a prompt on screen, which an answer ends,
// and not the end of a turn.
func asked(kind string) bool {
	return kind == WaitPermission || kind == WaitQuestion || kind == WaitPlan
}

// Wait records that a began to wait now. transcriptPath is the session's; a
// subagent's own is derived from it.
func (s Store) Wait(a Asker, transcriptPath, cwd, kind, tool string) error {
	if s.Off() {
		return nil
	}
	if !a.valid() {
		return ErrInvalidID
	}
	if kind != WaitPermission || len(tool) > maxTool {
		tool = ""
	}
	if a.AgentID != "" && transcriptPath != "" {
		transcriptPath = filepath.Join(strings.TrimSuffix(transcriptPath, ".jsonl"), "subagents", "agent-"+a.AgentID+".jsonl")
	}
	now := s.now()
	b, err := json.Marshal(waitFile{
		Wait:       Wait{Kind: kind, Since: now.UTC().Format(time.RFC3339Nano), Tool: tool, Agent: a.AgentID != ""},
		Transcript: capField(transcriptPath),
		Cwd:        capField(cwd),
	})
	if err != nil {
		return err
	}
	return s.replaceIn(s.waitDir(), a.file(), b, now)
}

// Resume ends a's wait, if it has one. It runs on every tool call, so it is
// one unlink.
func (s Store) Resume(a Asker) {
	if s.Off() || !a.valid() || dirOK(s.waitDir()) != nil {
		return
	}
	_ = os.Remove(filepath.Join(s.waitDir(), a.file()))
}

// ResumeAgents ends the waits of the session's subagents that keep does not
// name: an agent that was stopped sends nothing of its own.
func (s Store) ResumeAgents(sessionID string, keep []string) {
	if s.Off() || !ValidID(sessionID) {
		return
	}
next:
	for _, n := range s.waitNames() {
		id, agent, ok := strings.Cut(n, waitSep)
		if !ok || id != sessionID {
			continue
		}
		for _, k := range keep {
			if k == agent {
				continue next
			}
		}
		_ = os.Remove(filepath.Join(s.waitDir(), n))
	}
}

// Prompted reports whether an unanswered prompt of the session is recorded.
func (s Store) Prompted(sessionID string) bool {
	w, ok := s.Waits()[sessionID]
	return ok && asked(w.Kind)
}

// waitNames lists the file names in the waiting dir; none when it is
// missing or a symlink.
func (s Store) waitNames() []string {
	if s.Off() || dirOK(s.waitDir()) != nil {
		return nil
	}
	ents, err := os.ReadDir(s.waitDir())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out
}

// pruneWaits removes what the waiting dir holds past WaitMax.
func (s Store) pruneWaits(now time.Time) {
	if s.Off() || dirOK(s.waitDir()) != nil {
		return
	}
	ents, _ := os.ReadDir(s.waitDir())
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && now.Sub(fi.ModTime()) > WaitMax {
			_ = os.Remove(filepath.Join(s.waitDir(), e.Name()))
		}
	}
}

// Waits returns the sessions that wait now, by id. With several askers in
// one session a prompt on screen comes before the end of a turn, and then
// the longest wait counts. It reads only the small waiting dir, so a
// caller may poll it.
func (s Store) Waits() map[string]Wait {
	out := map[string]Wait{}
	for id, f := range s.waitFiles() {
		out[id] = f.Wait
	}
	return out
}

func (s Store) waitFiles() map[string]waitFile {
	out := map[string]waitFile{}
	for _, n := range s.waitNames() {
		id, _, _ := strings.Cut(n, waitSep)
		if !ValidID(id) {
			continue
		}
		f, ok := s.readWait(n)
		if !ok {
			continue
		}
		if was, seen := out[id]; !seen || f.before(was) {
			out[id] = f
		}
	}
	return out
}

func (f waitFile) before(g waitFile) bool {
	if asked(f.Kind) != asked(g.Kind) {
		return asked(f.Kind)
	}
	return f.sinceTime().Before(g.sinceTime())
}

func (w Wait) sinceTime() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, w.Since)
	return t
}

// readWait reads one file and reports whether its wait still stands.
func (s Store) readWait(name string) (waitFile, bool) {
	r, err := openRegular(filepath.Join(s.waitDir(), name), os.O_RDONLY, 0)
	if err != nil {
		return waitFile{}, false
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, maxMarker))
	if err != nil {
		return waitFile{}, false
	}
	var f waitFile
	if json.Unmarshal(b, &f) != nil {
		return waitFile{}, false
	}
	switch f.Kind {
	case WaitPermission, WaitQuestion, WaitPlan, WaitInstruction, WaitError:
	default:
		return waitFile{}, false
	}
	since := f.sinceTime()
	if age := s.now().Sub(since); since.IsZero() || age >= WaitMax || age < -futureSkew {
		return waitFile{}, false
	}
	if asked(f.Kind) && f.Transcript != "" && !s.NoTranscriptStat {
		if fi, err := os.Stat(f.Transcript); err == nil && fi.ModTime().After(since.Add(waitSettle)) {
			return waitFile{}, false // answered: the call has started
		}
	}
	return f, true
}

// dirOK refuses a directory that is a symlink (or not a directory).
func dirOK(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return ErrSymlink
	}
	return nil
}

// endWaits forgets every wait of a session that started anew or ended.
func (s Store) endWaits(sessionID string) {
	s.Resume(Asker{SessionID: sessionID})
	s.ResumeAgents(sessionID, nil)
}

// Waiting counts the sessions that wait for the person.
func Waiting(ss []Session) int {
	n := 0
	for _, x := range ss {
		if x.Waiting != nil {
			n++
		}
	}
	return n
}

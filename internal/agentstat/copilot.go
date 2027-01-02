package agentstat

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/Panda-Taps-LLC/watchdeck/internal/lifecycle"
)

// Copilot CLI's layout (checked 2027-01-02 by running 1.0.129):
//
//	<copilot home>/session-state/<id>/workspace.yaml   cwd, branch, name
//	<copilot home>/session-state/<id>/events.jsonl     one event per line
//	<copilot home>/session-state/<id>/inuse.<pid>.lock while it is open;
//	                                   left behind by a process that was killed
const (
	copilotEvents    = "events.jsonl"
	copilotWorkspace = "workspace.yaml"
	maxTail          = 1 << 20 // how much of the end of an event log is read
	maxSmall         = 64 << 10
	maxTitle         = 200
)

func (r *Reader) copilotSessions() string {
	if r.o.CopilotDir == "" || r.o.NoTranscripts {
		return ""
	}
	return filepath.Join(r.o.CopilotDir, "session-state")
}

func (r *Reader) copilotIDs() []string {
	dir := r.copilotSessions()
	if dir == "" {
		return nil
	}
	ents, _ := os.ReadDir(dir)
	var ids []string
	for _, e := range ents {
		if e.IsDir() && lifecycle.ValidID(e.Name()) { // IsDir is false for a symlink
			ids = append(ids, e.Name())
		}
	}
	return ids
}

type copilotMeta struct {
	Cwd     string `yaml:"cwd"`
	Branch  string `yaml:"branch"`
	Name    string `yaml:"name"`
	Created string `yaml:"created_at"`
}

// copilotNow is what the end of an event log says.
type copilotNow struct {
	working bool
	wait    *lifecycle.Wait
	model   string
}

func (r *Reader) copilot(id string, was map[string]cached) (Session, bool) {
	dir := filepath.Join(r.copilotSessions(), id)
	m, _, ok := r.read(filepath.Join(dir, copilotWorkspace), was, func(f *os.File, _ int64) any {
		var m copilotMeta
		b, err := io.ReadAll(io.LimitReader(f, maxSmall))
		if err == nil {
			_ = yaml.Unmarshal(b, &m)
		}
		return m
	})
	if !ok {
		return Session{}, false
	}
	meta := m.(copilotMeta)
	s := Session{ID: id, Harness: Copilot, Cwd: meta.Cwd, Branch: meta.Branch, Title: cut(meta.Name, maxTitle), Open: r.copilotOpen(dir)}
	s.First, _ = time.Parse(time.RFC3339Nano, meta.Created)
	events := filepath.Join(dir, copilotEvents)
	if !s.Open {
		fi, err := os.Lstat(events)
		if err != nil || !fi.Mode().IsRegular() {
			return Session{}, false // opened and left without a word
		}
		s.Last = fi.ModTime()
		return s, true
	}
	n, mtime, ok := r.read(events, was, func(f *os.File, size int64) any { return copilotTail(f, size) })
	if !ok {
		return s, false // just opened: nothing said yet
	}
	now := n.(copilotNow)
	s.Last, s.Model, s.Working, s.Wait = mtime, now.model, now.working, r.wait(now.wait)
	return s, true
}

// copilotOpen reports whether a running process holds the session.
func (r *Reader) copilotOpen(dir string) bool {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		p, ok := strings.CutPrefix(e.Name(), "inuse.")
		if !ok {
			continue
		}
		if p, ok = strings.CutSuffix(p, ".lock"); !ok {
			continue
		}
		if pid, err := strconv.Atoi(p); err == nil && r.alive(pid) {
			return true
		}
	}
	return false
}

// copilotEvent is one line of an event log: only what the state needs.
type copilotEvent struct {
	Type    string `json:"type"`
	TS      string `json:"timestamp"`
	AgentID string `json:"agentId"`
	Data    struct {
		RequestID  string `json:"requestId"`
		ToolCallID string `json:"toolCallId"`
		ToolName   string `json:"toolName"`
		Parent     string `json:"parentToolCallId"`
		NewModel   string `json:"newModel"`
		Selected   string `json:"selectedModel"`
		Model      string `json:"model"`
		Permission struct {
			Kind       string `json:"kind"`
			ToolCallID string `json:"toolCallId"`
		} `json:"permissionRequest"`
	} `json:"data"`
}

// copilotAsk is a prompt that has no answer yet.
type copilotAsk struct {
	key, call string
	wait      lifecycle.Wait
}

// copilotTail runs through the end of an event log.
func copilotTail(f io.ReaderAt, size int64) copilotNow {
	off := max(0, size-maxTail)
	b := make([]byte, size-off)
	n, _ := f.ReadAt(b, off)
	b = b[:n]
	if off > 0 {
		_, b, _ = bytes.Cut(b, []byte("\n")) // the first line is cut
	}
	var (
		now   copilotNow
		turn  *lifecycle.Wait // what the end of the turn waits for
		asks  []copilotAsk
		tools = map[string]string{} // call id → tool name
	)
	ask := func(key, call, kind, tool string, e *copilotEvent) {
		asks = append(asks, copilotAsk{key, call, lifecycle.Wait{Kind: kind, Since: e.TS, Tool: tool, Agent: e.AgentID != ""}})
	}
	drop := func(done func(copilotAsk) bool) {
		keep := asks[:0]
		for _, a := range asks {
			if !done(a) {
				keep = append(keep, a)
			}
		}
		asks = keep
	}
	for line := range bytes.Lines(b) {
		var e copilotEvent
		if json.Unmarshal(line, &e) != nil {
			continue // the last line can be half written
		}
		main := e.AgentID == "" && e.Data.Parent == ""
		switch e.Type {
		case "session.start", "session.resume", "session.model_change":
			for _, m := range []string{e.Data.NewModel, e.Data.Selected} {
				if m != "" {
					now.model = m
				}
			}
			if e.Type != "session.model_change" {
				now.working, turn, asks = false, nil, nil
			}
		case "session.shutdown":
			now.working, turn, asks = false, nil, nil
		case "user.message", "assistant.turn_start":
			if main {
				now.working, turn = true, nil
			}
		case "assistant.turn_end", "abort", "session.error":
			if !main {
				continue
			}
			kind := lifecycle.WaitInstruction
			if e.Type == "session.error" {
				kind = lifecycle.WaitError
			}
			if e.Type == "assistant.turn_end" && turn != nil {
				continue // an error or an abort said so already
			}
			now.working, turn = false, &lifecycle.Wait{Kind: kind, Since: e.TS}
			if e.Type != "assistant.turn_end" {
				asks = nil
			}
		case "tool.execution_start":
			tools[e.Data.ToolCallID] = e.Data.ToolName
			switch e.Data.ToolName {
			case "ask_user":
				ask(e.Data.ToolCallID, e.Data.ToolCallID, lifecycle.WaitQuestion, "", &e)
			case "exit_plan_mode":
				ask(e.Data.ToolCallID, e.Data.ToolCallID, lifecycle.WaitPlan, "", &e)
			}
		case "tool.execution_complete":
			drop(func(a copilotAsk) bool { return a.call == e.Data.ToolCallID })
		case "permission.requested":
			p := e.Data.Permission
			tool := tools[p.ToolCallID]
			if tool == "" {
				tool = p.Kind
			}
			ask(e.Data.RequestID, p.ToolCallID, lifecycle.WaitPermission, tool, &e)
		case "permission.completed":
			drop(func(a copilotAsk) bool { return a.key == e.Data.RequestID })
		}
	}
	if len(asks) > 0 {
		now.working, now.wait = true, &asks[0].wait
	} else {
		now.wait = turn
	}
	return now
}

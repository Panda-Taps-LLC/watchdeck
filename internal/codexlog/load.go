package codexlog

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// What the loader keeps of a row, as transcript.Load does.
const (
	snippetLen = 240
	errTextLen = 160
	commandLen = 512
	descLen    = 120
	nameLen    = 60
	summaryLen = 120
)

// ErrNoSession is returned by Load when the main file holds no first row.
var ErrNoSession = errors.New("codexlog: not a Codex session log")

// Load reads one session found by Discover into the agent map's model. A
// file over transcript.DefaultMaxBytes is read from its tail (Truncated).
// As with transcript.Load nothing of the model's text, of file contents or
// of results is kept beyond the short snippets transcript.Event names.
func Load(ref *transcript.SessionFiles) (*transcript.Session, error) {
	ld := &loader{s: &transcript.Session{ID: ref.ID, Harness: Harness, Path: ref.Path}, calls: map[string]*transcript.ToolCall{}}
	main := ld.read(ref.Main, transcript.MainAgentID)
	if main == nil {
		return nil, ErrNoSession
	}
	var subs []*transcript.Agent
	for _, f := range ref.SubagentFiles {
		id, _ := ThreadID(f.Name)
		if a := ld.read(f, id); a != nil {
			subs = append(subs, a)
		} else {
			ld.s.SkippedFiles++
		}
	}
	sort.SliceStable(subs, func(i, j int) bool { return before(subs[i].SpawnTS, subs[j].SpawnTS) })
	s := ld.s
	s.Agents = []transcript.Agent{*main}
	for _, a := range subs {
		for _, sp := range ld.spawns {
			if sp.thread != a.ID {
				continue
			}
			if tc := ld.calls[sp.call]; tc != nil && tc.Spawn != nil {
				a.SpawnedBy, a.SpawnLink = sp.call, "result"
				tc.Spawn.AgentID, tc.Spawn.Confidence = a.ID, "result"
				if a.Type != "" {
					tc.Spawn.SubagentType = a.Type
				}
			}
		}
		s.Agents = append(s.Agents, *a)
	}
	for i := range s.Events {
		e := &s.Events[i]
		if tc := ld.calls[e.ResultFor]; e.Kind == "tool_result" && tc != nil {
			if tc.Spawn != nil {
				e.Kind = "return"
			}
			if tc.Name != ToolBash {
				e.Snippet = ""
			}
		}
	}
	sort.SliceStable(s.Events, func(i, j int) bool { return before(s.Events[i].TS, s.Events[j].TS) })
	return s, nil
}

type spawn struct{ call, thread string }

type loader struct {
	s      *transcript.Session
	calls  map[string]*transcript.ToolCall
	spawns []spawn
	seq    int
}

func (ld *loader) read(ref transcript.FileRef, agent string) *transcript.Agent {
	f, err := os.Open(ref.Resolved)
	if err != nil {
		return nil
	}
	defer f.Close()
	a := &transcript.Agent{ID: agent, Kind: "subagent", File: ref.Path}
	if agent == transcript.MainAgentID {
		a.Kind = "main"
	}
	var st State
	lr := transcript.NewLineReader(bufio.NewReaderSize(f, 64<<10), 0)
	scan := func(one bool) {
		for {
			line, tooLong, partial, ok := lr.Next()
			if !ok {
				return
			}
			var r Row
			switch {
			case len(line) == 0 && !tooLong:
			case tooLong || partial || json.Unmarshal(line, &r) != nil:
				ld.s.SkippedLines++
			default:
				ld.row(a, &st, &r)
			}
			if one {
				return
			}
		}
	}
	scan(true)
	if st.ID == "" {
		return nil
	}
	if ref.Size > transcript.DefaultMaxBytes {
		if _, err := f.Seek(ref.Size-transcript.DefaultMaxBytes, 0); err != nil {
			return nil
		}
		lr = transcript.NewLineReader(bufio.NewReaderSize(f, 64<<10), 0)
		lr.Next() // the partial first line of the tail
		ld.s.Truncated = true
	}
	scan(false)
	if a.Model = st.Model; a.Model == "" {
		a.Model = "unknown"
	}
	return a
}

func (ld *loader) row(a *transcript.Agent, st *State, r *Row) {
	first := st.ID == ""
	items, _, _ := st.Next(r)
	if st.Inherited && !first {
		return
	}
	s := ld.s
	ts, _ := time.Parse(time.RFC3339Nano, r.Timestamp)
	if !ts.IsZero() {
		if a.SpawnTS.IsZero() {
			a.SpawnTS = ts
		}
		a.EndTS = ts
		if ts.After(s.LastEvent) {
			s.LastEvent = ts
		}
		if a.Kind == "main" && s.Started.IsZero() {
			s.Started = ts
		}
	}
	event := func(e transcript.Event) {
		ld.seq++
		e.Seq, e.TS, e.Agent = ld.seq, ts, a.ID
		s.Events = append(s.Events, e)
	}
	for i := range items {
		it := &items[i]
		switch it.Kind {
		case Started:
			if a.Kind == "main" {
				s.Cwd, s.Version = it.Meta.Cwd, it.Meta.Version
			} else {
				a.Name = cut(it.Meta.Nickname, nameLen)
				if a.Type = it.Meta.Role; a.Type == "" {
					a.Type = a.Name // Codex always names a subagent, and gives it a role only when asked for one
				}
			}
		case Prompt:
			if a.Kind == "main" && strings.TrimSpace(it.Text) != "" {
				s.Prompts = append(s.Prompts, transcript.Prompt{TS: ts, Summary: cut(strings.TrimSpace(it.Text), summaryLen)})
				event(transcript.Event{Kind: "prompt"})
			}
		case Call:
			tc, kind := toolCall(it)
			ld.calls[tc.ID] = tc
			a.Calls++
			event(transcript.Event{Kind: kind, ToolCall: tc})
		case Result:
			e := transcript.Event{Kind: "tool_result", ResultFor: it.ID, IsError: it.Failed, Snippet: cut(it.Text, snippetLen)}
			if it.Failed {
				e.ErrorText = cut(it.Text, errTextLen)
				if code := exitCode(it.Text); code != "" {
					// The map's word for a command that ran and failed; any
					// other error text is a refusal there (mapmodel.Refusal).
					e.ErrorText = cut("Exit code "+code+"\n"+it.Text, errTextLen)
				}
			}
			event(e)
		case Ran:
			// What ran is shown when a hook changed it. The log does not say
			// whose hook that was, so no decision is claimed for it: the map
			// would draw one as watchdeck's.
			if tc := ld.calls[it.ID]; tc != nil && it.Text != "" {
				tc.Command = cut(it.Text, commandLen)
			}
		case Spawned:
			ld.spawns = append(ld.spawns, spawn{call: it.ID, thread: it.Text})
		}
	}
}

func toolCall(it *Item) (*transcript.ToolCall, string) {
	tc := &transcript.ToolCall{ID: it.ID, Name: it.Tool}
	str := func(k string) string {
		s, _ := it.Args[k].(string)
		return s
	}
	switch {
	case it.Tool == ToolBash:
		tc.Command = cut(str("command"), commandLen)
	case it.Tool == ToolPatch:
		if files := PatchFiles(str("command")); len(files) > 0 {
			tc.Path = files[0].Path
		}
	case it.Tool == "spawn_agent" || strings.HasSuffix(it.Tool, ".spawn_agent"):
		tc.Name = "Agent" // drawn as a spawn, like Claude Code's
		name := str("task_name")
		if name == "" {
			name = str("message")
		}
		tc.Spawn = &transcript.Spawn{SubagentType: str("agent_type"), Description: cut(name, descLen), Model: str("model")}
		return tc, "spawn"
	case strings.HasPrefix(it.Tool, "mcp__"):
		if server, tool, ok := strings.Cut(it.Tool[len("mcp__"):], "__"); ok && server != "" {
			tc.MCPServer, tc.MCPTool = server, tool
		}
	}
	return tc, "tool_use"
}

// before orders by time; a zero time sorts last.
func before(a, b time.Time) bool {
	if a.IsZero() || b.IsZero() {
		return !a.IsZero() && b.IsZero()
	}
	return a.Before(b)
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

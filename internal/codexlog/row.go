package codexlog

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

// Row is one line of a rollout. Payload's shape depends on Type.
type Row struct {
	Timestamp string          `json:"timestamp"`
	Ordinal   *int64          `json:"ordinal"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// Row types read here. Every other type is ignored.
const (
	TypeMeta    = "session_meta"
	TypeTurn    = "turn_context"
	TypeItem    = "response_item"
	TypeEvent   = "event_msg"
	TypeUsage   = "token_usage_record"
	ToolBash    = "Bash"
	ToolPatch   = "apply_patch"
	patchHeader = "*** "
)

// Meta is the part of a session_meta payload that is read.
type Meta struct {
	ID        string          `json:"id"`
	SessionID string          `json:"session_id"`
	ParentID  string          `json:"parent_thread_id"`
	Timestamp string          `json:"timestamp"`
	Cwd       string          `json:"cwd"`
	Version   string          `json:"cli_version"`
	Source    json.RawMessage `json:"source"` // "cli", "exec", "vscode", …, or an object for a subagent
	Nickname  string          `json:"agent_nickname"`
	Role      string          `json:"agent_role"`
	StartAt   *int64          `json:"subagent_history_start_ordinal"`
	Git       struct {
		Branch string `json:"branch"`
	} `json:"git"`
}

// SourceWord is how the thread was started when that is one word, else "".
func (m *Meta) SourceWord() string { return str(m.Source) }

// State is what reading a rollout row by row has to remember. It is stored
// with the file's resume offset, so an append carries on where the last
// read stopped. The zero value is the start of a file.
type State struct {
	ID    string `json:"id,omitempty"`    // the thread, from the file's first row
	Model string `json:"model,omitempty"` // the newest turn's model
	// Inherited is set while the rows are a copy of the parent's history: a
	// forked subagent starts with one. Those rows were counted in the
	// parent's own file. StartAt is the first ordinal that is the thread's
	// own (0: not recorded), BornAt its creation time in Unix seconds.
	Inherited bool  `json:"inherited,omitempty"`
	StartAt   int64 `json:"start_at,omitempty"`
	BornAt    int64 `json:"born_at,omitempty"`
	// PerCall is set once a token_usage_record was seen: from then on the
	// token_count events say the same again and are not counted. Total is
	// the last token_count's running total, which repeats when Codex
	// reports only new rate limits.
	PerCall bool  `json:"per_call,omitempty"`
	Total   int64 `json:"total,omitempty"`
	// Turn is TurnOpen, TurnDone, TurnAborted or "" (no turn seen).
	Turn string `json:"turn,omitempty"`
	// TurnAt is when Turn last changed.
	TurnAt time.Time `json:"turn_at,omitzero"`
}

// Turn states.
const (
	TurnOpen    = "open"    // Codex is working, or is asking for a permission
	TurnDone    = "done"    // the turn finished: the next instruction is the person's
	TurnAborted = "aborted" // the person interrupted it, or it failed
)

// Kinds of Item.
const (
	Prompt  = "prompt"  // typed by the person
	Reply   = "reply"   // the model's text
	Call    = "call"    // a tool call
	Result  = "result"  // a tool call's output
	Ran     = "ran"     // the command that really ran, after any hook rewrote it
	Spawned = "spawned" // ID is the call that started a subagent, Text its thread id
	Started = "started" // the thread's own first row; Meta is set
)

// Item is one thing a row says. Args is a call's input: its JSON object, or
// {"command": text} for a shell call and for a patch, the shape Codex gives
// to hooks.
type Item struct {
	Kind   string
	ID     string // the call id, or a message's id
	Tool   string
	Args   map[string]any
	Text   string
	Failed bool // a shell command's output reports an exit code other than 0
	Meta   *Meta
}

// Next applies one decoded row to the state and returns what it says, with
// the tokens it carries (res as tally.Row's). Rows inherited from a parent
// thread yield nothing.
func (s *State) Next(r *Row) (items []Item, cur tally.MsgUsage, res tally.Result) {
	if r.Type == TypeMeta {
		return s.meta(r), cur, tally.None
	}
	if s.Inherited && !s.own(r) {
		return nil, cur, tally.None
	}
	switch r.Type {
	case TypeTurn:
		var t struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(r.Payload, &t) == nil && t.Model != "" {
			s.Model = t.Model
		}
	case TypeUsage:
		cur, res = s.perCall(r.Payload)
	case TypeItem:
		items = responseItem(r.Payload)
	case TypeEvent:
		was := s.Turn
		items, cur, res = s.event(r.Payload)
		if s.Turn != was {
			s.TurnAt, _ = time.Parse(time.RFC3339Nano, r.Timestamp)
		}
	}
	return items, cur, res
}

func (s *State) meta(r *Row) []Item {
	var m Meta
	if json.Unmarshal(r.Payload, &m) != nil || m.ID == "" {
		return nil
	}
	if s.ID != "" {
		if m.ID != s.ID && s.Total == 0 && !s.PerCall {
			s.Inherited = true // the parent's first row, copied: its history follows
		}
		return nil
	}
	s.ID = m.ID
	if t, err := time.Parse(time.RFC3339Nano, m.Timestamp); err == nil {
		s.BornAt = t.Unix()
	}
	if m.StartAt != nil && *m.StartAt > 0 {
		s.StartAt, s.Inherited = *m.StartAt, true
	}
	return []Item{{Kind: Started, Meta: &m}}
}

// own reports whether an inherited history ends at this row: at the ordinal
// the thread's first row names or, without one, at the first turn that
// started after the thread was made.
func (s *State) own(r *Row) bool {
	if s.StartAt > 0 && r.Ordinal != nil {
		s.Inherited = *r.Ordinal < s.StartAt
		return !s.Inherited
	}
	if r.Type != TypeEvent {
		return false
	}
	var e struct {
		Type      string `json:"type"`
		StartedAt *int64 `json:"started_at"`
	}
	if json.Unmarshal(r.Payload, &e) != nil || e.Type != "task_started" && e.Type != "turn_started" {
		return false
	}
	s.Inherited = e.StartedAt != nil && *e.StartedAt < s.BornAt
	return !s.Inherited
}

// counts is a token block. OpenAI's input_tokens includes the cached ones
// and the cache writes; output_tokens includes the reasoning.
type counts struct {
	Input      int64 `json:"input_tokens"`
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Total      int64 `json:"total_tokens"`
}

func (c counts) usage(id, model string) (tally.MsgUsage, tally.Result) {
	fresh := c.Input - c.Cached - c.CacheWrite
	for _, n := range []int64{fresh, c.Cached, c.CacheWrite, c.Output} {
		if n < 0 || n > tally.MaxTokens {
			return tally.MsgUsage{}, tally.Skip
		}
	}
	if fresh+c.Cached+c.CacheWrite+c.Output == 0 {
		return tally.MsgUsage{}, tally.None
	}
	if id == "" || model == "" {
		return tally.MsgUsage{}, tally.Skip
	}
	return tally.MsgUsage{ID: id, Model: model, Input: fresh, CacheRead: c.Cached, CacheWrite5m: c.CacheWrite, Output: c.Output}, tally.Count
}

func (s *State) perCall(raw json.RawMessage) (tally.MsgUsage, tally.Result) {
	var u struct {
		Thread   string `json:"thread_id"`
		Response string `json:"response_id"`
		Model    string `json:"model"`
		Usage    counts `json:"usage"`
	}
	if json.Unmarshal(raw, &u) != nil {
		return tally.MsgUsage{}, tally.Skip
	}
	if u.Thread != "" && u.Thread != s.ID {
		return tally.MsgUsage{}, tally.None
	}
	s.PerCall = true
	if u.Model == "" {
		u.Model = s.Model
	}
	return u.Usage.usage(u.Response, u.Model)
}

func (s *State) event(raw json.RawMessage) (items []Item, cur tally.MsgUsage, res tally.Result) {
	var e struct {
		Type    string          `json:"type"`
		Message string          `json:"message"`
		Info    json.RawMessage `json:"info"`
		Item    json.RawMessage `json:"item"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return nil, cur, tally.None
	}
	switch e.Type {
	case "task_started", "turn_started":
		s.Turn = TurnOpen
	case "task_complete", "turn_complete":
		s.Turn = TurnDone
	case "turn_aborted":
		s.Turn = TurnAborted
	case "user_message": // older versions
		items = []Item{{Kind: Prompt, Text: e.Message}}
	case "item_completed":
		items = completed(e.Item)
	case "token_count":
		if s.PerCall {
			break
		}
		var i struct {
			Total counts `json:"total_token_usage"`
			Last  counts `json:"last_token_usage"`
		}
		if len(e.Info) == 0 || json.Unmarshal(e.Info, &i) != nil || i.Total.Total == s.Total {
			break
		}
		s.Total = i.Total.Total
		cur, res = i.Last.usage("total:"+itoa(s.Total), s.Model)
	}
	return items, cur, res
}

// completed reads an item_completed event: what the person typed, the
// command that ran, and which thread a spawn call started. Everything else in it is also a response_item.
func completed(raw json.RawMessage) []Item {
	var it struct {
		Type    string          `json:"type"`
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
		Command []string        `json:"command"`
		Kind    string          `json:"kind"`
		Thread  string          `json:"agent_thread_id"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &it) != nil {
		return nil
	}
	switch it.Type {
	case "UserMessage":
		return []Item{{Kind: Prompt, ID: it.ID, Text: text(it.Content)}}
	case "CommandExecution":
		return []Item{{Kind: Ran, ID: it.ID, Tool: ToolBash, Text: shellCommand(it.Command)}}
	case "SubAgentActivity":
		if it.Kind == "started" {
			return []Item{{Kind: Spawned, ID: it.ID, Text: it.Thread}}
		}
	}
	return nil
}

func responseItem(raw json.RawMessage) []Item {
	var it struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		CallID    string          `json:"call_id"`
		Role      string          `json:"role"`
		Name      string          `json:"name"`
		Namespace string          `json:"namespace"`
		Arguments json.RawMessage `json:"arguments"`
		Input     json.RawMessage `json:"input"`
		Content   json.RawMessage `json:"content"`
		Output    json.RawMessage `json:"output"`
		Action    json.RawMessage `json:"action"`
	}
	if json.Unmarshal(raw, &it) != nil {
		return nil
	}
	id := it.CallID
	if id == "" {
		id = it.ID
	}
	switch it.Type {
	case "message":
		// The user role also carries what Codex adds by itself; what the
		// person typed comes from the events.
		if it.Role == "assistant" {
			return []Item{{Kind: Reply, ID: it.ID, Text: text(it.Content)}}
		}
	case "function_call":
		return []Item{call(id, it.Namespace, it.Name, object(it.Arguments))}
	case "custom_tool_call":
		in := object(it.Input)
		if in == nil {
			in = map[string]any{"command": str(it.Input)}
		}
		return []Item{call(id, it.Namespace, it.Name, in)}
	case "local_shell_call":
		return []Item{call(id, "", "shell", object(it.Action))}
	case "web_search_call":
		return []Item{call(id, "", "web_search", object(it.Action))}
	case "function_call_output", "custom_tool_call_output":
		t := text(it.Output)
		return []Item{{Kind: Result, ID: id, Text: t, Failed: failed(t)}}
	}
	return nil
}

// call names a tool as the hook payload does: a shell call is Bash whatever
// Codex's own tool is called, and an MCP tool is mcp__<server>__<tool>.
func call(id, ns, name string, args map[string]any) Item {
	it := Item{Kind: Call, ID: id, Tool: name, Args: args}
	switch name {
	case "exec_command", "shell", "shell_command", "local_shell", "container.exec":
		if ns != "" {
			break
		}
		cmd := ""
		for _, k := range []string{"cmd", "command"} {
			switch v := args[k].(type) {
			case string:
				cmd = v
			case []any:
				var argv []string
				for _, a := range v {
					s, _ := a.(string)
					argv = append(argv, s)
				}
				cmd = shellCommand(argv)
			}
			if cmd != "" {
				break
			}
		}
		it.Tool, it.Args = ToolBash, map[string]any{"command": cmd}
		return it
	}
	switch {
	case ns == "":
	case strings.HasPrefix(ns, "mcp__"):
		it.Tool = strings.TrimSuffix(ns, "__") + "__" + name
	default:
		it.Tool = ns + "." + name
	}
	return it
}

// shellCommand is the script of ["bash", "-lc", script], else the words
// joined with spaces.
func shellCommand(argv []string) string {
	if len(argv) == 3 && (argv[1] == "-lc" || argv[1] == "-c") {
		return argv[2]
	}
	return strings.Join(argv, " ")
}

// PatchFiles are the files a patch in Codex's format touches, as written,
// each once, with the verb it uses ("Add", "Update", "Delete", "Move").
func PatchFiles(patch string) (files []PatchFile) {
	at := map[string]int{} // path -> index in files
	cur := -1
	for _, line := range strings.Split(patch, "\n") {
		if added, ok := strings.CutPrefix(line, "+"); ok && cur >= 0 {
			files[cur].Added += strings.TrimSuffix(added, "\r") + "\n"
			continue
		}
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), patchHeader)
		if !ok {
			continue
		}
		for _, h := range [...][2]string{{"Add File: ", "Add"}, {"Update File: ", "Update"}, {"Delete File: ", "Delete"}, {"Move to: ", "Move"}} {
			p, ok := strings.CutPrefix(rest, h[0])
			if p = strings.TrimSpace(p); !ok || p == "" {
				continue
			}
			i, seen := at[p]
			if !seen {
				i = len(files)
				at[p] = i
				files = append(files, PatchFile{Verb: h[1], Path: p})
			}
			cur = i // after a "Move to", the added lines go to the new path
		}
	}
	return files
}

// PatchFile is one file of a patch, with the lines the patch adds to it.
type PatchFile struct{ Verb, Path, Added string }

// failed tells a refused or failed call from its output.
func failed(out string) bool {
	if c := exitCode(out); c != "" {
		return c != "0"
	}
	return strings.HasPrefix(out, "Command blocked by PreToolUse hook")
}

// exitCode reads the exit code line Codex puts in a shell command's output,
// above the output itself; "" when there is none.
func exitCode(out string) string {
	head, _, _ := strings.Cut(out, "\nOutput:")
	for _, line := range strings.Split(head, "\n") {
		for _, p := range [...]string{"Process exited with code ", "Exit code: "} {
			if c, ok := strings.CutPrefix(line, p); ok {
				return strings.TrimSpace(c)
			}
		}
	}
	return ""
}

// object decodes a JSON object, or a string that holds one (function call
// arguments); nil for anything else.
func object(raw json.RawMessage) map[string]any {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	if raw[0] == '"' {
		raw = []byte(str(raw))
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

// text is a string, or the joined text parts of a content array.
func text(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		return str(raw)
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if raw[0] != '[' || json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out []string
	for _, p := range parts {
		if p.Text != "" {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n")
}

func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

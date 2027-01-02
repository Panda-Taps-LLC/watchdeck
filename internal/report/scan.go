package report

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/hook"
	"github.com/Panda-Taps-LLC/watchdeck/internal/leakscan"
	"github.com/Panda-Taps-LLC/watchdeck/internal/mapmodel"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rules"
	"github.com/Panda-Taps-LLC/watchdeck/internal/safeio"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// maxLine is the longest transcript line read, 16 MiB. The dashboard's
// readers stop at 2 MiB; a report runs once, and a row with a pasted image
// must not turn the whole total into a floor.
const maxLine = 16 << 20

// row is the part of a transcript row the report reads. Fields whose shape
// may be odd are raw: an odd one costs itself, never the row.
type row struct {
	Type       string      `json:"type"`
	UUID       string      `json:"uuid"`
	Timestamp  string      `json:"timestamp"`
	Cwd        string      `json:"cwd"`
	Message    *rowMessage `json:"message"`
	Attachment *struct {
		Type      string `json:"type"`
		HookEvent string `json:"hookEvent"`
		ToolUseID string `json:"toolUseID"`
		Stdout    string `json:"stdout"`
	} `json:"attachment"`
	PermissionDecision *struct {
		Decision   string `json:"decision"`
		Source     string `json:"source"`
		ReasonType string `json:"reasonType"`
	} `json:"permissionDecision"`
	ToolDenialKind string `json:"toolDenialKind"`
}

type rowMessage struct {
	tally.Message
	Content json.RawMessage `json:"content"`
}

type block struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Text      string          `json:"text"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// message is one API message (or one recorded model call): its usage so
// far and the time of its first row, which decides the day it belongs to.
type message struct {
	use tally.MsgUsage
	ts  time.Time
}

type toolCall struct {
	id         string
	ts         time.Time
	hits       []rules.Hit
	powershell bool
}

type refusal struct {
	id  string
	ts  time.Time
	who string
}

type finding struct {
	pattern, label, where, ref string
	ts                         time.Time
}

// session is what one session's files hold inside the window.
type session struct {
	id, cwd  string
	messages []message
	calls    []toolCall
	refusals []refusal
	findings []finding
	bytes    int64
	// usageLost: tokens may be missing (an uncounted usage block, an
	// over-long line, a bad line, a file that could not be read).
	usageLost bool
	unread    int // files that could not be read
}

// reader reads one session. It keeps nothing of a transcript's text.
type reader struct {
	home       string
	w          window
	s          *session
	last       tally.MsgUsage // the message being counted in this file
	lastTS     time.Time
	scratch    tally.Tally
	ts, fallTS time.Time
	hookDenied map[string]bool
	// before holds the messages whose first row is outside the window, so a
	// later row of one inside it does not bring it in.
	before map[msgKey]bool
}

// window is a run of whole local days, by calendar date and not by
// instants: some zones change their clocks at midnight, so a day need not
// begin at 00:00.
type window struct {
	loc   *time.Location
	first int64 // dayNumber of the first day
	days  int
}

// dayNumber numbers calendar dates: the days since 1 January 1970.
func dayNumber(y int, m time.Month, d int) int64 {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400
}

// day is t's place in the window, 0 the first day; ok is false outside it.
func (w window) day(t time.Time) (i int, ok bool) {
	n := dayNumber(t.In(w.loc).Date()) - w.first
	return int(n), n >= 0 && n < int64(w.days)
}

func (w window) date(i int) string {
	return time.Unix((w.first+int64(i))*86400, 0).UTC().Format(time.DateOnly)
}

func readSession(sf *transcript.SessionFiles, home string, w window) *session {
	r := &reader{home: home, w: w, s: &session{id: sf.ID}, hookDenied: map[string]bool{}, before: map[msgKey]bool{}}
	r.file(&sf.Main, false)
	for i := range sf.SubagentFiles {
		r.file(&sf.SubagentFiles[i], false)
	}
	if sf.Calls != nil {
		r.file(sf.Calls, true)
	}
	// a hook's deny names its call in a row of its own, which may come
	// before or after the result row
	kept := r.s.refusals[:0]
	for _, f := range r.s.refusals {
		if r.hookDenied[f.id] {
			f.who = mapmodel.AuthorityHook
		}
		if f.who != "" {
			kept = append(kept, f)
		}
	}
	r.s.refusals = kept
	return r.s
}

func (r *reader) in(t time.Time) bool {
	_, ok := r.w.day(t)
	return ok
}

func (r *reader) file(ref *transcript.FileRef, record bool) {
	f, err := safeio.OpenRegular(ref.Resolved)
	if err != nil {
		r.s.unread++
		r.s.usageLost = true
		return
	}
	defer f.Close()
	r.last, r.lastTS, r.scratch, r.ts, r.fallTS = tally.MsgUsage{}, time.Time{}, nil, time.Time{}, ref.ModTime
	var pairing tally.Calls
	cr := &countingReader{r: f}
	lr := transcript.NewLineReader(bufio.NewReaderSize(cr, 256<<10), maxLine)
	for {
		line, tooLong, partial, ok := lr.Next()
		if !ok || partial {
			break // a final line without a newline is still being written
		}
		if tooLong {
			r.s.usageLost = true
			continue
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if record {
			var t struct {
				Timestamp string `json:"timestamp"`
			}
			cur, res := pairing.Line(line)
			if res != tally.None && json.Unmarshal(line, &t) == nil {
				r.setTime(t.Timestamp)
			}
			r.count(cur, res)
			continue
		}
		r.line(line)
	}
	r.flush()
	r.s.bytes += cr.n
	if cr.err != nil {
		r.s.unread++
		r.s.usageLost = true
	}
}

// countingReader counts bytes and remembers a read error, which the line
// reader reports as an ordinary end.
type countingReader struct {
	r   io.Reader
	n   int64
	err error
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if err != nil && err != io.EOF {
		c.err = err
	}
	return n, err
}

func (r *reader) setTime(s string) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		r.ts = t
	} else if r.ts.IsZero() {
		r.ts = r.fallTS
	}
}

func (r *reader) line(line []byte) {
	var w row
	if err := json.Unmarshal(line, &w); err != nil {
		var odd *json.UnmarshalTypeError
		if !errors.As(err, &odd) {
			r.s.usageLost = r.s.usageLost || tally.Has(line)
			return
		}
	}
	r.setTime(w.Timestamp)
	if r.s.cwd == "" {
		r.s.cwd = w.Cwd
	}
	switch {
	case w.Type == "assistant" && w.Message != nil:
		if tally.Has(line) {
			r.count(tally.Row(w.Type, &w.Message.Message))
		}
		if r.in(r.ts) {
			r.assistant(&w)
		}
	case w.Type == "user" && w.Message != nil:
		if r.in(r.ts) {
			r.user(&w)
		}
	case w.Type == "attachment" && w.Attachment != nil:
		a := w.Attachment
		if a.Type == "hook_success" && a.HookEvent == "PreToolUse" && a.ToolUseID != "" && denies(a.Stdout) {
			r.hookDenied[a.ToolUseID] = true
		}
	}
}

// denies reports a PreToolUse hook's output that refuses the call, in the
// current format or the older one.
func denies(stdout string) bool {
	stdout = strings.TrimSpace(stdout)
	if !strings.HasPrefix(stdout, "{") {
		return false
	}
	var o struct {
		H struct {
			D string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
		Decision string `json:"decision"`
	}
	return json.Unmarshal([]byte(stdout), &o) == nil && (o.H.D == "deny" || (o.H.D == "" && o.Decision == "block"))
}

// count adds one usage block to the message it belongs to.
func (r *reader) count(cur tally.MsgUsage, res tally.Result) {
	switch res {
	case tally.Count:
		before, beforeTS := r.last, r.lastTS
		_, fresh, ok := r.scratch.Add(&r.last, cur)
		if !ok {
			r.lost()
			return
		}
		if fresh {
			r.put(before, beforeTS)
			r.lastTS = r.ts
		}
	case tally.Skip:
		r.lost()
	case tally.BadLine:
		r.s.usageLost = true // no time to tell by
	}
}

// lost notes tokens the current row held and could not be counted; a row
// from outside the window loses nothing of it.
func (r *reader) lost() { r.s.usageLost = r.s.usageLost || r.in(r.ts) }

func (r *reader) flush() {
	r.put(r.last, r.lastTS)
	r.last = tally.MsgUsage{}
}

func (r *reader) put(m tally.MsgUsage, ts time.Time) {
	if m.ID == "" {
		return
	}
	k := msgKey{m.ID, m.Model}
	if !r.in(ts) {
		r.before[k] = true
	} else if !r.before[k] {
		r.s.messages = append(r.s.messages, message{use: m, ts: ts})
	}
}

func (r *reader) assistant(w *row) {
	c := bytes.TrimSpace(w.Message.Content)
	if len(c) == 0 {
		return
	}
	if c[0] == '"' {
		r.leaks(text(c), "reply", w.UUID)
		return
	}
	for _, b := range blocks(c) {
		switch b.Type {
		case "text":
			r.leaks(b.Text, "reply", w.UUID)
		case "tool_use":
			var in map[string]any
			_ = json.Unmarshal(b.Input, &in)
			cwd := w.Cwd
			if cwd == "" {
				cwd = r.s.cwd
			}
			r.s.calls = append(r.s.calls, toolCall{id: b.ID, ts: r.ts, hits: hook.PackHits(b.Name, in, cwd, r.home), powershell: b.Name == "PowerShell"})
			eachString(in, 0, func(s string) { r.leaks(s, "input", b.ID) })
		}
	}
}

func (r *reader) user(w *row) {
	c := bytes.TrimSpace(w.Message.Content)
	if len(c) == 0 {
		return
	}
	if c[0] == '"' {
		r.leaks(text(c), "prompt", w.UUID)
		return
	}
	a := transcript.Authority{DenialKind: w.ToolDenialKind}
	if d := w.PermissionDecision; d != nil {
		a.Decision, a.Source, a.ReasonType = d.Decision, d.Source, d.ReasonType
	}
	for _, b := range blocks(c) {
		if b.Type == "text" {
			r.leaks(b.Text, "prompt", w.UUID)
		}
		if b.Type != "tool_result" {
			continue
		}
		t := text(b.Content)
		r.leaks(t, "result", b.ToolUseID)
		if b.IsError && b.ToolUseID != "" {
			// who is "" for an ordinary failure; readSession drops those
			// that no hook refused either
			r.s.refusals = append(r.s.refusals, refusal{id: b.ToolUseID, ts: r.ts, who: mapmodel.Refusal(a, false, true, t)})
		}
	}
}

// leaks notes each secret pattern found in t, never the text that matched.
func (r *reader) leaks(t, where, ref string) {
	if t == "" {
		return
	}
	for _, h := range leakscan.Scan(t) {
		if ref == "" {
			ref = r.ts.Format(time.RFC3339Nano)
		}
		r.s.findings = append(r.s.findings, finding{pattern: h.ID, label: h.Label, where: where, ref: ref, ts: r.ts})
	}
}

// blocks decodes a content array; a block of an odd shape keeps the fields
// that could be read.
func blocks(c json.RawMessage) []block {
	var bs []block
	if c[0] == '[' {
		_ = json.Unmarshal(c, &bs)
	}
	return bs
}

// text is a content value's text: the string itself or its text blocks.
func text(c json.RawMessage) string {
	c = bytes.TrimSpace(c)
	if len(c) == 0 {
		return ""
	}
	if c[0] == '"' {
		var s string
		_ = json.Unmarshal(c, &s)
		return s
	}
	var parts []string
	for _, b := range blocks(c) {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func eachString(v any, depth int, f func(string)) {
	if depth > 32 {
		return
	}
	switch x := v.(type) {
	case string:
		f(x)
	case []any:
		for _, y := range x {
			eachString(y, depth+1, f)
		}
	case map[string]any:
		for _, y := range x {
			eachString(y, depth+1, f)
		}
	}
}

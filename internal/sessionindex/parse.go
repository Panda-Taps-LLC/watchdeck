package sessionindex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Panda-Taps-LLC/watchdeck/internal/leakscan"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// row is the tolerant shape of one transcript row, the fields the index
// reads. Unknown fields are ignored.
type row struct {
	Type        string          `json:"type"`
	UUID        string          `json:"uuid"`
	Timestamp   string          `json:"timestamp"`
	IsMeta      bool            `json:"isMeta"`
	IsSidechain bool            `json:"isSidechain"`
	Cwd         string          `json:"cwd"`
	Version     string          `json:"version"`
	GitBranch   string          `json:"gitBranch"`
	Entrypoint  string          `json:"entrypoint"`
	Summary     string          `json:"summary"`
	Message     *rowMessage     `json:"message"`
	Attachment  *rowAttachment  `json:"attachment"`
	Content     json.RawMessage `json:"content"` // system rows carry a string here
}

type rowMessage struct {
	ID      json.RawMessage `json:"id"`      // decoded in usage: an odd shape must not cost the row
	Model   json.RawMessage `json:"model"`   // likewise; read through model()
	Usage   json.RawMessage `json:"usage"`   // likewise
	Content json.RawMessage `json:"content"` // a string or an array of blocks
}

// model is the message's model id, "" when absent or not a string.
func (m *rowMessage) model() string {
	var s string
	if json.Unmarshal(m.Model, &s) != nil {
		return ""
	}
	return s
}

// rowUsage is the usage block of an assistant row. Every row of one API
// message repeats it. Each field is kept raw and read by tokens, so one odd
// value refuses the block and nothing else.
type rowUsage struct {
	Input         json.RawMessage `json:"input_tokens"`
	Output        json.RawMessage `json:"output_tokens"`
	CacheRead     json.RawMessage `json:"cache_read_input_tokens"`
	CacheCreation json.RawMessage `json:"cache_creation_input_tokens"`
	Speed         json.RawMessage `json:"speed"`
	Split         json.RawMessage `json:"cache_creation"`
}

type rowSplit struct {
	M5 json.RawMessage `json:"ephemeral_5m_input_tokens"`
	H1 json.RawMessage `json:"ephemeral_1h_input_tokens"`
}

// maxTokens bounds one token count of one message (about 10^12), far above
// any real message; maxTotal is where a model row's sum stops (add), so no
// number of messages can wrap it.
const (
	maxTokens = 1 << 40
	maxTotal  = 1 << 60
)

// hasJSON reports a raw value that is present and not null.
func hasJSON(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && string(raw) != "null"
}

// maxUsageRows bounds the model and variant rows one entry keeps.
const maxUsageRows = 64

// tokens reads one token count: absent or null is 0; anything but a whole
// number in [0, maxTokens] is refused.
func tokens(raw json.RawMessage) (int64, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return 0, true
	}
	var n int64
	if json.Unmarshal(raw, &n) != nil || n < 0 || n > maxTokens {
		return 0, false
	}
	return n, true
}

// decodeUsage reads a message's id and usage block. ok is false when either
// has a shape that cannot be counted.
func decodeUsage(m *rowMessage) (cur MsgUsage, ok bool) {
	var id string
	if json.Unmarshal(m.ID, &id) != nil || id == "" {
		return cur, false
	}
	var u rowUsage
	if json.Unmarshal(m.Usage, &u) != nil {
		return cur, false
	}
	cur = MsgUsage{ID: id, Model: m.model()}
	var oks [4]bool
	cur.Input, oks[0] = tokens(u.Input)
	cur.Output, oks[1] = tokens(u.Output)
	cur.CacheRead, oks[2] = tokens(u.CacheRead)
	cur.CacheWrite5m, oks[3] = tokens(u.CacheCreation)
	for _, o := range oks {
		if !o {
			return cur, false
		}
	}
	if s := bytes.TrimSpace(u.Split); len(s) > 0 && string(s) != "null" {
		var sp rowSplit
		if json.Unmarshal(s, &sp) != nil {
			return cur, false
		}
		m5, ok5 := tokens(sp.M5)
		h1, ok1 := tokens(sp.H1)
		if !ok5 || !ok1 {
			return cur, false
		}
		// a split smaller than the flat count leaves the rest a 5-minute write
		if rest := cur.CacheWrite5m - m5 - h1; rest > 0 {
			m5 += rest
		}
		cur.CacheWrite5m, cur.CacheWrite1h = m5, h1
	}
	if s := bytes.TrimSpace(u.Speed); len(s) > 0 && string(s) != "null" {
		var speed string
		if json.Unmarshal(s, &speed) != nil {
			return cur, false
		}
		if speed == "fast" {
			cur.Variant = VariantFast
		}
	}
	if cur.Variant == "" && cur.Input+cur.CacheRead+cur.CacheWrite5m+cur.CacheWrite1h > LongPromptTokens {
		cur.Variant = VariantLong
	}
	return cur, true
}

type rowAttachment struct {
	Type      string          `json:"type"`
	HookEvent string          `json:"hookEvent"`
	Stdout    string          `json:"stdout"`
	Content   json.RawMessage `json:"content"`
}

type block struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`          // tool_use
	ToolUseID string          `json:"tool_use_id"` // tool_result
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	Content   json.RawMessage `json:"content"` // tool_result: string or []{type,text}
}

// hookOut is the part of a PreToolUse hook's JSON the index reads: the
// rewritten command, which names the skills of a watchdeck run.
type hookOut struct {
	HookSpecificOutput struct {
		UpdatedInput struct {
			Command string `json:"command"`
		} `json:"updatedInput"`
	} `json:"hookSpecificOutput"`
}

// sink appends text parts, one per line, to the session's text file and
// stops at the per-session cap. Newlines inside a part become spaces so a
// line is always one part. A nil w counts and caps but writes nothing.
type sink struct {
	w      *bufio.Writer
	n      int64
	cap    int64
	capped bool
}

func (s *sink) part(t string) {
	t = strings.TrimSpace(t)
	if t == "" || s.capped {
		return
	}
	room := s.cap - s.n - 1
	if room <= 0 {
		s.capped = true
		return
	}
	if int64(len(t)) > room {
		t = cutRunes(t, int(room))
		s.capped = true
		if t == "" {
			return
		}
	}
	if s.w != nil {
		for i := 0; i < len(t); i++ {
			c := t[i]
			if c == '\n' || c == '\r' {
				c = ' '
			}
			s.w.WriteByte(c)
		}
		s.w.WriteByte('\n')
	}
	s.n += int64(len(t)) + 1
}

// builder accumulates one session's entry across its files. tools maps
// the tool use ids this pass has read to their tool and target, for the
// findings on their results; agent is the subagent id of the file being
// read ("" for the main file).
type builder struct {
	e       *Entry
	s       *sink
	maxLine int
	maxRead int64
	headCap int64
	tools   map[string]toolRef
	agent   string
	// last is the message being counted in the file being read (the entry's
	// LastMsg or a subagent FileState's Last); nil counts nothing.
	last *MsgUsage
}

type toolRef struct {
	tool, target string
	cut          bool // target is the first maxTarget bytes of a longer one
}

// toolUnknown is a result's tool when its tool use was read in an earlier
// pass (an incremental append resumed past it).
const toolUnknown = "unknown"

const maxTarget = 120

// readFile streams one file from offset from and returns the new resume
// offset. A file read from 0 that is larger than maxRead is read as head
// (metadata only, main file) plus its last maxRead bytes, and the entry is
// marked TailRead.
func (b *builder) readFile(path string, isMain bool, from int64) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return from, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return from, err
	}
	size := st.Size()
	base := from
	discard := false
	if from == 0 && size > b.maxRead {
		tailStart := size - b.maxRead
		if isMain {
			head := b.headCap
			if head > tailStart {
				head = tailStart
			}
			b.scan(transcript.NewLineReader(bufio.NewReaderSize(io.LimitReader(f, head), 64<<10), b.maxLine), isMain, true)
		}
		base = tailStart
		discard = true
		b.e.TailRead = true
	}
	if from > size {
		return from, errShrunk
	}
	if _, err := f.Seek(base, io.SeekStart); err != nil {
		return from, err
	}
	lr := transcript.NewLineReader(bufio.NewReaderSize(f, 64<<10), b.maxLine)
	if discard {
		lr.Next() // the partial first line of the tail
	}
	b.scan(lr, isMain, false)
	return base + lr.Consumed, nil
}

func (b *builder) scan(lr *transcript.LineReader, isMain, metaOnly bool) {
	for {
		line, tooLong, partial, ok := lr.Next()
		if !ok || partial {
			return // a final line without a newline is read again next time
		}
		if tooLong {
			if !metaOnly {
				b.e.SkippedLines++
			}
			continue
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var r row
		if json.Unmarshal(line, &r) != nil {
			if !metaOnly {
				b.e.SkippedLines++
			}
			continue
		}
		b.row(&r, isMain, metaOnly)
	}
}

func (b *builder) row(r *row, isMain, metaOnly bool) {
	e := b.e
	if ts := parseTS(r.Timestamp); !ts.IsZero() {
		if e.FirstTS.IsZero() || ts.Before(e.FirstTS) {
			e.FirstTS = ts
		}
		if ts.After(e.LastTS) {
			e.LastTS = ts
		}
	}
	if isMain {
		if e.Cwd == "" && r.Cwd != "" {
			e.Cwd = r.Cwd
		}
		if r.GitBranch != "" {
			e.GitBranch = r.GitBranch // the latest wins: a session can switch branches
		}
		if e.CCVersion == "" && r.Version != "" {
			e.CCVersion = r.Version
		}
		if e.Entrypoint == "" && r.Entrypoint != "" {
			e.Entrypoint = r.Entrypoint
		}
	}
	switch r.Type {
	case "user":
		b.userRow(r, isMain, metaOnly)
	case "assistant":
		if !metaOnly {
			b.assistantRow(r)
		}
	case "attachment":
		if !metaOnly && r.Attachment != nil {
			b.attachmentRow(r.Attachment)
		}
	case "summary":
		if !metaOnly {
			b.s.part(r.Summary)
		}
	case "system":
		if !metaOnly {
			b.s.part(rawString(r.Content))
		}
	}
}

func (b *builder) userRow(r *row, isMain, metaOnly bool) {
	if r.Message == nil {
		return
	}
	c := bytes.TrimSpace(r.Message.Content)
	if len(c) == 0 {
		return
	}
	var texts []string
	hasResult := false
	switch c[0] {
	case '"':
		texts = append(texts, rawString(c))
	case '[':
		var blocks []block
		if json.Unmarshal(c, &blocks) != nil {
			return
		}
		for i := range blocks {
			switch blocks[i].Type {
			case "text":
				texts = append(texts, blocks[i].Text)
			case "tool_result":
				hasResult = true
				if !metaOnly {
					t := resultText(blocks[i].Content)
					ref := blocks[i].ToolUseID
					tr, ok := b.tools[ref]
					if !ok {
						tr = toolRef{tool: toolUnknown}
					}
					b.leaks(t, WhereResult, rowRef(ref, r), tr, r.Timestamp)
					b.s.part(t)
				}
			}
		}
	}
	if !metaOnly {
		for _, t := range texts {
			b.s.part(t)
		}
	}
	if !isMain || hasResult || r.IsMeta || r.IsSidechain {
		return
	}
	text := strings.TrimSpace(strings.Join(texts, "\n"))
	if text == "" || isCommandText(text) {
		return
	}
	if !metaOnly {
		b.e.Turns++
	}
	if b.e.Title == "" {
		b.e.Title = cutRunes(strings.Join(strings.Fields(text), " "), titleLen)
	}
}

// isCommandText reports text Claude Code writes into a user row for a slash
// command, a local command or shell mode, rather than a typed prompt.
func isCommandText(t string) bool {
	for _, p := range []string{"<command-", "<local-command-", "<bash-input>", "<bash-stdout>", "<bash-stderr>", "<user-memory-input>", "Caveat: The messages below were generated by the user while running local commands"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func (b *builder) assistantRow(r *row) {
	if r.Message == nil {
		return
	}
	switch m := r.Message.model(); {
	case m == "<synthetic>":
	case m != "":
		b.e.Models = addUnique(b.e.Models, m)
		b.usage(r.Message)
	case hasJSON(r.Message.Usage):
		b.e.UsageSkipped++ // tokens with no model to count them under
	}
	c := bytes.TrimSpace(r.Message.Content)
	if len(c) == 0 {
		return
	}
	replyRef := rowRef(r.UUID, r)
	if c[0] == '"' {
		t := rawString(c)
		b.leaks(t, WhereReply, replyRef, toolRef{}, r.Timestamp)
		b.s.part(t)
		return
	}
	var blocks []block
	if c[0] != '[' || json.Unmarshal(c, &blocks) != nil {
		return
	}
	for i := range blocks {
		bl := &blocks[i]
		switch bl.Type {
		case "text":
			b.leaks(bl.Text, WhereReply, replyRef, toolRef{}, r.Timestamp)
			b.s.part(bl.Text)
		case "thinking":
			b.s.part(bl.Thinking) // plain-text thinking when present; redacted thinking has none
		case "tool_use":
			b.e.ToolCalls++
			var in any
			if len(bl.Input) > 0 && json.Unmarshal(bl.Input, &in) == nil {
				if bl.Name == "Skill" {
					if m, ok := in.(map[string]any); ok {
						if s, ok := m["skill"].(string); ok && s != "" {
							b.e.Skills = addUnique(b.e.Skills, s)
						}
					}
				}
				var parts []string
				collectStrings(in, &parts, 0)
				m, _ := in.(map[string]any)
				target, cut := toolTarget(bl.Name, m)
				tr := toolRef{tool: bl.Name, target: target, cut: cut}
				if bl.ID != "" {
					b.tools[bl.ID] = tr
				}
				for _, p := range parts {
					b.leaks(p, WhereInput, rowRef(bl.ID, r), tr, r.Timestamp)
				}
				b.s.part(bl.Name + " " + strings.Join(parts, " "))
			} else {
				if bl.ID != "" {
					b.tools[bl.ID] = toolRef{tool: bl.Name}
				}
				b.s.part(bl.Name)
			}
		}
	}
}

func (b *builder) attachmentRow(a *rowAttachment) {
	if a.Type == "hook_success" && a.HookEvent == "PreToolUse" {
		if s := strings.TrimSpace(a.Stdout); strings.HasPrefix(s, "{") {
			var h hookOut
			if json.Unmarshal([]byte(s), &h) == nil {
				for _, sk := range rewriteSkills(h.HookSpecificOutput.UpdatedInput.Command) {
					b.e.Skills = addUnique(b.e.Skills, sk)
				}
			}
		}
	}
	b.s.part(a.Stdout)
	b.s.part(rawString(a.Content))
}

// usage counts an assistant row's tokens. The rows of one API message
// (one per content block) repeat its usage, so a message is counted once: a
// row of the message already being counted adds only what grew, field by
// field. Rows of one message are contiguous in a file (DESIGN section 18).
// A block that cannot be counted (an unexpected shape, a number out of
// range, no message id, more model rows than maxUsageRows) counts nothing
// and adds to UsageSkipped, which marks the totals a floor.
func (b *builder) usage(m *rowMessage) {
	if b.last == nil || !hasJSON(m.Usage) {
		return
	}
	cur, ok := decodeUsage(m)
	if !ok {
		b.e.UsageSkipped++
		return
	}
	prev := MsgUsage{ID: cur.ID, Model: cur.Model}
	newMsg := b.last.ID != cur.ID || b.last.Model != cur.Model
	if !newMsg {
		prev = *b.last
		cur.Variant = prev.Variant // settled by the message's first row
	}
	t := b.modelUsage(cur.Model, cur.Variant)
	if t == nil {
		b.e.UsageSkipped++
		return
	}
	grow := func(c, p int64) (delta, max int64) {
		if c > p {
			return c - p, c
		}
		return 0, p
	}
	var d MsgUsage
	d.Input, cur.Input = grow(cur.Input, prev.Input)
	d.Output, cur.Output = grow(cur.Output, prev.Output)
	d.CacheRead, cur.CacheRead = grow(cur.CacheRead, prev.CacheRead)
	// Cache writes are one quantity read two ways: a row that reports more
	// than the message's rows so far replaces their split, and so does one
	// that reports the same with at least as much in the one-hour lifetime
	// (a count without a split is read as five-minute, so a later row may
	// carry the split an earlier one lacked, and a later row without it
	// does not undo it); any other row changes nothing. The deltas can be
	// negative for one lifetime.
	if cs, ps := cur.CacheWrite5m+cur.CacheWrite1h, prev.CacheWrite5m+prev.CacheWrite1h; cs > ps || (cs == ps && cur.CacheWrite1h >= prev.CacheWrite1h) {
		d.CacheWrite5m, d.CacheWrite1h = cur.CacheWrite5m-prev.CacheWrite5m, cur.CacheWrite1h-prev.CacheWrite1h
	} else {
		cur.CacheWrite5m, cur.CacheWrite1h = prev.CacheWrite5m, prev.CacheWrite1h
	}
	*b.last = cur
	full := false
	add := func(sum *int64, n int64) {
		if n < 0 {
			*sum = max(*sum+n, 0)
			return
		}
		if *sum > maxTotal-n {
			*sum, full = maxTotal, true
			return
		}
		*sum += n
	}
	add(&t.Input, d.Input)
	add(&t.Output, d.Output)
	add(&t.CacheRead, d.CacheRead)
	add(&t.CacheWrite5m, d.CacheWrite5m)
	add(&t.CacheWrite1h, d.CacheWrite1h)
	if full {
		b.e.UsageSkipped++
	}
	if newMsg {
		t.Messages++
	}
}

// modelUsage is the entry's row for a model and variant, added when new;
// nil when the entry already holds maxUsageRows.
func (b *builder) modelUsage(model, variant string) *ModelUsage {
	for i := range b.e.Usage {
		if b.e.Usage[i].Model == model && b.e.Usage[i].Variant == variant {
			return &b.e.Usage[i]
		}
	}
	if len(b.e.Usage) >= maxUsageRows {
		return nil
	}
	b.e.Usage = append(b.e.Usage, ModelUsage{Model: model, Variant: variant})
	return &b.e.Usage[len(b.e.Usage)-1]
}

// leaks adds a finding for each pattern leak watch finds in text, at most
// once per (pattern, ref, where) and at most MaxFindings per entry.
func (b *builder) leaks(text, where, ref string, tr toolRef, ts string) {
	if text == "" {
		return
	}
	hits := leakscan.Scan(text)
	if len(hits) == 0 {
		return
	}
	at := parseTS(ts)
	for _, h := range hits {
		b.addFinding(Finding{Pattern: h.ID, Label: h.Label, Where: where, Tool: tr.tool, Target: tr.target, TargetCut: tr.cut, Ref: ref, Agent: b.agent, TS: at})
	}
}

func (b *builder) addFinding(f Finding) {
	e := b.e
	for i := range e.Findings {
		if x := &e.Findings[i]; x.Pattern == f.Pattern && x.Ref == f.Ref && x.Where == f.Where {
			return
		}
	}
	if len(e.Findings) >= MaxFindings {
		e.FindingsCapped = true
		return
	}
	e.Findings = append(e.Findings, f)
}

// rowRef is ref, else "ts:" and the row's timestamp, so findings on rows
// without an id do not all share one.
func rowRef(ref string, r *row) string {
	if ref != "" {
		return ref
	}
	return "ts:" + r.Timestamp
}

// toolTarget names what a tool call touched, for a finding: the file path
// for the file tools (Grep and Glob: their path), the program for Bash, the
// host for WebFetch, else "". It is cut to 120 bytes (cut reports that it
// was), and a target that is secret-shaped before or after the cut is
// dropped.
func toolTarget(tool string, in map[string]any) (target string, cut bool) {
	str := func(k string) string {
		s, _ := in[k].(string)
		return s
	}
	t := ""
	switch tool {
	case "Read", "Write", "Edit", "MultiEdit", "NotebookEdit", "Grep", "Glob":
		t = str("file_path")
		if t == "" && tool == "NotebookEdit" {
			t = str("notebook_path")
		}
		if t == "" && (tool == "Grep" || tool == "Glob") {
			t = str("path")
		}
	case "Bash":
		t = argv0(str("command"))
	case "WebFetch":
		if u, err := url.Parse(str("url")); err == nil {
			t = u.Hostname()
		}
	}
	// Check the whole target as well as the cut one: a cut can leave a key's
	// prefix that no longer matches on its own.
	if len(leakscan.Scan(t)) > 0 {
		return "", false
	}
	cut = len(t) > maxTarget
	t = cutRunes(t, maxTarget)
	if len(leakscan.Scan(t)) > 0 {
		return "", false
	}
	return t, cut
}

// argv0 is the base name of a command's first word that is not a
// VAR=value assignment, quotes trimmed, at most 64 bytes (the inbox's rule).
func argv0(cmd string) string {
	w := ""
	for _, x := range strings.Fields(cmd) {
		if !strings.Contains(x, "=") {
			w = x
			break
		}
	}
	if w == "" {
		return ""
	}
	return cutRunes(filepath.Base(strings.Trim(w, `'"`)), 64)
}

// agentOf is the subagent id of agent-<id>.jsonl.
func agentOf(name string) string {
	return strings.TrimSuffix(strings.TrimPrefix(name, "agent-"), ".jsonl")
}

// rewriteSkills extracts the --skill names of a hook rewrite of the form
// `watchdeck run --skill <n> [--skill <n>] -c '<original>'` (the binary
// may be named by an absolute path). Anything else yields nil.
func rewriteSkills(cmd string) []string {
	f := strings.Fields(cmd)
	run := -1
	for i := 0; i+1 < len(f); i++ {
		if (f[i] == paths.BinaryName || strings.HasSuffix(f[i], "/"+paths.BinaryName)) && f[i+1] == "run" {
			run = i + 2
			break
		}
	}
	if run < 0 {
		return nil
	}
	var out []string
	for i := run; i < len(f); i++ {
		switch {
		case f[i] == "-c" || f[i] == "--":
			return out
		case f[i] == "--skill" && i+1 < len(f):
			i++
			if s := strings.Trim(f[i], `'"`); s != "" {
				out = append(out, s)
			}
		case strings.HasPrefix(f[i], "--skill="):
			if s := strings.Trim(strings.TrimPrefix(f[i], "--skill="), `'"`); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// collectStrings appends every string value of a decoded JSON value, depth
// first, map keys in no particular order.
func collectStrings(v any, out *[]string, depth int) {
	if depth > 32 {
		return
	}
	switch x := v.(type) {
	case string:
		if x != "" {
			*out = append(*out, x)
		}
	case []any:
		for _, y := range x {
			collectStrings(y, out, depth+1)
		}
	case map[string]any:
		for _, y := range x {
			collectStrings(y, out, depth+1)
		}
	}
}

// resultText returns a tool_result's text: the string itself or the joined
// text blocks.
func resultText(c json.RawMessage) string {
	c = bytes.TrimSpace(c)
	if len(c) == 0 {
		return ""
	}
	switch c[0] {
	case '"':
		return rawString(c)
	case '[':
		var blocks []block
		if json.Unmarshal(c, &blocks) != nil {
			return ""
		}
		var parts []string
		for _, bl := range blocks {
			if bl.Type == "text" && bl.Text != "" {
				parts = append(parts, bl.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func rawString(c json.RawMessage) string {
	c = bytes.TrimSpace(c)
	if len(c) == 0 || c[0] != '"' {
		return ""
	}
	var s string
	if json.Unmarshal(c, &s) != nil {
		return ""
	}
	return s
}

func parseTS(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func addUnique(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

// cutRunes cuts s to at most n bytes on a rune boundary.
func cutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

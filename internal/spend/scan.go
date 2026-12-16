package spend

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
	"github.com/Panda-Taps-LLC/watchdeck/internal/transcript"
)

// errRecount: a stored state does not continue the file it names (the
// file is shorter than its offset, or the bytes before the offset are not
// the ones that were read). The session is counted again from its start.
var errRecount = errors.New("spend: state does not continue the file")

// errCut is what cutReader returns when the deadline passes inside a line
// over the cap.
var errCut = errors.New("spend: deadline inside an over-long line")

// scanBuf is the size of the buffer a file is read through.
const scanBuf = 64 << 10

// cutReader reads a file for scanFile and looks at the deadline while the
// line reader drains a line over the cap. The line reader returns such a
// line only at its end, so the loop's own look at the clock (run.due) comes
// after it, however long it is (the review of 2026-12-14: one 48 GiB line
// held every call to the hook's watchdog). It never cuts a line within the
// cap, and it looks at the clock at most once per deadlineEvery bytes, as
// run.due does.
type cutReader struct {
	f    io.Reader
	r    *run
	lr   *transcript.LineReader
	n    int64 // bytes read from f
	next int64 // n at which the clock may be looked at next
	cut  bool  // the deadline passed inside an over-long line
}

func (c *cutReader) Read(p []byte) (int, error) {
	// More than the cap and the buffer past the last whole line: the line
	// reader is draining a line it will not return.
	if !c.r.o.Deadline.IsZero() && c.n-c.lr.Consumed > transcript.DefaultMaxLine+scanBuf && c.n >= c.next {
		c.next = c.n + deadlineEvery
		if time.Now().After(c.r.o.Deadline) {
			c.r.expired, c.cut = true, true
			return 0, errCut
		}
	}
	k, err := c.f.Read(p)
	c.n += int64(k)
	return k, err
}

// onCold is nil except in tests, which count the sessions read from their
// start.
var onCold func()

// slimRow is the part of a transcript row the counting reads. A line is
// decoded into it only when tally.Has passes it.
type slimRow struct {
	Type      string         `json:"type"`
	Timestamp string         `json:"timestamp"`
	Message   *tally.Message `json:"message"`
}

// callTime is the timestamp of a model-calls record row.
type callTime struct {
	Timestamp string `json:"timestamp"`
}

// acc is what reading a session adds up.
type acc struct {
	rows         tally.Tally
	skippedLines int
	skippedUsage int
	pushes       []push // today's messages that changed in this read
}

// foldSession brings one session's state up to its listed files, gives
// today's messages that changed to the day's ledger, saves the state when
// it changed and returns it. floor holds the causes that concern this
// session's own reading. An error means the main file could not be read:
// nothing was counted or written.
func (r *run) foldSession(sf *transcript.SessionFiles) (st *state, floor Cause, err error) {
	prev := r.loadState(sf.Main.Resolved)
	d := r.day
	if prev != nil && behind(prev, sf) {
		prev = nil
	}
	if prev != nil && d != nil && d.f != nil && prev.Day != d.ref() && !prev.ReadAt.Before(d.start) {
		// Rows of today were read and this ledger does not have them: only
		// reading them again can give them. A state last read before the
		// day began holds no row of today, and is continued.
		prev = nil
	}
	var a *acc
	var dirty, unread bool
	if prev != nil {
		st, a, dirty, unread, err = r.read(sf, prev)
		if errors.Is(err, errRecount) {
			prev = nil
		}
	}
	if prev == nil {
		if onCold != nil {
			onCold()
		}
		st, a, dirty, unread, err = r.read(sf, nil)
	}
	if err != nil {
		return nil, 0, err
	}
	st.Rows, st.SkippedLines, st.SkippedUsage = a.rows, a.skippedLines, a.skippedUsage
	if st.SkippedLines > 0 {
		floor |= SkippedLine
	}
	if st.SkippedUsage > 0 {
		floor |= SkippedUsage
	}
	if unread {
		floor |= Unreadable
	}
	claim := dayRef{}
	if d != nil {
		lines := d.give(a.pushes)
		switch {
		case d.f == nil:
			// no ledger to give to: the day figure holds this reading only
		case len(lines) == 0 || d.append(lines) == nil:
			claim = d.ref()
		default:
			floor |= DayIncomplete
		}
	} else if !dirty {
		claim = st.Day // nothing was read: what a ledger has is still all of it
	}
	if st.Day != claim {
		st.Day, dirty = claim, true
	}
	if dirty {
		st.ReadAt = r.now
		r.saveState(st)
	}
	return st, floor, nil
}

// read counts a session's files from prev's offsets (nil: from the start)
// into a new state. dirty reports that the new state differs from prev;
// unread that a subagent file or the record could not be read, so it
// contributes nothing new. Files are read in the order the session index
// reads them: the main file, the subagent files by name, the record.
func (r *run) read(sf *transcript.SessionFiles, prev *state) (st *state, a *acc, dirty, unread bool, err error) {
	st = &state{V: stateVersion, Path: sf.Main.Resolved}
	a = &acc{}
	old := map[string]*fileState{}
	if prev != nil {
		st.Day, st.ReadAt = prev.Day, prev.ReadAt
		a.rows = append(tally.Tally(nil), prev.Rows...)
		a.skippedLines, a.skippedUsage = prev.SkippedLines, prev.SkippedUsage
		for i := range prev.Files {
			old[prev.Files[i].Kind+"/"+prev.Files[i].Name] = &prev.Files[i]
		}
	} else {
		dirty = true
	}
	one := func(ref *transcript.FileRef, kind, name string) error {
		was := old[kind+"/"+name]
		if was != nil && was.same(ref) {
			st.Files = append(st.Files, *was)
			return nil
		}
		if r.due() {
			// out of time: what was counted before stays, and the file is
			// read on a later call
			if was != nil {
				st.Files = append(st.Files, *was)
			}
			return nil
		}
		fs := fileState{Name: name, Kind: kind}
		if was != nil {
			fs = *was
			fs.Pairing = was.Pairing.Clone()
			fs.ToolUses = slices.Clone(was.ToolUses)
		}
		// a file that cannot be read contributes nothing: work on copies
		rows := append(tally.Tally(nil), a.rows...)
		lines, usage, pushes, found := a.skippedLines, a.skippedUsage, len(a.pushes), r.found
		if err := r.scanFile(ref, &fs, a); err != nil {
			a.rows, a.skippedLines, a.skippedUsage, a.pushes, r.found = rows, lines, usage, a.pushes[:pushes], found
			if errors.Is(err, errRecount) || kind == kindMain {
				return err
			}
			unread = true
			if was != nil {
				st.Files = append(st.Files, *was)
			}
			return nil
		}
		fs.Size, fs.Mtime = ref.Size, ref.ModTime
		st.Files = append(st.Files, fs)
		dirty = true
		return nil
	}
	if err = one(&sf.Main, kindMain, filepath.Base(sf.Main.Resolved)); err != nil {
		return nil, nil, false, false, err
	}
	for i := range sf.SubagentFiles {
		if err = one(&sf.SubagentFiles[i], kindAgent, sf.SubagentFiles[i].Name); err != nil {
			return nil, nil, false, false, err
		}
	}
	if sf.Calls != nil {
		if err = one(sf.Calls, kindCalls, sf.Calls.Name); err != nil {
			return nil, nil, false, false, err
		}
	}
	if len(st.Files) == 0 || st.Files[0].Kind != kindMain {
		// the deadline passed before the main file of a session with no
		// state could be read: there is nothing to record yet
		st.Files = append([]fileState{{Name: filepath.Base(sf.Main.Resolved), Kind: kindMain, More: true}}, st.Files...)
	}
	return st, a, dirty, unread, nil
}

// scanFile reads one file from fs.Offset to its end, or to the deadline,
// counting into a and updating fs. The file must be at least as long as
// the offset and hold, before it, the bytes that were read (errRecount).
func (r *run) scanFile(ref *transcript.FileRef, fs *fileState, a *acc) error {
	f, fi, err := openRegular(ref.Resolved)
	if err != nil {
		return err
	}
	defer f.Close()
	if fs.Offset > fi.Size() {
		return errRecount
	}
	if fs.Offset > 0 {
		if tail, err := tailOf(f, fs.Offset); err != nil || tail != fs.Tail {
			return errRecount
		}
		if _, err := f.Seek(fs.Offset, io.SeekStart); err != nil {
			return err
		}
	}
	cr := &cutReader{f: f, r: r}
	lr := transcript.NewLineReader(bufio.NewReaderSize(cr, scanBuf), transcript.DefaultMaxLine)
	cr.lr = lr
	var (
		dirty bool // fs.Last changed in this read
		done  int64
		skip  int64 // bytes of an over-long line drained when the deadline cut it
	)
	fs.More = false
	count := func(cur tally.MsgUsage, res tally.Result, ts time.Time) {
		switch res {
		case tally.Count:
			before, beforeTS := fs.Last, fs.FirstTS
			delta, newMsg, ok := a.rows.Add(&fs.Last, cur)
			if !ok {
				a.skippedUsage++
			}
			if newMsg {
				if dirty {
					r.emit(a, before, beforeTS)
				}
				if fs.FirstTS = ts; ts.IsZero() {
					fs.FirstTS = fs.PrevTS
				}
				dirty = true
			} else if delta.Input != 0 || delta.Output != 0 || delta.CacheRead != 0 || delta.CacheWrite5m != 0 || delta.CacheWrite1h != 0 {
				dirty = true
			}
		case tally.Skip:
			a.skippedUsage++
		case tally.BadLine:
			a.skippedLines++
		}
		if !ts.IsZero() {
			fs.PrevTS = ts
		}
	}
	for {
		line, tooLong, partial, ok := lr.Next()
		if cr.cut {
			// The deadline passed inside a line over the cap: it is a
			// skipped line, and the next call goes on draining it from the
			// byte reached (every byte read was handed to the line reader).
			fs.More = true
			a.skippedLines++
			skip = cr.n - lr.Consumed
			break
		}
		if !ok || partial {
			break // a last line without its newline is read again next time
		}
		switch {
		case tooLong:
			a.skippedLines++
		case fs.Kind == kindCalls:
			// every line goes to the pairing: a row without tokens may link
			// a later one to its model
			if len(bytes.TrimSpace(line)) == 0 {
				break
			}
			cur, res := fs.Pairing.Line(line)
			var ts time.Time
			if res == tally.Count {
				var ct callTime
				if json.Unmarshal(line, &ct) == nil {
					ts = parseTS(ct.Timestamp)
				}
			}
			count(cur, res, ts)
		case tally.Has(line):
			var row slimRow
			if json.Unmarshal(line, &row) != nil {
				a.skippedLines++
				break
			}
			cur, res := tally.Row(row.Type, row.Message)
			count(cur, res, parseTS(row.Timestamp))
			if r.call != "" && row.Type == "assistant" && bytes.Contains(line, toolUseKey) {
				r.noteToolUses(fs, line)
			}
		}
		r.bytes += lr.Consumed - done
		done = lr.Consumed
		if r.due() {
			fs.More = true
			break
		}
	}
	if dirty {
		r.emit(a, fs.Last, fs.FirstTS)
	}
	fs.Offset += lr.Consumed + skip
	fs.Tail = ""
	if fs.Offset > 0 {
		if fs.Tail, err = tailOf(f, fs.Offset); err != nil {
			return err
		}
	}
	return nil
}

// toolUseKey is a tool_use block's type as Claude Code writes it: an
// assistant row without these bytes issued no tool use, and is not decoded
// again to find one.
var toolUseKey = []byte(`"tool_use"`)

// toolUses is the part of an assistant row that names the tool uses it
// issued: the message's id and its content blocks' types and ids. A field
// of another shape is left empty (json.Unmarshal goes on past a type it
// cannot fill), so such a row names no tool use or fewer.
type toolUses struct {
	Message struct {
		ID      string `json:"id"`
		Content []struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		} `json:"content"`
	} `json:"message"`
}

// noteToolUses reads the tool uses an assistant row of the session's own
// files issued (a fold that looks for a call, run.call): it sets run.found
// when one is the call, and keeps them in the file's state as the newest
// message's (fileState.ToolUses), so a later call of the same message
// finds its row read. A row of another message starts the list again. Ids
// past the bounds are not kept; the call is still found in this read.
func (r *run) noteToolUses(fs *fileState, line []byte) {
	var row toolUses
	_ = json.Unmarshal(line, &row) // the line is JSON; a field of another shape stays empty
	msg := row.Message.ID
	if len(msg) > maxToolUseID {
		msg = ""
	}
	started := false
	for _, b := range row.Message.Content {
		if b.Type != "tool_use" || b.ID == "" {
			continue
		}
		if b.ID == r.call {
			r.found = true
		}
		if len(b.ID) > maxToolUseID {
			continue
		}
		if !started {
			started = true
			// without a message id a row cannot be told to be of the same
			// message as the one before: it starts the list
			if msg == "" || msg != fs.ToolMsg {
				fs.ToolMsg, fs.ToolUses = msg, nil
			}
		}
		if len(fs.ToolUses) < maxToolUses && !slices.Contains(fs.ToolUses, b.ID) {
			fs.ToolUses = append(fs.ToolUses, b.ID)
		}
	}
}

// emit notes a message's cost so far for the day's ledger, when a day
// figure is wanted and the message belongs to today: its first row's time
// is not before the day's start. A message with no time at all counts as
// today's.
func (r *run) emit(a *acc, m tally.MsgUsage, first time.Time) {
	d := r.day
	if d == nil || (!first.IsZero() && first.Before(d.start)) {
		return
	}
	usd, ok := tally.USD(tally.ModelUsage{Model: m.Model, Variant: m.Variant, Input: m.Input, Output: m.Output, CacheRead: m.CacheRead, CacheWrite5m: m.CacheWrite5m, CacheWrite1h: m.CacheWrite1h})
	a.pushes = append(a.pushes, push{h: idHash(m.ID, m.Model), micro: tally.Micros(usd), unpriced: !ok})
}

// tailOf fingerprints the bytes before off, at most tailLen of them.
func tailOf(f *os.File, off int64) (string, error) {
	n := int64(tailLen)
	if off < n {
		n = off
	}
	var buf [tailLen]byte
	if _, err := f.ReadAt(buf[:n], off-n); err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf[:n])
	return hex.EncodeToString(sum[:8]), nil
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

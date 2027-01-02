package spend

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

const (
	ledgerPrefix  = "day-"
	ledgerSuffix  = ".log"
	ledgerVersion = "v1"
	sweptWord     = "swept"
	// incompleteWord ends the sweep line of a sweep that could not read
	// every session.
	incompleteWord = "incomplete"
	// maxLedger caps how much of a ledger is read (about half a million
	// lines). What lies beyond is not counted and the day figure is a
	// floor.
	maxLedger = 16 << 20
	// minLine is the shortest line that records a message: 16 hex digits,
	// a space, a digit and the newline.
	minLine = 19
)

// day is one local day and its ledger, as one call sees it.
type day struct {
	date  string    // 2006-01-02, for people and records
	key   string    // date and the zone offset of its midnight: names the ledger
	start time.Time // local midnight
	nonce string    // of the ledger file; "" when there is none
	// f is the ledger, open for appending; nil when the ledger cannot be
	// used or was opened only to be read.
	f *os.File
	// seen is the largest amount per message, total their sum.
	seen     map[uint64]Micro
	total    Micro
	unpriced bool // a message of a model without a list price
	swept    bool // a sweep is recorded, whole or incomplete, however it ended
	// incomplete: the last sweep recorded could not read every session, so
	// the day figure is a floor until a sweep reads them all
	incomplete bool
	over       bool // the file is larger than maxLedger
}

// dayOf is the local day now falls in. loc nil means time.Local.
func dayOf(now time.Time, loc *time.Location) *day {
	if loc == nil {
		loc = time.Local
	}
	y, m, d := now.In(loc).Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, loc)
	return &day{
		date:  start.Format("2006-01-02"),
		key:   start.Format("2006-01-02-0700"),
		start: start,
		seen:  map[uint64]Micro{},
	}
}

func (d *day) ref() dayRef { return dayRef{Date: d.key, Nonce: d.nonce} }

// floor is what the ledger's own state makes of the day figure.
func (d *day) floor() Cause {
	var c Cause
	if d.over || d.incomplete {
		c |= DayIncomplete
	}
	if d.unpriced {
		c |= Unpriced
	}
	return c
}

func (d *day) close() {
	if d != nil && d.f != nil {
		d.f.Close()
		d.f = nil
	}
}

func ledgerName(key string) string { return ledgerPrefix + key + ledgerSuffix }

var errLedger = errors.New("spend: ledger header")

// openDay reads today's ledger. With write it is opened for appending and
// made when missing, and one whose first line is not a header of this day
// is removed and made again (with a new nonce, so every session gives its
// messages again). Without write nothing is created or changed. A ledger
// that cannot be used leaves the day empty with f nil.
func (r *run) openDay(write bool) *day {
	d := dayOf(r.now, r.o.Loc)
	if write && !r.dirOK {
		return d
	}
	path := filepath.Join(r.dir, ledgerName(d.key))
	flag := os.O_RDONLY
	if write {
		flag = os.O_RDWR | os.O_APPEND
	}
	for try := 0; try < 4; try++ {
		f, err := osfile.OpenNoFollow(path, flag|osfile.NonBlock, 0)
		if errors.Is(err, fs.ErrNotExist) && write {
			if err := createLedger(path, d.key); err != nil && !errors.Is(err, fs.ErrExist) {
				return d
			}
			continue
		}
		if err != nil {
			return d
		}
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			f.Close()
			return d
		}
		// what the file held when it was opened, in one read; lines
		// appended since are the next call's
		b := make([]byte, min(fi.Size(), maxLedger+1))
		n, err := io.ReadFull(f, b)
		if err == io.ErrUnexpectedEOF || err == io.EOF {
			err = nil // it shrank: someone is replacing it
		}
		if err == nil {
			err = d.parse(b[:n])
		}
		if err == nil {
			if write {
				d.f = f
			} else {
				f.Close()
			}
			return d
		}
		f.Close()
		if !write || !errors.Is(err, errLedger) {
			return d
		}
		os.Remove(path) // not a ledger of this day: make a new one
	}
	return d
}

// createLedger makes a ledger that holds its header line. The file is
// written under a temp name and hard-linked into place, so another process
// sees it whole or not at all; fs.ErrExist means another process made it
// first.
func createLedger(path, key string) error {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), tmpPrefix+"*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(ledgerVersion + " " + key + " " + hex.EncodeToString(raw[:]) + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Link(name, path)
}

// parse reads a ledger's bytes into d. errLedger means the first line is
// not this day's header. Any other line that does not parse is skipped, and
// so is a last line without its newline (a write in progress, or a torn
// one). The last sweep line that parses is the ledger's sweep state.
func (d *day) parse(b []byte) error {
	if len(b) > maxLedger {
		b, d.over = b[:maxLedger], true
	}
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		return errLedger
	}
	head := bytes.Split(b[:i], []byte{' '})
	if len(head) != 3 || string(head[0]) != ledgerVersion || string(head[1]) != d.key || !isNonce(head[2]) {
		return errLedger
	}
	d.nonce = string(head[2])
	b = b[i+1:]
	// room for a message on every line: the map does not grow while it is
	// filled
	d.seen = make(map[uint64]Micro, len(b)/minLine)
	for {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return nil
		}
		line := b[:i]
		b = b[i+1:]
		// before the length test: "swept <ten digits> incomplete" has a
		// space where a message line has one
		if rest, ok := bytes.CutPrefix(line, []byte(sweptWord+" ")); ok {
			rest, partial := bytes.CutSuffix(rest, []byte(" "+incompleteWord))
			if _, ok := digits(rest); ok {
				d.swept, d.incomplete = true, partial
			}
			continue
		}
		if len(line) < 18 || line[16] != ' ' {
			continue
		}
		h, ok := unhex16(line[:16])
		if !ok {
			continue
		}
		rest, unpriced := bytes.CutSuffix(line[17:], []byte(" u"))
		n, ok := digits(rest)
		if !ok {
			continue
		}
		if unpriced {
			d.unpriced = true
		}
		d.set(h, n)
	}
}

// set records an amount for a message if it is the largest so far.
func (d *day) set(h uint64, n Micro) (grew bool) {
	cur, had := d.seen[h]
	if had && n <= cur {
		return false
	}
	d.seen[h] = n
	if d.total > tally.MaxMicro-(n-cur) {
		d.total = tally.MaxMicro
	} else {
		d.total += n - cur
	}
	return true
}

func isNonce(b []byte) bool {
	if len(b) != 16 {
		return false
	}
	_, ok := unhex16(b)
	return ok
}

// unhex16 reads 16 lower-case hex digits.
func unhex16(b []byte) (uint64, bool) {
	var v uint64
	for _, c := range b {
		switch {
		case c >= '0' && c <= '9':
			v = v<<4 | uint64(c-'0')
		case c >= 'a' && c <= 'f':
			v = v<<4 | uint64(c-'a'+10)
		default:
			return 0, false
		}
	}
	return v, true
}

// digits reads a decimal amount of 1 to 19 digits within [0, MaxMicro].
func digits(b []byte) (int64, bool) {
	if len(b) == 0 || len(b) > 19 {
		return 0, false
	}
	var v int64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		n := int64(c - '0')
		if v > (tally.MaxMicro-n)/10 {
			return 0, false
		}
		v = v*10 + n
	}
	return v, true
}

// idHash is a message's key in a ledger: the first eight bytes of
// sha256(id, NUL, model).
func idHash(id, model string) uint64 {
	h := sha256.New()
	h.Write([]byte(id))
	h.Write([]byte{0})
	h.Write([]byte(model))
	var sum [sha256.Size]byte
	return binary.BigEndian.Uint64(h.Sum(sum[:0]))
}

// push is one message's cost so far, to be given to a ledger.
type push struct {
	h        uint64
	micro    Micro
	unpriced bool
}

// give takes a session's pushes into the day and returns the lines to
// append for those that raise a message's amount (nil when none does).
func (d *day) give(ps []push) []byte {
	var out []byte
	for _, p := range ps {
		if p.unpriced {
			d.unpriced = true
		}
		if !d.set(p.h, p.micro) {
			continue
		}
		if out == nil {
			// A leading newline ends a line another process left torn, so
			// that line can only cost itself.
			out = append(out, '\n')
		}
		var hx [8]byte
		binary.BigEndian.PutUint64(hx[:], p.h)
		out = hex.AppendEncode(out, hx[:])
		out = append(out, ' ')
		out = strconv.AppendInt(out, p.micro, 10)
		if p.unpriced {
			out = append(out, ' ', 'u')
		}
		out = append(out, '\n')
	}
	return out
}

// append writes lines to the ledger in one write, so the lines of two
// processes do not mix.
func (d *day) append(lines []byte) error {
	if d.f == nil {
		return errLedger
	}
	n, err := d.f.Write(lines)
	if err == nil && n != len(lines) {
		err = io.ErrShortWrite
	}
	return err
}

// markSwept records a sweep however it ended: "swept <t>" when it read
// every session, "swept <t> incomplete" when it did not (a deadline cut, a
// listing or a project dir that could not be read, a session it could not
// read whole, lines the ledger did not take). A line is written only when
// it changes the ledger's sweep state as this call knows it, so the ledger
// gains a line per change, not per sweep.
func (d *day) markSwept(now time.Time, whole bool) {
	if d.swept && d.incomplete == !whole {
		return
	}
	line := "\n" + sweptWord + " " + strconv.FormatInt(now.Unix(), 10)
	if !whole {
		line += " " + incompleteWord
	}
	if d.append([]byte(line+"\n")) == nil {
		d.swept, d.incomplete = true, !whole
	}
}

// Package notify sends a desktop notification when the inbox gains an item
// (DESIGN section 19). The dashboard process uses it; the hook never does.
// A notification says what kind of thing happened and in which project. It
// never carries a command, a path, a reason, a secret or the dashboard
// token: the caller builds Title and Body from fixed phrases and a project
// name passed through Clean.
package notify

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/safeio"
)

// Notifier shows one notification. System returns the platform's.
type Notifier interface {
	Notify(ctx context.Context, title, body string) error
}

// Limits on what a Notifier is handed, in bytes.
const (
	MaxTitle = 64
	MaxBody  = 160
)

// sendTimeout bounds one call of the platform's notifier.
const sendTimeout = 5 * time.Second

// maxSeen bounds the remembered ids of items that are no longer open; the
// oldest are dropped first. maxStateBytes bounds the state file read.
const (
	maxSeen       = 4000
	maxStateBytes = 4 << 20
)

// escapeMarkup escapes the three characters a notification daemon that
// renders body markup reads as markup or as an entity.
func escapeMarkup(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Clean makes s safe to show: control and format characters (Unicode Cc and
// Cf: newlines, escapes, bidirectional overrides; combining marks stay)
// become spaces, runs of spaces collapse,
// and the result is cut to max bytes on a rune boundary.
func Clean(s string, max int) string {
	var b strings.Builder
	space := true
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) {
			r = ' '
		}
		if r == ' ' {
			if space {
				continue
			}
			space = true
		} else {
			space = false
		}
		b.WriteRune(r)
	}
	out := strings.TrimRight(b.String(), " ")
	if len(out) > max {
		n := max
		for n > 0 && !utf8.RuneStart(out[n]) {
			n--
		}
		out = strings.TrimRight(out[:n], " ")
	}
	return out
}

// Item is one inbox item as a notification would show it.
type Item struct {
	ID    string
	Title string
	Body  string
}

// Watcher remembers which inbox items it has seen (in the file at Path,
// mode 0600) and notifies for new ones: at most one notification per
// MinGap, several new items as one line. The first look of each Watcher (so
// of each dashboard process) only records what is there. Items that arrive
// while Enabled answers false are recorded and never announced.
type Watcher struct {
	N       Notifier         // nil: record only
	Enabled func() bool      // nil: on
	Path    string           // the state file
	Now     func() time.Time // nil: time.Now
	MinGap  time.Duration    // 0: one minute

	mu      sync.Mutex
	loaded  bool
	seen    []string
	set     map[string]bool
	last    time.Time
	pending []Item
}

type state struct {
	Seen []string `json:"seen"`
}

// Pending reports new items waiting for MinGap to pass.
func (w *Watcher) Pending() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.pending) > 0
}

// Offer hands the watcher the open inbox items. It blocks for at most the
// notifier's timeout. The first Offer of a Watcher is record-only: a
// dashboard that starts never announces what arrived while none ran.
func (w *Watcher) Offer(ctx context.Context, items []Item) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now
	if w.Now != nil {
		now = w.Now
	}
	gap := w.MinGap
	if gap <= 0 {
		gap = time.Minute
	}
	first := !w.loaded
	if first {
		w.loaded = true
		w.set = map[string]bool{}
		var st state
		// a regular file of bounded size, never a FIFO or a link
		if b, err := safeio.ReadRegular(w.Path, maxStateBytes, true); err == nil && json.Unmarshal(b, &st) == nil {
			for _, id := range st.Seen {
				if !w.set[id] {
					w.set[id] = true
					w.seen = append(w.seen, id)
				}
			}
		}
	}
	open := make(map[string]bool, len(items))
	var fresh []Item
	for _, it := range items {
		if it.ID == "" || open[it.ID] {
			continue
		}
		open[it.ID] = true
		if !w.set[it.ID] {
			fresh = append(fresh, it)
		}
	}
	changed := w.keep(items, open)
	if changed || first {
		w.save()
	}
	if first {
		return
	}
	if w.N == nil || (w.Enabled != nil && !w.Enabled()) {
		w.pending = nil
		return
	}
	w.pending = append(w.pending, fresh...) // fresh ids were not seen before, so each waits once
	still := w.pending[:0]
	for _, it := range w.pending { // what was resolved while it waited is no longer news
		if open[it.ID] {
			still = append(still, it)
		}
	}
	w.pending = still
	if len(w.pending) == 0 || (!w.last.IsZero() && now().Sub(w.last) < gap) {
		return
	}
	title, body := w.pending[0].Title, w.pending[0].Body
	if n := len(w.pending); n > 1 {
		title, body = paths.BinaryName, strconv.Itoa(n)+" new items need you"
	}
	w.pending = nil
	w.last = now()
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	_ = w.N.Notify(sctx, Clean(title, MaxTitle), Clean(body, MaxBody)) // a failed notification is not retried
}

// keep rebuilds the remembered ids: every open item, however many, so an
// open item is never news twice, after the newest maxSeen ids of items no
// longer open (an item that comes back, by an undo, is not news either). It
// reports whether the remembered ids changed.
func (w *Watcher) keep(items []Item, open map[string]bool) bool {
	next := make([]string, 0, len(w.seen)+len(items))
	for _, id := range w.seen {
		if !open[id] {
			next = append(next, id)
		}
	}
	if over := len(next) - maxSeen; over > 0 {
		next = next[over:]
	}
	added := map[string]bool{}
	for _, it := range items {
		if it.ID != "" && !added[it.ID] {
			added[it.ID] = true
			next = append(next, it.ID)
		}
	}
	changed := len(next) != len(w.seen)
	set := make(map[string]bool, len(next))
	for i, id := range next {
		set[id] = true
		if !changed && w.seen[i] != id {
			changed = true
		}
	}
	w.seen, w.set = next, set
	return changed
}

// save writes the state file through a temp file and a rename; a failure is
// ignored (the next process then seeds again, silently).
func (w *Watcher) save() {
	b, err := json.Marshal(state{Seen: w.seen})
	if err != nil {
		return
	}
	dir := filepath.Dir(w.Path)
	if osfile.MkdirPrivate(dir) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".notified-*.tmp")
	if err != nil {
		return
	}
	name := tmp.Name()
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Chmod(name, 0o600) != nil || osfile.Rename(name, w.Path) != nil {
		os.Remove(name)
	}
}

package ui

import (
	"context"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/notify"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
)

// notifyEveryDefault is how often the dashboard looks for new inbox items.
const notifyEveryDefault = 5 * time.Second

// notifyJoinTimeout is how long Serve waits at shutdown for the loop's
// pass in flight; a pass stuck reading the inbox is left behind.
const notifyJoinTimeout = time.Second

// notifySupported reports a dashboard that can show a desktop notification.
func (s *Server) notifySupported() bool { return s.opts.Notify != nil && s.opts.Notify.N != nil }

// notifyLoop offers the open inbox items to Options.Notify whenever the
// activity log or the leak findings changed, and while a notification waits
// for its minute to pass. It ends when ctx is done or the server closes.
func (s *Server) notifyLoop(ctx context.Context) {
	every := s.opts.NotifyEvery
	if every <= 0 {
		every = notifyEveryDefault
	}
	t := time.NewTicker(every)
	defer t.Stop()
	last := ""
	first := true
	over := func() bool {
		select {
		case <-ctx.Done():
			return true
		case <-s.closing:
			return true
		default:
			return false
		}
	}
	for {
		if over() { // the ticker and the end can be ready together
			return
		}
		if sig := s.notifySig(); first || sig != last || s.opts.Notify.Pending() {
			if over() { // reading the inbox can take as long as an index build
				return
			}
			first, last = false, sig
			s.NotifyOnce(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.closing:
			return
		case <-t.C:
		}
	}
}

// notifySig changes when the inbox may have: the activity log's size and
// time, and the number of leak findings.
func (s *Server) notifySig() string {
	var b strings.Builder
	if p := s.opts.Paths.Activity; p != "" {
		if fi, err := os.Stat(p); err == nil {
			b.WriteString(strconv.FormatInt(fi.Size(), 10) + "." + strconv.FormatInt(fi.ModTime().UnixNano(), 10))
		}
	}
	if s.opts.Leaks != nil {
		b.WriteString("|" + strconv.Itoa(len(s.opts.Leaks(time.Time{}))))
	}
	return b.String()
}

// NotifyOnce lists the inbox (user scope, as GET /api/needs without a
// project) and offers it to Options.Notify. An inbox that cannot be listed
// offers nothing.
func (s *Server) NotifyOnce(ctx context.Context) {
	if s.opts.Notify == nil {
		return
	}
	items, err := s.inboxItems(rulebook.Input{Paths: s.opts.Paths})
	if err != nil {
		return
	}
	select {
	case <-s.closing: // listing can outlast the shutdown; a stopped dashboard says nothing
		return
	default:
	}
	out := make([]notify.Item, 0, len(items))
	for _, it := range items {
		out = append(out, notify.Item{ID: it.ID, Title: notifyTitle, Body: notifyBody(it)})
	}
	s.opts.Notify.Offer(ctx, out)
}

const notifyTitle = paths.BinaryName

// notifyBody is one fixed sentence for the item's kind and the project's
// last path element. It never includes the call, its target, the reason or
// anything else read from a transcript or the activity log.
func notifyBody(it rulebook.Item) string {
	what := "Something needs you"
	switch it.Kind {
	case rulebook.ItemDenial:
		what = "Claude Code's auto check stopped a call"
	case rulebook.ItemAsk:
		what = "A watchdeck rule caught a call"
	case rulebook.ItemSandboxRefusal:
		what = "The sandbox refused a script"
	case rulebook.ItemSkillRequest:
		what = "A skill asked for more than it has"
	case rulebook.ItemRejection:
		what = "A call was refused"
	case rulebook.KindLeak:
		what = "A secret-shaped string appeared in a session"
	}
	if name := notify.Clean(path.Base(strings.TrimRight(strings.ReplaceAll(it.Project, "\\", "/"), "/")), 40); name != "" && name != "." && name != "/" && name != "~" {
		return what + " in " + name + "."
	}
	return what + "."
}

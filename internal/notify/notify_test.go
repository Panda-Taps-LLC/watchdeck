package notify

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/ostest"
)

type fake struct{ got [][2]string }

func (f *fake) Notify(_ context.Context, title, body string) error {
	f.got = append(f.got, [2]string{title, body})
	return nil
}

func newWatcher(t *testing.T) (*Watcher, *fake, *time.Time, *bool) {
	t.Helper()
	f := &fake{}
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	on := true
	w := &Watcher{N: f, Enabled: func() bool { return on }, Path: filepath.Join(t.TempDir(), "state", "notified.json"), Now: func() time.Time { return now }, MinGap: time.Minute}
	return w, f, &now, &on
}

func items(ids ...string) []Item {
	var out []Item
	for _, id := range ids {
		out = append(out, Item{ID: id, Title: "watchdeck", Body: "item " + id})
	}
	return out
}

// The first look at an inbox is silent: what is already there is not news.
func TestFirstOfferSeedsSilently(t *testing.T) {
	w, f, _, _ := newWatcher(t)
	w.Offer(context.Background(), items("a", "b"))
	if len(f.got) != 0 {
		t.Fatalf("notified on the first offer: %v", f.got)
	}
	fi, err := os.Stat(w.Path)
	if err != nil || !ostest.ModeIs(fi, 0o600) {
		t.Fatalf("state file: %v %v", err, fi)
	}
	// a second process (a restart) announces neither them nor what arrived
	// while no dashboard was running; what comes after its first look is news
	w2 := &Watcher{N: f, Enabled: w.Enabled, Path: w.Path, Now: w.Now, MinGap: time.Minute}
	w2.Offer(context.Background(), items("a", "b", "c", "d"))
	if len(f.got) != 0 {
		t.Fatalf("notified after a restart: %v", f.got)
	}
	w2.Offer(context.Background(), items("a", "b", "c", "d", "e"))
	if len(f.got) != 1 || f.got[0][1] != "item e" {
		t.Fatalf("after the restart's first look: %v", f.got)
	}
}

func TestNewItemNotifiesOnceAndCoalesces(t *testing.T) {
	w, f, now, _ := newWatcher(t)
	ctx := context.Background()
	w.Offer(ctx, items("a"))
	w.Offer(ctx, items("a", "b"))
	if len(f.got) != 1 || f.got[0] != [2]string{"watchdeck", "item b"} {
		t.Fatalf("one new item: %v", f.got)
	}
	w.Offer(ctx, items("a", "b"))
	if len(f.got) != 1 {
		t.Fatalf("the same item again: %v", f.got)
	}
	// two more inside the minute wait, then go out as one
	*now = now.Add(10 * time.Second)
	w.Offer(ctx, items("a", "b", "c"))
	w.Offer(ctx, items("a", "b", "c", "d"))
	if len(f.got) != 1 {
		t.Fatalf("notified inside the gap: %v", f.got)
	}
	if !w.Pending() {
		t.Fatal("nothing pending")
	}
	*now = now.Add(time.Minute)
	w.Offer(ctx, items("a", "b", "c", "d"))
	if len(f.got) != 2 || f.got[1][0] != "watchdeck" || !strings.Contains(f.got[1][1], "2 new") {
		t.Fatalf("coalesced: %v", f.got)
	}
	if w.Pending() {
		t.Fatal("still pending after the send")
	}
}

// Off means off: nothing is sent, and what arrived meanwhile is not
// announced when notifications are turned on later.
func TestDisabledSendsNothingAndForgets(t *testing.T) {
	w, f, now, on := newWatcher(t)
	ctx := context.Background()
	w.Offer(ctx, items("a"))
	*on = false
	w.Offer(ctx, items("a", "b"))
	*on = true
	*now = now.Add(time.Hour)
	w.Offer(ctx, items("a", "b"))
	if len(f.got) != 0 {
		t.Fatalf("sent: %v", f.got)
	}
	w.Offer(ctx, items("a", "b", "c"))
	if len(f.got) != 1 || f.got[0][1] != "item c" {
		t.Fatalf("after turning on: %v", f.got)
	}
}

// A state file that cannot be read is treated as a first look, never as
// "everything is new".
func TestCorruptStateSeeds(t *testing.T) {
	w, f, _, _ := newWatcher(t)
	if err := os.MkdirAll(filepath.Dir(w.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.Path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.Offer(context.Background(), items("a", "b", "c"))
	if len(f.got) != 0 {
		t.Fatalf("sent: %v", f.got)
	}
}

// Open items are never forgotten, however many there are, so none is
// announced twice; ids of items no longer open are kept up to maxSeen.
func TestOpenItemsAreNeverReannounced(t *testing.T) {
	w, f, now, _ := newWatcher(t)
	ctx := context.Background()
	var ids []string
	for i := 0; i < maxSeen+10; i++ {
		ids = append(ids, "id-"+time.Duration(i).String())
	}
	w.Offer(ctx, items(ids[:5]...)) // first look
	w.Offer(ctx, items(ids...))     // 4,005 new at once
	if len(f.got) != 1 {
		t.Fatalf("sent %d", len(f.got))
	}
	for i := 0; i < 5; i++ {
		*now = now.Add(2 * time.Minute)
		w.Offer(ctx, items(ids...))
	}
	if len(f.got) != 1 || w.Pending() {
		t.Fatalf("the same open items were announced again: %d sends, pending %v", len(f.got), w.Pending())
	}
	// resolved items leave; their ids are remembered up to the cap
	w.Offer(ctx, items(ids[:3]...))
	if n := len(w.seen); n > maxSeen+3 {
		t.Fatalf("seen holds %d ids", n)
	}
	*now = now.Add(2 * time.Minute)
	w.Offer(ctx, items(append(append([]string{}, ids[:3]...), ids[len(ids)-1])...)) // a recent one comes back (an undo): remembered, not news
	if len(f.got) != 1 {
		t.Fatalf("a remembered item was announced: %v", f.got[len(f.got)-1])
	}
}

// What waits for the minute is counted once per item.
func TestPendingIsDeduped(t *testing.T) {
	w, f, now, _ := newWatcher(t)
	ctx := context.Background()
	w.Offer(ctx, nil)
	w.Offer(ctx, items("a"))
	*now = now.Add(time.Second)
	for i := 0; i < 4; i++ {
		w.Offer(ctx, items("a", "b", "c"))
	}
	*now = now.Add(2 * time.Minute)
	w.Offer(ctx, items("a", "b", "c"))
	if len(f.got) != 2 || !strings.HasPrefix(f.got[1][1], "2 new") {
		t.Fatalf("sent: %v", f.got)
	}
}

// A state file that is a FIFO, a symlink out of the state dir or oversized
// is not read: the watcher seeds instead of blocking or following it.
func TestStateFileIsReadSafely(t *testing.T) {
	w, f, _, _ := newWatcher(t)
	if err := os.MkdirAll(filepath.Dir(w.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(outside, []byte(`{"seen":["a"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, w.Path); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { w.Offer(context.Background(), items("a", "b")); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Offer blocked on the state file")
	}
	if len(f.got) != 0 {
		t.Fatalf("sent: %v", f.got)
	}
	if b, _ := os.ReadFile(outside); string(b) != `{"seen":["a"]}` {
		t.Fatalf("the symlink's target was written: %s", b)
	}
}

// An item resolved while it waited for the minute is not announced, and is
// not counted in a coalesced notification.
func TestResolvedWhileWaitingIsNotAnnounced(t *testing.T) {
	w, f, now, _ := newWatcher(t)
	ctx := context.Background()
	w.Offer(ctx, nil)
	w.Offer(ctx, items("a"))
	*now = now.Add(10 * time.Second)
	w.Offer(ctx, items("a", "b", "c", "d"))
	w.Offer(ctx, items("a", "c")) // b and d resolved inside the gap
	*now = now.Add(2 * time.Minute)
	w.Offer(ctx, items("a", "c"))
	if len(f.got) != 2 || f.got[1][1] != "item c" {
		t.Fatalf("sent: %v", f.got)
	}
	*now = now.Add(10 * time.Second)
	w.Offer(ctx, items("a", "c", "e"))
	w.Offer(ctx, items("a", "c")) // e resolved
	if w.Pending() {
		t.Fatal("a resolved item still waits")
	}
	*now = now.Add(2 * time.Minute)
	w.Offer(ctx, items("a", "c"))
	if len(f.got) != 2 {
		t.Fatalf("a resolved item was announced: %v", f.got)
	}
}

func TestNilNotifierIsQuiet(t *testing.T) {
	w, _, _, _ := newWatcher(t)
	w.N = nil
	w.Offer(context.Background(), items("a"))
	w.Offer(context.Background(), items("a", "b"))
	if w.Pending() {
		t.Fatal("pending with no notifier")
	}
}

func TestClean(t *testing.T) {
	esc, nul, rlo, eAcute := string(rune(0x1b)), string(rune(0)), string(rune(0x202e)), string(rune(0xe9))
	cases := map[string]string{
		"plain": "plain",
		"two\nlines\tand" + nul + "nul" + esc + "[31m": "two lines and nul [31m",
		"  spaced   out  ":                       "spaced out",
		"caf" + eAcute + " " + rlo + " reversed": "caf" + eAcute + " reversed",
	}
	for in, want := range cases {
		if got := Clean(in, 100); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Clean(strings.Repeat(eAcute, 100), 11); len(got) > 11 || !strings.HasPrefix(got, eAcute) {
		t.Errorf("cut: %q", got)
	}
}

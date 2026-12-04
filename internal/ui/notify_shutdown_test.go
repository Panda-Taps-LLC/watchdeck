package ui

import (
	"context"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/notify"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
)

// A notification pass that is stuck reading the inbox (the first index
// build can take long) does not keep Serve, and so the process and its
// lock, alive after the context is done.
func TestServeDoesNotWaitForAStuckNotifyPass(t *testing.T) {
	o := fixtureOptions(t)
	o.Notify = &notify.Watcher{N: &fakeNotifier{}, Path: filepath.Join(o.Paths.StateDir, "notified.json")}
	o.NotifyEvery = 5 * time.Millisecond
	var armed atomic.Bool
	var once sync.Once
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	o.Leaks = func(time.Time) []rulebook.Leak {
		if armed.Load() {
			once.Do(func() { close(entered) })
			<-release
		}
		return nil
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	armed.Store(true)
	errc := make(chan error, 1)
	go func() { errc <- s.Serve(ctx, ln) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the notify loop never looked at the inbox")
	}
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(notifyJoinTimeout + 3*time.Second):
		t.Fatal("Serve waited for the stuck notification pass")
	}
}

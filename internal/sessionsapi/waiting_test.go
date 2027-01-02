package sessionsapi

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/lifecycle"
)

// waiting=1 lists the sessions that wait for the person, the longest wait
// first and not the latest activity; a wait that starts or ends reaches the
// page as a "session" event though the session's state did not change.
func TestWaitingSessions(t *testing.T) {
	e := newEnv(t, envOpts{})
	st := lifecycle.Store{Log: e.paths.Sessions, Live: e.paths.LiveDir}
	later := "f0000000-0000-4000-8000-000000000003"
	if _, err := st.Start(later, "", "/Users/you/proj", "startup"); err != nil {
		t.Fatal(err)
	}
	e.cat.Refresh(false)
	if l := e.list(t, "?waiting=1"); len(l.Sessions) != 0 || e.cat.Waiting() != 0 {
		t.Fatalf("nobody waits: %v, count %d", ids(l.Sessions), e.cat.Waiting())
	}
	s := e.openStream(t)
	defer s.resp.Body.Close()
	if n, _ := s.next(t, 2*time.Second); n != "hello" {
		t.Fatalf("first frame %q", n)
	}

	// alpha stopped 20 minutes ago, the newer session asks now.
	past := st
	past.Now = func() time.Time { return time.Now().Add(-20 * time.Minute) }
	if err := past.Wait(lifecycle.Asker{SessionID: sidAlpha}, "", e.alphaCwd, lifecycle.WaitInstruction, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Wait(lifecycle.Asker{SessionID: later}, "", "/Users/you/proj", lifecycle.WaitPermission, "Bash"); err != nil {
		t.Fatal(err)
	}
	e.cat.Refresh(false)
	var ev map[string]string
	if err := json.Unmarshal([]byte(s.until(t, "session", 2*time.Second)), &ev); err != nil || ev["state"] != StateLive || ev["prev"] != StateLive {
		t.Errorf("event for a wait: %v %v", ev, err)
	}
	l := e.list(t, "?waiting=1")
	if got, want := fmt.Sprint(ids(l.Sessions)), fmt.Sprint([]string{sidAlpha, later}); got != want {
		t.Fatalf("order %s, want %s", got, want)
	}
	if w := l.Sessions[1].Waiting; w == nil || w.Kind != lifecycle.WaitPermission || w.Tool != "Bash" {
		t.Errorf("wait on the row: %+v", w)
	}
	if n := e.cat.Waiting(); n != 2 {
		t.Errorf("count %d, want 2", n)
	}
	if l := e.list(t, "?waiting=1&limit=1"); len(l.Sessions) != 1 || l.Total != 2 || l.NextCursor != "" {
		t.Errorf("one of two: %v total %d cursor %q", ids(l.Sessions), l.Total, l.NextCursor)
	}

	st.Resume(lifecycle.Asker{SessionID: sidAlpha})
	e.cat.Refresh(false)
	if l := e.list(t, "?waiting=1"); fmt.Sprint(ids(l.Sessions)) != fmt.Sprint([]string{later}) {
		t.Errorf("after an answer: %v", ids(l.Sessions))
	}
	if resp, b := e.get(t, "/api/sessions?waiting=yes"); resp.StatusCode != 400 {
		t.Errorf("waiting=yes = %d %s", resp.StatusCode, b)
	}
}

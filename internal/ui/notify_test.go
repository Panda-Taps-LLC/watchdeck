package ui

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
	"github.com/Panda-Taps-LLC/watchdeck/internal/notify"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
	"github.com/Panda-Taps-LLC/watchdeck/internal/userconfig"
)

type fakeNotifier struct {
	mu  sync.Mutex
	got [][2]string
}

func (f *fakeNotifier) Notify(_ context.Context, title, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, [2]string{title, body})
	return nil
}

func (f *fakeNotifier) sent() [][2]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][2]string(nil), f.got...)
}

// fakeToken is shaped like a Slack token and plainly fake; built by
// concatenation so no scanner reads it as one.
var fakeToken = "xox" + "b-000000000000-FAKEFAKEFAKEFAKEFAKEFAKE"

// A new denial is announced once, by its kind and project name only: the
// command word, the target, the reason and a secret-shaped string in any of
// them never reach the notifier.
func TestNotifyOnceSaysKindAndProjectOnly(t *testing.T) {
	o := fixtureOptions(t)
	f := &fakeNotifier{}
	o.Notify = &notify.Watcher{N: f, Path: filepath.Join(o.Paths.StateDir, "notified.json")}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.NotifyOnce(ctx) // the first look is silent
	if n := len(f.sent()); n != 0 {
		t.Fatalf("first look sent %d", n)
	}
	appendRec(t, o.Paths.Activity, activity.Record{Kind: activity.KindDenied, SessionID: "s1", ToolUseID: "t1",
		ToolName: "Bash", Argv0: "curl", Target: "/Users/you/private/" + fakeToken, Reason: "sends " + fakeToken + " out", Cwd: o.Cwd})
	s.NotifyOnce(ctx)
	s.NotifyOnce(ctx)
	got := f.sent()
	if len(got) != 1 {
		t.Fatalf("sent %d notifications: %v", len(got), got)
	}
	title, body := got[0][0], got[0][1]
	want := "Claude Code's auto check stopped a call in " + filepath.Base(o.Cwd) + "."
	if title != "watchdeck" || body != want {
		t.Errorf("got %q / %q, want watchdeck / %q", title, body, want)
	}
	for _, bad := range []string{fakeToken, "curl", "private", "sends", o.Paths.Home, s.Token()} {
		if strings.Contains(title+body, bad) {
			t.Errorf("the notification holds %q", bad)
		}
	}
}

// Once the server is closing, a pass still in flight offers nothing: no
// notification and no state write after the dashboard stopped.
func TestNotifyOnceAfterClosingOffersNothing(t *testing.T) {
	o := fixtureOptions(t)
	f := &fakeNotifier{}
	o.Notify = &notify.Watcher{N: f, Path: filepath.Join(o.Paths.StateDir, "notified.json")}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.NotifyOnce(ctx)
	appendRec(t, o.Paths.Activity, activity.Record{Kind: activity.KindDenied, SessionID: "s1", ToolUseID: "t1", ToolName: "Bash", Argv0: "curl", Cwd: o.Cwd})
	s.closingOnce.Do(func() { close(s.closing) })
	s.NotifyOnce(ctx)
	if got := f.sent(); len(got) != 0 {
		t.Fatalf("sent after closing: %v", got)
	}
}

// A leak item's notification names no pattern, target or secret
// (TestLeakSurfacesCarryNoSecret's rule, for this surface).
func TestNotifyLeakCarriesNoSecret(t *testing.T) {
	o := fixtureOptions(t)
	f := &fakeNotifier{}
	o.Notify = &notify.Watcher{N: f, Path: filepath.Join(o.Paths.StateDir, "notified.json")}
	var leaks []rulebook.Leak
	o.Leaks = func(time.Time) []rulebook.Leak { return leaks }
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.NotifyOnce(ctx)
	leaks = []rulebook.Leak{{SessionID: "s9", Project: o.Cwd, Pattern: "slack-token", Label: "Slack token", Where: "result", Tool: "Read", Target: "~/work/.env", Ref: "toolu_1", TS: time.Now()}}
	s.NotifyOnce(ctx)
	got := f.sent()
	if len(got) != 1 || !strings.HasPrefix(got[0][1], "A secret-shaped string appeared in a session") {
		t.Fatalf("sent: %v", got)
	}
	for _, bad := range []string{"Slack", "slack", ".env", "Read", "toolu_1", fakeToken} {
		if strings.Contains(got[0][1], bad) {
			t.Errorf("the notification holds %q", bad)
		}
	}
}

func TestNotifyBodyProjectNames(t *testing.T) {
	esc := string(rune(0x1b))
	cases := map[string]string{
		"":                              "A watchdeck rule caught a call.",
		"~":                             "A watchdeck rule caught a call.",
		"/":                             "A watchdeck rule caught a call.",
		"~/work/api":                    "A watchdeck rule caught a call in api.",
		"/Users/you/proj/":              "A watchdeck rule caught a call in proj.",
		"/x/evil\n" + esc + "[31mname":  "A watchdeck rule caught a call in evil [31mname.",
		"/x/" + strings.Repeat("a", 90): "A watchdeck rule caught a call in " + strings.Repeat("a", 40) + ".",
	}
	for project, want := range cases {
		if got := notifyBody(rulebook.Item{Kind: rulebook.ItemAsk, Project: project}); got != want {
			t.Errorf("project %q: %q, want %q", project, got, want)
		}
	}
	if got := notifyBody(rulebook.Item{Kind: "new-kind"}); got != "Something needs you." {
		t.Errorf("unknown kind: %q", got)
	}
}

// The loop of a served dashboard announces a record appended after it
// started, and ui.notify decides through the watcher's Enabled.
func TestNotifyLoopFollowsTheActivityLog(t *testing.T) {
	o := fixtureOptions(t)
	f := &fakeNotifier{}
	cfg := o.Paths.ConfigFile()
	o.NotifyEvery = 10 * time.Millisecond
	o.Notify = &notify.Watcher{N: f, Path: filepath.Join(o.Paths.StateDir, "notified.json"), Enabled: func() bool {
		c, err := userconfig.Load(cfg)
		on, _ := c.NotifyUI()
		return err == nil && on
	}}
	startServer(t, o)
	time.Sleep(60 * time.Millisecond) // the silent first look
	appendRec(t, o.Paths.Activity, activity.Record{Kind: activity.KindDenied, SessionID: "s1", ToolUseID: "t1", ToolName: "Bash", Argv0: "curl", Reason: "r", Cwd: o.Cwd})
	time.Sleep(120 * time.Millisecond)
	if n := len(f.sent()); n != 0 {
		t.Fatalf("sent %d with ui.notify unset", n)
	}
	if err := userconfig.SetNotifyUI(cfg, true); err != nil {
		t.Fatal(err)
	}
	appendRec(t, o.Paths.Activity, activity.Record{Kind: activity.KindDenied, SessionID: "s1", ToolUseID: "t2", ToolName: "Bash", Argv0: "wget", Reason: "r", Cwd: o.Cwd})
	deadline := time.Now().Add(3 * time.Second)
	for len(f.sent()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := f.sent(); len(got) != 1 {
		t.Fatalf("sent: %v", got)
	}
}

func TestConfigNotify(t *testing.T) {
	o := emptyOptions(t)
	ts := startServer(t, o) // no notifier: not supported
	v, raw := getConfig(t, ts)
	if string(raw["notify"]) != "null" || string(raw["notify_supported"]) != "false" {
		t.Errorf("fresh: notify %s supported %s", raw["notify"], raw["notify_supported"])
	}
	if code, b := postConfig(t, ts, `{"nonce":`+jsonString(v.Nonce)+`,"notify":true}`); code != 400 {
		t.Errorf("turning on without a notifier = %d %s, want 400", code, b)
	}
	if code, b := postConfig(t, ts, `{"nonce":`+jsonString(v.Nonce)+`}`); code != 400 {
		t.Errorf("neither field = %d %s, want 400", code, b)
	}

	o2 := emptyOptions(t)
	o2.Notify = &notify.Watcher{N: &fakeNotifier{}, Path: filepath.Join(o2.Paths.StateDir, "notified.json")}
	ts2 := startServer(t, o2)
	v2, raw2 := getConfig(t, ts2)
	if string(raw2["notify_supported"]) != "true" {
		t.Errorf("supported = %s", raw2["notify_supported"])
	}
	if err := userconfig.SetAutostartUI(o2.Paths.ConfigFile(), true); err != nil {
		t.Fatal(err)
	}
	code, b := postConfig(t, ts2, `{"nonce":`+jsonString(v2.Nonce)+`,"notify":true}`)
	if code != 200 {
		t.Fatalf("POST = %d %s", code, b)
	}
	var res struct {
		Autostart, Notify bool
	}
	decode(t, b, &res)
	if !res.Notify || !res.Autostart {
		t.Errorf("answer %+v, want both true (autostart was already on)", res)
	}
	c, _ := userconfig.Load(o2.Paths.ConfigFile())
	if on, set := c.NotifyUI(); !on || !set {
		t.Errorf("file notify %v %v", on, set)
	}
}

package ui

import (
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
)

// TestCountsMatchNeeds: the number a menu bar shows is the one Home shows,
// and the answer holds nothing but numbers.
func TestCountsMatchNeeds(t *testing.T) {
	o := fixtureOptions(t)
	for _, id := range []string{"t1", "t2"} {
		appendRec(t, o.Paths.Activity, activity.Record{Kind: activity.KindDenied, SessionID: "s1", ToolUseID: id,
			ToolName: "Bash", Argv0: "curl", Reason: "auto mode classifier: sends data out", Cwd: o.Cwd})
	}
	ts := startServer(t, o)
	needs, _ := getNeeds(t, ts)
	if needs.Count != 2 {
		t.Fatalf("fixture has %d items, want 2", needs.Count)
	}
	resp, b := ts.do(t, req{Path: "/api/counts", Token: ts.s.Token()})
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/counts = %d %s", resp.StatusCode, b)
	}
	var got map[string]int // a value that is not a number fails to decode
	decode(t, b, &got)
	if len(got) != 2 || got["needs"] != needs.Count || got["live"] != 0 {
		t.Errorf("counts = %v, want needs %d and live 0", got, needs.Count)
	}
}

func TestCountsNeedsToken(t *testing.T) {
	ts := startServer(t, fixtureOptions(t))
	if resp, _ := ts.do(t, req{Path: "/api/counts"}); resp.StatusCode != 401 {
		t.Errorf("GET /api/counts without a token = %d, want 401", resp.StatusCode)
	}
}

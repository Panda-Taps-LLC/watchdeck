package main

import (
	"bytes"
	"encoding/json"
	"fmt"

	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/planlimits"
)

func TestLimitsRecordAndShow(t *testing.T) {
	rulesEnv(t)
	status := func(args []string, stdout, stderr *bytes.Buffer) int { return cmdStatus(args, stdout, stderr) }
	in := ""
	limits := func(args []string, stdout, stderr *bytes.Buffer) int {
		return cmdLimits(args, strings.NewReader(in), stdout, stderr)
	}
	code, out, _ := call(t, limits)
	if code != 0 || !strings.Contains(out, "No plan limits reported yet.") {
		t.Fatalf("with nothing recorded: exit %d\n%s", code, out)
	}
	if code, out, _ = call(t, limits, "--json"); code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("--json with nothing recorded: exit %d %q", code, out)
	}
	if code, _, errs := call(t, status, "--exit-zero"); code != 0 {
		t.Fatalf("status: exit %d %s", code, errs)
	}

	in = "not json"
	if code, _, errs := call(t, limits, "record"); code != 2 || errs == "" {
		t.Errorf("bad input: exit %d %q", code, errs)
	}
	if code, _, _ := call(t, limits, "record", "extra"); code != 3 {
		t.Errorf("an argument after record: exit %d, want 3", code)
	}
	in = fmt.Sprintf(`{"session_id":"s1","rate_limits":{"five_hour":{"used_percentage":23.5,"resets_at":%d},"seven_day":{"used_percentage":100,"resets_at":%d}}}`,
		time.Now().Add(time.Hour).Unix(), time.Now().Add(72*time.Hour).Unix())
	if code, out, errs := call(t, limits, "record"); code != 0 || out != "" || errs != "" {
		t.Fatalf("record: exit %d %q %q; a status line prints what it runs, so it must say nothing", code, out, errs)
	}
	_, out, _ = call(t, limits)
	for _, want := range []string{"Claude plan limits, as of ", "  5-hour limit: 76% left, resets ", "  weekly limit: none left, resets "} {
		if !strings.Contains(out, want) {
			t.Errorf("limits lacks %q:\n%s", want, out)
		}
	}
	if _, out, _ = call(t, status, "--exit-zero"); !strings.Contains(out, "\nClaude plan: 5-hour limit 76% left, resets ") {
		t.Errorf("status lacks the plan line:\n%s", out)
	}
	_, out, _ = call(t, status, "--exit-zero", "--json")
	var rep struct{ Limits []planlimits.Limits }
	if err := json.Unmarshal([]byte(out), &rep); err != nil || len(rep.Limits) != 1 || *rep.Limits[0].Windows[0].LeftPercent != 76.5 {
		t.Errorf("status --json limits: %v %+v", err, rep.Limits)
	}
}

func TestLimitWordsAfterAReset(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.Local)
	got := limitWords(planlimits.Status{Kind: planlimits.FiveHour, ResetsAt: now.Add(-time.Hour)}, now)
	if got != "reset 11:00, not reported since" {
		t.Errorf("got %q", got)
	}
}

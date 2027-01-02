package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/planlimits"
)

func TestLimits(t *testing.T) {
	p := tempPaths(t, filepath.Join(t.TempDir(), "home"))
	ts := startServer(t, Options{Paths: p})
	if resp, _ := ts.do(t, req{Path: "/api/limits"}); resp.StatusCode != 401 {
		t.Errorf("without the token = %d, want 401", resp.StatusCode)
	}
	get := func() string {
		resp, b := ts.do(t, req{Path: "/api/limits", Token: ts.s.Token()})
		if resp.StatusCode != 200 {
			t.Fatalf("GET = %d %s", resp.StatusCode, b)
		}
		return string(b)
	}
	if b := strings.Join(strings.Fields(get()), ""); b != `{"limits":[]}` {
		t.Errorf("with nothing reported: %s", b)
	}
	now := time.Now()
	in := fmt.Sprintf(`{"session_id":"s1","rate_limits":{"five_hour":{"used_percentage":40,"resets_at":%d}}}`, now.Add(time.Hour).Unix())
	if _, err := planlimits.Record(p.StateDir, strings.NewReader(in), now); err != nil {
		t.Fatal(err)
	}
	var v limitsJSON
	decode(t, []byte(get()), &v)
	if len(v.Limits) != 1 || v.Limits[0].Provider != "claude" || len(v.Limits[0].Windows) != 1 || *v.Limits[0].Windows[0].LeftPercent != 60 {
		t.Errorf("limits %+v", v.Limits)
	}
}

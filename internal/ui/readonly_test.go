package ui

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

// TestReadOnlyRefusesWrites: where nothing the dashboard sets would take
// effect, it says so instead of writing it; what it only keeps for itself
// still works.
func TestReadOnlyRefusesWrites(t *testing.T) {
	o := emptyOptions(t)
	o.ReadOnly = "this dashboard only shows things"
	ts := startServer(t, o)
	jsonBody := map[string]string{"Content-Type": "application/json"}
	for _, p := range []string{"/api/rules", "/api/rules/try", "/api/enforce", "/api/config", "/api/budget", "/api/skills/x/grant", "/api/needs/x"} {
		resp, b := ts.do(t, req{Method: http.MethodPost, Path: p, Origin: "auto", Token: ts.s.Token(), Body: "{}", Header: jsonBody})
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(b), o.ReadOnly) {
			t.Errorf("POST %s: %d %s", p, resp.StatusCode, b)
		}
	}
	if _, err := os.Stat(o.Paths.ConfigDir); !os.IsNotExist(err) {
		t.Errorf("something was written: %v", err)
	}
	var st statusJSON
	if _, b := ts.do(t, req{Path: "/api/status", Token: ts.s.Token()}); json.Unmarshal(b, &st) != nil || st.ReadOnly != o.ReadOnly {
		t.Errorf("/api/status: %s", b)
	}
	resp, b := ts.do(t, req{Method: http.MethodPost, Path: "/api/skill-changes/accept", Origin: "auto", Token: ts.s.Token(), Body: "{}", Header: jsonBody})
	if resp.StatusCode == http.StatusForbidden {
		t.Errorf("accepting a skill: %d %s", resp.StatusCode, b)
	}
}

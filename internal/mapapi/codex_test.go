package mapapi

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/mapmodel"
)

const cxRoot = "01a2d837-dcbe-7ff0-85f0-9b2b0a393c88"

func TestMapOfACodexSession(t *testing.T) {
	e := newEnv(t)
	copyTree(t, fromRepo(t, "internal", "codexlog", "testdata", "home"), e.paths.CodexDir)
	resp, b := e.get(t, "/api/sessions/"+cxRoot+"/map", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	var g mapmodel.Graph
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	if g.Session.Harness != "codex" || g.Session.Cwd != "/home/you/proj" {
		t.Fatalf("session = %+v", g.Session)
	}
	if !strings.Contains(string(b), "Euclid") {
		t.Errorf("the subagent is not on the map: %s", b)
	}
	// The ETag follows every file of the session, the subagent's too.
	tag := resp.Header.Get("ETag")
	if resp, _ := e.get(t, "/api/sessions/"+cxRoot+"/map", map[string]string{"If-None-Match": tag}); resp.StatusCode != 304 {
		t.Fatalf("unchanged: %d", resp.StatusCode)
	}
	s := e.api.codexSession(cxRoot)
	f, err := os.OpenFile(s.SubagentFiles[0].Path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("{}\n")
	f.Close()
	if resp, _ := e.get(t, "/api/sessions/"+cxRoot+"/map", map[string]string{"If-None-Match": tag}); resp.StatusCode != 200 {
		t.Fatalf("after the subagent's log grew: %d", resp.StatusCode)
	}
}

// watchdeck checks nothing in Codex: a hook's refusal shows as blocked, a
// command that failed in Codex's own sandbox as an ordinary failure, and a
// command another hook changed is not drawn as watchdeck's.
func TestMapClaimsNoDecisionInCodex(t *testing.T) {
	e := newEnv(t)
	copyTree(t, fromRepo(t, "internal", "codexlog", "testdata", "home"), e.paths.CodexDir)
	_, b := e.get(t, "/api/sessions/01a2d836-b78a-78d0-8161-48fcf2357589/map", nil)
	var g mapmodel.Graph
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	if by := g.Totals.ByAuthority; len(by) != 2 || by["blocked"] != 1 || by["none"] != 5 {
		t.Fatalf("by authority = %v", by)
	}
	if g.Totals.Allow+g.Totals.Ask+g.Totals.Deny != 0 || strings.Contains(string(b), "OS sandbox") {
		t.Fatalf("totals = %+v", g.Totals)
	}
}

func TestNoCodexMapWithoutTranscripts(t *testing.T) {
	e := newEnv(t, noTranscripts)
	copyTree(t, fromRepo(t, "internal", "codexlog", "testdata", "home"), e.paths.CodexDir)
	if resp, _ := e.get(t, "/api/sessions/"+cxRoot+"/map", nil); resp.StatusCode != 404 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

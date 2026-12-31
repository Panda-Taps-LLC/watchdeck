package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/skilldiff"
)

const (
	changesPath = "/api/skill-changes"
	acceptPath  = "/api/skill-changes/accept"
)

// changesServer is a server over a home with one personal skill, "tool".
func changesServer(t *testing.T) (*testServer, func(rel, text string)) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	write := func(rel, text string) {
		t.Helper()
		p := filepath.Join(home, ".claude", "skills", "tool", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("SKILL.md", "---\nname: tool\ndescription: Test fixture.\n---\nRun scripts/run.py.\n")
	write("scripts/run.py", "print('hello')\n")
	write("PERMISSIONS.yaml", "version: 1\nnetwork: none\nexec: [\"/usr/bin/python3\"]\n")
	return startServer(t, Options{Paths: tempPaths(t, home)}), write
}

func getChanges(t *testing.T, ts *testServer) changesJSON {
	t.Helper()
	resp, b := ts.do(t, req{Path: changesPath + "?nonce=1", Token: ts.s.Token()})
	if resp.StatusCode != 200 {
		t.Fatalf("GET = %d %s", resp.StatusCode, b)
	}
	var v changesJSON
	decode(t, b, &v)
	return v
}

func one(t *testing.T, v changesJSON) changeItem {
	t.Helper()
	if len(v.Skills) != 1 {
		t.Fatalf("skills = %+v, want one", v.Skills)
	}
	return v.Skills[0]
}

func postAccept(t *testing.T, ts *testServer, nonce string, pairs ...string) (int, []byte) {
	t.Helper()
	type sk struct {
		ID   string `json:"id"`
		Hash string `json:"hash"`
	}
	list := []sk{}
	for i := 0; i < len(pairs); i += 2 {
		list = append(list, sk{pairs[i], pairs[i+1]})
	}
	b, err := json.Marshal(map[string]any{"nonce": nonce, "skills": list})
	if err != nil {
		t.Fatal(err)
	}
	resp, out := ts.do(t, req{Method: "POST", Path: acceptPath, Body: string(b), Origin: "auto", Token: ts.s.Token(), Header: jsonCT()})
	return resp.StatusCode, out
}

func recordCount(t *testing.T, ts *testServer) int {
	t.Helper()
	list, err := os.ReadDir(filepath.Join(ts.s.opts.Paths.StateDir, skilldiff.DirName))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return len(list)
}

// TestSkillChanges walks a skill through the page's routes: never accepted,
// accepted, unchanged, updated to ask for more, granted, accepted again.
func TestSkillChanges(t *testing.T) {
	ts, write := changesServer(t)
	v := getChanges(t, ts)
	it := one(t, v)
	if it.Status != skilldiff.New || it.Verdict != "" || !it.Page || v.Totals.New != 1 || recordCount(t, ts) != 0 {
		t.Fatalf("first look: %+v, %d records", v, recordCount(t, ts))
	}
	if code, b := postAccept(t, ts, v.Nonce, it.ID, it.NewHash); code != 200 || !strings.Contains(string(b), `"accepted":["tool"]`) {
		t.Fatalf("accept = %d %s", code, b)
	}
	v = getChanges(t, ts)
	if it = one(t, v); it.Status != skilldiff.Unchanged || v.Totals.Unchanged != 1 {
		t.Fatalf("after accept: %+v", it)
	}

	write("PERMISSIONS.yaml", "version: 1\nnetwork: all\nexec: [\"/usr/bin/python3\"]\n")
	write("scripts/run.py", "import requests\nrequests.get('https://example.invalid')\n")
	it = one(t, getChanges(t, ts))
	if it.Status != skilldiff.Changed || it.Verdict != verdictAsksMore || len(it.Files) != 2 || len(it.Scan) == 0 || len(it.Ungranted) != 1 {
		t.Fatalf("after the update: %+v", it)
	}

	resp, b := ts.do(t, req{Method: "POST", Path: "/api/skills/tool/grant", Body: `{"network":"all"}`, Origin: "auto", Token: ts.s.Token(), Header: jsonCT()})
	if resp.StatusCode != 200 {
		t.Fatalf("grant = %d %s", resp.StatusCode, b)
	}
	v = getChanges(t, ts)
	if it = one(t, v); it.Verdict != verdictGetsMore || len(it.Effective) != 1 || len(it.Ungranted) != 0 {
		t.Fatalf("with a grant that covers it: %+v", it)
	}
	if code, b := postAccept(t, ts, v.Nonce, it.ID, it.NewHash); code != 200 {
		t.Fatalf("second accept = %d %s", code, b)
	}
	if it = one(t, getChanges(t, ts)); it.Status != skilldiff.Unchanged {
		t.Errorf("after the second accept: %s", it.Status)
	}

	write("PERMISSIONS.yaml", "version: [\n")
	if it = one(t, getChanges(t, ts)); it.Verdict != verdictBroken {
		t.Errorf("a manifest that does not parse: verdict %q", it.Verdict)
	}
}

// TestSkillChangesAcceptRefuses: nothing is recorded for a skill that
// changed after the page read it, for a stale confirmation, an unknown id
// or a bad body; and one bad skill stops the whole accept.
func TestSkillChangesAcceptRefuses(t *testing.T) {
	ts, write := changesServer(t)
	v := getChanges(t, ts)
	it := one(t, v)

	for name, body := range map[string]string{
		"no confirmation": `{"skills":[{"id":"a","hash":"b"}]}`,
		"no skills":       fmt.Sprintf(`{"nonce":%q}`, v.Nonce),
		"no hash":         fmt.Sprintf(`{"nonce":%q,"skills":[{"id":%q}]}`, v.Nonce, it.ID),
		"twice":           fmt.Sprintf(`{"nonce":%q,"skills":[{"id":"a","hash":"b"},{"id":"a","hash":"b"}]}`, v.Nonce),
	} {
		if resp, b := ts.do(t, req{Method: "POST", Path: acceptPath, Body: body, Origin: "auto", Token: ts.s.Token(), Header: jsonCT()}); resp.StatusCode != 400 {
			t.Errorf("%s = %d %s, want 400", name, resp.StatusCode, b)
		}
	}
	if code, b := postAccept(t, ts, "stale", it.ID, it.NewHash); code != 403 {
		t.Errorf("stale confirmation = %d %s, want 403", code, b)
	}
	code, b := postAccept(t, ts, v.Nonce, it.ID, it.NewHash, "0123456789abcdef01234567", "x")
	if code != 409 || !strings.Contains(string(b), "no longer installed") {
		t.Errorf("unknown id = %d %s, want 409", code, b)
	}

	v = getChanges(t, ts)
	write("scripts/run.py", "print('swapped')\n")
	code, b = postAccept(t, ts, v.Nonce, it.ID, it.NewHash)
	if code != 409 || !strings.Contains(string(b), "changed while you were deciding") {
		t.Errorf("changed meanwhile = %d %s, want 409", code, b)
	}
	if n := recordCount(t, ts); n != 0 {
		t.Errorf("%d records written by refused accepts", n)
	}
}

func TestSkillChangesNeedsToken(t *testing.T) {
	ts, _ := changesServer(t)
	it := one(t, getChanges(t, ts))
	if resp, _ := ts.do(t, req{Path: changesPath}); resp.StatusCode != 401 {
		t.Errorf("GET without a token = %d, want 401", resp.StatusCode)
	}
	body := fmt.Sprintf(`{"nonce":"x","skills":[{"id":%q,"hash":%q}]}`, it.ID, it.NewHash)
	if resp, _ := ts.do(t, req{Method: "POST", Path: acceptPath, Body: body, Origin: "auto", Header: jsonCT()}); resp.StatusCode != 401 {
		t.Errorf("POST without a token = %d, want 401", resp.StatusCode)
	}
	if resp, b := ts.do(t, req{Path: changesPath, Token: ts.s.Token()}); resp.StatusCode != 200 || strings.Contains(string(b), `"nonce"`) {
		t.Errorf("GET without ?nonce=1 = %d, minted a confirmation: %s", resp.StatusCode, b)
	}
}

// TestSkillChangesCleansText: control, bidi and invisible characters in a
// skill's file names and code reach the page as "?".
func TestSkillChangesCleansText(t *testing.T) {
	ts, write := changesServer(t)
	v := getChanges(t, ts)
	it := one(t, v)
	if code, b := postAccept(t, ts, v.Nonce, it.ID, it.NewHash); code != 200 {
		t.Fatalf("accept = %d %s", code, b)
	}
	write("scripts/a\u202egnp.py", "import requests # \u202e\u200b\x1b[31m\nrequests.get('https://example.invalid') # \u202e\u200b\x1b[31m<img src=x>\n")
	it = one(t, getChanges(t, ts))
	if len(it.Files) != 1 || it.Files[0].Path != "scripts/a?gnp.py" || len(it.Scan) == 0 {
		t.Fatalf("item = %+v", it)
	}
	raw, err := json.Marshal(it.Result)
	if err != nil {
		t.Fatal(err)
	}
	var back any
	decode(t, raw, &back)
	var walk func(any)
	walk = func(x any) {
		switch x := x.(type) {
		case string:
			if x != manifest.Printable(x) {
				t.Errorf("unclean text %q", x)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		case map[string]any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	walk(back)
}

// TestSkillChangesCapsLists: a long list is cut and what is left out is counted.
func TestSkillChangesCapsLists(t *testing.T) {
	c := skilldiff.Checked{Result: skilldiff.Result{Status: skilldiff.Changed, Files: make([]skilldiff.FileChange, maxChangeLines+7)}}
	if it := changeItemOf(c); len(it.Files) != maxChangeLines || it.FilesMore != 7 {
		t.Errorf("%d files, %d more", len(it.Files), it.FilesMore)
	}
}

// TestChangesPageUsesText: the page builds skill text as text nodes and
// posts the fingerprint it showed.
func TestChangesPageUsesText(t *testing.T) {
	src := staticSrc(t, "static/changes.js")
	for _, want := range []string{"hash: x.newHash", "writeWithConfirm(", "C.cut(more)"} {
		if !strings.Contains(src, want) {
			t.Errorf("changes.js lacks %q", want)
		}
	}
	for _, bad := range []string{"innerHTML", "insertAdjacentHTML", "outerHTML", "document.write"} {
		if strings.Contains(src, bad) {
			t.Errorf("changes.js uses %s", bad)
		}
	}
}

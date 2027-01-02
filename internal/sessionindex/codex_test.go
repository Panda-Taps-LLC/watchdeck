package sessionindex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	cxTools = "01a2d836-b78a-78d0-8161-48fcf2357589"
	cxRoot  = "01a2d837-dcbe-7ff0-85f0-9b2b0a393c88"
	cxChild = "01a2d837-dd0b-7c60-a93b-3044771ff676"
)

func codexIndex(t *testing.T, home string) *Index {
	t.Helper()
	ix, err := Open(Options{Dir: filepath.Join(t.TempDir(), "index"), ProjectsDir: filepath.Join(t.TempDir(), "none"), CodexDir: home})
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

func codexGet(t *testing.T, ix *Index, id string) Entry {
	t.Helper()
	if _, err := ix.Update(); err != nil {
		t.Fatal(err)
	}
	e, ok := ix.Get(id)
	if !ok {
		t.Fatalf("no entry for %s", id)
	}
	return e
}

func TestCodexSessionIsIndexed(t *testing.T) {
	ix := codexIndex(t, "../codexlog/testdata/home")
	e := codexGet(t, ix, cxTools)
	if e.Harness != "codex" || e.Title != "do the lab" || e.Turns != 1 || e.ToolCalls != 6 || e.Cwd != "/home/you/proj" || e.CCVersion != "0.180.0" || e.Codex.Turn != "done" {
		t.Fatalf("entry = %+v", e)
	}
	if len(e.Usage) != 1 || e.Usage[0].Messages != 7 || e.Usage[0].Input != 7*600 || e.Usage[0].CacheRead != 7*400 || e.Usage[0].Output != 7*50 || e.UsagePartial {
		t.Fatalf("usage = %+v", e.Usage)
	}
	hits, err := ix.Search("REWRITTEN", 10)
	if err != nil || len(hits) != 1 || hits[0].SessionID != cxTools {
		t.Fatalf("search = %+v, %v", hits, err)
	}
	// The subagent is part of its session, and the history it inherited is
	// not counted a second time.
	if _, ok := ix.Get(cxChild); ok {
		t.Fatal("the subagent is listed as a session")
	}
	r, _ := ix.Get(cxRoot)
	if r.Subagents != 1 || r.ToolCalls != 2 || r.Usage[0].Messages != 4 {
		t.Fatalf("root = %+v", r)
	}
}

// A log read as it grows, cut at every row and in the middle of one, gives
// the same entry as one read.
func TestCodexAppendEqualsOneRead(t *testing.T) {
	home := t.TempDir()
	day := filepath.Join(home, "sessions", "2027", "01", "02")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	src, err := filepath.Glob("../codexlog/testdata/home/sessions/2027/01/02/*" + cxTools + ".jsonl")
	if err != nil || len(src) != 1 {
		t.Fatal(src, err)
	}
	whole, err := os.ReadFile(src[0])
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(day, filepath.Base(src[0]))
	ix := codexIndex(t, home)
	var got Entry
	lines := bytes.SplitAfter(whole, []byte("\n"))
	n := 0
	for _, l := range lines {
		for _, end := range []int{n + len(l)/2, n + len(l)} {
			if err := os.WriteFile(p, whole[:end], 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ix.Update(); err != nil {
				t.Fatal(err)
			}
		}
		n += len(l)
	}
	got = codexGet(t, ix, cxTools)
	want := codexGet(t, codexIndex(t, home), cxTools)
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if !bytes.Equal(a, b) {
		t.Fatalf("grown:\n%s\none read:\n%s", a, b)
	}
}

func TestCodexLeaks(t *testing.T) {
	home := t.TempDir()
	day := filepath.Join(home, "sessions", "2027", "01", "02")
	os.MkdirAll(day, 0o700)
	key := "AKIA" + strings.Repeat("Q", 16)
	log := `{"timestamp":"2027-01-02T10:00:00Z","type":"session_meta","payload":{"id":"t1","cwd":"/p"}}
{"timestamp":"2027-01-02T10:00:01Z","type":"response_item","payload":{"type":"function_call","call_id":"c1","name":"exec_command","arguments":"{\"cmd\":\"cat creds\"}"}}
{"timestamp":"2027-01-02T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"Output:\nkey ` + key + `"}}
{"timestamp":"2027-01-02T10:00:03Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"c2","name":"apply_patch","input":"*** Begin Patch\n*** Add File: conf/app.env\n+K=` + key + `\n*** End Patch"}}
`
	os.WriteFile(filepath.Join(day, "rollout-2027-01-02T10-00-00-t1.jsonl"), []byte(log), 0o600)
	e := codexGet(t, codexIndex(t, home), "t1")
	if len(e.Findings) != 2 {
		t.Fatalf("findings = %+v", e.Findings)
	}
	if f := e.Findings[0]; f.Where != WhereResult || f.Tool != "Bash" || f.Target != "cat" || f.Ref != "c1" {
		t.Errorf("result finding = %+v", f)
	}
	if f := e.Findings[1]; f.Where != WhereInput || f.Tool != "apply_patch" || f.Target != "conf/app.env" {
		t.Errorf("input finding = %+v", f)
	}
}

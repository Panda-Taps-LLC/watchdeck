package ui

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/activity"
)

// static/needrows.js is the pure half of Needs you's rows (no DOM, no
// imports), so these tests run it in node. Without node on PATH they skip,
// except under CI (CI=true, which GitHub Actions sets), where a missing node
// is a failure: the runners ship one.

// needRowsRunner imports needrows.js and applies, to each case in the JSON
// file it is given, withoutNeeds then needRows ("without"), needRows
// ("rows"), projectNames ("names") or rowIDs ("rowids"). It reports whether
// withoutNeeds left its input as it was.
const needRowsRunner = `
import { readFileSync } from "node:fs";
import { needRows, withoutNeeds, rowIDs, projectNames } from "./needrows.mjs";
const cases = JSON.parse(readFileSync(process.argv[2], "utf8"));
const rows = (items) => needRows(items).map((r) => ({ id: r.it.id, n: r.n, ids: r.ids, projects: r.projects }));
const out = {
  without: (cases.without || []).map((c) => {
    const before = JSON.stringify(c.items);
    const items = withoutNeeds(c.items, new Set(c.gone));
    return { rows: rows(items), items, kept: JSON.stringify(c.items) === before };
  }),
  rows: (cases.rows || []).map((items) => rows(items)),
  names: (cases.names || []).map((p) => projectNames(p)),
  rowids: (cases.rowids || []).map((c) => rowIDs(c.items, c.id)),
};
process.stdout.write(JSON.stringify(out));
`

// jsRow is one row needRows draws: its newest item's id, how many it
// stands for, their ids and their projects.
type jsRow struct {
	ID       string   `json:"id"`
	N        int      `json:"n"`
	IDs      []string `json:"ids"`
	Projects []string `json:"projects"`
}

type jsCases struct {
	Without []jsWithout         `json:"without,omitempty"`
	Rows    [][]json.RawMessage `json:"rows,omitempty"`
	Names   [][]string          `json:"names,omitempty"`
	RowIDs  []jsRowIDs          `json:"rowids,omitempty"`
}

type jsRowIDs struct {
	Items []json.RawMessage `json:"items"`
	ID    string            `json:"id"`
}

type jsWithout struct {
	Items []json.RawMessage `json:"items"`
	Gone  []string          `json:"gone"`
}

type jsResults struct {
	Without []struct {
		Rows  []jsRow           `json:"rows"`
		Items []json.RawMessage `json:"items"`
		Kept  bool              `json:"kept"`
	} `json:"without"`
	Rows   [][]jsRow  `json:"rows"`
	Names  [][]string `json:"names"`
	RowIDs [][]string `json:"rowids"`
}

// runNeedRows runs the cases through needrows.js in node.
func runNeedRows(t *testing.T, cases jsCases) jsResults {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatalf("node is not on PATH under CI: %v", err)
		}
		t.Skipf("node not on PATH: %v", err)
	}
	src, err := StaticFS.ReadFile("static/needrows.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	in, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"needrows.mjs": src, "run.mjs": []byte(needRowsRunner), "cases.json": in} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(node, "run.mjs", "cases.json")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("node: %v\n%s", err, ee.Stderr)
		}
		t.Fatalf("node: %v", err)
	}
	var res jsResults
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("node printed no JSON: %v\n%s", err, out)
	}
	return res
}

func rawItems(t *testing.T, items ...map[string]any) []json.RawMessage {
	t.Helper()
	var out []json.RawMessage
	for _, it := range items {
		b, err := json.Marshal(it)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

// TestWithoutNeedsRegroupsAtOnce: when items leave the list (an answer to
// one of them, or "Acknowledge all N"), a row the server grouped is shown
// one smaller at once: its next newest item still listed leads it, with
// the ids still listed and their projects; a row left with one item is a
// plain item; a row a poll put under a newer item loses the ids that left.
// The input list is not changed.
func TestWithoutNeedsRegroupsAtOnce(t *testing.T) {
	head := func(id, project string, ids []string, projects []string) map[string]any {
		return map[string]any{"id": id, "kind": "denial", "project": project, "group": map[string]any{"ids": ids, "projects": projects}}
	}
	under := func(id, project, of string) map[string]any {
		return map[string]any{"id": id, "kind": "denial", "project": project, "under": of}
	}
	alone := func(id, project string) map[string]any {
		return map[string]any{"id": id, "kind": "ask", "project": project}
	}
	// a1 leads a row of three in two projects; x1 is alone.
	list := rawItems(t,
		head("a1", "~/work/api", []string{"a1", "a2", "a3"}, []string{"~/work/api", "~/work/web"}),
		alone("x1", "~/work/cli"),
		under("a2", "~/work/web", "a1"),
		under("a3", "~/work/api", "a1"),
	)
	// A poll put the same items under a newer like item d1 while a sheet
	// for a1 was open.
	polled := rawItems(t,
		head("d1", "~/work/data", []string{"d1", "a1", "a2", "a3"}, []string{"~/work/data", "~/work/api", "~/work/web"}),
		under("a1", "~/work/api", "d1"),
		alone("x1", "~/work/cli"),
		under("a2", "~/work/web", "d1"),
		under("a3", "~/work/api", "d1"),
	)
	res := runNeedRows(t, jsCases{
		Without: []jsWithout{
			{Items: list, Gone: []string{"a1"}},
			{Items: list, Gone: []string{"a1", "a2"}},
			{Items: list, Gone: []string{"a2"}},
			{Items: list, Gone: []string{"x1"}},
			{Items: list, Gone: []string{"zz"}},
			{Items: polled, Gone: []string{"a1"}},
			{Items: polled, Gone: []string{"a1", "a2", "a3"}},
		},
		RowIDs: []jsRowIDs{{list, "a1"}, {list, "a2"}, {list, "x1"}, {list, "zz"}, {polled, "a1"}},
	})
	x1 := jsRow{ID: "x1", N: 1, IDs: []string{"x1"}, Projects: []string{"~/work/cli"}}
	whole := jsRow{ID: "a1", N: 3, IDs: []string{"a1", "a2", "a3"}, Projects: []string{"~/work/api", "~/work/web"}}
	want := [][]jsRow{
		// the newest answered alone: a2 leads the two left, in the
		// projects they came from, placed where a2 is
		{x1, {ID: "a2", N: 2, IDs: []string{"a2", "a3"}, Projects: []string{"~/work/web", "~/work/api"}}},
		// one left: a plain row
		{x1, {ID: "a3", N: 1, IDs: []string{"a3"}, Projects: []string{"~/work/api"}}},
		// a member left: the row keeps its head, one smaller
		{{ID: "a1", N: 2, IDs: []string{"a1", "a3"}, Projects: []string{"~/work/api"}}, x1},
		{whole},
		{whole, x1},
		{{ID: "d1", N: 3, IDs: []string{"d1", "a2", "a3"}, Projects: []string{"~/work/data", "~/work/web", "~/work/api"}}, x1},
		{{ID: "d1", N: 1, IDs: []string{"d1"}, Projects: []string{"~/work/data"}}, x1},
	}
	if len(res.Without) != len(want) {
		t.Fatalf("%d results, want %d", len(res.Without), len(want))
	}
	for i, w := range want {
		got := res.Without[i]
		if !reflect.DeepEqual(got.Rows, w) {
			t.Errorf("case %d: rows %+v, want %+v", i, got.Rows, w)
		}
		if !got.Kept {
			t.Errorf("case %d: withoutNeeds changed its input", i)
		}
	}
	// The row an item is in, as the list groups it: what home.js's leave
	// asks to tell whether some of the row stays.
	wantRow := [][]string{{"a1", "a2", "a3"}, {"a1", "a2", "a3"}, {"x1"}, {"zz"}, {"d1", "a1", "a2", "a3"}}
	if !reflect.DeepEqual(res.RowIDs, wantRow) {
		t.Errorf("rowIDs = %q, want %q", res.RowIDs, wantRow)
	}
	// A row left with one item carries neither group nor under.
	var a3 map[string]any
	if err := json.Unmarshal(res.Without[1].Items[1], &a3); err != nil {
		t.Fatal(err)
	}
	if _, ok := a3["group"]; ok {
		t.Errorf("a lone item kept a group: %v", a3)
	}
	if _, ok := a3["under"]; ok {
		t.Errorf("a lone item kept under: %v", a3)
	}
}

// TestProjectNamesDisambiguate: the sheet's note names each project of a
// row once, by the last part of its path, and two different projects that
// share that last part by as many parent folders as tell them apart.
func TestProjectNamesDisambiguate(t *testing.T) {
	cases := [][]string{
		{"~/work/api", "~/oss/api"},
		{"~/work/api", "~/work/api", "~/work/web"},
		{"~/work/api", "~/work/api/"},
		{"~/a/x/api", "~/b/x/api", "~/web"},
		{"~/api", "~/work/api"},
		{"/srv/api", "~/srv/api"},
		{"", "~/web"},
		{},
		{"~/work/api", "~/work/web", "~/work/cli", "~/work/data"},
	}
	want := [][]string{
		{"work/api", "oss/api"},
		{"api", "web"},
		{"api"},
		{"a/x/api", "b/x/api", "web"},
		{"~/api", "work/api"},
		{"/srv/api", "~/srv/api"},
		{"web"},
		{},
		{"api", "web", "cli", "data"},
	}
	res := runNeedRows(t, jsCases{Names: cases})
	if len(res.Names) != len(want) {
		t.Fatalf("%d results, want %d", len(res.Names), len(want))
	}
	for i, w := range want {
		got := res.Names[i]
		if len(got) == 0 && len(w) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, w) {
			t.Errorf("projectNames(%q) = %q, want %q", cases[i], got, w)
		}
	}
}

// TestWithoutNeedsMatchesTheServer: the row the page draws at once after
// an answer to one item of a row (withoutNeeds over the list it had) is
// the row the server lists when the page fetches the list again, for the
// newest item and for one under it.
func TestWithoutNeedsMatchesTheServer(t *testing.T) {
	for _, which := range []string{"t4", "t2"} {
		t.Run(which, func(t *testing.T) {
			o := fixtureOptions(t)
			curlAt(t, o, "s1", "t1", "a", 4*time.Hour)
			curlAt(t, o, "s2", "t2", "b", 3*time.Hour)
			curlAt(t, o, "s3", "t3", "c", 2*time.Hour)
			curlAt(t, o, "s4", "t4", "a", time.Hour)
			appendRec(t, o.Paths.Activity, wgetDenial(o, "t9", 150*time.Minute))
			ts := startServer(t, o)
			before := needsItems(t, ts)
			v := listGroups(t, ts)
			it := v.use(t, which)
			if code, _, b := postNeed(t, ts, it.ID, `{"nonce":"`+v.Nonce+`","action":"acknowledge"}`); code != 200 {
				t.Fatalf("acknowledge = %d %s", code, b)
			}
			after := needsItems(t, ts)
			res := runNeedRows(t, jsCases{Without: []jsWithout{{Items: before, Gone: []string{it.ID}}}, Rows: [][]json.RawMessage{after}})
			if len(res.Without) != 1 || len(res.Rows) != 1 {
				t.Fatalf("results %+v", res)
			}
			local, server := res.Without[0].Rows, res.Rows[0]
			if !reflect.DeepEqual(local, server) {
				t.Fatalf("drawn at once %+v, the server's list %+v", local, server)
			}
			if len(server) != 2 || server[0].N+server[1].N != 4 {
				t.Fatalf("the server's rows %+v, want the row of three and wget", server)
			}
		})
	}
}

// wgetDenial is an auto-mode denial of wget in the fixture's cwd, stamped
// ago before now: not like curlAt's.
func wgetDenial(o Options, toolUse string, ago time.Duration) activity.Record {
	return activity.Record{Kind: activity.KindDenied, TS: time.Now().Add(-ago).UTC().Format(time.RFC3339Nano),
		SessionID: "s9", ToolUseID: toolUse, ToolName: "Bash", Argv0: "wget", Reason: "auto mode classifier: sends data out", Cwd: o.Cwd}
}

// needsItems is GET /api/needs's items, as the page receives them.
func needsItems(t *testing.T, ts *testServer) []json.RawMessage {
	t.Helper()
	resp, b := ts.do(t, req{Path: "/api/needs", Token: ts.s.Token()})
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/needs = %d %s", resp.StatusCode, b)
	}
	var v struct {
		Items []json.RawMessage `json:"items"`
	}
	decode(t, b, &v)
	return v.Items
}

package spend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

// Every test works on a temp projects dir and a temp state dir; nothing
// reads a real home. The transcript fixtures are copied from
// ../transcript/testdata.

// The models of the synthetic transcripts. modelA has a list price; the
// tests read the price through tally, never from a number written here.
const (
	modelA   = "claude-haiku-5-5"
	unpriced = "mystery-model-9"
)

// noon is the time most tests call at, and the day it falls in (UTC).
var noon = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

type env struct {
	root, projects, state string
}

func newEnv(t testing.TB) env {
	t.Helper()
	root := t.TempDir()
	e := env{root: root, projects: filepath.Join(root, "projects"), state: filepath.Join(root, "state", "watchdeck")}
	if err := os.MkdirAll(e.projects, 0o700); err != nil {
		t.Fatal(err)
	}
	return e
}

// opts are day-figure options at noon UTC.
func (e env) opts(mod ...func(*Options)) Options {
	o := Options{StateDir: e.state, ProjectsDir: e.projects, Now: noon, Loc: time.UTC, WantDay: true}
	for _, f := range mod {
		f(&o)
	}
	return o
}

func at(now time.Time) func(*Options) { return func(o *Options) { o.Now = now } }
func in(loc *time.Location) func(*Options) {
	return func(o *Options) { o.Loc = loc }
}
func stateDir(dir string) func(*Options) { return func(o *Options) { o.StateDir = dir } }
func noDay(o *Options)                   { o.WantDay = false }
func withSweep(o *Options)               { o.Sweep = true }

func (e env) fold(t testing.TB, path string, mod ...func(*Options)) Figure {
	t.Helper()
	f, err := Fold(e.opts(mod...), path)
	if err != nil {
		t.Fatalf("Fold(%s): %v", filepath.Base(path), err)
	}
	return f
}

// cold folds with a state dir of its own, so nothing is resumed.
func (e env) cold(t testing.TB, path string, mod ...func(*Options)) Figure {
	t.Helper()
	return e.fold(t, path, append([]func(*Options){stateDir(filepath.Join(t.TempDir(), "state"))}, mod...)...)
}

func (e env) session(dir, id string) string {
	return filepath.Join(e.projects, dir, id+".jsonl")
}

func (e env) agent(dir, id, agent string) string {
	return filepath.Join(e.projects, dir, id, "subagents", "agent-"+agent+".jsonl")
}

func (e env) calls(dir, id string) string {
	return filepath.Join(e.projects, dir, id, "subagents", "model-calls", "calls.jsonl.record")
}

// clock hands out file times that only go forward, starting an hour before
// noon: a test that writes a file sets its mtime from here, so what a
// listing sees does not depend on the machine's clock.
type clock struct{ t time.Time }

func newClock() *clock { return &clock{t: noon.Add(-time.Hour)} }

func (c *clock) next() time.Time {
	c.t = c.t.Add(time.Second)
	return c.t
}

// put appends content to path (creating it and its dirs) and stamps it.
func (c *clock) put(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	c.stamp(t, path)
}

// replace writes content over path and stamps it.
func (c *clock) replace(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c.stamp(t, path)
}

func (c *clock) stamp(t testing.TB, path string) {
	t.Helper()
	mt := c.next()
	if err := os.Chtimes(path, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func jsonLine(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b) + "\n"
}

// use is a usage block: input, output, cache read, cache creation.
type use struct{ in, out, read, write int64 }

func (u use) block() map[string]any {
	return map[string]any{"input_tokens": u.in, "output_tokens": u.out, "cache_read_input_tokens": u.read, "cache_creation_input_tokens": u.write}
}

// asst is an assistant row of message id by model at ts ("" for none).
func asst(ts time.Time, id, model string, u use) string {
	row := map[string]any{
		"type":    "assistant",
		"message": map[string]any{"id": id, "role": "assistant", "model": model, "usage": u.block(), "content": []any{map[string]any{"type": "text", "text": "ok"}}},
	}
	if !ts.IsZero() {
		row["timestamp"] = ts.UTC().Format(time.RFC3339Nano)
	}
	return jsonLine(row)
}

// prompt is a user row, which carries no usage.
func prompt(ts time.Time, text string) string {
	return jsonLine(map[string]any{"type": "user", "timestamp": ts.UTC().Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "content": text}})
}

// call is the three rows of one model call in a model-calls record.
func call(ts time.Time, n, model, requestID string, u use) string {
	stamp := ts.UTC().Format(time.RFC3339Nano)
	return jsonLine(map[string]any{"type": "attachment", "timestamp": stamp, "uuid": "sent-" + n, "attachment": map[string]any{"type": "model_call", "source": "compact", "sent": map[string]any{"model": model}}}) +
		jsonLine(map[string]any{"type": "user", "timestamp": stamp, "uuid": "link-" + n, "parentUuid": "sent-" + n}) +
		jsonLine(map[string]any{"type": "attachment", "timestamp": stamp, "uuid": "came-" + n, "parentUuid": "link-" + n, "attachment": map[string]any{"type": "model_call", "came": map[string]any{"requestId": requestID, "isAborted": false, "usage": u.block()}}})
}

// cost is the list price of one message of a model with the given usage,
// as the ledger holds it.
func cost(t testing.TB, model string, u use) Micro {
	t.Helper()
	variant := ""
	if u.in+u.read+u.write > tally.LongPromptTokens {
		variant = tally.VariantLong
	}
	usd, ok := tally.USD(tally.ModelUsage{Model: model, Variant: variant, Input: u.in, Output: u.out, CacheRead: u.read, CacheWrite5m: u.write})
	if !ok {
		t.Fatalf("model %s has no list price", model)
	}
	return tally.Micros(usd)
}

// sorted is rows by model and variant, for comparing two tallies whose
// first-seen orders may differ.
func sorted(rows []tally.ModelUsage) []tally.ModelUsage {
	out := append([]tally.ModelUsage(nil), rows...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Model != out[j].Model {
			return out[i].Model < out[j].Model
		}
		return out[i].Variant < out[j].Variant
	})
	return out
}

func sameRows(a, b []tally.ModelUsage) bool {
	a, b = sorted(a), sorted(b)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// copyTree copies every regular file under src to the same relative path
// under dst.
func copyTree(t testing.TB, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// fixtureProjects is the projects dir of a committed transcript fixture.
func fixtureProjects(t testing.TB, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "transcript", "testdata", name, "projects"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// fixtures are the transcript fixtures and the sessions in them.
var fixtureNames = []string{"e2e-canary", "e2e-deny", "synthetic-subagents", "b1-fork-compact"}

// The b1 fixture: a parent and its fork, which was compacted.
const (
	b1Dir    = "-Users-you-proj"
	b1Parent = "11111111-1111-4111-8111-111111111111"
	b1Fork   = "22222222-2222-4222-8222-222222222222"
)

// b1Night is a time on the b1 fixture's day (UTC) after its last row.
var b1Night = time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)

// ledgerPath is the ledger of the UTC day now falls in.
func (e env) ledgerPath(now time.Time) string {
	return filepath.Join(Dir(e.state), ledgerName(dayOf(now, time.UTC).key))
}

// spendFiles lists the files under the spend dir, relative to it.
func (e env) spendFiles(t testing.TB) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(Dir(e.state), func(p string, info os.FileInfo, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return filepath.SkipAll
			}
			return err
		}
		if !info.IsDir() {
			rel, _ := filepath.Rel(Dir(e.state), p)
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// stateFile is the state file of the session whose transcript is path.
func (e env) stateFile(t testing.TB, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(Dir(e.state), stateName(resolved))
}

// states counts the session state files under the spend dir.
func (e env) states(t testing.TB) int {
	t.Helper()
	n := 0
	for _, name := range e.spendFiles(t) {
		if strings.HasSuffix(name, ".json") && !strings.Contains(name, string(filepath.Separator)) {
			n++
		}
	}
	return n
}

// copyFixture copies a transcript fixture into the projects dir and gives
// every file the time mt, so that which sessions "changed today" does not
// depend on when the test runs.
func (e env) copyFixture(t testing.TB, name string, mt time.Time) {
	t.Helper()
	copyTree(t, fixtureProjects(t, name), e.projects)
	err := filepath.Walk(e.projects, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		return os.Chtimes(p, mt, mt)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// countCold counts the sessions read from their start while fn runs.
func countCold(fn func()) int {
	n := 0
	onCold = func() { n++ }
	defer func() { onCold = nil }()
	fn()
	return n
}

package spend

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/ostest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/sessionindex"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

// indexEntries indexes a projects dir into a fresh index dir and returns
// the entries by session id.
func indexEntries(t testing.TB, projects string) map[string]sessionindex.Entry {
	t.Helper()
	ix, err := sessionindex.Open(sessionindex.Options{Dir: filepath.Join(t.TempDir(), "index"), ProjectsDir: projects})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Update(); err != nil {
		t.Fatal(err)
	}
	out := map[string]sessionindex.Entry{}
	for _, e := range ix.Entries() {
		out[e.ID] = e
	}
	return out
}

// TestDirIsPathsSpendDir: the dir the package writes to is the one the
// paths resolver names.
func TestDirIsPathsSpendDir(t *testing.T) {
	ostest.PosixPaths(t)
	p := paths.Resolve("/home/you", map[string]string{"XDG_STATE_HOME": "/x/state"})
	if got := Dir(p.StateDir); got != p.SpendDir() || got != "/x/state/watchdeck/spend" {
		t.Errorf("Dir = %q, paths.SpendDir = %q", got, p.SpendDir())
	}
}

// TestSpendEqualsIndexOnFixtures: for every session of every transcript
// fixture, the rows and the cost Fold returns are the session index's.
func TestSpendEqualsIndexOnFixtures(t *testing.T) {
	e := newEnv(t)
	for _, name := range fixtureNames {
		copyTree(t, fixtureProjects(t, name), e.projects)
	}
	entries := indexEntries(t, e.projects)
	if len(entries) != 5 {
		t.Fatalf("the index found %d sessions, want 5", len(entries))
	}
	counted := 0
	for id, ent := range entries {
		if ent.UsagePartial {
			t.Fatalf("%s: the index's totals are a floor; the fixture cannot show equality", id)
		}
		fig := e.fold(t, ent.Path, noDay)
		if !sameRows(fig.Rows, ent.Usage) {
			t.Errorf("%s: rows\n spend %+v\n index %+v", id, sorted(fig.Rows), sorted(ent.Usage))
		}
		want, unpriced := tally.Cost(ent.Usage)
		if fig.Session != want || len(unpriced) > 0 {
			t.Errorf("%s: session %d, index cost %d (unpriced %v)", id, fig.Session, want, unpriced)
		}
		if fig.Floor != 0 {
			t.Errorf("%s: floor %q on a fixture", id, fig.Floor)
		}
		if fig.Day != 0 || fig.Date != "" {
			t.Errorf("%s: a day figure (%d, %q) that was not asked for", id, fig.Day, fig.Date)
		}
		if again := e.fold(t, ent.Path, noDay); !sameRows(again.Rows, fig.Rows) || again.Session != fig.Session {
			t.Errorf("%s: a second fold differs: %+v", id, again)
		}
		if len(fig.Rows) > 0 {
			counted++
		}
	}
	if counted < 4 {
		t.Errorf("only %d fixture sessions carry usage; the comparison is thin", counted)
	}
	if files := e.spendFiles(t); len(files) != 5 {
		t.Errorf("spend files %v, want five session states and no ledger", files)
	}
}

// costState is the cost-state row Claude Code ends a run with.
type costState struct {
	Type         string  `json:"type"`
	TotalCostUSD float64 `json:"totalCostUSD"`
}

// lastCostState is the totalCostUSD of the last cost-state row of a file.
func lastCostState(t testing.TB, path string) float64 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	usd, found := 0.0, false
	for _, line := range bytes.Split(b, []byte("\n")) {
		var cs costState
		if json.Unmarshal(line, &cs) == nil && cs.Type == "cost-state" {
			usd, found = cs.TotalCostUSD, true
		}
	}
	if !found {
		t.Fatalf("%s has no cost-state row", path)
	}
	return usd
}

// TestSpendMatchesCostState: on the fork-and-compaction capture the
// session figure is Claude Code's own cumulative cost, for the parent and
// for the fork (which includes the parent's copied messages and the
// compaction's model call), to the micro-dollar.
func TestSpendMatchesCostState(t *testing.T) {
	e := newEnv(t)
	copyTree(t, fixtureProjects(t, "b1-fork-compact"), e.projects)
	for _, c := range []struct {
		id   string
		usd  float64
		want Micro
	}{
		{b1Parent, 0.00277701, 2777},
		{b1Fork, 0.00859823, 8598},
	} {
		path := e.session(b1Dir, c.id)
		if got := lastCostState(t, path); got != c.usd {
			t.Fatalf("%s: the fixture's cost-state is %v, want %v", c.id, got, c.usd)
		}
		fig := e.fold(t, path, noDay)
		if fig.Session != c.want || fig.Session != Micro(math.Round(c.usd*1e6)) || fig.Floor != 0 {
			t.Errorf("%s: session %d floor %q, want %d (cost-state %v)", c.id, fig.Session, fig.Floor, c.want, c.usd)
		}
	}
}

// step is one growth of a session's files: bytes appended to one file.
type step struct {
	rel  string // path under the projects dir
	data []byte
}

// cutSteps turns a session's files into appends that stop at every line
// boundary and once inside every line, file after file in the order they
// are read (main, subagent files, record).
func cutSteps(t testing.TB, projects string, rels []string) []step {
	t.Helper()
	var steps []step
	for _, rel := range rels {
		b, err := os.ReadFile(filepath.Join(projects, rel))
		if err != nil {
			t.Fatal(err)
		}
		for len(b) > 0 {
			n := bytes.IndexByte(b, '\n') + 1
			if n == 0 {
				n = len(b)
			}
			if half := n / 2; half > 0 {
				steps = append(steps, step{rel, b[:half]}, step{rel, b[half:n]})
			} else {
				steps = append(steps, step{rel, b[:n]})
			}
			b = b[n:]
		}
	}
	return steps
}

// TestSpendEqualsIndexAtEveryCut grows each fixture session cut by cut:
// every line boundary and a cut inside every line, of the main file, then
// of each subagent file, then of the model-calls record. At every cut a
// fold that resumes its state, a fold with no state and the session index
// give the same rows and the same cost, and the two folds the same day
// figure.
func TestSpendEqualsIndexAtEveryCut(t *testing.T) {
	src := newEnv(t)
	for _, name := range fixtureNames {
		copyTree(t, fixtureProjects(t, name), src.projects)
	}
	total := 0
	for id, ent := range indexEntries(t, src.projects) {
		dir := ent.ProjectDir
		rels := []string{filepath.Join(dir, id+".jsonl")}
		for _, f := range ent.SubagentFiles {
			rels = append(rels, filepath.Join(dir, id, "subagents", f.Name))
		}
		if ent.Calls != nil {
			rels = append(rels, filepath.Join(dir, id, "subagents", "model-calls", ent.Calls.Name))
		}
		e := newEnv(t)
		c := newClock()
		// the day the session's last row was written in, late
		day := time.Date(ent.LastTS.Year(), ent.LastTS.Month(), ent.LastTS.Day(), 23, 59, 0, 0, time.UTC)
		path := e.session(dir, id)
		for i, s := range cutSteps(t, src.projects, rels) {
			c.put(t, filepath.Join(e.projects, s.rel), string(s.data))
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("%s: step %d wrote no main file", id, i)
			}
			warm := e.fold(t, path, at(day))
			cold := e.cold(t, path, at(day))
			got := indexEntries(t, e.projects)[id]
			if !sameRows(warm.Rows, cold.Rows) || !sameRows(warm.Rows, got.Usage) {
				t.Fatalf("%s: step %d (%s +%d bytes): rows\n warm  %+v\n cold  %+v\n index %+v", id, i, filepath.Base(s.rel), len(s.data), sorted(warm.Rows), sorted(cold.Rows), sorted(got.Usage))
			}
			want, _ := tally.Cost(got.Usage)
			if warm.Session != want || cold.Session != want {
				t.Fatalf("%s: step %d: session warm %d cold %d index %d", id, i, warm.Session, cold.Session, want)
			}
			if warm.Day != cold.Day || warm.Date != cold.Date || warm.Floor != cold.Floor {
				t.Fatalf("%s: step %d: day warm %d %q floor %q, cold %d %q floor %q", id, i, warm.Day, warm.Date, warm.Floor, cold.Day, cold.Date, cold.Floor)
			}
			total++
		}
		// the whole session: nothing is left to read, and the figure stands
		full := e.fold(t, path, at(day))
		if !sameRows(full.Rows, ent.Usage) {
			t.Errorf("%s: after every cut the rows are %+v, want the index's %+v", id, sorted(full.Rows), sorted(ent.Usage))
		}
	}
	if total < 150 {
		t.Errorf("only %d cuts were compared", total)
	}
}

// TestSpendAtLeastIndexOnTailRead: where the index reads only a file's
// tail (a file over its read cap), spend reads all of it and counts at
// least as much.
func TestSpendAtLeastIndexOnTailRead(t *testing.T) {
	e := newEnv(t)
	c := newClock()
	path := e.session("-p", "s-1")
	var b strings.Builder
	for i := 0; i < 40; i++ {
		b.WriteString(asst(noon, "msg_"+string(rune('a'+i%26))+string(rune('a'+i/26)), modelA, use{in: 10, out: 100}))
	}
	c.put(t, path, b.String())
	ix, err := sessionindex.Open(sessionindex.Options{Dir: filepath.Join(t.TempDir(), "index"), ProjectsDir: e.projects, MaxRead: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Update(); err != nil {
		t.Fatal(err)
	}
	ent, ok := ix.Get("s-1")
	if !ok || !ent.TailRead || !ent.UsagePartial {
		t.Fatalf("the index did not tail-read: %+v", ent)
	}
	fig := e.fold(t, path)
	if fig.Floor != 0 || len(fig.Rows) != 1 || fig.Rows[0].Messages != 40 || fig.Rows[0].Output != 4000 {
		t.Fatalf("spend: %+v", fig)
	}
	if len(ent.Usage) != 1 || ent.Usage[0].Messages >= 40 || fig.Rows[0].Output < ent.Usage[0].Output {
		t.Errorf("index %+v, spend %+v: spend must hold at least the index's", ent.Usage, fig.Rows)
	}
}

// TestImportsStayNarrow: the package is linked into the hook, so what it
// imports from this module is a short list, and the session index (which
// it must agree with, not depend on) is not on it.
func TestImportsStayNarrow(t *testing.T) {
	const mod = "github.com/Panda-Taps-LLC/watchdeck/internal/"
	allowed := map[string]bool{"tally": true, "pricing": true, "transcript": true, "safeio": true, "osfile": true}
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		files++
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if rest, ok := strings.CutPrefix(p, mod); ok && !allowed[rest] {
				t.Errorf("%s imports %s", name, p)
			}
			if p == "regexp" || p == "text/template" || p == "html/template" || p == "net/http" {
				t.Errorf("%s imports %s", name, p)
			}
		}
	}
	if files < 7 {
		t.Errorf("%d source files read, want the package's seven", files)
	}
}

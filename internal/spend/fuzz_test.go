package spend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

// One execution of the fuzz target is kept cheap, because the CI job gives
// it 20 s: the three inputs together are at most fuzzMaxInput bytes, and
// they grow in at most fuzzMaxPieces pieces before the rest is written in
// one. The job also bounds minimization (-fuzzminimizetime=10x in ci.yml):
// about one input in four reaches code no other did (temp names, a random
// nonce), and by default each of those is shrunk for up to a minute.
const (
	fuzzMaxInput  = 32 << 10
	fuzzMaxPieces = 24
)

// fuzzSeeds are the main file, a subagent file and a model-calls record of
// a session, and a string of cut sizes.
func fuzzSeeds(f *testing.F) {
	add := func(main, sub, rec, cuts []byte) {
		if n := len(main) + len(sub) + len(rec); n > fuzzMaxInput {
			f.Fatalf("a seed of %d bytes is over the target's cap of %d and would be skipped", n, fuzzMaxInput)
		}
		f.Add(main, sub, rec, cuts)
	}
	read := func(parts ...string) []byte {
		b, err := os.ReadFile(filepath.Join(append([]string{"..", "transcript", "testdata"}, parts...)...))
		if err != nil {
			f.Fatal(err)
		}
		return b
	}
	fork := read("b1-fork-compact", "projects", b1Dir, b1Fork+".jsonl")
	rec := read("b1-fork-compact", "projects", b1Dir, b1Fork, "subagents", "model-calls", "calls.jsonl.record")
	canary := read("e2e-canary", "projects", "-Users-you-proj", "a9896c55-0b77-4f85-a0e0-9be2948b8aa6.jsonl")
	canarySub := read("e2e-canary", "projects", "-Users-you-proj", "a9896c55-0b77-4f85-a0e0-9be2948b8aa6", "subagents", "agent-a3033ade8c1d9c1a5.jsonl")
	add(fork, []byte(nil), rec, []byte{50, 7, 255, 31, 90})
	add(canary, canarySub, []byte(nil), []byte{255, 255, 3, 120})
	add(fork, canarySub, rec, []byte{9, 0, 3})
	rows := asst(noon, "msg_1", modelA, use{in: 5, out: 10}) +
		asst(noon, "msg_1", modelA, use{in: 5, out: 90, write: 20}) +
		asst(noon.Add(-48*3600e9), "msg_2", unpriced, use{in: 1, out: 1}) +
		`{"type":"assistant","message":{"id":"msg_3","model":"claude-opus-5","usage":{"input_tokens":3,"cache_creation_input_tokens":100,"cache_creation":{"ephemeral_1h_input_tokens":100}}}}` + "\n" +
		`{"type":"assistant","message":{"usage":{"input_tokens":-1}}}` + "\n" +
		"{broken \"usage\"\n" +
		asst(noon, "msg_1", modelA, use{in: 5, out: 10})
	add([]byte(rows), []byte(rows), []byte(call(noon, "1", modelA, "req_1", use{in: 9, out: 9})+call(noon, "2", unpriced, "req_1", use{in: 9, out: 19})), []byte{10, 3, 0})
	add([]byte("\n\n\r\n{}\n"), []byte(`{"type":"assistant","timestamp":"x","message":"usage"}`), []byte(`[1,"usage"]`+"\n"), []byte{0, 0})
	// A2 (the review of 2026-12-14): a later row of one message reports one
	// more cache write but moves all of them to the cheaper five-minute
	// lifetime, so the message's cost drops (tally.Add takes the larger
	// total with its split). A fold between the rows gives the ledger the
	// higher amount, and the ledger keeps it. The cut ends the first piece
	// inside the second row.
	split := func(write, m5, h1 int64) string {
		return jsonLine(map[string]any{"type": "assistant", "timestamp": noon.Format(time.RFC3339Nano), "message": map[string]any{
			"id": "msg_1", "model": modelA, "usage": map[string]any{
				"input_tokens": 1, "output_tokens": 1, "cache_creation_input_tokens": write,
				"cache_creation": map[string]any{"ephemeral_5m_input_tokens": m5, "ephemeral_1h_input_tokens": h1},
			},
		}})
	}
	r1, r2 := split(100000, 0, 100000), split(100001, 100001, 0)
	c := (len(r1) + 14) / 16 // the smallest piece 1+16c that holds the first row
	if c > 255 || 1+16*c >= len(r1)+len(r2) {
		f.Fatalf("the A2 seed's rows are %d and %d bytes: no cut ends inside the second", len(r1), len(r2))
	}
	add([]byte(r1+r2), nil, nil, []byte{byte(c)})
}

// FuzzSpendIncrementalEqualsCold: whatever a session's files hold and in
// whatever pieces they grow, a fold that resumes its state after every
// piece ends with the figure a single fold of the finished files gives:
// the same rows, the same session amount, the same floor, and a day amount
// at least as large (the ledger keeps a message's largest amount, and a
// later row can lower it). The three inputs are grown in turn, in pieces
// whose sizes come from cuts.
func FuzzSpendIncrementalEqualsCold(f *testing.F) {
	fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, main, sub, rec, cuts []byte) {
		if len(main)+len(sub)+len(rec) > fuzzMaxInput {
			t.Skip()
		}
		e := newEnv(t)
		c := newClock()
		path := e.session("-p", "s-1")
		files := []struct {
			path string
			data []byte
		}{{path, main}, {e.agent("-p", "s-1", "a1"), sub}, {e.calls("-p", "s-1"), rec}}
		// the main file exists from the start, as it does for a hook
		c.put(t, path, "")
		var warm Figure
		step := 0
		for grew := true; grew; {
			grew = false
			for i := range files {
				fl := &files[i]
				if len(fl.data) == 0 {
					continue
				}
				n := 1 + len(fl.data)/4
				if len(cuts) > 0 {
					n = 1 + int(cuts[step%len(cuts)])*16
				}
				step++
				if n > len(fl.data) {
					n = len(fl.data)
				}
				c.put(t, fl.path, string(fl.data[:n]))
				fl.data = fl.data[n:]
				grew = true
				var err error
				if warm, err = Fold(e.opts(), path); err != nil {
					t.Fatalf("warm fold: %v", err)
				}
				if step > fuzzMaxPieces {
					// enough pieces: the rest in one
					c.put(t, fl.path, string(fl.data))
					fl.data = nil
				}
			}
		}
		warm, err := Fold(e.opts(), path)
		if err != nil {
			t.Fatalf("last warm fold: %v", err)
		}
		cold, err := Fold(e.opts(stateDir(filepath.Join(t.TempDir(), "state"))), path)
		if err != nil {
			t.Fatalf("cold fold: %v", err)
		}
		if warm.Floor != cold.Floor || warm.Date != cold.Date {
			t.Fatalf("warm floor %q date %q, cold floor %q date %q", warm.Floor, warm.Date, cold.Floor, cold.Date)
		}
		// With as many model rows as a tally holds, which usage blocks were
		// turned away depends on the order the files were read in; below
		// that the two reads counted the same blocks.
		if len(cold.Rows) < tally.MaxRows && len(warm.Rows) < tally.MaxRows {
			if !sameRows(warm.Rows, cold.Rows) {
				t.Fatalf("rows\n warm %+v\n cold %+v", sorted(warm.Rows), sorted(cold.Rows))
			}
			// the rows are equal as a set; priced in one order they are
			// one amount (first-seen order may differ, and with it the
			// last bit of a float sum)
			w, _ := tally.Cost(sorted(warm.Rows))
			k, _ := tally.Cost(sorted(cold.Rows))
			if w != k || abs(warm.Session-cold.Session) > 1 {
				t.Fatalf("session warm %d cold %d (in one order %d and %d)", warm.Session, cold.Session, w, k)
			}
			// The ledger keeps the largest amount a message has had, and a
			// later row can lower a message's cost (the A2 seed), so a warm
			// day figure is never below a cold one, and can be above it.
			if warm.Day < cold.Day {
				t.Fatalf("day warm %d below cold %d", warm.Day, cold.Day)
			}
		}
		if strings.Contains(cold.Floor.String(), "deadline") || cold.Floor&(NoTranscript|Outside|Unreadable|DayIncomplete) != 0 {
			t.Fatalf("floor %q on a readable session with no deadline", cold.Floor)
		}
		// one more fold on the warm state dir changes nothing
		again, err := Fold(e.opts(), path)
		if err != nil || again.Session != warm.Session || again.Day != warm.Day {
			t.Fatalf("a fold with nothing new: %+v err %v, was %+v", again, err, warm)
		}
	})
}

func abs(n Micro) Micro {
	if n < 0 {
		return -n
	}
	return n
}

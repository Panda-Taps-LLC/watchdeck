package spend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The benchmarks measure what a hook call pays with a budget set. They
// write real files under a temp dir; the numbers are for the machine they
// run on (DESIGN section 21 records one run).

// benchRow is an assistant row of about 1.3 KB, the size of a real one.
func benchRow(i int, ts time.Time) string {
	return jsonLine(map[string]any{
		"type": "assistant", "timestamp": ts.UTC().Format(time.RFC3339Nano), "uuid": fmt.Sprintf("uuid-%d", i), "sessionId": "bench", "cwd": "/Users/you/proj", "version": "2.1.346",
		"message": map[string]any{"id": fmt.Sprintf("msg_%d", i), "role": "assistant", "model": modelA,
			"usage":   map[string]any{"input_tokens": 2, "output_tokens": 72 + i%50, "cache_read_input_tokens": 12539, "cache_creation_input_tokens": 100, "cache_creation": map[string]any{"ephemeral_1h_input_tokens": 100}},
			"content": []any{map[string]any{"type": "text", "text": strings.Repeat("reply ", 180)}}},
	})
}

// benchBlob is a tool result row of about 87 KB that carries no usage: the
// rows a reader skips with the byte test.
func benchBlob(ts time.Time) string {
	return jsonLine(map[string]any{
		"type": "user", "timestamp": ts.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": strings.Repeat("line of output\\n", 5400)}}},
	})
}

// benchSession writes a transcript of about size bytes: one blob row for
// every eight assistant rows.
func benchSession(b *testing.B, c *clock, path string, size int) (rows int) {
	b.Helper()
	var sb strings.Builder
	for sb.Len() < size {
		sb.WriteString(benchRow(rows, noon))
		rows++
		if rows%8 == 0 {
			sb.WriteString(benchBlob(noon))
		}
	}
	c.replace(b, path, sb.String())
	return rows
}

// BenchmarkFoldWarmTail is the common hook call: a session already folded,
// one tool result and one assistant row appended since, a day figure
// wanted. Each iteration appends and folds; only the fold is timed.
func BenchmarkFoldWarmTail(b *testing.B) {
	e := newEnv(b)
	c := newClock()
	path := e.session("-p", "s-1")
	n := benchSession(b, c, path, 4<<20)
	o := e.opts()
	if _, err := Fold(o, path); err != nil {
		b.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	mt := noon
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if _, err := f.WriteString(benchBlob(noon) + benchRow(n+i, noon)); err != nil {
			b.Fatal(err)
		}
		mt = mt.Add(time.Second)
		if err := os.Chtimes(path, mt, mt); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		fig, err := Fold(o, path)
		if err != nil || fig.Floor != 0 {
			b.Fatalf("%+v %v", fig, err)
		}
	}
}

// BenchmarkFoldUnchanged is a hook call that finds nothing new.
func BenchmarkFoldUnchanged(b *testing.B) {
	e := newEnv(b)
	c := newClock()
	path := e.session("-p", "s-1")
	benchSession(b, c, path, 1<<20)
	o := e.opts()
	if _, err := Fold(o, path); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Fold(o, path); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkFoldCold32MiB is a session of 32 MiB counted from its start:
// the first call for a session, and the one after its state was deleted.
func BenchmarkFoldCold32MiB(b *testing.B) {
	e := newEnv(b)
	c := newClock()
	path := e.session("-p", "s-1")
	benchSession(b, c, path, 32<<20)
	o := e.opts()
	if _, err := Fold(o, path); err != nil {
		b.Fatal(err)
	}
	state := e.stateFile(b, path)
	b.SetBytes(32 << 20)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if err := os.Remove(state); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, err := Fold(o, path); err != nil {
			b.Fatal(err)
		}
	}
}

// benchLedger times a fold that finds nothing new against a day ledger
// that already holds lines messages: the cost of reading the ledger.
func benchLedger(b *testing.B, lines int) {
	e := newEnv(b)
	c := newClock()
	path := e.session("-p", "s-1")
	c.put(b, path, benchRow(0, noon))
	o := e.opts()
	if _, err := Fold(o, path); err != nil {
		b.Fatal(err)
	}
	var sb strings.Builder
	for i := 0; i < lines; i++ {
		fmt.Fprintf(&sb, "%016x %d\n", idHash(fmt.Sprintf("msg_other_%d", i), modelA), 1000+i)
	}
	f, err := os.OpenFile(e.ledgerPath(noon), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := f.WriteString(sb.String()); err != nil {
		b.Fatal(err)
	}
	f.Close()
	fig, err := Fold(o, path)
	if err != nil || fig.Day < Micro(lines)*1000 {
		b.Fatalf("%+v %v", fig, err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Fold(o, path); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFoldLedger1000(b *testing.B)   { benchLedger(b, 1000) }
func BenchmarkFoldLedger10000(b *testing.B)  { benchLedger(b, 10000) }
func BenchmarkFoldLedger100000(b *testing.B) { benchLedger(b, 100000) }

// BenchmarkFold500SubagentFiles is a hook call in a session with 500
// subagent files, one of which grew.
func BenchmarkFold500SubagentFiles(b *testing.B) {
	e := newEnv(b)
	c := newClock()
	path := e.session("-p", "s-1")
	c.put(b, path, benchRow(0, noon))
	for i := 0; i < 500; i++ {
		c.put(b, e.agent("-p", "s-1", fmt.Sprintf("a%03d", i)), benchRow(1000+i, noon)+benchRow(2000+i, noon))
	}
	o := e.opts()
	if _, err := Fold(o, path); err != nil {
		b.Fatal(err)
	}
	grow := e.agent("-p", "s-1", "a250")
	f, err := os.OpenFile(grow, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	mt := noon
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if _, err := f.WriteString(benchRow(5000+i, noon)); err != nil {
			b.Fatal(err)
		}
		mt = mt.Add(time.Second)
		if err := os.Chtimes(grow, mt, mt); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		fig, err := Fold(o, path)
		if err != nil || fig.Floor != 0 {
			b.Fatalf("%+v %v", fig, err)
		}
	}
}

// BenchmarkFoldSweep500ProjectDirs is a prompt's call: the fold of one
// session plus the sweep's walk over 500 project dirs of ten sessions
// each, of which twenty changed today and are already counted.
func BenchmarkFoldSweep500ProjectDirs(b *testing.B) {
	e := newEnv(b)
	c := newClock()
	old := noon.Add(-72 * time.Hour)
	row := benchRow(0, old)
	for d := 0; d < 500; d++ {
		dir := filepath.Join(e.projects, fmt.Sprintf("-Users-you-proj-%03d", d))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			b.Fatal(err)
		}
		for s := 0; s < 10; s++ {
			p := filepath.Join(dir, fmt.Sprintf("%08d-0000-4000-8000-%012d.jsonl", d, s))
			if err := os.WriteFile(p, []byte(row), 0o600); err != nil {
				b.Fatal(err)
			}
			if err := os.Chtimes(p, old, old); err != nil {
				b.Fatal(err)
			}
		}
	}
	for s := 0; s < 20; s++ {
		c.put(b, e.session(fmt.Sprintf("-Users-you-proj-%03d", s*20), fmt.Sprintf("today-%d", s)), benchRow(100+s, noon))
	}
	path := e.session("-Users-you-proj-000", "today-0")
	o := e.opts(withSweep)
	fig, err := Fold(o, path)
	if err != nil || fig.Floor != 0 {
		b.Fatalf("%+v %v", fig, err)
	}
	if n := e.states(b); n != 20 {
		b.Fatalf("%d sessions folded, want the 20 of today", n)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Fold(o, path); err != nil {
			b.Fatal(err)
		}
	}
}

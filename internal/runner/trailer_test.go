package runner

import (
	"bytes"
	"strings"
	"testing"
)

// With several --skill flags the effective policy is the intersection, so
// widening one skill alone changes nothing; the trailer must name each
// (review 2026-10-14).
func TestTrailerNamesEverySkill(t *testing.T) {
	var buf bytes.Buffer
	writeTrailer(&buf, &Policy{Skills: []string{"alpha", "beta"}, Hash: "deadbeef"}, 1)
	out := buf.String()
	for _, want := range []string{"watchdeck allow alpha ", "watchdeck allow beta "} {
		if !strings.Contains(out, want) {
			t.Errorf("trailer lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "every skill") {
		t.Errorf("trailer does not say every named skill needs the grant:\n%s", out)
	}

	buf.Reset()
	writeTrailer(&buf, &Policy{Skills: []string{"alpha"}, Hash: "deadbeef"}, 1)
	if out := buf.String(); !strings.Contains(out, "Widen: watchdeck allow alpha --network all") || strings.Contains(out, "every skill") {
		t.Errorf("single-skill trailer changed:\n%s", out)
	}
}

// TestTrailerExecAdvice: when exec is a list, the trailer's advice is the
// one that works. It names `allow <skill> --exec` with the real program;
// says a program in, or leading into, a place the script may write is
// ignored, a venv's python3 included, and how to find what that link
// points to; that a framework build of Python also starts Python.app,
// whose refusal reads as a posix_spawn error (TestRunExecVenvFrameworkPython);
// and that a pyenv or asdf shim is a script running the tool's own helpers,
// so the real interpreter is the entry to list. It no longer sends anyone
// to list a shim's first line.
func TestTrailerExecAdvice(t *testing.T) {
	var buf bytes.Buffer
	pol := &Policy{Skills: []string{"pdf"}, Hash: "deadbeef"}
	pol.Effective.Exec = []string{"/usr/bin/python3"}
	writeTrailer(&buf, pol, 126)
	out := buf.String()
	for _, want := range []string{
		"watchdeck allow pdf --exec <absolute path of the real program>",
		"the working directory, a temp dir or a write grant is ignored",
		"a venv's python3 too",
		`realpath "$(command -v python3)"`,
		"a posix_spawn error",
		"a framework build of Python",
		"Resources/Python.app/Contents/MacOS/Python under its Versions/3.X directory",
		"pyenv which python3",
		"asdf which python3",
		"runs the tool's own helpers",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("trailer lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "first line names") {
		t.Errorf("trailer still asks for the shim's first line:\n%s", out)
	}
	// Exec unrestricted: no exec advice at all.
	buf.Reset()
	pol.Effective.ExecAny = true
	writeTrailer(&buf, pol, 1)
	if strings.Contains(buf.String(), "--exec") {
		t.Errorf("exec advice with exec any:\n%s", buf.String())
	}
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionsListsCodex(t *testing.T) {
	src, err := filepath.Abs("../../internal/codexlog/testdata/home")
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t)
	if err := os.CopyFS(filepath.Join(e.home, ".codex"), os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	var out, errb strings.Builder
	if code := cmdSessions(nil, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if n := strings.Count(out.String(), "[codex]"); n != 3 || !strings.Contains(out.String(), "do the lab") {
		t.Fatalf("%d codex rows:\n%s", n, out.String())
	}
}

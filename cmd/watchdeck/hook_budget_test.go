package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestHookBudgetThroughBinary: the built binary finds the transcript under
// Claude Code's projects dir (hook.Env.ProjectsDir from the host paths),
// stops a session over its cap with the captured shape, and writes one
// budget record and no decision record. Without a budget the same call is
// silent and leaves no spend state.
func TestHookBudgetThroughBinary(t *testing.T) {
	const sid = "22222222-2222-4222-8222-222222222222"
	// read the fixture before newTestEnv moves the working directory
	b, err := os.ReadFile(filepath.Join("..", "..", "internal", "transcript", "testdata", "b1-fork-compact", "projects", "-Users-you-proj", sid+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	bin := testBinary(t)
	e := newTestEnv(t)
	hp, _, err := hostPaths()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(hp.ClaudeProjectsDir(), "-Users-you-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(dir, sid+".jsonl")
	if err := os.WriteFile(transcript, b, 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{
		"session_id": sid, "tool_use_id": "toolu_b", "transcript_path": transcript, "cwd": e.proj,
		"permission_mode": "default", "hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": "git status"},
	})
	if err != nil {
		t.Fatal(err)
	}
	run := func() string {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "hook")
		cmd.Stdin = strings.NewReader(string(payload))
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}

	if got := run(); got != "" {
		t.Fatalf("without a budget: %s", got)
	}
	if _, err := os.Stat(filepath.Join(hp.StateDir, "spend")); !os.IsNotExist(err) {
		t.Fatalf("spend state without a budget: %v", err)
	}

	if err := os.MkdirAll(hp.ConfigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hp.ConfigDir, "overrides.yaml"), []byte("version: 2\nbudget: {session: 0.005}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := run()
	var o struct {
		Continue   *bool  `json:"continue"`
		StopReason string `json:"stopReason"`
		Specific   struct {
			Decision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(got), &o); err != nil {
		t.Fatalf("%v: %s", err, got)
	}
	if o.Continue == nil || *o.Continue || o.Specific.Decision != "deny" || !strings.Contains(o.StopReason, "$0.005 spend budget") {
		t.Fatalf("stop: %s", got)
	}
	log, err := os.ReadFile(e.activityPath())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `"kind":"budget"`) || !strings.Contains(lines[0], `"event":"stop"`) {
		t.Fatalf("activity log:\n%s", log)
	}
}

package hook

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/lifecycle"
)

// waitStep is one payload and what the session then waits for ("" nothing).
// The payloads are those Claude Code 2.1.358 sent, in their order, in
// interactive sessions against a local stand-in for the API (2027-01-02).
type waitStep struct{ name, payload, want string }

func runWaits(t *testing.T, steps []waitStep) lifecycle.Store {
	t.Helper()
	f := newFx(t)
	st, _ := lifecycleStore(t)
	f.env.Lifecycle = st
	f.env.ActivityPath = filepath.Join(t.TempDir(), "activity.jsonl")
	for i, s := range steps {
		var out bytes.Buffer
		p := `{"session_id":"s1","cwd":"/Users/you/proj",` + s.payload + `}`
		if code := Run(strings.NewReader(p), &out, f.env); code != 0 || out.Len() != 0 {
			t.Fatalf("%d %s: exit %d, stdout %q", i, s.name, code, out.String())
		}
		w, ok := st.Waits()["s1"]
		got := w.Kind
		if w.Tool != "" {
			got += " " + w.Tool
		}
		if w.Agent {
			got += " agent"
		}
		if got != s.want || ok != (s.want != "") {
			t.Fatalf("%d %s: waits for %q, want %q", i, s.name, got, s.want)
		}
	}
	if _, err := os.Stat(f.env.ActivityPath); !os.IsNotExist(err) {
		t.Fatal("a wait wrote the activity log")
	}
	return st
}

func TestWaitEvents(t *testing.T) {
	const (
		prompt  = `"hook_event_name":"UserPromptSubmit","prompt":"PROMPT-TEXT"`
		pre     = `"hook_event_name":"PreToolUse","tool_name":"Read","tool_use_id":"t1","tool_input":{"file_path":"/x"}`
		perm    = `"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"COMMAND-TEXT"}`
		note    = `"hook_event_name":"Notification","message":"MESSAGE-TEXT","notification_type":"permission_prompt"`
		stop    = `"hook_event_name":"Stop","stop_hook_active":false,"last_assistant_message":"ANSWER-TEXT","background_tasks":[],"session_crons":[]`
		failure = `"hook_event_name":"StopFailure","error":"unknown","last_assistant_message":"ANSWER-TEXT"`
		agPre   = `"agent_id":"a1","agent_type":"general-purpose","hook_event_name":"PreToolUse","tool_name":"Read","tool_use_id":"t2","tool_input":{"file_path":"/x"}`
		agPerm  = `"agent_id":"a1","agent_type":"general-purpose","hook_event_name":"PermissionRequest","tool_name":"Write","tool_input":{"file_path":"/x"}`
		stopBg  = `"hook_event_name":"Stop","background_tasks":[{"id":"%","type":"%T","status":"running","command":"COMMAND-TEXT","description":"d"}]`
	)
	bg := func(id, typ string) string {
		return strings.NewReplacer("%T", typ, "%", id).Replace(stopBg)
	}
	t.Run("permission", func(t *testing.T) {
		st := runWaits(t, []waitStep{
			{"prompt", prompt, ""}, {"call", pre, ""}, {"ask", perm, "permission Bash"}, {"still open", note, "permission Bash"},
			{"the next call", pre, ""}, {"turn ends", stop, "instruction"}, {"prompt", prompt, ""}, {"API error", failure, "error"},
			{"prompt", prompt, ""}, {"ended too early, mended", note, "permission"},
			{"end", `"hook_event_name":"SessionEnd","reason":"other"`, ""},
		})
		_ = st
	})
	t.Run("question and plan", func(t *testing.T) {
		runWaits(t, []waitStep{
			{"question", `"hook_event_name":"PermissionRequest","tool_name":"AskUserQuestion","tool_input":{}`, "question"},
			{"answered", `"hook_event_name":"PreToolUse","tool_name":"ExitPlanMode","tool_use_id":"t3","tool_input":{}`, ""},
			{"plan", `"hook_event_name":"PermissionRequest","tool_name":"ExitPlanMode","tool_input":{"plan":"PLAN-TEXT"}`, "plan"},
		})
	})
	t.Run("subagent", func(t *testing.T) {
		runWaits(t, []waitStep{
			{"call", agPre, ""}, {"ask", agPerm, "permission Write agent"},
			{"the turn ends, the agent still asks", bg("a1", "subagent"), "permission Write agent"},
			{"a task report starts a turn", prompt, "permission Write agent"},
			{"the agent goes on", agPre, ""},
			{"the agent works, Claude will come back", bg("a1", "subagent"), ""},
			{"ask", agPerm, "permission Write agent"}, {"the agent was stopped", stop, "instruction"},
		})
	})
	t.Run("a background shell", func(t *testing.T) {
		runWaits(t, []waitStep{{"a dev server runs on", bg("b1", "shell"), "instruction"}})
	})
	t.Run("other notification", func(t *testing.T) {
		runWaits(t, []waitStep{{"idle", `"hook_event_name":"Notification","notification_type":"idle_prompt"`, ""}})
	})
}

// TestWaitStoresNoText: of these events only the kind, the tool's name and
// the two paths reach the disk.
func TestWaitStoresNoText(t *testing.T) {
	for _, p := range []string{
		`"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"SECRET-TEXT"}`,
		`"hook_event_name":"Notification","notification_type":"permission_prompt","message":"SECRET-TEXT"`,
		`"hook_event_name":"Stop","last_assistant_message":"SECRET-TEXT","background_tasks":[{"id":"b","type":"shell","status":"running","command":"SECRET-TEXT"}]`,
		`"hook_event_name":"StopFailure","error":"SECRET-TEXT"`,
	} {
		f := newFx(t)
		st, state := lifecycleStore(t)
		f.env.Lifecycle = st
		Run(strings.NewReader(`{"session_id":"s1",`+p+`}`), &bytes.Buffer{}, f.env)
		n := 0
		_ = filepath.WalkDir(state, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				n++
				if b, _ := os.ReadFile(path); bytes.Contains(b, []byte("SECRET-TEXT")) {
					t.Errorf("%s holds event text: %s", path, b)
				}
			}
			return nil
		})
		if n != 1 {
			t.Errorf("%d files written for %s", n, p)
		}
	}
}

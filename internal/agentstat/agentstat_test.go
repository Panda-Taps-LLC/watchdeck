package agentstat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/lifecycle"
)

func at(s string) func() time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return func() time.Time { return t }
}

func say(s Session) string {
	out := s.State()
	if s.Wait != nil {
		out += " " + s.Wait.Kind
		if s.Wait.Tool != "" {
			out += ":" + s.Wait.Tool
		}
		if s.Wait.Agent {
			out += " agent"
		}
	}
	return out
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A real session with a permission prompt, seen after each of its events.
func TestCopilotStateAfterEachEvent(t *testing.T) {
	b, err := os.ReadFile("testdata/copilot-permission.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	dir := filepath.Join(home, "session-state", "s1")
	write(t, filepath.Join(dir, "workspace.yaml"), "id: s1\ncwd: /p/app\nbranch: main\nname: do it please\ncreated_at: 2027-01-02T21:27:06.156Z\n")
	write(t, filepath.Join(dir, "inuse.77.lock"), "77")
	r := New(Options{CopilotDir: home, Now: at("2027-01-02T21:30:00Z")})
	running := true
	r.alive = func(pid int) bool { return pid == 77 && running }
	var got []string
	var text, sig string
	lines := strings.SplitAfter(strings.TrimSpace(string(b)), "\n")
	for _, l := range lines {
		text += l
		write(t, filepath.Join(dir, "events.jsonl"), text)
		var e struct{ Type string }
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatal(err)
		}
		changed := r.Sig() != sig
		ss := r.List()
		sig = r.Sig()
		if len(ss) != 1 {
			t.Fatalf("after %s: %d sessions", e.Type, len(ss))
		}
		if s := say(ss[0]); len(got) == 0 || !strings.HasSuffix(got[len(got)-1], "= "+s) {
			if got = append(got, e.Type+" = "+s); !changed {
				t.Errorf("%s: Sig did not change", e.Type)
			}
		}
	}
	want := []string{
		"session.start = idle",
		"user.message = live",
		"permission.requested = live permission:bash",
		"permission.completed = live",
		"assistant.turn_end = idle instruction",
		"assistant.turn_start = live",
		"assistant.turn_end = idle instruction",
		"session.shutdown = idle",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("states:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
	s := r.List()[0]
	if s.Cwd != "/p/app" || s.Title != "do it please" || s.Branch != "main" || s.Model != "fake" || s.Harness != Copilot {
		t.Errorf("session = %+v", s)
	}
	// A killed Copilot leaves its lock file; its process tells.
	running = false
	if s := r.List()[0]; s.State() != lifecycle.Ended || s.Wait != nil {
		t.Errorf("process gone: %s", say(s))
	}
}

func TestCopilotTail(t *testing.T) {
	ev := func(typ, rest string) string {
		return `{"type":"` + typ + `","timestamp":"2027-01-02T10:00:00Z"` + rest + "}\n"
	}
	ask := ev("tool.execution_start", `,"data":{"toolCallId":"q","toolName":"ask_user"}`)
	user := ev("user.message", "")
	for name, c := range map[string]struct{ log, want string }{
		"question":          {user + ask, "true question"},
		"question answered": {user + ask + ev("tool.execution_complete", `,"data":{"toolCallId":"q"}`), "true"},
		"plan":              {user + ev("tool.execution_start", `,"data":{"toolCallId":"p","toolName":"exit_plan_mode"}`), "true plan"},
		"interrupted":       {user + ask + ev("abort", ""), "false instruction"},
		"error stays":       {user + ev("session.error", "") + ev("assistant.turn_end", ""), "false error"},
		"subagent ends":     {user + ev("assistant.turn_end", `,"agentId":"a1"`), "true"},
		"subagent asks":     {user + ev("permission.requested", `,"agentId":"a1","data":{"requestId":"r","permissionRequest":{"kind":"write"}}`), "true permission agent"},
		"resumed":           {user + ev("session.shutdown", "") + ev("session.resume", ""), "false"},
		"half a line":       {user + ask[:40], "true"},
		"long log":          {ask + strings.Repeat(ev("assistant.message", ""), maxTail/50) + user, "true"},
	} {
		n := copilotTail(strings.NewReader(c.log), int64(len(c.log)))
		got := fmt.Sprint(n.working)
		if n.wait != nil {
			got += " " + n.wait.Kind
			if n.wait.Agent {
				got += " agent"
			}
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestOldWaitAndNoTranscripts(t *testing.T) {
	home, status := t.TempDir(), t.TempDir()
	dir := filepath.Join(home, "session-state", "s1")
	write(t, filepath.Join(dir, "workspace.yaml"), "cwd: /p\n")
	write(t, filepath.Join(dir, "inuse.77.lock"), "77")
	write(t, filepath.Join(dir, "events.jsonl"), `{"type":"assistant.turn_end","timestamp":"2027-01-01T01:00:00Z"}`+"\n")
	write(t, filepath.Join(status, "ses_1.json"), `{"pid":77,"title":"secret plan","cwd":"/q","state":"working"}`)
	write(t, filepath.Join(status, "bad.json"), `{`)
	if err := os.Symlink(filepath.Join(status, "ses_1.json"), filepath.Join(status, "ses_2.json")); err != nil {
		t.Fatal(err)
	}
	o := Options{CopilotDir: home, OpencodeDir: status, Now: at("2027-01-02T01:00:00Z")}
	r := New(o)
	r.alive = func(int) bool { return true }
	ss := r.List()
	if len(ss) != 2 || say(ss[0]) != "idle" || say(ss[1]) != "live" {
		t.Errorf("sessions = %+v", ss)
	}
	o.NoTranscripts = true
	r = New(o)
	r.alive = func(int) bool { return true }
	if ss = r.List(); len(ss) != 1 || ss[0].Harness != Opencode || ss[0].Title != "" {
		t.Errorf("without transcripts: %+v", ss)
	}
}

func TestAlive(t *testing.T) {
	if !alive(os.Getpid()) || alive(0) || alive(-1) {
		t.Error("alive is wrong about this process, 0 or -1")
	}
	c := exec.Command(os.Args[0], "-test.run=^$")
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	if alive(c.Process.Pid) {
		t.Error("a process that exited is alive")
	}
}

// pluginRunner feeds the plugin the events of cases.json, one per line, and
// prints the status files after each.
const pluginRunner = `import { readFileSync, readdirSync } from "node:fs";
import { Watchdeck } from "./watchdeck.mjs";
const dir = process.argv[2];
const hooks = await Watchdeck({});
for (const event of JSON.parse(readFileSync("events.json", "utf8"))) {
  await hooks.event({ event });
  console.log(JSON.stringify(readdirSync(dir).sort().map((n) => [n, JSON.parse(readFileSync(dir + "/" + n, "utf8"))])));
}
`

func TestOpencodePlugin(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatalf("node is not on PATH under CI: %v", err)
		}
		t.Skipf("node not on PATH: %v", err)
	}
	type step struct{ typ, props, want string }
	steps := []step{
		{"session.created", `{"sessionID":"ses_1","info":{"id":"ses_1","title":"new","directory":"/p","time":{"created":1000}}}`, ""},
		{"session.status", `{"sessionID":"ses_1","status":{"type":"busy"}}`, "working"},
		{"permission.asked", `{"id":"per_1","sessionID":"ses_1","permission":"bash","patterns":["PRIVATE"],"metadata":{"command":"PRIVATE"}}`, "waiting permission bash"},
		{"permission.replied", `{"sessionID":"ses_1","requestID":"per_1","reply":"once"}`, "working"},
		{"session.created", `{"sessionID":"ses_2","info":{"id":"ses_2","parentID":"ses_1","title":"sub","directory":"/p"}}`, "working"},
		{"question.asked", `{"id":"que_1","sessionID":"ses_2","questions":[{"question":"PRIVATE"}]}`, "waiting question agent"},
		{"question.rejected", `{"sessionID":"ses_2","requestID":"que_1"}`, "working"},
		{"session.status", `{"sessionID":"ses_2","status":{"type":"idle"}}`, "working"},
		{"session.status", `{"sessionID":"ses_1","status":{"type":"retry","message":"PRIVATE"}}`, "working"},
		{"session.error", `{"sessionID":"ses_1","error":{"name":"APIError","data":{"message":"PRIVATE"}}}`, "waiting error"},
		{"session.status", `{"sessionID":"ses_1","status":{"type":"idle"}}`, "waiting error"},
		{"session.status", `{"sessionID":"ses_1","status":{"type":"busy"}}`, "working"},
		{"session.error", `{"sessionID":"ses_1","error":{"name":"MessageAbortedError"}}`, "waiting instruction"},
		{"session.idle", `{"sessionID":"ses_1"}`, "waiting instruction"},
		{"message.part.updated", `{"part":{"sessionID":"ses_1","text":"PRIVATE"}}`, "waiting instruction"},
		{"session.status", `{"sessionID":"../../x","status":{"type":"busy"}}`, "waiting instruction"},
		{"session.deleted", `{"sessionID":"ses_1","info":{"id":"ses_1"}}`, ""},
	}
	var events []map[string]any
	for _, s := range steps {
		events = append(events, map[string]any{"type": s.typ, "properties": json.RawMessage(s.props)})
	}
	in, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	status := filepath.Join(dir, `state "quoted"`, "opencode")
	write(t, filepath.Join(dir, "watchdeck.mjs"), Plugin(status))
	write(t, filepath.Join(dir, "run.mjs"), pluginRunner)
	write(t, filepath.Join(dir, "events.json"), string(in))
	cmd := exec.Command(node, "run.mjs", status)
	cmd.Dir, cmd.Env = dir, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, stderr.String())
	}
	if bytes.Contains(out, []byte("PRIVATE")) {
		t.Errorf("the plugin stored a command, a question or an error text:\n%s", out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != len(steps) {
		t.Fatalf("%d lines for %d events", len(lines), len(steps))
	}
	for i, l := range lines {
		var files [][2]json.RawMessage
		if err := json.Unmarshal([]byte(l), &files); err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, f := range files {
			var o opencodeFile
			if string(f[0]) != `"ses_1.json"` || json.Unmarshal(f[1], &o) != nil || o.PID <= 0 || o.Cwd != "/p" || o.Title != "new" || o.Created != 1000 {
				t.Fatalf("event %d: file %s = %s", i, f[0], f[1])
			}
			got = strings.TrimSpace(strings.Join([]string{o.State, o.Kind, o.Tool}, " "))
			if o.Agent {
				got += " agent"
			}
		}
		if got != steps[i].want {
			t.Errorf("after %d %s: %q, want %q", i, steps[i].typ, got, steps[i].want)
		}
	}
	if fi, err := os.Stat(status); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("status dir: %v %v", fi, err)
	}
}

func TestPluginInstallAndUninstall(t *testing.T) {
	cfg, status := filepath.Join(t.TempDir(), "opencode"), t.TempDir()
	p := PluginPath(cfg)
	if ok, err := UninstallPlugin(cfg, status); ok || err != nil {
		t.Fatalf("nothing there: %v %v", ok, err)
	}
	if ok, err := InstallPlugin(cfg, status); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := InstallPlugin(cfg, status); ok || err != nil {
		t.Fatalf("second install: %v %v", ok, err)
	}
	write(t, p, pluginMark+" of an older version\n")
	if in, cur, err := PluginState(cfg, status); !in || cur || err != nil {
		t.Fatal(in, cur, err)
	}
	if ok, err := InstallPlugin(cfg, status); !ok || err != nil {
		t.Fatal(ok, err)
	}
	write(t, filepath.Join(status, "ses_1.json"), "{}")
	if ok, err := UninstallPlugin(cfg, status); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if left, _ := os.ReadDir(status); len(left) != 0 {
		t.Errorf("records left: %v", left)
	}
	// Somebody else's file of that name is neither replaced nor deleted.
	write(t, p, "export const Mine = 1\n")
	if _, err := InstallPlugin(cfg, status); !errors.Is(err, ErrNotOurs) {
		t.Errorf("install over a stranger: %v", err)
	}
	if _, err := UninstallPlugin(cfg, status); !errors.Is(err, ErrNotOurs) {
		t.Errorf("uninstall of a stranger: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "export const Mine = 1\n" {
		t.Errorf("the stranger's file is now %q", b)
	}
}

package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexInstallAndUninstall(t *testing.T) {
	const theirs = `{
  "description": "mine",
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "/x/other hook"
          }
        ]
      }
    ],
    "Stop": []
  }
}
`
	for name, before := range map[string]string{"no file": "", "their hooks": theirs} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "codex", "hooks.json")
			if before != "" {
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(before), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ch, err := CodexInstall(p, "/opt/a b/watchdeck")
			if err != nil || len(ch.Added) != 1 || (ch.Backup == "") != (before == "") {
				t.Fatalf("install: %+v %v", ch, err)
			}
			st, err := CodexInspect(p)
			if err != nil || st.Count != 1 || st.Command != "'/opt/a b/watchdeck' hook --harness codex" || CodexBinary(st.Command) != "/opt/a b/watchdeck" {
				t.Fatalf("status: %+v %v", st, err)
			}
			b, _ := os.ReadFile(p)
			if before != "" && strings.Index(string(b), "/x/other") > strings.Index(string(b), "watchdeck") {
				t.Fatalf("our group moved theirs:\n%s", b)
			}
			if ch, err := CodexInstall(p, "/opt/a b/watchdeck"); err != nil || ch.Changed() {
				t.Fatalf("second install: %+v %v", ch, err)
			}
			if ch, err := CodexInstall(p, "/new/watchdeck"); err != nil || len(ch.Updated) != 1 || len(ch.Added) != 0 {
				t.Fatalf("moved binary: %+v %v", ch, err)
			}
			if ch, err := CodexUninstall(p, false); err != nil || len(ch.Removed) != 1 {
				t.Fatalf("plan: %+v %v", ch, err)
			}
			if ch, err := CodexUninstall(p, true); err != nil || len(ch.Removed) != 1 {
				t.Fatalf("uninstall: %+v %v", ch, err)
			}
			want := before
			if want == "" {
				want = "{}\n"
			}
			if b, _ := os.ReadFile(p); string(b) != want {
				t.Fatalf("after uninstall:\n%s\nwant:\n%s", b, want)
			}
		})
	}
}

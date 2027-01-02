package sessionsapi

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/agentstat"
	"github.com/Panda-Taps-LLC/watchdeck/internal/lifecycle"
)

// An opencode session is listed by its state alone, counts as waiting, and
// the page hears of a change within the watch period.
func TestCatalogListsStatusOnlySessions(t *testing.T) {
	e := newEnv(t, envOpts{})
	dir := agentstat.StatusDir(e.paths.StateDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(rest string) {
		t.Helper()
		b := fmt.Sprintf(`{"pid":%d,"cwd":%q,"title":"fix it","model":"m1","updated":%d,%s}`, os.Getpid(), filepath.Join(e.home, "work"), time.Now().UnixMilli(), rest)
		if err := os.WriteFile(filepath.Join(dir, "ses_1.json"), []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(`"state":"working"`)
	e.cat.Refresh(false)
	find := func() *Row {
		for _, r := range e.list(t, "").Sessions {
			if r.ID == "ses_1" {
				return &r
			}
		}
		return nil
	}
	r := find()
	if r == nil || r.Harness != "opencode" || !r.StatusOnly || r.State != StateLive || r.Waiting != nil || r.Project != "~/work" || r.Title != "fix it" {
		t.Fatalf("working: %+v", r)
	}
	put(fmt.Sprintf(`"state":"waiting","kind":"permission","tool":"bash","since":%d`, time.Now().UnixMilli()))
	e.cat.Refresh(false)
	if r = find(); r.Waiting == nil || r.Waiting.Kind != lifecycle.WaitPermission || r.Waiting.Tool != "bash" || e.cat.Waiting() != 1 {
		t.Fatalf("waiting: %+v, count %d", r, e.cat.Waiting())
	}
}

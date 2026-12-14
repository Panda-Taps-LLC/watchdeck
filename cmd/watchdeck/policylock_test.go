package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
)

// holdPolicyLock takes the policy file's lock (policy.Update) and keeps it
// until the returned function is called. Just before the lock is given up
// the holder raises the session cap to 9.00 and saves, as a budget writer
// would; the returned function returns once that write is done.
func holdPolicyLock(t *testing.T, path string) (release func()) {
	t.Helper()
	held, free, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, _, err := policy.Update(path, func(f *policy.File) (bool, error) {
			close(held)
			<-free
			return policy.Apply(f, policy.Edit{SetBudget: &manifest.Budget{SessionMicro: 9_000_000}})
		})
		done <- err
	}()
	select {
	case <-held:
	case err := <-done:
		t.Fatalf("the lock was not taken: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the lock was not taken in 5 s")
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			close(free)
			if err := <-done; err != nil {
				t.Errorf("holder: %v", err)
			}
		})
	}
	t.Cleanup(release)
	return release
}

// waitsForPolicyLock runs write while another writer holds the policy
// file's lock: write must not return while the lock is held, and must
// return within 5 s once it is free. It returns write's exit code.
func waitsForPolicyLock(t *testing.T, path string, write func() int) int {
	t.Helper()
	release := holdPolicyLock(t, path)
	done := make(chan int, 1)
	go func() { done <- write() }()
	select {
	case code := <-done:
		t.Fatalf("the writer did not wait for the policy lock (exit %d while it was held)", code)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	select {
	case code := <-done:
		return code
	case <-time.After(5 * time.Second):
		t.Fatal("the writer did not finish after the lock was free")
	}
	return -1
}

// budgetFile writes a user policy file with a 5.00 session budget.
func budgetFile(t *testing.T, e testEnv) string {
	t.Helper()
	path := filepath.Join(e.cfg, "watchdeck", "overrides.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("version: 2\nbudget:\n  session: 5.00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestAllowWaitsForThePolicyLock (Plan 11, review of T2): `allow` writes
// the user policy file under the lock the budget writers hold, and loads
// the file only once it has the lock. So a budget change that lands while
// `allow` is waiting is still in the file after the grant is written.
func TestAllowWaitsForThePolicyLock(t *testing.T) {
	e := newTestEnv(t)
	path := budgetFile(t, e)
	if code := waitsForPolicyLock(t, path, func() int { return cmdAllow([]string{"docx", "--network", "all"}) }); code != 0 {
		t.Fatalf("allow exit %d", code)
	}
	f, _, err := policy.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.Budget == nil || f.Budget.SessionMicro != 9_000_000 {
		t.Errorf("the budget change made while allow waited is gone: %+v", f.Budget)
	}
	if n := f.SkillOverrides().Skills["docx"].Network; n == nil || *n != manifest.NetAll {
		t.Errorf("the grant was not written: %+v", f.SkillOverrides().Skills)
	}
}

// TestMCPWrapWritesThePolicyUnderTheLock: `mcp wrap` shows a preview and
// asks before it writes, so it cannot hold the lock from its first load.
// At the write it takes the lock, loads the file again and puts its one
// subject into that file: a budget change made since the preview stays.
func TestMCPWrapWritesThePolicyUnderTheLock(t *testing.T) {
	e, _, _, bin := mcpTestEnv(t)
	path := budgetFile(t, e)
	code := waitsForPolicyLock(t, path, func() int {
		code, _, _ := call(t, mcpCmd, "wrap", "canary", "--yes", "--binary", bin)
		return code
	})
	if code != 0 {
		t.Fatalf("wrap exit %d", code)
	}
	f, _, err := policy.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.Budget == nil || f.Budget.SessionMicro != 9_000_000 {
		t.Errorf("the budget change made while wrap waited is gone: %+v", f.Budget)
	}
	found := false
	for _, s := range f.Subjects {
		if s.Kind == manifest.KindMCP && s.Name == "canary" && s.Launch != nil && s.Launch.Sandbox {
			found = true
		}
	}
	if !found {
		t.Errorf("the launch subject was not written: %+v", f.Subjects)
	}
}

// TestPolicySaveCallers: outside internal/policy, exactly one place saves
// a policy file by hand, rulebook's write of a project's file; every write
// of the user policy file goes through policy.Update and so holds its
// lock. A new policy.Save call elsewhere would bring back the lost update
// the review of T2 measured (7 budget extras of 30).
func TestPolicySaveCallers(t *testing.T) {
	root := filepath.Join("..", "..")
	var found []string
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "internal/policy/") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, line := range strings.Split(string(b), "\n") {
				code, _, _ := strings.Cut(line, "//")
				if strings.Contains(code, "policy.Save(") || strings.Contains(code, "= policy.Save") {
					found = append(found, rel)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(found) != 1 || found[0] != "internal/rulebook/apply.go" {
		t.Fatalf("policy.Save is called by hand in %v; want only internal/rulebook/apply.go (a project's file). Write the user policy file through policy.Update", found)
	}
}

package rulebook

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
)

// holdPolicyLock takes the policy file's lock (policy.Update) and keeps it
// until the returned function is called; that function returns once the
// lock is free again. Nothing is written while it is held.
func holdPolicyLock(t *testing.T, path string) (release func()) {
	t.Helper()
	held, free, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, _, err := policy.Update(path, func(*policy.File) (bool, error) {
			close(held)
			<-free
			return false, nil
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

// TestRulebookWritersWaitForThePolicyLock (Plan 11, review of T2): every
// rulebook write of the user policy file goes through editPolicy, and
// editPolicy holds the lock the budget writers hold (policy.Update). So
// while another writer is between its load and its save, a rulebook writer
// waits, then works on the file that writer left; it never saves over it.
func TestRulebookWritersWaitForThePolicyLock(t *testing.T) {
	in := Input{Paths: testEnv(t)}
	path := in.Paths.OverridesFile()
	if _, err := policy.SetBudget(path, policy.BudgetPatch{Session: ptrInt64(5_000_000)}); err != nil {
		t.Fatal(err)
	}
	writers := map[string]func() error{
		"SetShadow": func() error { _, err := SetShadow(in, true); return err },
		"Pause":     func() error { _, err := Pause(in, []string{"pack:pipe-to-shell/curl-pipe-shell"}, "1h"); return err },
		"End":       func() error { return End(in, "all") },
	}
	for _, name := range []string{"SetShadow", "Pause", "End"} {
		release := holdPolicyLock(t, path)
		done := make(chan error, 1)
		go func() { done <- writers[name]() }()
		select {
		case err := <-done:
			t.Fatalf("%s did not wait for the policy lock (returned %v while it was held)", name, err)
		case <-time.After(300 * time.Millisecond):
		}
		release()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s after the lock was free: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not finish after the lock was free", name)
		}
	}
	f, _, err := policy.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.Mode != manifest.ModeShadow || f.Budget == nil || len(f.Temporary) != 0 {
		t.Fatalf("file after the three writers: mode %q budget %+v temporaries %+v", f.Mode, f.Budget, f.Temporary)
	}
}

// retryBusy calls write again while it returns policy.ErrPolicyBusy, for
// at most 30 s. That error means the other writer held the lock for the
// whole deadline and nothing was written, so trying again is what a caller
// does; two writers in a tight loop on a slow disk can meet it.
func retryBusy(write func() error) error {
	end := time.Now().Add(30 * time.Second)
	for {
		err := write()
		if !errors.Is(err, policy.ErrPolicyBusy) || time.Now().After(end) {
			return err
		}
	}
}

// TestBudgetAndRulebookWritersLoseNothing: two different writers on one
// policy file, a budget writer (policy.AddBudgetExtra) and a rulebook
// writer (SetShadow, through editPolicy), each writing many times at once.
// Every extra is in the file at the end and the last mode stands: neither
// writer saved a file it had loaded before the other's write. Without the
// shared lock the review's probe lost 7 extras of 30.
func TestBudgetAndRulebookWritersLoseNothing(t *testing.T) {
	in := Input{Paths: testEnv(t)}
	path := in.Paths.OverridesFile()
	if _, err := policy.SetBudget(path, policy.BudgetPatch{Session: ptrInt64(5_000_000)}); err != nil {
		t.Fatal(err)
	}
	const rounds = 40
	var wg sync.WaitGroup
	errs := make(chan error, 2*rounds)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			err := retryBusy(func() error {
				w, err := policy.AddBudgetExtra(path, "s-1", 1_000_000)
				if err == nil && !w.Changed {
					err = os.ErrInvalid
				}
				return err
			})
			if err != nil {
				errs <- err
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			if err := retryBusy(func() error { _, err := SetShadow(in, i%2 == 0); return err }); err != nil {
				errs <- err
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("a writer failed: %v", err)
	}
	f, _, err := policy.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	extras := 0
	for _, tmp := range f.Temporary {
		if tmp.Kind == manifest.TempBudgetExtra && tmp.Session == "s-1" && tmp.ExtraMicro == 1_000_000 {
			extras++
		}
	}
	if extras != rounds {
		t.Errorf("%d of %d extras are in the file: a writer saved over another's change", extras, rounds)
	}
	if f.Mode == manifest.ModeShadow { // the last SetShadow call was off (i = 39)
		t.Errorf("mode %q after the last call switched shadow off", f.Mode)
	}
	if f.Budget == nil || f.Budget.SessionMicro != 5_000_000 {
		t.Errorf("budget %+v", f.Budget)
	}
}

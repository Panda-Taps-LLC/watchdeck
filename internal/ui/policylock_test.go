package ui

import (
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/claudesettings"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
)

// TestGrantRouteWaitsForThePolicyLock (Plan 11, review of T2): the grant
// route writes the user policy file under the lock every other writer of
// that file holds, and loads the file only once it has the lock. A budget
// change another watchdeck saves while the route waits is still in the
// file after the grant is written.
func TestGrantRouteWaitsForThePolicyLock(t *testing.T) {
	o := fixtureOptions(t)
	ts := startServer(t, o)
	tok := ts.s.Token()
	path := o.Paths.OverridesFile()

	held, free, holder := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, _, err := policy.Update(path, func(f *policy.File) (bool, error) {
			close(held)
			<-free
			return policy.Apply(f, policy.Edit{SetBudget: &manifest.Budget{SessionMicro: 9_000_000}})
		})
		holder <- err
	}()
	var once sync.Once
	release := func() { once.Do(func() { close(free) }) }
	t.Cleanup(release)
	select {
	case <-held:
	case err := <-holder:
		t.Fatalf("the lock was not taken: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the lock was not taken in 5 s")
	}

	done := make(chan int, 1)
	go func() {
		resp, _ := ts.do(t, req{Method: "POST", Path: "/api/skills/canary-request/grant", Origin: "auto", Token: tok, Body: `{"network":"all"}`, Header: jsonCT()})
		done <- resp.StatusCode
	}()
	select {
	case code := <-done:
		t.Fatalf("the grant route did not wait for the policy lock (status %d while it was held)", code)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	if err := <-holder; err != nil {
		t.Fatalf("holder: %v", err)
	}
	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Fatalf("grant status %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the grant route did not finish after the lock was free")
	}
	f, _, err := policy.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.Budget == nil || f.Budget.SessionMicro != 9_000_000 {
		t.Errorf("the budget change made while the route waited is gone: %+v", f.Budget)
	}
	if n := f.SkillOverrides().Skills["canary-request"].Network; n == nil || *n != manifest.NetAll {
		t.Errorf("the grant was not written: %+v", f.SkillOverrides().Skills)
	}
}

// TestWriteStatusPolicyLock: the policy file's lock held elsewhere for the
// whole deadline is a 409 with a fixed message, like the settings lock:
// nothing was written and trying again is safe. It is never a 400 or a 500.
func TestWriteStatusPolicyLock(t *testing.T) {
	for _, err := range []error{policy.ErrPolicyBusy, errors.Join(errors.New("x"), policy.ErrPolicyBusy)} {
		code, msg := writeStatus(err)
		if code != http.StatusConflict || msg != policyBusyMessage {
			t.Errorf("writeStatus(%v) = %d %q", err, code, msg)
		}
		if !lockBusy(err) {
			t.Errorf("lockBusy(%v) is false", err)
		}
	}
	if code, msg := writeStatus(claudesettings.ErrLockTimeout); code != http.StatusConflict || msg != lockBusyMessage || !lockBusy(claudesettings.ErrLockTimeout) {
		t.Errorf("the settings lock: %d %q", code, msg)
	}
	if lockBusy(errors.New("other")) || lockBusy(nil) {
		t.Error("lockBusy is true for another error")
	}
}

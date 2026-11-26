package notify

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestSystemNotifyManual shows one real notification through the platform's
// notifier. It runs only with WATCHDECK_NOTIFY_MANUAL=1 (a hand check, never
// CI): the body holds quotes, a backslash and what would be script source,
// to see that the texts arrive as text.
func TestSystemNotifyManual(t *testing.T) {
	if os.Getenv("WATCHDECK_NOTIFY_MANUAL") != "1" {
		t.Skip("set WATCHDECK_NOTIFY_MANUAL=1 to show one real notification")
	}
	n := System(os.Getenv)
	if n == nil {
		t.Skip("no notifier on this system")
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	body := Clean(`Hand check: "quotes", a \ backslash and " & do shell script "true" stay text.`, MaxBody)
	if err := n.Notify(ctx, "watchdeck", body); err != nil {
		t.Fatalf("notify: %v", err)
	}
	t.Logf("sent at %s: title watchdeck, body %q", time.Now().Format(time.RFC3339), body)
}

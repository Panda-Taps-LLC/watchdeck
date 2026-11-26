package notify

import (
	"context"
	"os/exec"
)

const osascript = "/usr/bin/osascript"

type darwin struct{}

// System is the macOS notifier: Notification Center through osascript. The
// script is fixed and the two texts are its arguments, so nothing in them is
// ever read as script source. env is unused here.
func System(env func(string) string) Notifier { return darwin{} }

func (darwin) Notify(ctx context.Context, title, body string) error {
	cmd := exec.CommandContext(ctx, osascript,
		"-e", "on run argv",
		"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run",
		"--", title, body)
	return cmd.Run()
}

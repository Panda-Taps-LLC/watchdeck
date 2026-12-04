package notify

import (
	"context"
	"os"
	"os/exec"

	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
)

type linux struct{ bin string }

// System is the Linux notifier: notify-send from a system directory, when a
// session bus is named in the environment; nil otherwise. Designed, not
// tested on a desktop (DESIGN section 19).
func System(env func(string) string) Notifier {
	if env == nil || (env("DBUS_SESSION_BUS_ADDRESS") == "" && env("XDG_RUNTIME_DIR") == "") {
		return nil
	}
	for _, p := range [...]string{"/usr/bin/notify-send", "/bin/notify-send"} {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return linux{bin: p}
		}
	}
	return nil
}

func (l linux) Notify(ctx context.Context, title, body string) error {
	return exec.CommandContext(ctx, l.bin, "--app-name="+paths.BinaryName, "--", title, escapeMarkup(body)).Run() // the summary is plain text; only the body is markup
}

package uistate

import (
	"os/exec"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
)

// spawn starts binary with args detached from this process and its terminal
// (osfile.Detached), stdio on the null device, cwd the root directory, and
// does not wait for it.
func spawn(binary string, args, env []string) (int, error) {
	cmd := exec.Command(binary, args...)
	cmd.Dir = "/"
	cmd.Env = env // nil: inherit
	cmd.SysProcAttr = osfile.Detached()
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	// Reap it when it exits, in case this process outlives it; Release
	// alone would leave a zombie in a long-running caller.
	go cmd.Wait() //nolint:errcheck
	return pid, nil
}

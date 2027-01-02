//go:build !unix

package agentstat

import "os"

// alive reports whether a process with this id exists. On Windows
// os.FindProcess opens the process, so it fails for one that is gone.
func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	_ = p.Release()
	return true
}

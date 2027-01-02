package main

import "runtime"

// onWindows gates what has not been carried over to Windows yet. A variable
// so that tests on every system can check both sides.
var onWindows = runtime.GOOS == "windows"

// windowsNote is what watchdeck says on Windows, in one place: the help, a
// refused command and the dashboard's guard all print it.
const windowsNote = "On Windows, watchdeck only shows what Claude Code did: the report, your sessions and the dashboard. " +
	"It does not check calls, apply rules or stop at a budget there yet, and skill scripts are not sandboxed."

// windowsRuns reports whether a command works on Windows. The list names
// what works, so a command added later is refused there until someone has
// tried it. "hook" is not on it: runWith answers it before this.
func windowsRuns(name string) bool {
	switch name {
	case "version", "--version", "-v", "report", "sessions", "activity", "audit", "diff", "index", "paths", "ui":
		return true
	}
	return false
}

package main

import "syscall"

// isTerminal reports whether fd is a console. Git Bash's own window hands
// programs a pipe, so there it is false and commands that ask need --yes.
func isTerminal(fd uintptr) bool {
	var mode uint32
	return syscall.GetConsoleMode(syscall.Handle(fd), &mode) == nil
}

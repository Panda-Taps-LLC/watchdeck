package main

import "syscall"

func dupTo(old, new int) error { return syscall.Dup2(old, new) }

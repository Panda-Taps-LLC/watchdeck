//go:build !darwin && !linux

package main

import "errors"

func dupTo(int, int) error { return errors.New("not supported here") }

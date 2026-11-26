//go:build !darwin && !linux

package notify

// System is nil where no notifier is built.
func System(env func(string) string) Notifier { return nil }

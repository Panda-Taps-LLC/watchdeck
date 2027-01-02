//go:build !darwin && !windows

package policy

// No path aliases outside macOS (canon_darwin.go).

func aliasPrefix(string) bool { return false }

func nativePath(p, _ string) string { return p }

func stripDataVolume(p string) string { return p }

func canonicalDir(dir string) string { return dir }

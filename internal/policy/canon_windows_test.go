package policy

import "testing"

// TestNormalizePathWindows: every spelling of one file gives one target, and
// one that hides which file it opens is not taken at its word.
func TestNormalizePathWindows(t *testing.T) {
	const home, cwd = `C:\Users\no-such-user`, `C:\Users\no-such-user\proj`
	const want = "C:/Users/no-such-user/.ssh/id_fake"
	for _, p := range []string{
		`C:\Users\no-such-user\.ssh\id_fake`, `C:/Users/no-such-user/.ssh/id_fake`, `\\?\C:\Users\no-such-user\.ssh\id_fake`,
		`/c/Users/no-such-user/.ssh/id_fake`, `\Users\no-such-user\.ssh\id_fake`, `~/.ssh/id_fake`, `~\.ssh\id_fake`, `..\.ssh\id_fake`,
	} {
		if got := NormalizePath(p, cwd, home); !got.OK || got.Lexical != want {
			t.Errorf("%s = %+v, want %s", p, got, want)
		}
	}
	for _, p := range []string{
		`C:\x\id_fake::$DATA`, `C:\x\id_fake.`, `C:\x\id_fake. \y`, `\\.\C:\x\id_fake`, `\\?\GLOBALROOT\x`, `C:id_fake:s`,
	} {
		if got := NormalizePath(p, "", home); got.OK {
			t.Errorf("%s was taken as %+v", p, got)
		}
	}
}

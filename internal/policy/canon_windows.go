package policy

import (
	"path/filepath"
	"strings"
)

// aliasPrefix reports a spelling whose file cannot be told from its text, so
// gates ask: a device path (\\.\C:\x), and a part that Windows reads as
// another name: "id_rsa." and "id_rsa " open id_rsa, and so does
// "id_rsa::$DATA". Short names (PROGRA~1) are resolved like links.
func aliasPrefix(p string) bool {
	vol := filepath.VolumeName(p)
	if strings.HasPrefix(vol, `\\.`) || strings.HasPrefix(vol, `\\?`) {
		return true
	}
	rest := p[len(vol):]
	for _, part := range strings.Split(rest, `\`) {
		if strings.Contains(part, ":") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return true
		}
	}
	return false
}

// nativePath writes the other spellings a tool can be given as C:\x: either
// slash, \\?\C:\x, Git Bash's /c/x, and \x on the drive of cwd.
func nativePath(p, cwd string) string {
	if p == "" {
		return ""
	}
	p = filepath.FromSlash(p)
	if long, ok := strings.CutPrefix(p, `\\?\`); ok && len(long) > 2 && long[1] == ':' && long[2] == '\\' {
		p = long
	}
	if p[0] == '~' {
		return filepath.ToSlash(p) // "~/" is what NormalizePath expands
	}
	if p[0] != '\\' || strings.HasPrefix(p, `\\`) {
		return p
	}
	if len(p) >= 2 && isLetter(p[1]) && (len(p) == 2 || p[2] == '\\') {
		return strings.ToUpper(p[1:2]) + `:\` + strings.TrimPrefix(p[2:], `\`)
	}
	return filepath.VolumeName(cwd) + p
}

func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

func stripDataVolume(p string) string { return p }

func canonicalDir(dir string) string { return dir }

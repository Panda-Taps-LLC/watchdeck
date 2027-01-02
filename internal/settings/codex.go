package settings

import (
	"strings"

	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
)

// Codex CLI's hooks file ($CODEX_HOME/hooks.json) has the shape of Claude
// Code's hooks: {"hooks": {"PreToolUse": [{"hooks": [{type, command,
// timeout}]}]}}. The command is one shell line. One group without a matcher
// gets every tool call; nothing else is registered.

// codexArgs follows the binary in our entry; it tells ours from any other.
const codexArgs = " hook --harness codex"

// CodexStatus describes a Codex hooks file.
type CodexStatus struct {
	Exists  bool
	Command string // our entry's command line; "" when there is none
	Count   int    // how many entries are ours
}

// CodexCommand is the command line registered for binary.
func CodexCommand(binary string) string { return quoteSh(binary) + codexArgs }

// CodexBinary is the program a registered command line runs.
func CodexBinary(command string) string {
	s := strings.TrimSuffix(command, codexArgs)
	if len(s) > 1 && s[0] == '\'' && s[len(s)-1] == '\'' {
		s = strings.ReplaceAll(s[1:len(s)-1], `'\''`, `'`)
	}
	return s
}

func isCodexHook(h any) (string, bool) {
	ho, ok := h.(*Object)
	if !ok {
		return "", false
	}
	v, _ := ho.Get("command")
	s, _ := v.(string)
	bin := CodexBinary(s)
	return s, strings.HasSuffix(s, codexArgs) && strings.HasPrefix(bin[strings.LastIndexByte(bin, '/')+1:], paths.BinaryName)
}

// CodexInspect reads the file at path.
func CodexInspect(path string) (CodexStatus, error) {
	obj, existed, err := Load(path)
	if err != nil {
		return CodexStatus{}, err
	}
	st := CodexStatus{Exists: existed}
	groups, _, err := eventGroups(obj, EventPre, false)
	if err != nil {
		return st, err
	}
	for _, g := range groups {
		if o, ok := g.(*Object); ok {
			hs, _ := o.Array("hooks")
			for _, h := range hs {
				if cmd, ok := isCodexHook(h); ok {
					st.Count++
					st.Command = cmd
				}
			}
		}
	}
	return st, nil
}

// CodexInstall registers binary's hook, after every group already there:
// Codex ties a person's trust in a hook to its position. An entry of ours
// that names another binary is replaced. Idempotent.
func CodexInstall(path, binary string) (Change, error) {
	obj, _, err := Load(path)
	if err != nil {
		return Change{}, err
	}
	want := CodexCommand(binary)
	groups, hooks, err := eventGroups(obj, EventPre, true)
	if err != nil {
		return Change{}, err
	}
	var ch Change
	have := false
	for _, g := range groups {
		o, ok := g.(*Object)
		if !ok {
			continue
		}
		hs, _ := o.Array("hooks")
		for _, h := range hs {
			cmd, ok := isCodexHook(h)
			if !ok {
				continue
			}
			have = true
			if cmd != want {
				h.(*Object).Set("command", want)
				ch.Updated = append(ch.Updated, "hooks."+EventPre+": "+cmd+" -> "+want)
			}
		}
	}
	if !have {
		h := NewObject()
		h.Set("type", "command")
		h.Set("command", want)
		h.Set("timeout", 5)
		g := NewObject()
		g.Set("hooks", []any{h})
		hooks.Set(EventPre, append(groups, g))
		ch.Added = append(ch.Added, "hooks."+EventPre+": "+want)
	}
	if !ch.Changed() {
		return ch, nil
	}
	ch.Backup, err = Save(path, obj, true)
	return ch, err
}

// CodexUninstall removes our entries, and what the removal leaves empty.
// With write false it only reports them.
func CodexUninstall(path string, write bool) (Change, error) {
	obj, existed, err := Load(path)
	if err != nil || !existed {
		return Change{}, err
	}
	groups, hooks, err := eventGroups(obj, EventPre, false)
	if err != nil || hooks == nil {
		return Change{}, err
	}
	var ch Change
	var kept []any
	for _, g := range groups {
		o, ok := g.(*Object)
		if !ok {
			kept = append(kept, g)
			continue
		}
		hs, _ := o.Array("hooks")
		var rest []any
		for _, h := range hs {
			if cmd, ok := isCodexHook(h); ok {
				ch.Removed = append(ch.Removed, "hooks."+EventPre+": "+cmd)
				continue
			}
			rest = append(rest, h)
		}
		if len(rest) == len(hs) {
			kept = append(kept, g)
		} else if len(rest) > 0 {
			o.Set("hooks", rest)
			kept = append(kept, g)
		}
	}
	if !ch.Changed() || !write {
		return ch, nil
	}
	if len(kept) > 0 {
		hooks.Set(EventPre, kept)
	} else {
		hooks.Delete(EventPre)
	}
	if hooks.Len() == 0 {
		obj.Delete("hooks")
	}
	ch.Backup, err = Save(path, obj, true)
	return ch, err
}

// quoteSh quotes s for a POSIX shell when it needs it.
func quoteSh(s string) string {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+", r)) {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}

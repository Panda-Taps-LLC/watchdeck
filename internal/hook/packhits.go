package hook

import (
	"path/filepath"

	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rules"
)

// PackHits is what the built-in rules, at their defaults, say about one past
// tool call: the input is built the way the hook builds it (toolInputs), but
// a file path is judged as written, without looking at the disk. The report
// uses it to replay calls from transcripts. It decides nothing.
func PackHits(tool string, input map[string]any, cwd, home string) []rules.Hit {
	if !rules.HasPreRules(rules.Config{}, tool) {
		return nil
	}
	in := Input{ToolName: tool, ToolInput: input, Cwd: cwd}
	var target policy.Target
	if isFileTool(tool) {
		p := rawPath(in)
		if p != "" && !filepath.IsAbs(p) && p[0] != '~' && filepath.IsAbs(cwd) {
			p = filepath.Join(cwd, p)
		}
		if filepath.IsAbs(p) {
			target = policy.Target{Lexical: filepath.Clean(p), OK: true}
		}
	}
	ri, _ := toolInputs(in, Env{Home: home}, target)
	return rules.Eval(rules.Config{}, tool, ri)
}

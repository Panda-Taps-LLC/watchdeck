package sessionindex

import (
	"encoding/json"
	"strings"

	"github.com/Panda-Taps-LLC/watchdeck/internal/codexlog"
	"github.com/Panda-Taps-LLC/watchdeck/internal/tally"
)

// codexLine adds one line of a Codex log to the entry, by the same rules as
// a Claude Code row: the same counts, search text, token rows and leak
// watch. It reports false for a line that is not a JSON object.
func (b *builder) codexLine(line []byte, isMain, metaOnly bool) bool {
	var r codexlog.Row
	if json.Unmarshal(line, &r) != nil {
		return false
	}
	inherited := b.codex.Inherited
	items, cur, res := b.codex.Next(&r)
	e := b.e
	if !inherited || !b.codex.Inherited {
		if ts := parseTS(r.Timestamp); !ts.IsZero() {
			if e.FirstTS.IsZero() || ts.Before(e.FirstTS) {
				e.FirstTS = ts
			}
			if ts.After(e.LastTS) {
				e.LastTS = ts
			}
		}
	}
	if m := b.codex.Model; m != "" {
		e.Models = addUnique(e.Models, m)
	}
	if !metaOnly && res != tally.None {
		b.count(cur, res)
	}
	for i := range items {
		b.codexItem(&items[i], r.Timestamp, isMain, metaOnly)
	}
	return true
}

func (b *builder) codexItem(it *codexlog.Item, ts string, isMain, metaOnly bool) {
	e := b.e
	ref := it.ID
	if ref == "" {
		ref = "ts:" + ts
	}
	switch it.Kind {
	case codexlog.Started:
		if isMain {
			e.Cwd, e.CCVersion, e.GitBranch = it.Meta.Cwd, it.Meta.Version, it.Meta.Git.Branch
			e.Entrypoint = it.Meta.SourceWord()
		}
		return
	case codexlog.Prompt:
		text := strings.TrimSpace(it.Text)
		if isMain && text != "" {
			if e.Title == "" {
				e.Title = cutRunes(strings.Join(strings.Fields(text), " "), titleLen)
			}
			if !metaOnly {
				e.Turns++
			}
		}
	}
	if metaOnly {
		return
	}
	switch it.Kind {
	case codexlog.Prompt:
		b.s.part(it.Text)
	case codexlog.Reply:
		b.leaks(it.Text, WhereReply, ref, toolRef{}, ts)
		b.s.part(it.Text)
	case codexlog.Call:
		e.ToolCalls++
		target, cut := codexTarget(it)
		tr := toolRef{tool: it.Tool, target: target, cut: cut}
		if it.ID != "" {
			b.tools[it.ID] = tr
		}
		var parts []string
		collectStrings(it.Args, &parts, 0)
		for _, p := range parts {
			b.leaks(p, WhereInput, ref, tr, ts)
		}
		b.s.part(it.Tool + " " + strings.Join(parts, " "))
	case codexlog.Result:
		tr, ok := b.tools[it.ID]
		if !ok {
			tr = toolRef{tool: toolUnknown}
		}
		b.leaks(it.Text, WhereResult, ref, tr, ts)
		b.s.part(it.Text)
	case codexlog.Ran:
		for _, sk := range rewriteSkills(it.Text) {
			e.Skills = addUnique(e.Skills, sk)
		}
	}
}

// codexTarget is toolTarget for a Codex call; a patch names the first file
// it touches.
func codexTarget(it *codexlog.Item) (string, bool) {
	if it.Tool == codexlog.ToolPatch {
		patch, _ := it.Args["command"].(string)
		if files := codexlog.PatchFiles(patch); len(files) > 0 {
			return toolTarget("Edit", map[string]any{"file_path": files[0].Path})
		}
		return "", false
	}
	return toolTarget(it.Tool, it.Args)
}

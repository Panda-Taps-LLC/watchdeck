package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/scan"
	"github.com/Panda-Taps-LLC/watchdeck/internal/skilldiff"
	"github.com/Panda-Taps-LLC/watchdeck/internal/skills"
)

const diffUsage = `usage: watchdeck diff [NAME...] [--accept [--yes]] [--all] [--deep] [--dir PATH]... [--json] [--strict]

Says how each installed skill changed since you accepted it: what its
PERMISSIONS.yaml asks for, what a run would get under your grant as it is
now, what the static scan finds, and which files and links differ. A skill
you never accepted is listed as such; nothing is recorded until you say so.

  --accept   record the listed skills, as they are now, as accepted (asks
             first; --yes answers yes). With names, only those skills, and
             a named skill whose record is damaged gets a new one.
  --strict   exit 1 when any skill changed, was never accepted or cannot
             be compared, for scripts and CI
  --all, --deep, --dir   which skills are found, as in "watchdeck audit"

The record is kept in watchdeck's state dir. Exits 0 once the report is
printed; 2 is a discovery error, 3 a usage error.

`

// diffReport is the --json shape.
type diffReport struct {
	Skills []skilldiff.Result `json:"skills"`
	Totals diffTotals         `json:"totals"`
}

type diffTotals struct {
	Skills     int `json:"skills"`
	Changed    int `json:"changed"`
	New        int `json:"new"`
	Unchanged  int `json:"unchanged"`
	Unreadable int `json:"unreadable"` // not compared: unreadable, damaged record or too large
}

// diffItem is one skill as diff read and compared it.
type diffItem struct {
	skill  skilldiff.Skill
	key    string
	state  skilldiff.State // the read that was shown (none when unreadable)
	result skilldiff.Result
	record string // the record's path, for a damaged one
}

func cmdDiff(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, diffUsage) }
	accept := fs.Bool("accept", false, "")
	yes := fs.Bool("yes", false, "")
	all := fs.Bool("all", false, "")
	deep := fs.Bool("deep", false, "")
	asJSON := fs.Bool("json", false, "")
	strict := fs.Bool("strict", false, "")
	var dirs multiFlag
	fs.Var(&dirs, "dir", "")
	names, flags := splitMCPArgs(args, "dir")
	if err := fs.Parse(flags); err != nil {
		return 3
	}
	if *accept && *asJSON {
		fmt.Fprintln(stderr, "watchdeck diff: --accept prints what it records; it does not take --json")
		return 3
	}
	if *yes && !*accept {
		fmt.Fprintln(stderr, "watchdeck diff: --yes goes with --accept")
		return 3
	}
	hp, env, err := hostPaths()
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck diff:", manifest.Printable(err.Error()))
		return 2
	}
	cwd, _ := os.Getwd()
	roots := skills.Roots{Home: hp.Home, Cwd: cwd, ExtraDirs: dirs, All: *all, Deep: *deep}
	if v := env["CLAUDE_SKILL_DIR"]; v != "" {
		roots.Env = map[string]string{"CLAUDE_SKILL_DIR": v}
	}
	projectRoot := paths.ProjectRoot(cwd, hp.Home)
	items, code := collectDiff(hp, roots, projectRoot, names, stderr)
	if code != 0 {
		return code
	}
	results := make([]skilldiff.Result, len(items))
	for i, it := range items {
		results[i] = it.result
	}
	tot := diffTotalsOf(results)

	if *asJSON {
		if err := writeDiffJSON(stdout, diffReport{Skills: results, Totals: tot}); err != nil {
			return 2
		}
	} else {
		writeDiff(stdout, items, hp.Home, tot, len(names) > 0, *accept)
	}

	if *accept {
		return acceptDiff(newConsole(stdout, stderr, *yes), hp.StateDir, items, len(names) > 0, stderr)
	}
	if *strict && tot.Changed+tot.New+tot.Unreadable > 0 {
		return 1
	}
	return 0
}

// collectDiff finds the skills, reads each one once and compares it with
// its record. A non-zero code is an exit code (2: discovery, unknown name).
func collectDiff(hp paths.Paths, roots skills.Roots, projectRoot string, names []string, stderr io.Writer) ([]diffItem, int) {
	found, err := skills.Scan(roots)
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck diff:", manifest.Printable(err.Error()))
		return nil, 2
	}
	user, project, err := manifest.LoadOverrides(hp.ConfigDir, projectRoot)
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck diff:", manifest.Printable(err.Error()))
		return nil, 2
	}
	list := make([]skilldiff.Skill, len(found))
	for i, s := range found {
		list[i] = skilldiff.FromFound(s)
	}
	if len(names) > 0 {
		var pick []skilldiff.Skill
		for _, n := range names {
			hit := false
			for _, s := range list {
				if s.Name == n {
					pick, hit = append(pick, s), true
				}
			}
			if !hit {
				fmt.Fprintf(stderr, "watchdeck diff: no skill named %s (watchdeck audit lists them)\n", manifest.DisplayPath(n))
				return nil, 2
			}
		}
		list = pick
	}
	items := make([]diffItem, len(list))
	for i, sk := range list {
		it := diffItem{skill: sk, key: skilldiff.Key(sk)}
		base := skilldiff.Result{Name: sk.Name, Source: sk.Source, Root: sk.Root}
		st, rerr := skilldiff.ReadSkill(sk.Root)
		if rerr != nil {
			base.Status, base.Problem = skilldiff.Unreadable, rerr.Error()
			it.result = base
			items[i] = it
			continue
		}
		it.state = st
		grant, _ := manifest.Grant(sk.Name, user, project)
		b, ok, lerr := skilldiff.Load(hp.StateDir, it.key)
		switch {
		case lerr != nil && st.Over == "":
			base.Status, base.Problem, base.NewHash = skilldiff.Damaged, lerr.Error(), st.Fingerprint
			base.ManifestLink, base.SkillMDLink = st.ManifestLink, st.SkillMDLink
			base.OutsideLinks = skilldiff.OutsideLinks(st)
			it.result, it.record = base, skilldiff.Path(hp.StateDir, it.key)
		case lerr != nil || !ok:
			it.result = skilldiff.Compare(nil, sk, st, grant)
		default:
			it.result = skilldiff.Compare(&b, sk, st, grant)
		}
		items[i] = it
	}
	return items, 0
}

func diffTotalsOf(results []skilldiff.Result) diffTotals {
	var tot diffTotals
	for _, r := range results {
		tot.Skills++
		switch r.Status {
		case skilldiff.Changed:
			tot.Changed++
		case skilldiff.New:
			tot.New++
		case skilldiff.Unchanged:
			tot.Unchanged++
		default:
			tot.Unreadable++
		}
	}
	return tot
}

// acceptDiff records every changed or never-accepted skill as it was shown.
// With names, a skill whose record is damaged is recorded too. Unchanged
// skills need nothing; one that cannot be compared is left alone and named.
// After the yes every picked skill is read again: if any differs from what
// was shown, nothing is recorded.
func acceptDiff(c *console, stateDir string, items []diffItem, named bool, stderr io.Writer) int {
	var pick []int
	skipped := 0
	for i, it := range items {
		switch it.result.Status {
		case skilldiff.Changed, skilldiff.New:
			pick = append(pick, i)
		case skilldiff.Damaged:
			if named {
				pick = append(pick, i)
			} else {
				skipped++
			}
		case skilldiff.Unreadable, skilldiff.TooLarge:
			skipped++
		}
	}
	if len(pick) == 0 {
		fmt.Fprintln(c.out, "nothing to accept")
		if skipped > 0 {
			return 1
		}
		return 0
	}
	ans, ok := confirmWrite(c, fmt.Sprintf("Record %s as accepted, as %s now?", countNoun(len(pick), "skill"), itThey(len(pick))))
	if !ok {
		fmt.Fprintln(stderr, "watchdeck diff: no terminal to confirm: rerun with --yes")
		return 1
	}
	if !ans {
		fmt.Fprintln(c.out, "nothing recorded")
		return 1
	}
	moved := false
	for _, i := range pick {
		it := items[i]
		st, err := skilldiff.ReadSkill(it.skill.Root)
		if err != nil || st.Fingerprint != it.state.Fingerprint {
			fmt.Fprintf(stderr, "watchdeck diff: %s changed while you were deciding; run watchdeck diff again\n", manifest.DisplayPath(it.skill.Name))
			moved = true
		}
	}
	if moved {
		fmt.Fprintln(c.out, "nothing recorded")
		return 1
	}
	now := time.Now()
	code := 0
	for _, i := range pick {
		it := items[i]
		b, err := skilldiff.Snapshot(it.skill, it.state, now)
		if err == nil {
			err = skilldiff.Save(stateDir, it.key, b)
		}
		if err != nil {
			why := err.Error()
			if errors.Is(err, skilldiff.ErrRecordTooLarge) {
				why += "; nothing was written"
			}
			fmt.Fprintf(stderr, "watchdeck diff: %s: %s\n", manifest.DisplayPath(it.skill.Name), manifest.Printable(why))
			code = 2
			continue
		}
		fmt.Fprintf(c.out, "accepted %s  %s\n", manifest.DisplayPath(it.skill.Name), short(b.Hash))
	}
	if skipped > 0 && code == 0 {
		code = 1
	}
	return code
}

func countNoun(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func itThey(n int) string {
	if n == 1 {
		return "it is"
	}
	return "they are"
}

// short is the first eight characters of a hash, cleaned: a hash read back
// from a record is text from a file.
func short(hash string) string {
	if len(hash) > 8 {
		hash = hash[:8]
	}
	return manifest.Printable(hash)
}

// writeDiffJSON writes the report with every character that could steer a
// terminal escaped: encoding/json escapes C0 controls, and this escapes
// the rest that is not printable (C1 controls, bidi overrides and other
// format characters, non-ASCII spaces) as \uXXXX. The values decode the
// same.
func writeDiffJSON(w io.Writer, rep diffReport) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		return err
	}
	_, err := w.Write(escapeJSONUnprintable(buf.Bytes()))
	return err
}

// escapeJSONUnprintable rewrites, in JSON text, DEL and every non-ASCII
// rune that is not printable as a \u escape (a surrogate pair past
// U+FFFF). encoding/json has escaped the other ASCII controls already, and
// JSON outside strings is printable ASCII, so only string contents change,
// and they decode to the same runes.
func escapeJSONUnprintable(b []byte) []byte {
	var out []byte
	for i := 0; i < len(b); {
		r, n := utf8.DecodeRune(b[i:])
		if (r < utf8.RuneSelf && r != 0x7f) || (r != utf8.RuneError && unicode.IsPrint(r)) {
			if out != nil {
				out = append(out, b[i:i+n]...)
			}
			i += n
			continue
		}
		if out == nil {
			out = append(make([]byte, 0, len(b)+64), b[:i]...)
		}
		if r == utf8.RuneError && n == 1 {
			out = append(out, `�`...)
		} else if r1, r2 := utf16.EncodeRune(r); r1 != utf8.RuneError {
			out = fmt.Appendf(out, `\u%04x\u%04x`, r1, r2)
		} else {
			out = fmt.Appendf(out, `\u%04x`, r)
		}
		i += n
	}
	if out == nil {
		return b
	}
	return out
}

// maxDiffLines caps the scan lines and the file lines printed for one
// skill; --json has them all.
const maxDiffLines = 20

func writeDiff(w io.Writer, items []diffItem, home string, tot diffTotals, named, accepting bool) {
	for _, it := range items {
		r := it.result
		head := fmt.Sprintf("%s  %s", manifest.DisplayPath(r.Name), manifest.Printable(r.Source))
		switch r.Status {
		case skilldiff.Unchanged:
			if named {
				fmt.Fprintf(w, "%s  %s  unchanged since %s\n", head, short(r.NewHash), r.Accepted.Local().Format("2006-01-02"))
				writeLinks(w, r)
			}
		case skilldiff.New:
			fmt.Fprintf(w, "%s  %s  never accepted\n", head, short(r.NewHash))
			writeLinks(w, r)
		case skilldiff.Unreadable:
			fmt.Fprintf(w, "%s  cannot be compared: %s\n", head, manifest.Printable(r.Problem))
		case skilldiff.TooLarge:
			fmt.Fprintf(w, "%s  too large to compare whole: %s\n", head, manifest.Printable(r.Problem))
		case skilldiff.Damaged:
			fmt.Fprintf(w, "%s  cannot be compared: %s (%s)\n", head, manifest.Printable(r.Problem), manifest.Printable(displayHome(it.record, home)))
			fmt.Fprintf(w, "  to replace it with the skill as it is now: watchdeck diff --accept %s\n", manifest.DisplayPath(r.Name))
			writeLinks(w, r)
		case skilldiff.Changed:
			fmt.Fprintf(w, "%s  %s → %s  accepted %s\n", head, short(r.OldHash), short(r.NewHash), r.Accepted.Local().Format("2006-01-02"))
			writeLinks(w, r)
			writeChanged(w, r)
		}
	}
	if tot.Skills == 0 {
		fmt.Fprintln(w, "no skills found")
		return
	}
	var parts []string
	add := func(n int, what string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, what))
		}
	}
	add(tot.Changed, "changed")
	add(tot.New, "never accepted")
	add(tot.Unchanged, "unchanged")
	add(tot.Unreadable, "not compared")
	fmt.Fprintf(w, "%s: %s.\n", countNoun(tot.Skills, "skill"), strings.Join(parts, ", "))
	if !accepting && tot.Changed+tot.New > 0 {
		fmt.Fprintln(w, "Accept them as they are now: watchdeck diff --accept [NAME...]")
	}
}

// writeLinks says, one line each, when PERMISSIONS.yaml or SKILL.md is a
// symlink: diff reads the file it points at, as a run does. Then it names
// each other link that points out of what diff reads: diff compares those
// by target only, so a change behind one is not seen.
func writeLinks(w io.Writer, r skilldiff.Result) {
	if r.ManifestLink != "" {
		fmt.Fprintf(w, "  PERMISSIONS.yaml is a link to %s; diff reads the file it points at\n", manifest.DisplayPath(r.ManifestLink))
	}
	if r.SkillMDLink != "" {
		fmt.Fprintf(w, "  SKILL.md is a link to %s; diff reads the file it points at\n", manifest.DisplayPath(r.SkillMDLink))
	}
	for i, l := range r.OutsideLinks {
		if i == maxDiffLines {
			fmt.Fprintf(w, "  … and %d more such links (--json lists them)\n", len(r.OutsideLinks)-i)
			break
		}
		fmt.Fprintf(w, "  %s links to %s, which diff does not read: a change there is not seen\n", manifest.DisplayPath(l.Path), manifest.DisplayPath(l.Link))
	}
}

func writeChanged(w io.Writer, r skilldiff.Result) {
	any := false
	section := func(title string) {
		fmt.Fprintf(w, "  %s\n", title)
		any = true
	}
	if len(r.Declared) > 0 {
		section("asks for (PERMISSIONS.yaml)")
		for _, c := range r.Declared {
			fmt.Fprintf(w, "    %s %s\n", manifest.Printable(c.Sign), changeText(c))
		}
	}
	if len(r.Effective) > 0 || r.EffectiveNote != "" {
		section("runs under (your grant as it is now)")
		for _, c := range r.Effective {
			fmt.Fprintf(w, "    %s %s\n", manifest.Printable(c.Sign), changeText(c))
		}
		if r.EffectiveNote != "" {
			fmt.Fprintf(w, "    %s\n", r.EffectiveNote)
		}
	}
	if len(r.Ungranted) > 0 {
		list := make([]string, len(r.Ungranted))
		for i, u := range r.Ungranted {
			list[i] = manifest.Printable(u)
		}
		fmt.Fprintf(w, "  asks for more than your grant, refused: %s\n", strings.Join(list, "; "))
		any = true
	}
	if len(r.Scan) > 0 || r.NewCaps != nil || r.OldCaps != nil {
		section("scan")
		if r.NewCaps != nil || r.OldCaps != nil {
			fmt.Fprintf(w, "    capabilities: %s → %s\n", capsText(r.OldCaps), capsText(r.NewCaps))
		}
		for i, s := range r.Scan {
			if i == maxDiffLines {
				fmt.Fprintf(w, "    … and %d more (--json lists them)\n", len(r.Scan)-i)
				break
			}
			more := ""
			if s.N > 1 {
				more = fmt.Sprintf("  (%d lines)", s.N)
			}
			cat := manifest.Printable(string(s.Category))
			if s.Sign == "+" {
				fmt.Fprintf(w, "    + %-5s %s:%d  %s%s\n", cat, manifest.DisplayPath(s.File), s.Line, manifest.Printable(s.Snippet), more)
			} else {
				fmt.Fprintf(w, "    - %-5s %s  %s%s\n", cat, manifest.DisplayPath(s.File), manifest.Printable(s.Pattern), more)
			}
		}
		if r.ScanNote != "" {
			fmt.Fprintf(w, "    %s\n", r.ScanNote)
		}
	}
	if len(r.Files) > 0 {
		section("files")
		for i, f := range r.Files {
			if i == maxDiffLines {
				fmt.Fprintf(w, "    … and %d more (--json lists them)\n", len(r.Files)-i)
				break
			}
			fmt.Fprintf(w, "    %s %s%s\n", manifest.Printable(f.Op), manifest.DisplayPath(f.Path), fileNote(f))
		}
	}
	if !any {
		// Not expected: a fingerprint that differs comes with a file above.
		fmt.Fprintln(w, "  the fingerprint differs")
	}
}

// fileNote is what follows a file line: what the entry is when it is not
// a file, and what changed when it is not the content.
func fileNote(f skilldiff.FileChange) string {
	var parts []string
	if f.Note != "" {
		parts = append(parts, manifest.Printable(f.Note))
	}
	switch {
	case f.Kind == "link" && f.Op == "D":
		parts = append(parts, "was a link to "+manifest.DisplayPath(f.Link))
	case f.Kind == "link":
		parts = append(parts, "link to "+manifest.DisplayPath(f.Link))
	case f.Kind == "other":
		parts = append(parts, "not a file or a link")
	}
	if len(parts) == 0 {
		return ""
	}
	return "  (" + strings.Join(parts, ", ") + ")"
}

func changeText(c skilldiff.Change) string {
	if c.Field == "manifest" {
		return manifest.Printable(c.Text)
	}
	return manifest.Printable(c.Field) + ": " + manifest.Printable(c.Text)
}

func capsText(caps []scan.Category) string {
	if len(caps) == 0 {
		return "none"
	}
	parts := make([]string, len(caps))
	for i, c := range caps {
		parts[i] = manifest.Printable(string(c))
	}
	return strings.Join(parts, " ")
}

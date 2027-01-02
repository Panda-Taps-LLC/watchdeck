// Package skilldiff says how a skill changed since it was accepted.
//
// A Baseline is what a skill looked like at the moment its owner accepted
// it: a fingerprint of one read of its tree (ReadSkill), the PERMISSIONS.yaml
// bytes that were parsed, what the static scan found and an entry per file
// and symlink. Baselines live in watchdeck's state dir, which a sandboxed
// run cannot read or write. Compare sets a baseline against the skill as it
// is now and reports four things: what the manifest asks for, what a run
// would get under the grant as it is now, what the scan finds, and which
// files differ.
//
// The scan is a helper, not the trust anchor (package scan): a change it
// does not see is still in the file list.
package skilldiff

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
	"github.com/Panda-Taps-LLC/watchdeck/internal/safeio"
	"github.com/Panda-Taps-LLC/watchdeck/internal/scan"
	"github.com/Panda-Taps-LLC/watchdeck/internal/skills"
)

const (
	// DirName is the baselines directory under the state dir.
	DirName = "baselines"
	// MaxRecordBytes caps a baseline file, on write as on read.
	MaxRecordBytes = 16 << 20
	// MaxHitLines caps the scan matches one record keeps. Past it, whole
	// (category, file, rule) groups are left out and counted.
	MaxHitLines = 5000
	version     = 1
)

// Statuses of a Result.
const (
	Unchanged  = "unchanged"
	Changed    = "changed"
	New        = "new"        // no baseline: never accepted
	Unreadable = "unreadable" // the skill's tree could not be read
	Damaged    = "damaged"    // the baseline file could not be read
	TooLarge   = "too-large"  // the skill is past a bound of ReadSkill
)

// HitCount is how many lines of one file matched one scan rule. Lines
// identifies each matched line by a short hash of its text, so a line that
// only moved is the same line and an added one is new; no code is kept.
type HitCount struct {
	Category scan.Category `json:"category"`
	File     string        `json:"file"`
	Pattern  string        `json:"pattern"`
	N        int           `json:"n"`
	Lines    []string      `json:"lines"`
}

// Baseline is one skill as it was accepted.
type Baseline struct {
	V        int       `json:"v"`
	Name     string    `json:"name"`
	Source   string    `json:"source"`
	Root     string    `json:"root"`
	Accepted time.Time `json:"accepted"`
	// Hash is the fingerprint of the read that was shown and accepted
	// (State.Fingerprint). It is not the tree hash "watchdeck audit"
	// prints.
	Hash string `json:"hash"`
	// Manifest is none, ok or invalid. ManifestText is the exact bytes
	// that were parsed, kept only when it is ok, so the old request can be
	// clipped by today's grant; an invalid or unreadable manifest's bytes
	// are never kept.
	Manifest     string          `json:"manifest"`
	ManifestText []byte          `json:"manifestText,omitempty"`
	Caps         []scan.Category `json:"caps"`
	Hits         []HitCount      `json:"hits"`
	// HitsOmitted counts the scan matches left out past MaxHitLines.
	HitsOmitted int              `json:"hitsOmitted,omitempty"`
	Files       map[string]Entry `json:"files"`
	// ManifestSum and SkillMDSum are State's: what was read at
	// PERMISSIONS.yaml and SKILL.md, through a link when either is one.
	ManifestSum string `json:"manifestSum"`
	SkillMDSum  string `json:"skillMdSum"`
}

// Skill is what diff needs of a discovered skill.
type Skill struct {
	Name     string `json:"name"`
	Source   string `json:"source"` // "personal", "project", ..., "plugin:<id>"
	PluginID string `json:"-"`
	Root     string `json:"-"` // as discovered (may be a symlink)
	RealRoot string `json:"-"`
}

// FromFound is the Skill of a discovered skill, with its source named as
// "watchdeck audit" names it.
func FromFound(s skills.Skill) Skill {
	src := s.Kind.String()
	if s.Kind == skills.Plugin && s.PluginID != "" {
		src = "plugin:" + s.PluginID
	}
	return Skill{Name: s.Name, Source: src, PluginID: s.PluginID, Root: s.Root, RealRoot: s.RealRoot}
}

// Key identifies a skill across updates. A plugin's skill is its plugin id
// and its directory's name under the plugin's skills/ directory: the
// version directory above it changes with every update, the skill's own
// directory does not, and two skills of one plugin that give the same name
// in SKILL.md still have two directories. Any other skill is where it was
// discovered (the path as found, not resolved: an installer may repoint a
// symlink to a new version).
func Key(s Skill) string {
	if s.PluginID != "" {
		return "plugin\x00" + s.PluginID + "\x00" + filepath.Base(s.Root)
	}
	return s.Source + "\x00" + s.Root
}

// Path is the file the baseline of key is kept in.
func Path(stateDir, key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(stateDir, DirName, hex.EncodeToString(sum[:12])+".json")
}

// Snapshot is the baseline of sk from st, the read that was shown. A skill
// past a bound has no baseline: it cannot be compared whole.
func Snapshot(sk Skill, st State, now time.Time) (Baseline, error) {
	if st.Fingerprint == "" {
		return Baseline{}, errors.New("its files could not be read")
	}
	if st.Over != "" {
		return Baseline{}, fmt.Errorf("too large to compare whole: %s", st.Over)
	}
	b := Baseline{
		V: version, Name: sk.Name, Source: sk.Source, Root: sk.Root,
		Accepted: now.UTC().Truncate(time.Second),
		Hash:     st.Fingerprint, Manifest: st.Manifest,
		ManifestSum: st.ManifestSum, SkillMDSum: st.SkillMDSum,
		Caps:  append([]scan.Category{}, scan.Flags(st.Hits)...),
		Files: make(map[string]Entry, len(st.Entries)),
	}
	if st.Manifest == "ok" {
		b.ManifestText = append([]byte(nil), st.ManifestBytes...)
	}
	b.Hits, b.HitsOmitted = countHits(st.Hits)
	for rel, e := range st.Entries {
		b.Files[rel] = e
	}
	return b, nil
}

// lineID identifies a matched line by its text (the scan's snippet).
func lineID(snippet string) string {
	sum := sha256.Sum256([]byte(snippet))
	return hex.EncodeToString(sum[:8])
}

type hitKey struct {
	c    scan.Category
	f, p string
}

// countHits groups hits by (category, file, rule) in the scan's order and
// keeps whole groups up to MaxHitLines lines; omitted counts the rest.
func countHits(hits []scan.Hit) (out []HitCount, omitted int) {
	idx := map[hitKey]int{}
	var groups []HitCount
	for _, h := range hits {
		key := hitKey{h.Category, h.File, h.Pattern}
		i, ok := idx[key]
		if !ok {
			i = len(groups)
			idx[key] = i
			groups = append(groups, HitCount{Category: h.Category, File: h.File, Pattern: h.Pattern})
		}
		groups[i].N++
		groups[i].Lines = append(groups[i].Lines, lineID(h.Snippet))
	}
	out = make([]HitCount, 0, len(groups))
	kept := 0
	for _, g := range groups {
		if kept+g.N > MaxHitLines {
			omitted += g.N
			continue
		}
		kept += g.N
		out = append(out, g)
	}
	return out, omitted
}

// ErrRecordTooLarge is a baseline that would be larger than MaxRecordBytes.
var ErrRecordTooLarge = errors.New("the record would be larger than 16 MiB")

// Save writes b as the baseline of key, replacing any earlier one. A record
// over MaxRecordBytes is refused and nothing is written, since Load would
// not read it. The file is written beside its final name, synced, and
// renamed, mode 0600 in a 0700 directory.
func Save(stateDir, key string, b Baseline) error {
	if stateDir == "" {
		return errors.New("no state dir")
	}
	data, err := json.MarshalIndent(withNames(b, recordName), "", " ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > MaxRecordBytes {
		return ErrRecordTooLarge
	}
	dir := filepath.Join(stateDir, DirName)
	if err := osfile.MkdirPrivate(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".baseline-*")
	if err != nil {
		return err
	}
	name := f.Name()
	fail := func(err error) error {
		f.Close()
		os.Remove(name)
		return fmt.Errorf("writing the record failed: %w", err)
	}
	if err := f.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("writing the record failed: %w", err)
	}
	if err := osfile.Rename(name, Path(stateDir, key)); err != nil {
		os.Remove(name)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// Load reads the baseline of key. ok is false when there is none. A file
// that is empty, too large, does not parse, is of another version or lacks
// its fingerprint or file list is an error and not "no baseline": the
// caller must not present a damaged record as a new skill. The errors
// carry no text from the file.
func Load(stateDir, key string) (b Baseline, ok bool, err error) {
	if stateDir == "" {
		return Baseline{}, false, nil
	}
	data, err := safeio.ReadRegular(Path(stateDir, key), MaxRecordBytes, true)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Baseline{}, false, nil
	case errors.Is(err, safeio.ErrTooLarge):
		return Baseline{}, false, errors.New("the record is larger than 16 MiB")
	case err != nil:
		return Baseline{}, false, errors.New("the record cannot be read")
	case len(data) == 0:
		return Baseline{}, false, errors.New("the record is empty")
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return Baseline{}, false, errors.New("the record does not parse")
	}
	if b.V != version {
		return Baseline{}, false, fmt.Errorf("the record has version %d, this watchdeck reads %d", b.V, version)
	}
	if b.Hash == "" || len(b.Files) == 0 {
		return Baseline{}, false, errors.New("the record has no fingerprint or no file list")
	}
	switch b.Manifest {
	case "none", "ok", "invalid":
	default:
		return Baseline{}, false, errors.New("the record's manifest status is not none, ok or invalid")
	}
	if b.ManifestSum == "" || b.SkillMDSum == "" {
		return Baseline{}, false, errors.New("the record has no sum for PERMISSIONS.yaml or SKILL.md")
	}
	bad := false
	b = withNames(b, func(s string) string {
		name, ok := readName(s)
		bad = bad || !ok
		return name
	})
	if bad {
		return Baseline{}, false, errors.New("the record has a file name it cannot read back")
	}
	return b, true, nil
}

// withNames is b with every file name passed through f: the keys of Files,
// each link's target and the file of each scan group.
func withNames(b Baseline, f func(string) string) Baseline {
	files := make(map[string]Entry, len(b.Files))
	for name, e := range b.Files {
		e.Link = f(e.Link)
		files[f(name)] = e
	}
	hits := make([]HitCount, len(b.Hits))
	for i, h := range b.Hits {
		h.File = f(h.File)
		hits[i] = h
	}
	b.Files, b.Hits = files, hits
	return b
}

// recordName spells a file name or a link's target for the record. JSON
// holds only UTF-8, and a file name need not be (on Linux), nor a link's
// target (anywhere), so every byte that is not part of valid UTF-8, and
// every "%", is written as %XX in upper-case hex. It is one to one, and
// readName undoes it.
func recordName(s string) string {
	if utf8.ValidString(s) && !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && n == 1) || r == '%' {
			fmt.Fprintf(&b, "%%%02X", s[i])
			i++
			continue
		}
		b.WriteString(s[i : i+n])
		i += n
	}
	return b.String()
}

// readName undoes recordName. ok is false for a name recordName would not
// have written, so two spellings cannot name one file.
func readName(s string) (name string, ok bool) {
	if !strings.Contains(s, "%") {
		return s, utf8.ValidString(s)
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '%' {
			b.WriteByte(s[i])
			i++
			continue
		}
		if i+3 > len(s) {
			return "", false
		}
		v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil {
			return "", false
		}
		b.WriteByte(byte(v))
		i += 3
	}
	name = b.String()
	return name, recordName(name) == s
}

// Change is one difference between two policy views. Sign is "+" when the
// new side has or asks for more, "-" for less and "~" for neither.
type Change struct {
	Sign  string `json:"sign"`
	Field string `json:"field"` // manifest | network | write | read | deny | exec | env
	Text  string `json:"text"`
}

// ScanChange is a scan rule that matches lines of a file it did not match
// ("+") or no longer matches lines it did ("-"). Lines are told apart by
// their text, so a line that only moved is not a change. For a "+", Line
// and Snippet are the first new matching line as the file is now; a "-"
// has neither, since no code is kept.
type ScanChange struct {
	Sign     string        `json:"sign"`
	Category scan.Category `json:"category"`
	File     string        `json:"file"`
	Pattern  string        `json:"pattern"`
	N        int           `json:"n"` // how many lines more or fewer
	Line     int           `json:"line,omitempty"`
	Snippet  string        `json:"snippet,omitempty"`
}

// FileChange is a file or symlink added ("A"), modified ("M") or deleted
// ("D"). Kind is "link" or "other" for the side that is not a file (the
// new side, the old for a "D"), with Link the link's target as written.
// Note says what changed when it is not the content: "now a link",
// "no longer a link", "now executable", "no longer executable", or, for
// PERMISSIONS.yaml or SKILL.md behind an unchanged link, "the file it
// points at changed".
type FileChange struct {
	Op   string `json:"op"`
	Path string `json:"path"`
	Kind string `json:"kind,omitempty"`
	Link string `json:"link,omitempty"`
	Note string `json:"note,omitempty"`
}

// OutsideLink is a link in the skill whose target leaves it.
type OutsideLink struct {
	Path string `json:"path"`
	Link string `json:"link"`
}

// Result is how one skill compares with its baseline.
type Result struct {
	Name     string     `json:"name"`
	Source   string     `json:"source"`
	Root     string     `json:"root"`
	Status   string     `json:"status"`
	OldHash  string     `json:"oldHash,omitempty"`
	NewHash  string     `json:"newHash,omitempty"`
	Accepted *time.Time `json:"accepted,omitempty"`
	// Problem says why a skill is not compared (Unreadable, Damaged,
	// TooLarge).
	Problem string `json:"problem,omitempty"`
	// ManifestLink and SkillMDLink are set when PERMISSIONS.yaml or
	// SKILL.md is a symlink: diff reads the file it points at.
	ManifestLink string `json:"manifestLink,omitempty"`
	SkillMDLink  string `json:"skillMdLink,omitempty"`
	// OutsideLinks are the links whose target leaves the skill (State's
	// Outside). diff compares them by target only: what is behind them can
	// change without a change here.
	OutsideLinks []OutsideLink `json:"outsideLinks,omitempty"`

	// Declared is the manifest as written, old against new.
	Declared []Change `json:"declared,omitempty"`
	// Effective is what a run gets, old manifest against new, both under
	// the grant as it is now. EffectiveNote says why it is empty when
	// that needs saying.
	Effective     []Change `json:"effective,omitempty"`
	EffectiveNote string   `json:"effectiveNote,omitempty"`
	// Ungranted is what the skill asks for now that the grant refuses.
	Ungranted []string `json:"ungranted,omitempty"`

	OldCaps []scan.Category `json:"oldCaps,omitempty"`
	NewCaps []scan.Category `json:"newCaps,omitempty"`
	Scan    []ScanChange    `json:"scan,omitempty"`
	// ScanNote is set when the record left scan matches out: a "+" line
	// may then be one that was there.
	ScanNote string `json:"scanNote,omitempty"`

	Files []FileChange `json:"files,omitempty"`
}

// Compare sets st, one read of sk as it is now, against its baseline. old
// is nil when the skill was never accepted. grant is the skill's grant as
// it is now (manifest.Grant), before the manifest clips it.
func Compare(old *Baseline, sk Skill, st State, grant manifest.Effective) Result {
	r := Result{Name: sk.Name, Source: sk.Source, Root: sk.Root, NewHash: st.Fingerprint,
		ManifestLink: st.ManifestLink, SkillMDLink: st.SkillMDLink}
	if st.Over != "" {
		r.Status, r.Problem, r.NewHash = TooLarge, st.Over, ""
		return r
	}
	r.OutsideLinks = OutsideLinks(st)
	if old == nil {
		r.Status = New
		return r
	}
	at := old.Accepted
	r.Accepted, r.OldHash = &at, old.Hash
	if old.Hash == st.Fingerprint {
		r.Status = Unchanged
		return r
	}
	r.Status = Changed

	// The manifest, as written.
	var oldReq *manifest.Manifest
	if old.Manifest == "ok" {
		if m, err := manifest.ParseBytes(old.ManifestText); err == nil {
			oldReq = &m
		}
	}
	oldUsable := old.Manifest == "none" || oldReq != nil
	newUsable := st.Manifest == "none" || st.Manifest == "ok"
	switch {
	case old.Manifest == st.Manifest && old.Manifest != "ok":
		// none and none, or invalid and invalid: nothing to say
	case st.Manifest == "invalid":
		r.Declared = append(r.Declared, Change{"~", "manifest", "PERMISSIONS.yaml no longer parses: a run is refused until it does"})
	case old.Manifest == "none":
		r.Declared = append(r.Declared, Change{"~", "manifest", "PERMISSIONS.yaml added"})
	case st.Manifest == "none":
		r.Declared = append(r.Declared, Change{"+", "manifest", "PERMISSIONS.yaml removed: the skill now gets all of your grant"})
	case old.Manifest == "invalid":
		r.Declared = append(r.Declared, Change{"~", "manifest", "PERMISSIONS.yaml parses again"})
	}
	if oldReq != nil && st.Request != nil {
		r.Declared = append(r.Declared, diffViews(oldReq.View(), st.Request.View())...)
	}

	// What a run gets, both sides under today's grant.
	newEff := grant
	if st.Request != nil {
		newEff, r.Ungranted = manifest.Clip(*st.Request, grant)
	}
	switch {
	case !newUsable:
		r.EffectiveNote = "nothing runs while the manifest is invalid"
	case !oldUsable:
		r.EffectiveNote = "the accepted manifest cannot be read back, so the old side is unknown"
	default:
		oldEff := grant
		if oldReq != nil {
			oldEff, _ = manifest.Clip(*oldReq, grant)
		}
		r.Effective = diffViews(oldEff.View(), newEff.View())
		if len(r.Effective) == 0 && hasSign(r.Declared, "+") {
			r.EffectiveNote = "no change: your grant does not cover what it now asks for"
		}
	}

	// The scan.
	newCaps := scan.Flags(st.Hits)
	if !sameCaps(old.Caps, newCaps) {
		r.OldCaps, r.NewCaps = append([]scan.Category{}, old.Caps...), append([]scan.Category{}, newCaps...)
	}
	r.Scan = diffHits(old.Hits, st.Hits)
	if old.HitsOmitted > 0 {
		r.ScanNote = fmt.Sprintf("the record left out %d scan matches, so a + line may be one that was there", old.HitsOmitted)
	}

	// The files, and PERMISSIONS.yaml and SKILL.md as read through a link.
	r.Files = diffFiles(old.Files, st.Entries)
	r.Files = readThrough(r.Files, "PERMISSIONS.yaml", old.ManifestSum, st.ManifestSum, old.Files, st.Entries)
	r.Files = readThrough(r.Files, "SKILL.md", old.SkillMDSum, st.SkillMDSum, old.Files, st.Entries)
	sort.Slice(r.Files, func(i, j int) bool { return r.Files[i].Path < r.Files[j].Path })
	return r
}

// readThrough adds a line for name, PERMISSIONS.yaml or SKILL.md, when it
// is a link on either side, what diff read through it changed, and the
// files list has no line for it yet (a link whose target text changed, or
// a file that became a link, already has one).
func readThrough(files []FileChange, name, oldSum, newSum string, old, now map[string]Entry) []FileChange {
	if oldSum == newSum || (old[name].Link == "" && now[name].Link == "") {
		return files
	}
	for _, f := range files {
		if f.Path == name {
			return files
		}
	}
	e := now[name]
	return append(files, FileChange{Op: "M", Path: name, Kind: entryKind(e), Link: e.Link, Note: "the file it points at changed"})
}

// OutsideLinks are st's links that leave the skill, with their targets.
func OutsideLinks(st State) []OutsideLink {
	var out []OutsideLink
	for _, rel := range st.Outside {
		out = append(out, OutsideLink{Path: rel, Link: st.Entries[rel].Link})
	}
	return out
}

func hasSign(cs []Change, sign string) bool {
	for _, c := range cs {
		if c.Sign == sign {
			return true
		}
	}
	return false
}

func sameCaps(a, b []scan.Category) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func netRank(s string) int {
	switch s {
	case "localhost":
		return 1
	case "all":
		return 2
	}
	return 0
}

// diffViews lists how view b differs from view a, field by field in a
// fixed order. A nil Read is "everything except the deny list" on both a
// request and a resolved policy.
func diffViews(a, b manifest.View) []Change {
	var out []Change
	if a.Network != b.Network {
		sign := "-"
		if netRank(b.Network) > netRank(a.Network) {
			sign = "+"
		}
		out = append(out, Change{sign, "network", a.Network + " → " + b.Network})
	}
	out = append(out, diffSet("write", a.Write, b.Write, "+", "-", "", "")...)
	switch {
	case a.Read == nil && b.Read != nil:
		out = append(out, Change{"-", "read", fmt.Sprintf("everything → %s only", countOf(len(b.Read), "listed path"))})
	case a.Read != nil && b.Read == nil:
		out = append(out, Change{"+", "read", fmt.Sprintf("%s → everything except the deny list", countOf(len(a.Read), "listed path"))})
	default:
		out = append(out, diffSet("read", a.Read, b.Read, "+", "-", "", "")...)
	}
	// A deny entry that goes away is more access, one that arrives is less.
	deny := func(v manifest.View) []string { return append(append([]string(nil), v.Deny...), v.DenyPatterns...) }
	out = append(out, diffSet("deny", deny(a), deny(b), "-", "+", "now also denies ", "no longer denies ")...)
	switch {
	case a.ExecAny && !b.ExecAny:
		out = append(out, Change{"-", "exec", fmt.Sprintf("any program → %s", countOf(len(b.Exec), "listed program"))})
	case !a.ExecAny && b.ExecAny:
		out = append(out, Change{"+", "exec", fmt.Sprintf("%s → any program", countOf(len(a.Exec), "listed program"))})
	case !a.ExecAny:
		out = append(out, diffSet("exec", a.Exec, b.Exec, "+", "-", "", "")...)
	}
	out = append(out, diffSet("env", a.Env, b.Env, "+", "-", "", "")...)
	return out
}

func countOf(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// diffSet lists the entries only in b (addSign, addWord) and then those
// only in a (delSign, delWord), each sorted.
func diffSet(field string, a, b []string, addSign, delSign, addWord, delWord string) []Change {
	in := func(list []string) map[string]bool {
		m := make(map[string]bool, len(list))
		for _, s := range list {
			m[s] = true
		}
		return m
	}
	am, bm := in(a), in(b)
	var added, removed []string
	for s := range bm {
		if !am[s] {
			added = append(added, s)
		}
	}
	for s := range am {
		if !bm[s] {
			removed = append(removed, s)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	var out []Change
	for _, s := range added {
		out = append(out, Change{addSign, field, addWord + s})
	}
	for _, s := range removed {
		out = append(out, Change{delSign, field, delWord + s})
	}
	return out
}

// diffHits compares rule matches per (category, file, rule) by the text of
// each matched line, so a line that only moved is not a change and a "+"
// shows a line that is new, not the first match in the file. More matches
// come first, in the scan's own order (file, line), then fewer, by file and
// rule.
func diffHits(old []HitCount, now []scan.Hit) []ScanChange {
	was := map[hitKey]map[string]int{}
	for _, h := range old {
		key := hitKey{h.Category, h.File, h.Pattern}
		if was[key] == nil {
			was[key] = map[string]int{}
		}
		for _, id := range h.Lines {
			was[key][id]++
		}
	}
	added := map[hitKey]int{}
	first := map[hitKey]scan.Hit{}
	var order []hitKey
	for _, h := range now {
		key := hitKey{h.Category, h.File, h.Pattern}
		if id := lineID(h.Snippet); was[key][id] > 0 {
			was[key][id]--
			continue
		}
		if added[key] == 0 {
			first[key] = h
			order = append(order, key)
		}
		added[key]++
	}
	var out []ScanChange
	for _, key := range order {
		h := first[key]
		out = append(out, ScanChange{Sign: "+", Category: key.c, File: key.f, Pattern: key.p, N: added[key], Line: h.Line, Snippet: h.Snippet})
	}
	var gone []ScanChange
	for _, h := range old {
		key := hitKey{h.Category, h.File, h.Pattern}
		n := 0
		for _, c := range was[key] {
			n += c
		}
		if n > 0 {
			gone = append(gone, ScanChange{Sign: "-", Category: key.c, File: key.f, Pattern: key.p, N: n})
			delete(was, key)
		}
	}
	sort.SliceStable(gone, func(i, j int) bool {
		if gone[i].File != gone[j].File {
			return gone[i].File < gone[j].File
		}
		return gone[i].Pattern < gone[j].Pattern
	})
	return append(out, gone...)
}

func entryKind(e Entry) string {
	switch {
	case e.Link != "":
		return "link"
	case e.Other != "":
		return "other"
	}
	return ""
}

// diffFiles lists the entries added, modified and deleted, by path.
func diffFiles(old, now map[string]Entry) []FileChange {
	var out []FileChange
	for p, e := range now {
		was, ok := old[p]
		switch {
		case !ok:
			out = append(out, FileChange{Op: "A", Path: p, Kind: entryKind(e), Link: e.Link})
		case was != e:
			fc := FileChange{Op: "M", Path: p, Kind: entryKind(e), Link: e.Link}
			switch {
			case was.Link == "" && e.Link != "":
				fc.Note = "now a link"
			case was.Link != "" && e.Link == "":
				fc.Note = "no longer a link"
			case was.Sum == e.Sum && e.Sum != "" && !was.Exec && e.Exec:
				fc.Note = "now executable"
			case was.Sum == e.Sum && e.Sum != "" && was.Exec && !e.Exec:
				fc.Note = "no longer executable"
			}
			out = append(out, fc)
		}
	}
	for p, e := range old {
		if _, ok := now[p]; !ok {
			out = append(out, FileChange{Op: "D", Path: p, Kind: entryKind(e), Link: e.Link})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

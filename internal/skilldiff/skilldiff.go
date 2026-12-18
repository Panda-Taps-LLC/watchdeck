// Package skilldiff says how a skill changed since it was accepted.
//
// A Baseline is what a skill looked like at the moment its owner accepted
// it: the tree hash, the PERMISSIONS.yaml text, what the static scan found
// and a hash per file. Baselines live in watchdeck's state dir, which a
// sandboxed run cannot read or write. Compare sets a baseline against the
// skill as it is now and reports four things: what the manifest asks for,
// what a run would get under the grant as it is now, what the scan finds,
// and which files differ.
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
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/audit"
	"github.com/Panda-Taps-LLC/watchdeck/internal/inventory"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/safeio"
	"github.com/Panda-Taps-LLC/watchdeck/internal/scan"
)

const (
	// DirName is the baselines directory under the state dir.
	DirName = "baselines"
	// MaxFiles caps the per-file hashes kept for one skill. A larger tree
	// is compared by its tree hash, manifest and scan only.
	MaxFiles = 4000
	// maxBaseline caps a baseline file on read.
	maxBaseline = 4 << 20
	version     = 1
)

// Statuses of a Result.
const (
	Unchanged  = "unchanged"
	Changed    = "changed"
	New        = "new"        // no baseline: never accepted
	Unreadable = "unreadable" // the skill's tree could not be hashed
)

// HitCount is how many lines of one file matched one scan rule.
type HitCount struct {
	Category scan.Category `json:"category"`
	File     string        `json:"file"`
	Pattern  string        `json:"pattern"`
	N        int           `json:"n"`
}

// Baseline is one skill as it was accepted.
type Baseline struct {
	V        int       `json:"v"`
	Name     string    `json:"name"`
	Source   string    `json:"source"`
	Root     string    `json:"root"`
	Accepted time.Time `json:"accepted"`
	Hash     string    `json:"hash"`
	// Manifest is none, ok or invalid, as audit reports it. ManifestText
	// is the PERMISSIONS.yaml as it was (at most 64 KiB, the size Parse
	// accepts), kept so the old request can be clipped by today's grant.
	Manifest     string          `json:"manifest"`
	ManifestText string          `json:"manifestText,omitempty"`
	Caps         []scan.Category `json:"caps"`
	Hits         []HitCount      `json:"hits"`
	// Files is nil when the tree had more than MaxFiles files.
	Files map[string]string `json:"files,omitempty"`
}

// Key identifies a skill across updates. A plugin's skill is its plugin id
// and name, because its directory changes with every version; any other
// skill is where it was discovered (the path as found, not resolved: an
// installer may repoint a symlink to a new version).
func Key(row audit.Row) string {
	if row.PluginID != "" {
		return "plugin\x00" + row.PluginID + "\x00" + row.Name
	}
	return row.Source + "\x00" + row.Root
}

func path(stateDir, key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(stateDir, DirName, hex.EncodeToString(sum[:12])+".json")
}

// Snapshot is the baseline of row as it is now. row must carry its scan
// hits (audit's Verbose). A tree that cannot be hashed is an error: there
// is nothing to compare a later state with.
func Snapshot(row audit.Row, now time.Time) (Baseline, error) {
	if row.Hash == "" {
		return Baseline{}, fmt.Errorf("skilldiff: %s: the skill's files could not be hashed", manifest.DisplayPath(row.Name))
	}
	b := Baseline{
		V: version, Name: row.Name, Source: row.Source, Root: row.Root,
		Accepted: now.UTC().Truncate(time.Second),
		Hash:     row.Hash, Manifest: row.ManifestStatus,
		Caps: append([]scan.Category{}, row.Caps...),
		Hits: countHits(row.Hits),
	}
	if row.ManifestStatus != "none" && row.ManifestPath != "" {
		// An unreadable or oversized manifest is recorded as invalid with
		// no text; Compare then has no old request to clip.
		if text, err := safeio.ReadRegular(row.ManifestPath, safeio.MaxUntrusted, false); err == nil {
			b.ManifestText = string(text)
		}
	}
	files, ok, err := inventory.FileHashes(row.RealRoot, MaxFiles)
	if err != nil {
		return Baseline{}, fmt.Errorf("skilldiff: %s: %w", manifest.DisplayPath(row.Name), err)
	}
	if ok {
		b.Files = files
	}
	return b, nil
}

func countHits(hits []scan.Hit) []HitCount {
	type k struct {
		c    scan.Category
		f, p string
	}
	n := map[k]int{}
	var order []k
	for _, h := range hits {
		key := k{h.Category, h.File, h.Pattern}
		if n[key] == 0 {
			order = append(order, key)
		}
		n[key]++
	}
	out := make([]HitCount, 0, len(order))
	for _, key := range order {
		out = append(out, HitCount{Category: key.c, File: key.f, Pattern: key.p, N: n[key]})
	}
	return out
}

// Save writes b as the baseline of key, replacing any earlier one. The
// file is written beside its final name and renamed, mode 0600 in a 0700
// directory.
func Save(stateDir, key string, b Baseline) error {
	if stateDir == "" {
		return errors.New("skilldiff: no state dir")
	}
	dir := filepath.Join(stateDir, DirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("skilldiff: %w", err)
	}
	data, err := json.MarshalIndent(b, "", " ")
	if err != nil {
		return fmt.Errorf("skilldiff: %w", err)
	}
	f, err := os.CreateTemp(dir, ".baseline-*")
	if err != nil {
		return fmt.Errorf("skilldiff: %w", err)
	}
	name := f.Name()
	_, werr := f.Write(append(data, '\n'))
	cerr := f.Close()
	if werr != nil || cerr != nil || os.Chmod(name, 0o600) != nil {
		os.Remove(name)
		return fmt.Errorf("skilldiff: writing the baseline failed: %w", errors.Join(werr, cerr))
	}
	if err := os.Rename(name, path(stateDir, key)); err != nil {
		os.Remove(name)
		return fmt.Errorf("skilldiff: %w", err)
	}
	return nil
}

// Load reads the baseline of key. ok is false when there is none. A file
// that does not parse, or is of another version, is an error and not "no
// baseline": the caller must not present a damaged record as a new skill.
func Load(stateDir, key string) (b Baseline, ok bool, err error) {
	if stateDir == "" {
		return Baseline{}, false, nil
	}
	data, err := safeio.ReadRegular(path(stateDir, key), maxBaseline, true)
	if errors.Is(err, fs.ErrNotExist) {
		return Baseline{}, false, nil
	}
	if err != nil {
		return Baseline{}, false, fmt.Errorf("skilldiff: baseline: %w", err)
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return Baseline{}, false, fmt.Errorf("skilldiff: baseline does not parse: %w", err)
	}
	if b.V != version {
		return Baseline{}, false, fmt.Errorf("skilldiff: baseline has version %d, this watchdeck reads %d", b.V, version)
	}
	return b, true, nil
}

// Change is one difference between two policy views. Sign is "+" when the
// new side has or asks for more, "-" for less and "~" for neither.
type Change struct {
	Sign  string `json:"sign"`
	Field string `json:"field"` // manifest | network | write | read | deny | exec | env
	Text  string `json:"text"`
}

// ScanChange is a scan rule that matches more ("+") or fewer ("-") lines
// of a file than it did. Line and Snippet are the first matching line as
// the file is now, and are absent for a "-".
type ScanChange struct {
	Sign     string        `json:"sign"`
	Category scan.Category `json:"category"`
	File     string        `json:"file"`
	Pattern  string        `json:"pattern"`
	N        int           `json:"n"` // how many lines more or fewer
	Line     int           `json:"line,omitempty"`
	Snippet  string        `json:"snippet,omitempty"`
}

// FileChange is a file added ("A"), modified ("M") or deleted ("D").
type FileChange struct {
	Op   string `json:"op"`
	Path string `json:"path"`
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

	Files []FileChange `json:"files,omitempty"`
	// FilesUnknown is set when either side has more than MaxFiles files:
	// the tree hash differs and the files are not listed.
	FilesUnknown bool `json:"filesUnknown,omitempty"`
}

// Compare sets row (with its scan hits) against its baseline. old is nil
// when the skill was never accepted. grant is the skill's grant as it is
// now (manifest.Grant), before the manifest clips it.
func Compare(old *Baseline, row audit.Row, grant manifest.Effective) Result {
	r := Result{Name: row.Name, Source: row.Source, Root: row.Root, NewHash: row.Hash}
	if row.Hash == "" {
		r.Status = Unreadable
		return r
	}
	if old == nil {
		r.Status = New
		return r
	}
	at := old.Accepted
	r.Accepted, r.OldHash = &at, old.Hash
	if old.Hash == row.Hash {
		r.Status = Unchanged
		return r
	}
	r.Status = Changed
	r.Ungranted = append([]string(nil), row.Ungranted...)

	// The manifest, as written.
	var oldReq *manifest.Manifest
	if old.Manifest == "ok" {
		if m, err := manifest.ParseBytes([]byte(old.ManifestText)); err == nil {
			oldReq = &m
		}
	}
	oldUsable := old.Manifest == "none" || oldReq != nil
	newUsable := row.ManifestStatus == "none" || row.ManifestStatus == "ok"
	switch {
	case old.Manifest == row.ManifestStatus && old.Manifest != "ok":
		// none and none, or invalid and invalid: nothing to say
	case row.ManifestStatus == "invalid":
		r.Declared = append(r.Declared, Change{"~", "manifest", "PERMISSIONS.yaml no longer parses: a run is refused until it does"})
	case old.Manifest == "none":
		r.Declared = append(r.Declared, Change{"~", "manifest", "PERMISSIONS.yaml added"})
	case row.ManifestStatus == "none":
		r.Declared = append(r.Declared, Change{"+", "manifest", "PERMISSIONS.yaml removed: the skill now gets all of your grant"})
	case old.Manifest == "invalid":
		r.Declared = append(r.Declared, Change{"~", "manifest", "PERMISSIONS.yaml parses again"})
	}
	if oldReq != nil && row.Request != nil {
		ov := oldReq.View()
		r.Declared = append(r.Declared, diffViews(ov, *row.Request)...)
	}

	// What a run gets, both sides under today's grant.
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
		r.Effective = diffViews(oldEff.View(), row.EffectiveDetail)
		if len(r.Effective) == 0 && hasSign(r.Declared, "+") {
			r.EffectiveNote = "no change: your grant does not cover what it now asks for"
		}
	}

	// The scan.
	if !sameCaps(old.Caps, row.Caps) {
		r.OldCaps, r.NewCaps = append([]scan.Category{}, old.Caps...), append([]scan.Category{}, row.Caps...)
	}
	r.Scan = diffHits(old.Hits, row.Hits)

	// The files.
	now, ok, err := inventory.FileHashes(row.RealRoot, MaxFiles)
	if old.Files == nil || !ok || err != nil {
		r.FilesUnknown = true
	} else {
		r.Files = diffFiles(old.Files, now)
	}
	return r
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

// diffHits compares rule matches per (category, file, rule), ignoring line
// numbers, which move whenever a file is edited. More matches come first,
// in the scan's own order (file, line), then fewer, by file and rule.
func diffHits(old []HitCount, now []scan.Hit) []ScanChange {
	type k struct {
		c    scan.Category
		f, p string
	}
	was := map[k]int{}
	for _, h := range old {
		was[k{h.Category, h.File, h.Pattern}] = h.N
	}
	is := map[k]int{}
	first := map[k]scan.Hit{}
	var order []k
	for _, h := range now {
		key := k{h.Category, h.File, h.Pattern}
		if is[key] == 0 {
			first[key] = h
			order = append(order, key)
		}
		is[key]++
	}
	var out []ScanChange
	for _, key := range order {
		if d := is[key] - was[key]; d > 0 {
			h := first[key]
			out = append(out, ScanChange{Sign: "+", Category: key.c, File: key.f, Pattern: key.p, N: d, Line: h.Line, Snippet: h.Snippet})
		}
	}
	var gone []ScanChange
	for _, h := range old {
		key := k{h.Category, h.File, h.Pattern}
		if d := h.N - is[key]; d > 0 {
			gone = append(gone, ScanChange{Sign: "-", Category: key.c, File: key.f, Pattern: key.p, N: d})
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

func diffFiles(old, now map[string]string) []FileChange {
	var out []FileChange
	for p, sum := range now {
		switch was, ok := old[p]; {
		case !ok:
			out = append(out, FileChange{"A", p})
		case was != sum:
			out = append(out, FileChange{"M", p})
		}
	}
	for p := range old {
		if _, ok := now[p]; !ok {
			out = append(out, FileChange{"D", p})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

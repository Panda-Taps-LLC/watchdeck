package skilldiff

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/Panda-Taps-LLC/watchdeck/internal/inventory"
	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/safeio"
	"github.com/Panda-Taps-LLC/watchdeck/internal/scan"
)

// Bounds of one read of a skill (ReadSkill). A skill past any of them is
// "too large to compare whole": diff says so and never says "unchanged".
const (
	// MaxEntries caps the files, links and other entries of one skill.
	MaxEntries = 20000
	// MaxTreeBytes caps the bytes read from one skill in all.
	MaxTreeBytes = 256 << 20
	// MaxFileBytes caps one file. A larger file is named in State.Over.
	MaxFileBytes = 32 << 20
)

// The bounds in force; tests lower them.
var (
	maxEntries   = MaxEntries
	maxTreeBytes = int64(MaxTreeBytes)
	maxFileBytes = int64(MaxFileBytes)
)

// Entry is one thing in a skill's tree that is not a directory. Exactly
// one of Sum, Link and Other is set.
type Entry struct {
	// Sum is the SHA-256 of a regular file's content; Exec says whether
	// it has an executable bit.
	Sum  string `json:"sum,omitempty"`
	Exec bool   `json:"exec,omitempty"`
	// Link is a symlink's target as written. The file it points at is not
	// read, except for PERMISSIONS.yaml and SKILL.md (State).
	Link string `json:"link,omitempty"`
	// Other is the type of anything else (a FIFO, a socket, a device). It
	// is never opened.
	Other string `json:"other,omitempty"`
}

// State is one read of a skill as it is now. Every field comes from the
// same pass over the tree: the entries, the manifest as manifest.Parse
// reads it, and the scan's hits, taken from the bytes that were hashed.
type State struct {
	// Fingerprint is a SHA-256 over everything below. Two reads with the
	// same fingerprint saw the same skill.
	Fingerprint string
	// Entries is every file, symlink and other entry below the skill root,
	// by slash-separated path, .git excepted. node_modules is included.
	Entries map[string]Entry
	// Over says why the skill is past a bound ("" when it was read whole).
	// Entries, hits and the fingerprint are then partial.
	Over string

	// Manifest is none, ok or invalid, decided from ManifestBytes the way
	// manifest.Parse decides: the file at PERMISSIONS.yaml, read through a
	// symlink, at most 64 KiB, a regular file. ManifestBytes and Request
	// are set only when it is ok.
	Manifest      string
	ManifestBytes []byte
	Request       *manifest.Manifest
	// ManifestLink and SkillMDLink are the targets, as written, of
	// PERMISSIONS.yaml and SKILL.md when either is a symlink.
	ManifestLink string
	SkillMDLink  string

	// Hits is what the static scan finds, as scan.Dir would.
	Hits []scan.Hit
}

// ReadSkill reads the skill whose resolved directory is root once. A
// directory or file that cannot be read is an error: what diff cannot see
// it cannot compare. A tree past a bound is not an error; State.Over says
// so.
func ReadSkill(root string) (State, error) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return State{}, errors.New("its directory cannot be read")
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return State{}, errors.New("its directory cannot be read")
	}
	r := reader{real: real, st: State{Entries: map[string]Entry{}}}
	if err := r.walk(); err != nil {
		return State{}, err
	}
	r.readManifest()
	if err := r.readSkillMD(); err != nil {
		return State{}, err
	}
	scan.Sort(r.st.Hits)
	r.st.Fingerprint = fingerprint(r.st, r.manifestSum, r.skillMDSum)
	return r.st, nil
}

type reader struct {
	real                    string
	st                      State
	total                   int64
	manifestSum, skillMDSum string
}

// over records the first bound the read passed.
func (r *reader) over(why string) {
	if r.st.Over == "" {
		r.st.Over = why
	}
}

func (r *reader) walk() error {
	err := filepath.WalkDir(r.real, func(p string, d fs.DirEntry, walkErr error) error {
		rel := "."
		if p != r.real {
			rel = filepath.ToSlash(p[len(r.real)+1:])
		}
		if walkErr != nil {
			return fmt.Errorf("%s cannot be read", rel)
		}
		if d.IsDir() {
			if p != r.real && d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if len(r.st.Entries) >= maxEntries {
			r.over(fmt.Sprintf("more than %d files and links", maxEntries))
			return fs.SkipAll
		}
		switch t := d.Type(); {
		case t&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return fmt.Errorf("%s cannot be read", rel)
			}
			r.st.Entries[rel] = Entry{Link: target}
		case t.IsRegular():
			return r.file(p, rel, d)
		default:
			r.st.Entries[rel] = Entry{Other: typeName(t)}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

// file reads one regular file: hashed, and scanned when scan.Dir would
// scan it, from the same bytes.
func (r *reader) file(p, rel string, d fs.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return fmt.Errorf("%s cannot be read", rel)
	}
	if info.Size() > maxFileBytes {
		r.over(tooBig(rel))
		r.st.Entries[rel] = Entry{Other: "too large"}
		return nil
	}
	if r.total+info.Size() > maxTreeBytes {
		r.over(fmt.Sprintf("more than %s of files", mib(maxTreeBytes)))
		return fs.SkipAll
	}
	// Not following a link, not blocking, a regular file only: a file
	// swapped for a link or a FIFO after the walk listed it is an error.
	b, err := safeio.ReadRegular(p, maxFileBytes, true)
	if errors.Is(err, safeio.ErrTooLarge) {
		r.over(tooBig(rel))
		r.st.Entries[rel] = Entry{Other: "too large"}
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s cannot be read", rel)
	}
	r.total += int64(len(b))
	sum := sha256.Sum256(b)
	r.st.Entries[rel] = Entry{Sum: hex.EncodeToString(sum[:]), Exec: info.Mode()&0o111 != 0}
	if inventory.InScriptTree(rel) {
		if lang, ok := inventory.ClassifyHead(path.Base(rel), info.Mode(), b); ok {
			r.st.Hits = append(r.st.Hits, scan.Content(lang, rel, b)...)
		}
	}
	return nil
}

// readManifest reads PERMISSIONS.yaml as manifest.Parse does.
func (r *reader) readManifest() {
	p := filepath.Join(r.real, "PERMISSIONS.yaml")
	r.st.ManifestLink = linkTarget(p)
	b, err := safeio.ReadRegular(p, safeio.MaxUntrusted, false)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.st.Manifest, r.manifestSum = "none", "none"
		return
	case err != nil:
		r.st.Manifest, r.manifestSum = "invalid", "unreadable"
		return
	}
	r.total += int64(len(b))
	sum := sha256.Sum256(b)
	m, perr := manifest.ParseBytes(b)
	if perr != nil {
		r.st.Manifest, r.manifestSum = "invalid", "invalid "+hex.EncodeToString(sum[:])
		return
	}
	r.st.Manifest, r.manifestSum = "ok", "ok "+hex.EncodeToString(sum[:])
	r.st.ManifestBytes, r.st.Request = b, &m
}

// readSkillMD reads SKILL.md through a symlink, as discovery and the scan
// do, and scans it for instruction-level patterns.
func (r *reader) readSkillMD() error {
	p := filepath.Join(r.real, "SKILL.md")
	r.st.SkillMDLink = linkTarget(p)
	b, err := safeio.ReadRegular(p, maxFileBytes, false)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.skillMDSum = "none"
		return nil
	case errors.Is(err, safeio.ErrTooLarge):
		r.over(tooBig("SKILL.md"))
		r.skillMDSum = "too large"
		return nil
	case errors.Is(err, safeio.ErrNotRegular):
		// Discovery reads no such SKILL.md either (skills.SkillMDIrregular).
		r.skillMDSum = "not a regular file"
		return nil
	case err != nil:
		return errors.New("SKILL.md cannot be read")
	}
	r.total += int64(len(b))
	sum := sha256.Sum256(b)
	r.skillMDSum = hex.EncodeToString(sum[:])
	r.st.Hits = append(r.st.Hits, scan.Content("skillmd", "SKILL.md", b)...)
	return nil
}

// tooBig names a file past the one-file bound.
func tooBig(rel string) string {
	return fmt.Sprintf("%s is larger than %s", rel, mib(maxFileBytes))
}

func mib(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

// linkTarget is the target of p when p is a symlink, else "".
func linkTarget(p string) string {
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		return ""
	}
	target, err := os.Readlink(p)
	if err != nil {
		return "?"
	}
	return target
}

func typeName(t fs.FileMode) string {
	switch {
	case t&fs.ModeNamedPipe != 0:
		return "fifo"
	case t&fs.ModeSocket != 0:
		return "socket"
	case t&fs.ModeDevice != 0:
		return "device"
	}
	return "special file"
}

// fingerprint is one SHA-256 over every entry, the manifest and SKILL.md
// as read, and the bound passed, each value quoted so no two states write
// the same stream.
func fingerprint(st State, manifestSum, skillMDSum string) string {
	rels := make([]string, 0, len(st.Entries))
	for rel := range st.Entries {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	h := sha256.New()
	fmt.Fprintf(h, "watchdeck diff %d\n", version)
	for _, rel := range rels {
		e := st.Entries[rel]
		fmt.Fprintf(h, "entry %s %s %t %s %s\n", strconv.Quote(rel), e.Sum, e.Exec, strconv.Quote(e.Link), strconv.Quote(e.Other))
	}
	fmt.Fprintf(h, "manifest %s\nskill.md %s\nover %s\n", manifestSum, skillMDSum, strconv.Quote(st.Over))
	return hex.EncodeToString(h.Sum(nil))
}

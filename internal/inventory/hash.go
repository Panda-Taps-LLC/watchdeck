package inventory

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"sort"

	"github.com/Panda-Taps-LLC/watchdeck/internal/safeio"
)

// hashSkipDir mirrors vercel-labs/skills: only these two directory names are
// skipped, everything else (lockfiles, images, dotfiles) is hashed.
func hashSkipDir(name string) bool { return name == ".git" || name == "node_modules" }

// Hash computes the vercel-labs/skills folder hash of root: every regular file
// below root except under `.git` and `node_modules`, relative paths sorted in
// byte order, one SHA-256 over `relpath` then `content` for each file, hex
// encoded. root may be a symlink. Symlinks inside the tree are ignored, as
// they are by the reference implementation's isFile()/isDirectory() checks.
//
// Caveat: the reference sorts with JavaScript localeCompare, so this value
// equals the vercel lock hash only for all-lowercase-ASCII trees. It is still
// a stable content fingerprint for change detection.
func Hash(root string) (string, error) {
	real, files, err := hashedFiles(root)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, rel := range files {
		if err := hashFile(h, rel, filepath.Join(real, filepath.FromSlash(rel))); err != nil {
			return "", fmt.Errorf("inventory: hash: %w", err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FileHashes is the SHA-256 of the content of each file Hash covers, keyed
// by its slash-separated path relative to root: which files differ between
// two trees whose Hash differs. A tree of more than max files gives ok
// false and no map (the caller says so instead of listing files).
func FileHashes(root string, max int) (sums map[string]string, ok bool, err error) {
	real, files, err := hashedFiles(root)
	if err != nil {
		return nil, false, err
	}
	if len(files) > max {
		return nil, false, nil
	}
	sums = make(map[string]string, len(files))
	for _, rel := range files {
		h := sha256.New()
		if err := hashFile(h, "", filepath.Join(real, filepath.FromSlash(rel))); err != nil {
			return nil, false, fmt.Errorf("inventory: hash: %w", err)
		}
		sums[rel] = hex.EncodeToString(h.Sum(nil))
	}
	return sums, true, nil
}

// hashedFiles lists the files Hash covers, sorted in byte order, with the
// resolved root they are relative to.
func hashedFiles(root string) (real string, files []string, err error) {
	real, err = realDir(root)
	if err != nil {
		return "", nil, err
	}
	err = filepath.WalkDir(real, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != real && hashSkipDir(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(real, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", nil, fmt.Errorf("inventory: hash: %w", err)
	}
	sort.Strings(files)
	return real, files, nil
}

// hashFile opens p without blocking and only as a regular file
// (safeio.OpenRegular): a file swapped for a FIFO after the walk listed it
// is an error, not a hang.
func hashFile(h io.Writer, rel, p string) error {
	f, err := safeio.OpenRegular(p)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.WriteString(h, rel); err != nil {
		return err
	}
	_, err = io.Copy(h, f)
	return err
}

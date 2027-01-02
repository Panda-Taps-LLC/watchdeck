package skilldiff

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
)

// linkCheck tells which links of one read lead out of what the read
// covers. It follows a link the way the kernel looks its target up: part by
// part, ".." applied to where the lookup is (after a link, that is where the
// link points, not the text before it), and through every link on the way.
// It opens nothing and stops at the first part that would leave the read:
//
//   - a part outside the skill's resolved directory, unless it is a path
//     the lookup of the skill's directory itself looks at, from where
//     discovery found it to the resolved directory (onTheWay). So a target
//     that leaves the skill is named even when it comes back, since what it
//     passes on the way can change unseen;
//   - a part below the skill's directory named .git in any letter case, or
//     a directory that is one the walk skipped as .git under any spelling;
//   - more than MaxLinkHops links on the way (a loop), or a part that
//     exists but cannot be looked at.
//
// A part that does not exist, or a file where the lookup needs a
// directory, is taken as an empty directory and the lookup goes on: an
// empty directory can be made later without a change to any entry (and a
// file replaced by one is a change), so a link that dangles is judged by
// where it would then lead.
// The lookup must end in the skill's directory or below it.
type linkCheck struct {
	real string
	// trail holds every path the lookup of the directory as found looks
	// at, through every link on the way to the resolved one.
	trail map[string]bool
	// gits are the .git directories the walk skipped.
	gits map[osfile.FileID]bool
	// steps counts the parts looked at, all links together.
	steps int
}

// errLinkSteps is a skill whose links take more than maxLinkSteps parts
// to follow.
var errLinkSteps = errors.New("too many steps")

// leaves says whether the link at rel (a path below the skill's directory)
// with target as written leads out of what the read covers.
func (c *linkCheck) leaves(rel, target string) (bool, error) {
	hops := 0
	end, out, err := c.follow(filepath.Join(c.real, filepath.FromSlash(path.Dir(rel))), target, &hops)
	if err != nil {
		return false, err
	}
	return out || !c.below(end), nil
}

// follow looks target up from dir, a directory path that holds no link.
// end is where the lookup ends; out is true when it left what the read
// covers on the way.
func (c *linkCheck) follow(dir, target string, hops *int) (end string, out bool, err error) {
	sep := string(filepath.Separator)
	cur, target := linkStart(dir, target)
	for _, part := range strings.Split(target, sep) {
		if c.steps++; c.steps > maxLinkSteps {
			return "", false, errLinkSteps
		}
		switch part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		in := c.below(next)
		if (in && strings.EqualFold(part, ".git")) || (!in && !c.onTheWay(next)) {
			return next, true, nil
		}
		fi, err := os.Lstat(next)
		switch {
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
			// Not there: an empty directory, as far as this lookup goes.
		case err != nil:
			return next, true, nil
		case fi.Mode()&fs.ModeSymlink != 0:
			if *hops++; *hops > MaxLinkHops {
				return next, true, nil
			}
			t, err := os.Readlink(next)
			if err != nil {
				return next, true, nil
			}
			end, out, err := c.follow(cur, t, hops)
			if out || err != nil {
				return end, out, err
			}
			next = end
		case in && fi.IsDir() && c.isGit(next):
			return next, true, nil
		}
		cur = next
	}
	return cur, false, nil
}

// linkStart splits a link's target, found in dir, into where its lookup
// starts and the parts to look up from there. On Windows a target can name
// a drive, be rooted on the current one, or use either slash.
func linkStart(dir, target string) (start, rest string) {
	sep := string(filepath.Separator)
	if sep != "/" {
		target = strings.TrimPrefix(filepath.FromSlash(target), `\\?\`)
	}
	vol := filepath.VolumeName(target)
	switch {
	case vol != "": // C:\x, and C:x, which is taken as rooted
		return vol + sep, target[len(vol):]
	case strings.HasPrefix(target, sep):
		return filepath.VolumeName(dir) + sep, target
	}
	return dir, target
}

// below says whether p is the skill's resolved directory or below it.
func (c *linkCheck) below(p string) bool {
	sep := string(filepath.Separator)
	return p == c.real || c.real == sep || strings.HasPrefix(p, c.real+sep)
}

// onTheWay says whether p is a path the lookup of the skill's directory
// itself looks at (the trail). If one of them changes, the skill's
// directory changes with it, and diff reads the new one. Every directory
// above the resolved one is on the trail, since the lookup builds the
// resolved path one part at a time.
func (c *linkCheck) onTheWay(p string) bool {
	return c.trail[p]
}

// setTrail records in c.trail every path the lookup of found looks at, in
// the form the lookup reaches it (a link on the way replaced by where it
// points), so that a link whose target goes through found counts as
// inside. When that lookup does not end at the resolved directory (found
// changed since), the trail stays empty, and every link that leaves the
// resolved directory is named.
func (c *linkCheck) setTrail(found string) {
	c.trail = map[string]bool{}
	hops := 0
	if end, err := c.addTrail(string(filepath.Separator), found, &hops); err != nil || end != c.real {
		c.trail = nil
	}
}

func (c *linkCheck) addTrail(dir, target string, hops *int) (string, error) {
	sep := string(filepath.Separator)
	cur, target := linkStart(dir, target)
	for _, part := range strings.Split(target, sep) {
		if c.steps++; c.steps > maxLinkSteps {
			return "", errLinkSteps
		}
		switch part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		c.trail[next] = true
		fi, err := os.Lstat(next)
		if err != nil {
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			if *hops++; *hops > MaxLinkHops {
				return "", errors.New("too many links")
			}
			t, err := os.Readlink(next)
			if err != nil {
				return "", err
			}
			if next, err = c.addTrail(cur, t, hops); err != nil {
				return "", err
			}
		}
		cur = next
	}
	return cur, nil
}

func (c *linkCheck) isGit(dir string) bool {
	id, ok := osfile.ID(dir)
	return !ok || c.gits[id]
}

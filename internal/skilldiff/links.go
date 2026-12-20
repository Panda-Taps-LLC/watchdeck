package skilldiff

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// linkCheck tells which links of one read lead out of what the read
// covers. It follows a link the way the kernel looks its target up: part by
// part, ".." applied to where the lookup is (after a link, that is where the
// link points, not the text before it), and through every link on the way.
// It opens nothing and stops at the first part that would leave the read:
//
//   - a part outside the skill's resolved directory, unless it is one of the
//     directories the lookup of the skill itself passes (the directories
//     above the resolved one, the directory as discovery found it and those
//     above it). So a target that leaves the skill is named even when it
//     comes back, since what it passes on the way can change unseen;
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
	// homes are the resolved directory and the directory as found.
	homes [2]string
	// gits are the .git directories the walk skipped.
	gits map[fileID]bool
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
	cur := dir
	if filepath.IsAbs(target) {
		cur = sep
	}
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
		case in && fi.IsDir() && c.isGit(fi):
			return next, true, nil
		}
		cur = next
	}
	return cur, false, nil
}

// below says whether p is the skill's resolved directory or below it.
func (c *linkCheck) below(p string) bool {
	sep := string(filepath.Separator)
	return p == c.real || c.real == sep || strings.HasPrefix(p, c.real+sep)
}

// onTheWay says whether p is a directory the lookup of the skill itself
// passes: a home or a directory above one.
func (c *linkCheck) onTheWay(p string) bool {
	for _, h := range c.homes {
		if h == p || strings.HasPrefix(h, p+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (c *linkCheck) isGit(fi fs.FileInfo) bool {
	id, ok := idOf(fi)
	return ok && c.gits[id]
}

// fileID names a file on this machine: its device and inode.
type fileID struct{ dev, ino uint64 }

func idOf(fi fs.FileInfo) (fileID, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{uint64(st.Dev), uint64(st.Ino)}, true
}

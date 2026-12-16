package transcript

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ErrNotRegular is returned by SessionFilesFor when the transcript path
// names something that is not a regular file (a FIFO, a device, a
// directory).
var ErrNotRegular = errors.New("transcript: session file is not a regular file")

// ErrStopped is returned by ModifiedSince when its stop func ended the
// listing before every project dir was looked at.
var ErrStopped = errors.New("transcript: listing stopped before every project dir was looked at")

// ErrUnlisted is returned by ModifiedSince, with every session it could
// list, when a project dir could not be listed or an entry in it could not
// be looked at: the sessions in that dir may be missing from the result.
var ErrUnlisted = errors.New("transcript: a project dir could not be listed")

// SessionFilesFor lists one session's files from its transcript path, the
// path a hook is given: the main file, its subagent files and its
// model-calls record, from Stat and one directory listing. No file is
// opened.
//
// The checks are DiscoverAll's: the path must resolve, through every
// symlink, to <projects>/<escaped cwd>/<id>.jsonl with an id that passes
// ValidID before and after the resolution (ErrBadID, ErrOutsideProjects),
// and it must be a regular file (ErrNotRegular). A missing file or projects
// dir is an error that satisfies errors.Is(err, fs.ErrNotExist). The
// subagent files and the record are those beside the resolved file, each
// resolving under the projects dir.
//
// The result has Source "path", the id of the resolved file, and Path as
// the caller named it.
func SessionFilesFor(projectsDir, transcriptPath string) (SessionFiles, error) {
	if projectsDir == "" {
		return SessionFiles{}, ErrNoProjectsDir
	}
	root, err := resolveRoot(projectsDir)
	if err != nil {
		return SessionFiles{}, err
	}
	resolved, err := resolveSessionPath(root, transcriptPath)
	if err != nil {
		return SessionFiles{}, err
	}
	st, err := os.Stat(resolved)
	if err != nil {
		return SessionFiles{}, err
	}
	if !st.Mode().IsRegular() {
		return SessionFiles{}, ErrNotRegular
	}
	rdir := filepath.Dir(resolved)
	id := strings.TrimSuffix(filepath.Base(resolved), ".jsonl")
	sf := SessionFiles{
		SessionRef: SessionRef{
			ID:         id,
			Path:       transcriptPath,
			CwdGuess:   UnescapeProjectDirGuess(filepath.Base(rdir)),
			ProjectDir: rdir,
			Size:       st.Size(),
			ModTime:    st.ModTime(),
			Source:     "path",
		},
		Main: FileRef{Name: filepath.Base(transcriptPath), Path: transcriptPath, Resolved: resolved, Size: st.Size(), ModTime: st.ModTime()},
	}
	sf.SubagentFiles, sf.Calls = listSubagentFiles(root, filepath.Join(rdir, id, "subagents"))
	sf.Subagents = len(sf.SubagentFiles)
	return sf, nil
}

// ModifiedSince lists the sessions under projectsDir whose main file was
// modified at or after t, each with its subagent files and its model-calls
// record. It is DiscoverAll with that filter and the same checks, made
// cheap for a caller that runs it often: a session file that is a plain
// file in a plain project dir costs one Lstat, and only the sessions that
// pass the filter have their subagents dir listed. Nothing is opened.
// Results are newest first, then by id. A missing projects dir yields no
// sessions and no error.
//
// stop, when not nil, is asked before each entry of the projects dir is
// looked at, so a caller's deadline bounds a listing of many project dirs
// (one project dir is the unit: its files are listed whole). When it
// answers true the listing ends there: the result is the sessions found so
// far, in the same order, with ErrStopped.
//
// A project dir that cannot be listed, or holds a session file that cannot
// be looked at (a dir that lists but cannot be searched), is not skipped in
// silence: the listing goes on, and the result is every session it could
// list, with ErrUnlisted (ErrStopped when the listing was also stopped). A
// project dir or a file gone since its dir was listed is no error.
//
// The filter looks at the main file alone. That rests on an assumption no
// capture has put to the test: that a session whose subagent file or
// record changed writes to its main file too. A session whose main file
// was last written before t is not listed, whatever its other files hold.
func ModifiedSince(projectsDir string, t time.Time, stop func() bool) ([]SessionFiles, error) {
	if projectsDir == "" {
		return nil, ErrNoProjectsDir
	}
	root, err := resolveRoot(projectsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	dirs, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	seen := map[string]bool{}
	var out []SessionFiles
	unlisted := false // a project dir or an entry of one could not be read
	for _, d := range dirs {
		if stop != nil && stop() {
			sortNewestFirst(out)
			return out, ErrStopped
		}
		dir := filepath.Join(projectsDir, d.Name())
		rdir := filepath.Join(root, d.Name())
		switch {
		case d.Type().IsDir():
			// a plain directory in the resolved projects dir is its own
			// resolution
		case d.Type()&os.ModeSymlink != 0:
			var ok bool
			if rdir, ok = underRoot(root, dir); !ok || filepath.Dir(rdir) != root {
				continue
			}
			if st, err := os.Stat(rdir); err != nil || !st.IsDir() {
				continue
			}
		default:
			continue
		}
		entries, err := os.ReadDir(rdir)
		if err != nil {
			// gone since the projects dir was listed: nothing in it to miss
			if !errors.Is(err, fs.ErrNotExist) {
				unlisted = true
			}
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".jsonl") || !ValidID(strings.TrimSuffix(name, ".jsonl")) {
				continue
			}
			p := filepath.Join(dir, name)
			var resolved string
			var st os.FileInfo
			if e.Type().IsRegular() {
				// a plain file in a resolved dir: no link to follow, and
				// Lstat is Stat
				if st, err = e.Info(); err != nil {
					// a dir that lists but cannot be searched (mode 0600):
					// whether the session changed cannot be known
					if !errors.Is(err, fs.ErrNotExist) {
						unlisted = true
					}
					continue
				}
				if !st.Mode().IsRegular() || st.ModTime().Before(t) {
					continue
				}
				resolved = filepath.Join(rdir, name)
			} else {
				if resolved, err = resolveSessionPath(root, p); err != nil {
					continue
				}
				if st, err = os.Stat(resolved); err != nil || !st.Mode().IsRegular() || st.ModTime().Before(t) {
					continue
				}
			}
			if seen[resolved] {
				continue
			}
			seen[resolved] = true
			id := strings.TrimSuffix(filepath.Base(resolved), ".jsonl")
			sf := SessionFiles{
				SessionRef: SessionRef{
					ID:         id,
					Path:       p,
					CwdGuess:   UnescapeProjectDirGuess(d.Name()),
					ProjectDir: dir,
					Size:       st.Size(),
					ModTime:    st.ModTime(),
					Source:     "all",
				},
				Main: FileRef{Name: name, Path: p, Resolved: resolved, Size: st.Size(), ModTime: st.ModTime()},
			}
			sf.SubagentFiles, sf.Calls = listSubagentFiles(root, filepath.Join(dir, id, "subagents"))
			sf.Subagents = len(sf.SubagentFiles)
			out = append(out, sf)
		}
	}
	sortNewestFirst(out)
	if unlisted {
		return out, ErrUnlisted
	}
	return out, nil
}

// sortNewestFirst orders sessions by their main file's mtime, newest first,
// then by id.
func sortNewestFirst(out []SessionFiles) {
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].ModTime.Equal(out[j].ModTime) {
			return out[i].ModTime.After(out[j].ModTime)
		}
		return out[i].ID < out[j].ID
	})
}

package ui

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/projectscope"
	"github.com/Panda-Taps-LLC/watchdeck/internal/scan"
	"github.com/Panda-Taps-LLC/watchdeck/internal/skilldiff"
	"github.com/Panda-Taps-LLC/watchdeck/internal/skills"
)

const (
	// maxChangeLines caps each of the files, scan and links lists of one
	// skill in GET /api/skill-changes; what is left out is counted.
	maxChangeLines = 500
	// maxAcceptSkills caps the skills one accept may name.
	maxAcceptSkills = 1000
)

// changesJSON is GET /api/skill-changes: `watchdeck diff` for every
// installed skill, from the same comparison (skilldiff.Check). Nonce is set
// only with ?nonce=1, so Home's poll never evicts a confirmation.
type changesJSON struct {
	Skills          []changeItem     `json:"skills"`
	Totals          skilldiff.Totals `json:"totals"`
	RecordsDir      string           `json:"records_dir"` // display form
	Nonce           string           `json:"nonce,omitempty"`
	NonceTTLSeconds int              `json:"nonce_ttl_seconds,omitempty"`
}

// changeItem is one skill's result, cleaned for the page (cleanResult). ID
// names the skill in an accept: two skills may share a name. Page is true
// when the name has a skill page.
type changeItem struct {
	ID string `json:"id"`
	skilldiff.Result
	Page      bool   `json:"page"`
	Verdict   string `json:"verdict,omitempty"` // changed skills only
	FilesMore int    `json:"filesMore,omitempty"`
	ScanMore  int    `json:"scanMore,omitempty"`
	LinksMore int    `json:"linksMore,omitempty"`
}

// Verdicts: the one line a changed skill's card opens with, worst first.
const (
	verdictGetsMore  = "gets_more"  // a run gets more access under the grant as it is now
	verdictAsksMore  = "asks_more"  // it asks for more, and a run gets nothing new
	verdictUnknown   = "unknown"    // the accepted request cannot be read back, so access cannot be compared
	verdictBroken    = "broken"     // PERMISSIONS.yaml does not parse: runs are refused
	verdictFindsMore = "finds_more" // no new access asked for, but new scan findings
	verdictOther     = "other"      // none of these: files changed
)

func verdictOf(c skilldiff.Checked) string {
	r := c.Result
	more := func(list []skilldiff.Change) bool {
		return slices.ContainsFunc(list, func(x skilldiff.Change) bool { return x.Sign == "+" })
	}
	switch {
	case more(r.Effective):
		return verdictGetsMore
	case c.State.Manifest == "invalid":
		return verdictBroken
	case more(r.Declared):
		return verdictAsksMore
	case r.EffectiveNote != "":
		return verdictUnknown
	case slices.ContainsFunc(r.Scan, func(x skilldiff.ScanChange) bool { return x.Sign == "+" }):
		return verdictFindsMore
	}
	return verdictOther
}

// changeRank orders the list: changed skills by verdict, then those that
// cannot be compared, then never accepted, then unchanged.
func changeRank(it changeItem) int {
	switch it.Status {
	case skilldiff.Changed:
		return slices.Index([]string{verdictGetsMore, verdictAsksMore, verdictUnknown, verdictBroken, verdictFindsMore, verdictOther}, it.Verdict)
	case skilldiff.New:
		return 20
	case skilldiff.Unchanged:
		return 30
	}
	return 10
}

func (s *Server) changesRoutes() []route {
	return []route{
		{"GET /api/skill-changes", http.HandlerFunc(s.handleChanges)},
		{"POST /api/skill-changes/accept", http.HandlerFunc(s.handleChangesAccept)},
	}
}

// changeID is the name of the skill's record without its extension: a hash
// of the key, so it carries no path and stays the same across updates.
func changeID(key string) string {
	return strings.TrimSuffix(filepath.Base(skilldiff.Path("", key)), ".json")
}

// checkSkills compares every skill `watchdeck diff` would list from cwd, or
// only those whose id is in only. The caller holds changesMu: a check reads
// whole skills, so two never run at once.
func (s *Server) checkSkills(cwd string, only map[string]string) ([]skilldiff.Checked, error) {
	o := s.auditOptions(cwd)
	found, err := skills.Scan(o.Roots)
	if err != nil {
		return nil, err
	}
	user, project, err := manifest.LoadOverrides(o.UserCfgDir, o.ProjectRoot)
	if err != nil {
		return nil, err
	}
	var out []skilldiff.Checked
	for _, f := range found {
		sk := skilldiff.FromFound(f)
		if only != nil {
			if _, ok := only[changeID(skilldiff.Key(sk))]; !ok {
				continue
			}
		}
		out = append(out, skilldiff.Check(s.opts.Paths.StateDir, sk, user, project))
	}
	return out, nil
}

func (s *Server) handleChanges(w http.ResponseWriter, r *http.Request) {
	cwd, err := s.cwdFor(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.changesMu.Lock()
	checked, err := s.checkSkills(cwd, nil)
	s.changesMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, manifest.Printable(err.Error()))
		return
	}
	out := changesJSON{
		Skills:     make([]changeItem, 0, len(checked)),
		RecordsDir: projectscope.Display(filepath.Join(s.opts.Paths.StateDir, skilldiff.DirName), s.opts.Paths.Home),
	}
	for _, c := range checked {
		out.Totals.Add(c.Result)
		out.Skills = append(out.Skills, changeItemOf(c))
	}
	slices.SortStableFunc(out.Skills, func(a, b changeItem) int { return changeRank(a) - changeRank(b) })
	if r.URL.Query().Get("nonce") == "1" {
		if out.Nonce, err = s.issueNonce(purposeChanges); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		out.NonceTTLSeconds = int(nonceTTL / time.Second)
	}
	writeJSON(w, http.StatusOK, out)
}

func changeItemOf(c skilldiff.Checked) changeItem {
	it := changeItem{ID: changeID(c.Key), Result: c.Result, Page: c.Skill.Name != "*" && manifest.ValidSkillName(c.Skill.Name)}
	if c.Result.Status == skilldiff.Changed {
		it.Verdict = verdictOf(c)
	}
	it.Files, it.FilesMore = capLines(it.Files)
	it.Scan, it.ScanMore = capLines(it.Scan)
	it.OutsideLinks, it.LinksMore = capLines(it.OutsideLinks)
	it.Result = cleanResult(it.Result)
	return it
}

func capLines[T any](list []T) ([]T, int) {
	if len(list) <= maxChangeLines {
		return list, 0
	}
	return list[:maxChangeLines], len(list) - maxChangeLines
}

// cleanResult is r with every string that comes from a skill or a record
// passed through manifest.Printable. The page puts text in text nodes, so
// markup is inert there already; this is for what a text node still obeys:
// a bidi override or an invisible character that makes one file name or
// line of code look like another. r's own lists are not changed.
func cleanResult(r skilldiff.Result) skilldiff.Result {
	p := manifest.Printable
	r.Name, r.Source, r.Root, r.Problem = p(r.Name), p(r.Source), p(r.Root), p(r.Problem)
	r.OldHash, r.NewHash = p(r.OldHash), p(r.NewHash)
	r.ManifestLink, r.SkillMDLink = p(r.ManifestLink), p(r.SkillMDLink)
	changes := func(in []skilldiff.Change) []skilldiff.Change {
		out := append([]skilldiff.Change(nil), in...)
		for i := range out {
			out[i].Text = p(out[i].Text)
		}
		return out
	}
	r.Declared, r.Effective = changes(r.Declared), changes(r.Effective)
	r.Ungranted = append([]string(nil), r.Ungranted...)
	for i := range r.Ungranted {
		r.Ungranted[i] = p(r.Ungranted[i])
	}
	r.OutsideLinks = append([]skilldiff.OutsideLink(nil), r.OutsideLinks...)
	for i, l := range r.OutsideLinks {
		r.OutsideLinks[i] = skilldiff.OutsideLink{Path: p(l.Path), Link: p(l.Link)}
	}
	r.OldCaps, r.NewCaps = cleanCaps(r.OldCaps), cleanCaps(r.NewCaps)
	r.Scan = append([]skilldiff.ScanChange(nil), r.Scan...)
	for i := range r.Scan {
		x := &r.Scan[i]
		x.Category, x.File, x.Pattern, x.Snippet = scan.Category(p(string(x.Category))), p(x.File), p(x.Pattern), p(x.Snippet)
	}
	r.Files = append([]skilldiff.FileChange(nil), r.Files...)
	for i := range r.Files {
		r.Files[i].Path, r.Files[i].Link = p(r.Files[i].Path), p(r.Files[i].Link)
	}
	return r
}

func cleanCaps(in []scan.Category) []scan.Category {
	if in == nil {
		return nil
	}
	out := make([]scan.Category, len(in))
	for i, c := range in {
		out[i] = scan.Category(manifest.Printable(string(c)))
	}
	return out
}

// acceptRequest is POST /api/skill-changes/accept: the skills to record,
// each with the fingerprint the page showed (newHash).
type acceptRequest struct {
	Nonce  string `json:"nonce"`
	Skills []struct {
		ID   string `json:"id"`
		Hash string `json:"hash"`
	} `json:"skills"`
}

type acceptResult struct {
	Accepted []string `json:"accepted"` // the names recorded
	Nonce    string   `json:"nonce"`
}

// handleChangesAccept records skills as accepted, as `watchdeck diff
// --accept` does. Every named skill is read again first; when any is gone,
// cannot be compared or no longer has the fingerprint the page showed,
// nothing is recorded (409). What is saved is that same second read, so a
// change after it is a change against the record. The body is checked before
// the nonce is spent, and every answer after the spend carries a fresh one.
func (s *Server) handleChangesAccept(w http.ResponseWriter, r *http.Request) {
	var body acceptRequest
	if !readJSON(w, r, &body) {
		return
	}
	if body.Nonce == "" {
		writeError(w, http.StatusBadRequest, "nonce is required: GET /api/skill-changes?nonce=1 first")
		return
	}
	if len(body.Skills) == 0 || len(body.Skills) > maxAcceptSkills {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("skills must name 1 to %d skills", maxAcceptSkills))
		return
	}
	want := make(map[string]string, len(body.Skills))
	for _, x := range body.Skills {
		if x.ID == "" || x.Hash == "" {
			writeError(w, http.StatusBadRequest, "each skill needs its id and hash")
			return
		}
		if _, dup := want[x.ID]; dup {
			writeError(w, http.StatusBadRequest, "a skill is named twice")
			return
		}
		want[x.ID] = x.Hash
	}
	cwd, err := s.cwdFor(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fresh, ok := s.spendAndRenew(w, body.Nonce, purposeChanges)
	if !ok {
		return
	}
	s.changesMu.Lock()
	defer s.changesMu.Unlock()
	fail := func(code int, msg string) {
		writeJSON(w, code, writeErrBody{Error: manifest.Printable(msg), Nonce: fresh})
	}
	checked, err := s.checkSkills(cwd, want)
	if err != nil {
		fail(http.StatusInternalServerError, err.Error())
		return
	}
	if len(checked) != len(want) {
		fail(http.StatusConflict, "a skill is no longer installed; nothing was recorded")
		return
	}
	for _, c := range checked {
		switch {
		case c.Result.Status == skilldiff.Unreadable || c.Result.Status == skilldiff.TooLarge:
			fail(http.StatusConflict, c.Skill.Name+" cannot be compared, so it cannot be accepted; nothing was recorded")
			return
		case c.State.Fingerprint != want[changeID(c.Key)]:
			fail(http.StatusConflict, c.Skill.Name+" changed while you were deciding; nothing was recorded")
			return
		}
	}
	out := acceptResult{Accepted: []string{}, Nonce: fresh}
	now := s.opts.Now()
	for _, c := range checked {
		if _, err := c.Accept(s.opts.Paths.StateDir, now); err != nil {
			why := err.Error()
			if errors.Is(err, skilldiff.ErrRecordTooLarge) {
				why += "; nothing was written for it"
			}
			fail(http.StatusInternalServerError, fmt.Sprintf("%s: %s (%d of %d recorded)", c.Skill.Name, why, len(out.Accepted), len(checked)))
			return
		}
		out.Accepted = append(out.Accepted, manifest.Printable(c.Skill.Name))
	}
	writeJSON(w, http.StatusOK, out)
}

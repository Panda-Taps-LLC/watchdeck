package skilldiff

import (
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
)

// Checked is one skill as Check read it and compared it with its record.
type Checked struct {
	Skill  Skill
	Key    string
	State  State // the read that was compared (zero when unreadable)
	Result Result
	Record string // the record's path, for a damaged one
}

// Check reads sk once and compares it with its record under stateDir, with
// the grant user and project give it now. `watchdeck diff` and the
// dashboard both show what it returns, so they cannot disagree. It writes
// nothing.
func Check(stateDir string, sk Skill, user, project manifest.Overrides) Checked {
	c := Checked{Skill: sk, Key: Key(sk)}
	base := Result{Name: sk.Name, Source: sk.Source, Root: sk.Root}
	st, err := ReadSkill(sk.Root)
	if err != nil {
		base.Status, base.Problem = Unreadable, err.Error()
		c.Result = base
		return c
	}
	c.State = st
	grant, _ := manifest.Grant(sk.Name, user, project)
	b, ok, err := Load(stateDir, c.Key)
	switch {
	case err != nil && st.Over == "":
		base.Status, base.Problem, base.NewHash = Damaged, err.Error(), st.Fingerprint
		base.ManifestLink, base.SkillMDLink = st.ManifestLink, st.SkillMDLink
		base.OutsideLinks = OutsideLinks(st)
		c.Result, c.Record = base, Path(stateDir, c.Key)
	case err != nil || !ok:
		c.Result = Compare(nil, sk, st, grant)
	default:
		c.Result = Compare(&b, sk, st, grant)
	}
	return c
}

// Accept saves c, the read that was shown, as accepted at now.
func (c Checked) Accept(stateDir string, now time.Time) (Baseline, error) {
	b, err := Snapshot(c.Skill, c.State, now)
	if err != nil {
		return Baseline{}, err
	}
	return b, Save(stateDir, c.Key, b)
}

// Totals counts results by status.
type Totals struct {
	Skills     int `json:"skills"`
	Changed    int `json:"changed"`
	New        int `json:"new"`
	Unchanged  int `json:"unchanged"`
	Unreadable int `json:"unreadable"` // not compared: unreadable, damaged record or too large
}

// Add counts one result.
func (t *Totals) Add(r Result) {
	t.Skills++
	switch r.Status {
	case Changed:
		t.Changed++
	case New:
		t.New++
	case Unchanged:
		t.Unchanged++
	default:
		t.Unreadable++
	}
}

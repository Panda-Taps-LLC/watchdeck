package planlimits

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

func line(session string, five, week float64, at time.Time) string {
	return fmt.Sprintf(`{"session_id":%q,"cwd":"/secret/project","rate_limits":{"five_hour":{"used_percentage":%g,"resets_at":%d},"seven_day":{"used_percentage":%g,"resets_at":%d}}}`,
		session, five, at.Add(2*time.Hour).Unix(), week, at.Add(72*time.Hour).Unix())
}

func record(t *testing.T, dir, in string, now time.Time) bool {
	t.Helper()
	wrote, err := Record(dir, strings.NewReader(in), now)
	if err != nil {
		t.Fatal(err)
	}
	return wrote
}

func left(t *testing.T, l []Limits, kind string) string {
	t.Helper()
	if len(l) != 1 || l[0].Provider != Claude {
		t.Fatalf("limits %+v, want one for claude", l)
	}
	for _, w := range l[0].Windows {
		if w.Kind == kind {
			if w.LeftPercent == nil {
				return "reset"
			}
			return fmt.Sprint(*w.LeftPercent)
		}
	}
	return "absent"
}

func TestRecordAndCurrent(t *testing.T) {
	dir := t.TempDir()
	if got := Current(dir, t0); got == nil || len(got) != 0 {
		t.Fatalf("before a reading: %#v, want an empty list", got)
	}
	if !record(t, dir, line("s1", 23.5, 41.2, t0), t0) {
		t.Fatal("nothing was written")
	}
	got := Current(dir, t0.Add(time.Minute))
	if left(t, got, FiveHour) != "76.5" || left(t, got, SevenDay) != "58.8" || !got[0].AsOf.Equal(t0) {
		t.Errorf("limits %+v", got)
	}
	path := filepath.Join(Dir(dir, Claude), "s1.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "secret") {
		t.Errorf("the file keeps more than the limits: %s", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, want 0600", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(path)); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v, want 0700", fi.Mode().Perm())
	}
}

// A limit whose reset time passed has no figure: neither the old one nor a
// guessed 100% left.
func TestNoFigureAfterTheReset(t *testing.T) {
	dir := t.TempDir()
	record(t, dir, line("s1", 90, 41, t0), t0)
	got := Current(dir, t0.Add(2*time.Hour))
	if left(t, got, FiveHour) != "reset" || left(t, got, SevenDay) != "59" {
		t.Errorf("limits %+v, want no 5-hour figure and 59%% of the week", got)
	}
	if got := Current(dir, t0.Add(keepFor+time.Hour)); len(got) != 0 {
		t.Errorf("an old reading still shows: %+v", got)
	}
}

// An idle session whose status line repeats its figures, or loses the one
// that reset, does not replace a newer reading of another session.
func TestRepeatedFiguresAreNotNews(t *testing.T) {
	dir := t.TempDir()
	record(t, dir, line("idle", 10, 20, t0), t0)
	record(t, dir, line("busy", 50, 30, t0), t0.Add(time.Hour))
	if record(t, dir, line("idle", 10, 20, t0), t0.Add(90*time.Minute)) {
		t.Error("the same figures were written again")
	}
	onlyWeek := fmt.Sprintf(`{"session_id":"idle","rate_limits":{"seven_day":{"used_percentage":20,"resets_at":%d}}}`, t0.Add(72*time.Hour).Unix())
	if record(t, dir, onlyWeek, t0.Add(100*time.Minute)) {
		t.Error("a limit dropping out counted as a new reading")
	}
	if got := Current(dir, t0.Add(100*time.Minute)); left(t, got, FiveHour) != "50" {
		t.Errorf("limits %+v, want the busy session's", got)
	}
	// the idle session works again: its reading is the newest
	record(t, dir, line("idle", 55, 31, t0), t0.Add(101*time.Minute))
	if got := Current(dir, t0.Add(102*time.Minute)); left(t, got, FiveHour) != "45" {
		t.Errorf("limits %+v, want the idle session's new ones", got)
	}
}

func TestUnusableInput(t *testing.T) {
	future := t0.Add(time.Hour).Unix()
	window := func(s string) string { return `{"session_id":"s1","rate_limits":{` + s + `}}` }
	for name, in := range map[string]string{
		"no limits":     `{"session_id":"s1"}`,
		"null":          `{"session_id":"s1","rate_limits":null}`,
		"no figure":     window(fmt.Sprintf(`"five_hour":{"resets_at":%d}`, future)),
		"no reset time": window(`"five_hour":{"used_percentage":5}`),
		"past reset":    window(fmt.Sprintf(`"five_hour":{"used_percentage":5,"resets_at":%d}`, t0.Unix())),
		"far reset":     window(`"five_hour":{"used_percentage":5,"resets_at":1e300}`),
		"negative":      window(fmt.Sprintf(`"five_hour":{"used_percentage":-1,"resets_at":%d}`, future)),
		"over 100":      window(fmt.Sprintf(`"five_hour":{"used_percentage":101,"resets_at":%d}`, future)),
		"text":          window(fmt.Sprintf(`"five_hour":{"used_percentage":"5","resets_at":%d}`, future)),
		"unknown kind":  window(fmt.Sprintf(`"monthly":{"used_percentage":5,"resets_at":%d}`, future)),
	} {
		dir := t.TempDir()
		if record(t, dir, in, t0) || len(Current(dir, t0)) != 0 {
			t.Errorf("%s: something was stored", name)
		}
	}
	for _, in := range []string{"", "no", `{"rate_limits":{}}`, `{"session_id":"../x"}`, `{"session_id":"` + strings.Repeat("a", maxInput) + `"}`} {
		if _, err := Record(t.TempDir(), strings.NewReader(in), t0); err == nil {
			t.Errorf("%.40q: no error", in)
		}
	}
}

func TestExceededSpendLimit(t *testing.T) {
	dir := t.TempDir()
	record(t, dir, fmt.Sprintf(`{"session_id":"s1","rate_limits":{"spend_limit":{"used_percentage":120.5,"resets_at":%d}}}`, t0.Add(time.Hour).Unix()), t0)
	if got := Current(dir, t0); left(t, got, SpendLimit) != "0" {
		t.Errorf("limits %+v, want none left", got)
	}
}

// A damaged file, a link or a reading from the future is passed over, and
// old files go with the next write.
func TestBadAndOldFiles(t *testing.T) {
	dir := t.TempDir()
	record(t, dir, line("s1", 10, 20, t0), t0)
	d := Dir(dir, Claude)
	outside := filepath.Join(t.TempDir(), "x.json")
	future := `{"at":"2027-02-01T00:00:00Z","windows":[{"kind":"five_hour","used_percent":1,"resets_at":"2027-02-01T02:00:00Z"}]}`
	for p, body := range map[string]string{outside: strings.Replace(future, "2027-02-01T00", "2027-01-02T12", 1), filepath.Join(d, "bad.json"): "{", filepath.Join(d, "future.json"): future, filepath.Join(d, "old.json"): "{}", filepath.Join(d, "notes.txt"): "mine"} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(d, "link.json")); err != nil {
		t.Fatal(err)
	}
	now := t0.Add(time.Minute)
	if got := Current(dir, now); left(t, got, FiveHour) != "90" {
		t.Errorf("limits %+v, want session s1's", got)
	}
	old := now.Add(-keepFor - time.Hour)
	for _, f := range []string{"old.json", "notes.txt"} {
		if err := os.Chtimes(filepath.Join(d, f), old, old); err != nil {
			t.Fatal(err)
		}
	}
	record(t, dir, line("s2", 11, 20, t0), now)
	if _, err := os.Stat(filepath.Join(d, "old.json")); !os.IsNotExist(err) {
		t.Error("the old reading was kept")
	}
	if _, err := os.Stat(filepath.Join(d, "notes.txt")); err != nil {
		t.Error("a file that is not a reading was removed")
	}
}

func TestLeftWords(t *testing.T) {
	for left, want := range map[float64]string{0: "none left", 0.4: "less than 1% left", 1: "1% left", 76.5: "76% left", 99.9: "99% left", 100: "100% left"} {
		if got := LeftWords(left); got != want {
			t.Errorf("LeftWords(%g) = %q, want %q", left, got, want)
		}
	}
}

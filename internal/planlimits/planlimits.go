// Package planlimits keeps the plan limits a coding agent reports about
// itself: how much of each limit is used and when it resets. watchdeck
// never asks a service for them and never reads a login. Claude Code hands
// the figures to its plugins and to status line commands, and `watchdeck
// limits record` stores what it is given (DESIGN section 35).
//
// Each session has one small file, <state dir>/limits/<provider>/<session
// id>.json, holding its last reading. The newest reading is the one shown.
// Nothing is estimated: a limit whose reset time has passed has no figure
// until a session reports the next one.
//
// The package is linked into the hook's binary and is init-free.
package planlimits

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/safeio"
)

// Claude is the only provider so far. Another one gets its own directory
// beside it, an entry in providers and a parser for what it reports.
const Claude = "claude"

// providers lists the providers Current reads, in display order.
func providers() []string { return []string{Claude} }

// The limits Claude Code reports. Any other kind is left out: what it
// measures would be a guess.
const (
	FiveHour   = "five_hour"
	SevenDay   = "seven_day"
	SpendLimit = "spend_limit" // a Claude apps gateway's, by its own estimate
)

// Kinds are the known kinds in display order.
func Kinds() []string { return []string{FiveHour, SevenDay, SpendLimit} }

// Label is a kind's name on a screen.
func Label(kind string) string {
	switch kind {
	case FiveHour:
		return "5-hour limit"
	case SevenDay:
		return "weekly limit"
	case SpendLimit:
		return "gateway spend limit"
	}
	return kind
}

const (
	dirName = "limits"
	fileExt = ".json"
	// maxInput bounds what Record reads; a status line's JSON is a few KiB.
	maxInput = 1 << 20
	maxFile  = 16 << 10
	// keepFor is how long a session's file stays after its last change:
	// past the longest plan window.
	keepFor = 8 * 24 * time.Hour
	// maxAhead is how far ahead a reset time may be (a gateway's spend
	// limit can be yearly).
	maxAhead = 400 * 24 * time.Hour
	// maxSkew is how far in the future a stored reading may be.
	maxSkew = 5 * time.Minute
)

// Window is one limit as it was reported.
type Window struct {
	Kind        string    `json:"kind"`
	UsedPercent float64   `json:"used_percent"` // 0 to 100; above it on an exceeded spend limit
	ResetsAt    time.Time `json:"resets_at"`
}

// reading is a session's file.
type reading struct {
	At      time.Time `json:"at"` // when these figures were first reported
	Windows []Window  `json:"windows"`
}

// Status is one limit now. LeftPercent is nil once ResetsAt has passed:
// the limit started over and nothing has reported on it since.
type Status struct {
	Kind        string    `json:"kind"`
	LeftPercent *float64  `json:"left_percent"`
	ResetsAt    time.Time `json:"resets_at"`
}

// Limits is a provider's newest reading, as of AsOf.
type Limits struct {
	Provider string    `json:"provider"`
	AsOf     time.Time `json:"as_of"`
	Windows  []Status  `json:"windows"`
}

// Dir is where a provider's readings are kept.
func Dir(stateDir, provider string) string {
	return filepath.Join(stateDir, dirName, provider)
}

// ErrInput is returned for input that is not a status line's JSON.
var ErrInput = errors.New("the input is not the JSON Claude Code gives a status line")

// Record stores the plan limits in r, the JSON Claude Code gives a status
// line command: session_id, and rate_limits with used_percentage and
// resets_at (Unix seconds) per limit. Nothing else in it is kept. Input
// without a usable limit (an API key, or a session with no answer yet) is
// not an error and stores nothing. It reports whether it wrote.
func Record(stateDir string, r io.Reader, now time.Time) (bool, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	if err != nil {
		return false, err
	}
	if len(b) > maxInput {
		return false, ErrInput
	}
	var in struct {
		SessionID  string                     `json:"session_id"`
		RateLimits map[string]json.RawMessage `json:"rate_limits"`
	}
	if json.Unmarshal(b, &in) != nil {
		return false, ErrInput
	}
	if !manifest.ValidSessionID(in.SessionID) {
		return false, errors.New("the input has no valid session_id")
	}
	var next []Window
	for _, kind := range Kinds() {
		if w, ok := parseWindow(kind, in.RateLimits[kind], now); ok {
			next = append(next, w)
		}
	}
	if len(next) == 0 {
		return false, nil
	}
	dir := Dir(stateDir, Claude)
	path := filepath.Join(dir, in.SessionID+fileExt)
	// An idle session's status line can run on a timer and repeat old
	// figures. They must not pass for the newest reading.
	if old, err := load(path, now); err == nil && repeats(old.Windows, next) {
		return false, nil
	}
	if err := save(dir, path, reading{At: now.UTC(), Windows: next}); err != nil {
		return false, err
	}
	prune(dir, now)
	return true, nil
}

// parseWindow reads one limit. A missing or impossible figure drops it,
// and so does a missing or past reset time: without one there is no
// telling when the figure stops being true.
func parseWindow(kind string, raw json.RawMessage, now time.Time) (Window, bool) {
	var v struct {
		Used     *float64 `json:"used_percentage"`
		ResetsAt *float64 `json:"resets_at"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil || v.Used == nil || v.ResetsAt == nil {
		return Window{}, false
	}
	if *v.ResetsAt <= 0 || *v.ResetsAt > float64(now.Add(maxAhead).Unix()) {
		return Window{}, false
	}
	w := Window{Kind: kind, UsedPercent: *v.Used, ResetsAt: time.Unix(int64(*v.ResetsAt), 0).UTC()}
	return w, w.valid() && w.ResetsAt.After(now)
}

func (w Window) valid() bool {
	top := 100.0
	if w.Kind == SpendLimit {
		top = 1e6
	}
	return w.UsedPercent >= 0 && w.UsedPercent <= top && !w.ResetsAt.IsZero()
}

// repeats reports whether next says nothing old did not already say. A
// limit that only dropped out (Claude Code drops one that reset) is no news.
func repeats(old, next []Window) bool {
	for _, n := range next {
		found := false
		for _, o := range old {
			found = found || (o.Kind == n.Kind && o.UsedPercent == n.UsedPercent && o.ResetsAt.Equal(n.ResetsAt))
		}
		if !found {
			return false
		}
	}
	return true
}

func load(path string, now time.Time) (reading, error) {
	var rd reading
	b, err := safeio.ReadRegular(path, maxFile, true)
	if err != nil {
		return rd, err
	}
	if err := json.Unmarshal(b, &rd); err != nil {
		return rd, err
	}
	if rd.At.IsZero() || rd.At.After(now.Add(maxSkew)) {
		return rd, errors.New("the reading has no usable time")
	}
	return rd, nil
}

func save(dir, path string, rd reading) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(rd)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".reading-*.tmp") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // fails once it was renamed
	if _, err := io.Copy(tmp, bytes.NewReader(append(b, '\n'))); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// prune removes this package's files that nothing changed for keepFor.
func prune(dir string, now time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		ours := strings.HasSuffix(e.Name(), fileExt) || strings.HasPrefix(e.Name(), ".reading-")
		if fi, err := e.Info(); ours && err == nil && fi.Mode().IsRegular() && now.Sub(fi.ModTime()) > keepFor {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// Current is each provider's newest reading, never nil. A provider with
// none, or whose newest is older than keepFor, is left out. Readings of
// several sessions are never mixed: they can belong to different accounts.
func Current(stateDir string, now time.Time) []Limits {
	out := []Limits{}
	for _, p := range providers() {
		dir := Dir(stateDir, p)
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var newest reading
		for _, e := range ents {
			if !strings.HasSuffix(e.Name(), fileExt) {
				continue
			}
			if rd, err := load(filepath.Join(dir, e.Name()), now); err == nil && rd.At.After(newest.At) {
				newest = rd
			}
		}
		if newest.At.IsZero() || now.Sub(newest.At) > keepFor {
			continue
		}
		l := Limits{Provider: p, AsOf: newest.At}
		for _, kind := range Kinds() {
			for _, w := range newest.Windows {
				if w.Kind != kind || !w.valid() {
					continue
				}
				st := Status{Kind: kind, ResetsAt: w.ResetsAt}
				if now.Before(w.ResetsAt) {
					left := math.Round(math.Max(0, 100-w.UsedPercent)*10) / 10
					st.LeftPercent = &left
				}
				l.Windows = append(l.Windows, st)
				break
			}
		}
		if len(l.Windows) > 0 {
			out = append(out, l)
		}
	}
	return out
}

// LeftWords is a percentage left in words. It rounds down, so it never
// promises more than is left.
func LeftWords(left float64) string {
	switch {
	case left <= 0:
		return "none left"
	case left < 1:
		return "less than 1% left"
	}
	return fmt.Sprintf("%d%% left", int(left))
}

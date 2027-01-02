package agentstat

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/lifecycle"
)

//go:embed opencode_plugin.js
var pluginSource string

const (
	pluginMark = "// watchdeck: session status for opencode"
	pluginDir  = `"__WATCHDECK_STATUS_DIR__"`
	pluginName = "watchdeck.js"
)

// PluginPath is the plugin's file in opencode's config dir
// (paths.Paths.OpencodeDir); opencode loads every file there.
func PluginPath(configDir string) string { return filepath.Join(configDir, "plugins", pluginName) }

// Plugin is the plugin's text for a status dir.
func Plugin(statusDir string) string {
	b, _ := json.Marshal(statusDir)
	return strings.Replace(pluginSource, pluginDir, string(b), 1)
}

// ErrNotOurs is returned for a file at the plugin's path that watchdeck did
// not write.
var ErrNotOurs = errors.New("the file is not watchdeck's")

// PluginState reads the installed plugin: whether there is one, and whether
// it is the text Plugin gives now.
func PluginState(configDir, statusDir string) (installed, current bool, err error) {
	p := PluginPath(configDir)
	fi, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if !fi.Mode().IsRegular() {
		return false, false, fmt.Errorf("%s: %w", p, ErrNotOurs)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return false, false, err
	}
	if !strings.HasPrefix(string(b), pluginMark) {
		return false, false, fmt.Errorf("%s: %w", p, ErrNotOurs)
	}
	return true, string(b) == Plugin(statusDir), nil
}

// InstallPlugin writes the plugin; changed is false when it was there.
func InstallPlugin(configDir, statusDir string) (changed bool, err error) {
	_, current, err := PluginState(configDir, statusDir)
	if err != nil || current {
		return false, err
	}
	p := PluginPath(configDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return false, err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".watchdeck-*") // no .js: never loaded half written
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(Plugin(statusDir))
	err = errors.Join(err, f.Chmod(0o644), f.Close())
	if err != nil {
		return false, err
	}
	return true, os.Rename(f.Name(), p)
}

// UninstallPlugin removes the plugin and what it recorded.
func UninstallPlugin(configDir, statusDir string) (changed bool, err error) {
	installed, _, err := PluginState(configDir, statusDir)
	if err != nil || !installed {
		return false, err
	}
	if err := os.Remove(PluginPath(configDir)); err != nil {
		return false, err
	}
	for _, id := range statusIDs(statusDir) {
		_ = os.Remove(filepath.Join(statusDir, id+".json"))
	}
	return true, nil
}

// statusIDs lists the sessions in the status dir; none when it is a symlink.
func statusIDs(dir string) []string {
	if fi, err := os.Lstat(dir); dir == "" || err != nil || !fi.IsDir() {
		return nil
	}
	ents, _ := os.ReadDir(dir)
	var ids []string
	for _, e := range ents {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok && e.Type().IsRegular() && lifecycle.ValidID(id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (r *Reader) opencodeIDs() []string { return statusIDs(r.o.OpencodeDir) }

// opencodeFile is what the plugin writes. Times are Unix milliseconds.
type opencodeFile struct {
	PID     int    `json:"pid"`
	Cwd     string `json:"cwd"`
	Title   string `json:"title"`
	Model   string `json:"model"`
	Created int64  `json:"created"`
	Updated int64  `json:"updated"`
	State   string `json:"state"` // working | waiting
	Kind    string `json:"kind"`
	Since   int64  `json:"since"`
	Tool    string `json:"tool"`
	Agent   bool   `json:"agent"`
}

func (r *Reader) opencode(id string, was map[string]cached) (Session, bool) {
	v, _, ok := r.read(filepath.Join(r.o.OpencodeDir, id+".json"), was, func(f *os.File, _ int64) any {
		var o opencodeFile
		b, err := io.ReadAll(io.LimitReader(f, maxSmall))
		if err != nil || json.Unmarshal(b, &o) != nil {
			return nil
		}
		return &o
	})
	o, _ := v.(*opencodeFile)
	if !ok || o == nil {
		return Session{}, false
	}
	s := Session{ID: id, Harness: Opencode, Cwd: o.Cwd, Title: cut(o.Title, maxTitle), Model: o.Model, First: millis(o.Created), Last: millis(o.Updated), Open: r.alive(o.PID)}
	if r.o.NoTranscripts {
		s.Title = ""
	}
	if !s.Open {
		return s, true
	}
	s.Working = o.State == "working"
	if o.State == "waiting" {
		switch o.Kind {
		case lifecycle.WaitPermission, lifecycle.WaitQuestion, lifecycle.WaitInstruction, lifecycle.WaitError:
			w := lifecycle.Wait{Kind: o.Kind, Since: millis(o.Since).UTC().Format(time.RFC3339Nano), Agent: o.Agent}
			if o.Kind == lifecycle.WaitPermission {
				w.Tool = cut(o.Tool, maxTitle)
			}
			s.Working, s.Wait = asked(o.Kind), r.wait(&w)
		}
	}
	return s, true
}

func millis(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(n)
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClipboardArgv(t *testing.T) {
	const wl, xclip, xsel = "/usr/bin/wl-copy", "/usr/bin/xclip", "/usr/bin/xsel"
	for _, c := range []struct {
		name, goos, wayland, display string
		have                         []string
		want                         string
	}{
		{"mac", "darwin", "", "", []string{"/usr/bin/pbcopy"}, "/usr/bin/pbcopy"},
		{"wayland first", "linux", "wayland-0", ":0", []string{wl, xclip}, wl},
		{"wayland without wl-copy", "linux", "wayland-0", ":0", []string{xclip}, xclip + " -selection clipboard"},
		{"x11", "linux", "", ":0", []string{wl, xclip, xsel}, xclip + " -selection clipboard"},
		{"x11 with xsel", "linux", "", ":0", []string{xsel}, xsel + " --clipboard --input"},
		{"no display", "linux", "", "", []string{wl, xclip, xsel}, ""},
		{"nothing installed", "linux", "wayland-0", ":0", nil, ""},
		{"another system", "windows", "", ":0", []string{xclip}, ""},
	} {
		env := func(k string) string {
			return map[string]string{"WAYLAND_DISPLAY": c.wayland, "DISPLAY": c.display}[k]
		}
		exists := func(p string) bool {
			for _, h := range c.have {
				if h == p {
					return true
				}
			}
			return false
		}
		if got := strings.Join(clipboardArgv(c.goos, env, exists), " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestWhyNoClipboard(t *testing.T) {
	none := func(string) string { return "" }
	x11 := func(k string) string {
		if k == "DISPLAY" {
			return ":0"
		}
		return ""
	}
	if whyNoClipboard("linux", none) != errNoDisplay || whyNoClipboard("linux", x11) != errNoClipboard || whyNoClipboard("darwin", none) != errNoClipboard {
		t.Error("the wrong reason for a missing clipboard")
	}
}

// The text reaches the program byte for byte, and its failure is reported.
// A stand-in is used: no test touches the real clipboard.
func TestPipeTo(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	const text = "≈ $1.00  ▁▂█·\n"
	if err := pipeTo([]string{"/bin/sh", "-c", `cat >"$1"`, "sh", out}, text); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != text {
		t.Errorf("got %q (%v)", b, err)
	}
	if err := pipeTo([]string{"/bin/sh", "-c", "exit 1"}, text); err == nil || !strings.Contains(err.Error(), "/bin/sh could not reach the clipboard") {
		t.Errorf("a failing program was reported as %v", err)
	}
}

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/osfile"
)

// errNoClipboard means this machine has no clipboard program watchdeck knows.
var errNoClipboard = errors.New("no clipboard program found (macOS has pbcopy; on Linux install wl-clipboard for Wayland, or xclip or xsel for X11)")

// errNoDisplay means a Linux session without a desktop, such as one over SSH:
// installing a clipboard program would not help.
var errNoDisplay = errors.New("this session has no display (over SSH, for example), so it has no clipboard; select the text above instead")

// clipboardArgv picks the system's clipboard program, by absolute path from a
// system directory, never through PATH: a project can put a directory there.
// On Linux a program counts only when the display it talks to is named in the
// environment, so a remote shell gets a clear answer instead of a wait.
func clipboardArgv(goos string, env func(string) string, exists func(string) bool) []string {
	if goos == "darwin" {
		if exists("/usr/bin/pbcopy") {
			return []string{"/usr/bin/pbcopy"}
		}
		return nil
	}
	if goos != "linux" {
		return nil
	}
	if env("WAYLAND_DISPLAY") != "" && exists("/usr/bin/wl-copy") {
		return []string{"/usr/bin/wl-copy"}
	}
	if env("DISPLAY") != "" {
		if exists("/usr/bin/xclip") {
			return []string{"/usr/bin/xclip", "-selection", "clipboard"}
		}
		if exists("/usr/bin/xsel") {
			return []string{"/usr/bin/xsel", "--clipboard", "--input"}
		}
	}
	return nil
}

// copyToClipboard puts text on the clipboard.
func copyToClipboard(text string) error {
	argv := clipboardArgv(runtime.GOOS, os.Getenv, func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && fi.Mode().IsRegular()
	})
	if argv == nil {
		return whyNoClipboard(runtime.GOOS, os.Getenv)
	}
	return pipeTo(argv, text)
}

func whyNoClipboard(goos string, env func(string) string) error {
	if goos == "linux" && env("WAYLAND_DISPLAY") == "" && env("DISPLAY") == "" {
		return errNoDisplay
	}
	return errNoClipboard
}

// pipeTo runs argv with text on its standard input. Its output is not read:
// xclip and wl-copy leave a child behind that keeps the streams open.
func pipeTo(argv []string, text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = strings.NewReader(text)
	cmd.WaitDelay = time.Second
	if runtime.GOOS == "darwin" {
		// pbcopy reads its input in the locale's encoding, and the report
		// holds characters outside ASCII
		cmd.Env = append(os.Environ(), "LC_ALL=en_US.UTF-8")
	} else {
		// on Linux that child serves the clipboard: in a session of its own
		// it outlives the terminal, else closing the window empties it
		cmd.SysProcAttr = osfile.Detached()
	}
	if err := cmd.Run(); err != nil {
		// most often a display that is named but gone, in an old tmux session
		return fmt.Errorf("%s could not reach the clipboard (%w); select the text above instead", argv[0], err)
	}
	return nil
}

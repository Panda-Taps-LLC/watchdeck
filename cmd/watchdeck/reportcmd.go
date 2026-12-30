package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/report"
)

const reportUsage = `usage: watchdeck report [--days N] [--share [--copy] | --json]

What Claude Code did on this machine over the last N days (30 unless you say
otherwise, today included): estimated spend at API list prices by day, project
and model; past calls that match watchdeck's built-in rules; refused calls;
and possible secrets. It needs no setup, reads this machine's Claude Code
transcripts read-only, and sends and saves nothing.

--share prints a version made to be posted: no project, path, session or
prompt, only totals, model names on the public price list and rule
descriptions. It leaves possible secrets out. --share --copy also puts that
version on the clipboard, replacing what is there; it needs a terminal, which
a command Claude types normally does not have. --json is the full report, with
project paths and session ids.
Exit 0 on success, also when there is nothing to report; 1 when --copy copied
nothing; 2 when the transcripts cannot be listed; 3 usage.

`

// setClipboard and stdinIsTerminal are what --copy needs from the machine;
// tests replace them.
var (
	setClipboard    = copyToClipboard
	stdinIsTerminal = func() bool { return isTerminal(os.Stdin.Fd()) }
)

func cmdReport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, reportUsage)
		fs.PrintDefaults()
	}
	days := fs.Int("days", 30, "how many days, today included (1 to 365)")
	share := fs.Bool("share", false, "a version without names or paths, made to be posted")
	toCopy := fs.Bool("copy", false, "with --share: also put it on the clipboard")
	asJSON := fs.Bool("json", false, "machine-readable output, with project paths and session ids")
	at := fs.String("now", "", "count back from this RFC3339 time instead of now")
	if err := fs.Parse(args); err != nil {
		return 3
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "watchdeck report: unexpected argument %q\n", fs.Arg(0))
		return 3
	}
	if *days < 1 || *days > report.MaxDays {
		fmt.Fprintf(stderr, "watchdeck report: --days must be 1 to %d\n", report.MaxDays)
		return 3
	}
	if *share && *asJSON {
		fmt.Fprintln(stderr, "watchdeck report: --share and --json are exclusive (--json names projects)")
		return 3
	}
	if *toCopy && !*share {
		fmt.Fprintln(stderr, "watchdeck report: --copy goes with --share (the full report names projects)")
		return 3
	}
	now := time.Now()
	if *at != "" {
		t, err := time.Parse(time.RFC3339, *at)
		if err != nil {
			fmt.Fprintln(stderr, "watchdeck report: --now wants an RFC3339 time")
			return 3
		}
		now = t.In(time.Local)
	}
	hp, _, err := hostPaths()
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck report:", err)
		return 2
	}
	o := report.Options{ProjectsDir: hp.ClaudeProjectsDir(), Home: hp.Home, Now: now, Days: *days}
	if isTerminal(os.Stderr.Fd()) {
		o.Progress = func(n int, bytes int64) {
			fmt.Fprintf(stderr, "Reading %d sessions (%d MB)...\n\n", n, (bytes+1<<20-1)>>20)
		}
	}
	r, err := report.Build(o)
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck report:", manifest.Printable(err.Error()))
		return 2
	}
	switch {
	case *asJSON:
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(r); err != nil {
			fmt.Fprintln(stderr, "watchdeck report:", err)
			return 2
		}
	case r.Sessions == 0:
		where := ""
		if !*share {
			where = " under " + manifest.Printable(o.ProjectsDir)
		}
		fmt.Fprintf(stdout, "No Claude Code sessions in the last %d days%s.\n", *days, where)
		if r.Partial {
			fmt.Fprintln(stdout, "Some session files there could not be read.")
		}
		if *toCopy {
			fmt.Fprintln(stderr, "\nwatchdeck report: not copied: there is nothing to share")
			return 1
		}
	case *share:
		var b bytes.Buffer
		r.WriteShare(&b)
		fmt.Fprint(stdout, b.String())
		if *toCopy {
			// A report the model types passes without a question because it
			// only reads, so the clipboard is meant for a person at a terminal.
			if !stdinIsTerminal() {
				fmt.Fprintln(stderr, "\nwatchdeck report: not copied: --copy needs a terminal")
				return 1
			}
			if err := setClipboard(b.String()); err != nil {
				fmt.Fprintln(stderr, "\nwatchdeck report: not copied:", err)
				return 1
			}
			fmt.Fprintln(stderr, "\nCopied to the clipboard.")
		}
	default:
		r.WriteText(stdout)
	}
	return 0
}

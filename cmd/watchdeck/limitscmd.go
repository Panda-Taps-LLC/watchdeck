package main

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/planlimits"
)

const limitsUsage = `usage: watchdeck limits [--json]
       watchdeck limits record < status-line.json

How much of your Claude plan's limits is left and when each one resets, as
Claude Code last reported them on this machine. The watchdeck plugin stores
the figures while you work. Without the plugin, have your own status line
script pass on the JSON it gets:

  echo "$input" | watchdeck limits record

record keeps the percentages and reset times and nothing else. Claude Code
reports them for a Claude subscription, or behind a gateway with a spend
limit; with an API key there is nothing to show. watchdeck asks no service
for them and reads no login.

  --json  [{"provider","as_of","windows":[{"kind","left_percent","resets_at"}]}];
          left_percent is null once the limit has reset and nothing has
          reported on it since

Exit codes: 0 done (also with nothing to show), 2 failed, 3 usage.
`

func cmdLimits(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "record" {
		return cmdLimitsRecord(args[1:], stdin, stderr)
	}
	fs := flag.NewFlagSet("limits", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, limitsUsage) }
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil {
		return 3
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "%s limits: unexpected argument %q\n", paths.BinaryName, fs.Arg(0))
		return 3
	}
	hp, _, err := hostPaths()
	if err != nil {
		fmt.Fprintf(stderr, "%s limits: %v\n", paths.BinaryName, err)
		return 2
	}
	now := time.Now()
	all := planlimits.Current(hp.StateDir, now)
	if *asJSON {
		return writeJSON(stdout, stderr, all)
	}
	if len(all) == 0 {
		fmt.Fprintln(stdout, "No plan limits reported yet. They come from Claude Code, through the watchdeck plugin or your status line script, after a session's first answer on a Claude subscription. See: watchdeck limits --help")
		return 0
	}
	for _, l := range all {
		fmt.Fprintf(stdout, "%s plan limits, as of %s\n", providerName(l.Provider), limitTime(l.AsOf, now))
		for _, w := range l.Windows {
			fmt.Fprintf(stdout, "  %s: %s\n", planlimits.Label(w.Kind), limitWords(w, now))
		}
	}
	return 0
}

func cmdLimitsRecord(args []string, stdin io.Reader, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprint(stderr, limitsUsage)
		return 3
	}
	hp, _, err := hostPaths()
	if err == nil {
		_, err = planlimits.Record(hp.StateDir, stdin, time.Now())
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s limits record: %v\n", paths.BinaryName, err)
		return 2
	}
	return 0
}

// limitsStatusLines are the status screen's plan limit lines, one per
// provider, "" with none.
func limitsStatusLines(all []planlimits.Limits, now time.Time) string {
	var b strings.Builder
	for _, l := range all {
		var parts []string
		for _, w := range l.Windows {
			parts = append(parts, planlimits.Label(w.Kind)+" "+limitWords(w, now))
		}
		fmt.Fprintf(&b, "%s plan: %s (as of %s)\n", providerName(l.Provider), strings.Join(parts, "; "), limitTime(l.AsOf, now))
	}
	return b.String()
}

func limitWords(w planlimits.Status, now time.Time) string {
	if w.LeftPercent == nil {
		return "reset " + limitTime(w.ResetsAt, now) + ", not reported since"
	}
	return planlimits.LeftWords(*w.LeftPercent) + ", resets " + limitTime(w.ResetsAt, now)
}

// limitTime is a local time, with the date when it is not today.
func limitTime(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("Mon 2 Jan 15:04")
}

func providerName(p string) string {
	if p == planlimits.Claude {
		return "Claude"
	}
	return p
}

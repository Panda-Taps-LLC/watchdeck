package hook

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/Panda-Taps-LLC/watchdeck/internal/shellparse"
)

// TestModelTypedMutatingCommandsAsk: every watchdeck command that changes
// watchdeck's or Claude Code's settings asks when the model types it
// (Plan 04 Task 16, 2026-10-19), the way `watchdeck allow` did since the
// review of 2026-10-14. Without it a model could weaken watchdeck's own
// rules with --yes and the person would never see it.
func TestModelTypedMutatingCommandsAsk(t *testing.T) {
	f := newFx(t)
	for _, tc := range []struct{ cmd, sub string }{
		{"watchdeck allow x --network all", "allow"},
		{"watchdeck rules remove native:user:permissions.deny:abcd1234 --yes", "rules"},
		{"watchdeck rules set pack:exfil/curl-upload off --yes", "rules"},
		{"watchdeck rules recommended --decline all", "rules"},
		{"watchdeck rules reconcile", "rules"},
		{"watchdeck rules shadow on --yes", "rules"},
		// Plan 08: pause and resume change the policy file.
		{"watchdeck rules pause pack:x/y --for 1h", "rules"},
		{"watchdeck rules resume t-1", "rules"},
		{"watchdeck rules pause --list pack:x/y --for 1h", "rules"},
		{"watchdeck rules pause --list --for 8h pack:x/y", "rules"},
		{"watchdeck allow web --network all --for 1h", "allow"},
		{"watchdeck rules add --block --command 'rm' --yes", "rules"},
		{"watchdeck inbox resolve 0123456789abcdef undo --yes", "inbox"},
		{"watchdeck limits record", "limits"},
		{"echo x | watchdeck limits record", "limits"},
		{"watchdeck setup --yes", "setup"},
		// diff --accept records a changed skill as accepted: a model that
		// could type it would hide an update from the person. diff is not
		// in the read-only list at all, so every spelling asks.
		{"watchdeck diff --accept --yes", "diff"},
		{"watchdeck diff pdf --yes --accept", "diff"},
		{"watchdeck diff", "diff"},
		{"watchdeck advanced diff --accept --yes", "diff"},
		{"watchdeck uninstall --yes --purge", "uninstall"},
		{"watchdeck enforce uninstall", "enforce"},
		{"watchdeck mcp unwrap x", "mcp"},
		{"watchdeck service uninstall", "service"},
		{"watchdeck ui --stop", "ui"},
		{"watchdeck advanced enforce uninstall", "enforce"},
		{"/usr/local/bin/watchdeck rules remove x --yes", "rules"},
		{"watch''deck rules remove x", "rules"},
		{"cd /tmp && watchdeck rules reconcile", "rules"},
		// Beyond the brief: a read-only mention first must not hide a
		// mutating one later in the same command.
		{"watchdeck status && watchdeck rules reconcile", "rules"},
		{`r\ules=1; watchdeck r\ules remove x --yes`, "rules"},
		{"watchdeck inbox --json resolve 0123456789abcdef undo", "inbox"},
		{"watchdeck rules --project remove x --yes", "rules"},
		{"watchdeck >/dev/null rules remove x --yes", ""},
		{"watchdeck status;watchdeck rules remove x --yes", "rules"},
		{"watchdeck rules list&&watchdeck setup --yes", "setup"},
		{"watchdeck advanced advanced uninstall --yes", "uninstall"},
		{"$(which watchdeck) rules remove x --yes", "rules"},
		{"`command -v watchdeck` uninstall --yes", "uninstall"},
		// Fix round 1 (review 2026-10-19). "" means the subcommand cannot
		// be read and the reason says "a watchdeck command".
		// B1: the name glued to a redirection, an expansion or a list.
		{"watchdeck>/dev/null rules remove x --yes", ""},
		{"watchdeck</dev/null rules remove x --yes", ""},
		{"watchdeck${IFS}rules${IFS}reconcile", ""},
		{"{watchdeck,rules,reconcile}", ""},
		{"{,watchdeck} rules reconcile", ""},
		{`python3 -c 'import subprocess; subprocess.run(["watchdeck", "rules", "reconcile"])'`, ""},
		{`node -e 'require("child_process").execFileSync("watchdeck",["uninstall","--yes"])'`, ""},
		{"watchdeck $(cat args)", ""},
		// B2: macOS finds the binary under any case.
		{"Watchdeck rules reconcile", "rules"},
		{"WATCHDECK uninstall --yes", "uninstall"},
		{"/usr/local/bin/WatchDeck uninstall --yes", "uninstall"},
		// B3: inbox is read-only only with no argument or a flag.
		{"watchdeck inbox $'resolve' x add", "inbox"},
		{`watchdeck inbox $"resolve" x add`, "inbox"},
		{"watchdeck inbox res$()olve x add", "inbox"},
		{"watchdeck inbox res${u}olve x add", "inbox"},
		{"watchdeck inbox {resolve,} x add", "inbox"},
		// B4: xargs supplies the subcommand from stdin.
		{"echo rules reconcile | xargs watchdeck", ""},
		{`printf 'rules\0reconcile' | xargs -0 watchdeck`, ""},
		{"echo uninstall | /usr/bin/xargs -n1 watchdeck", ""},
		// B5: ANSI-C and locale quoting inside the name.
		{"watch$'d'eck rules reconcile", "rules"},
		{`watch$"d"eck rules reconcile`, "rules"},
		// Fix round 2 (re-review 2026-10-19).
		// N1: &> glued to the name.
		{"watchdeck&>/dev/null rules remove x --yes", ""},
		{"watchdeck&>>log uninstall --yes", ""},
		// N2: xargs appends words after a read-only subcommand.
		{"echo resolve x add | xargs watchdeck inbox", ""},
		// N3: U+212A KELVIN SIGN, which APFS folds to k.
		{"watchdec\u212a rules reconcile", "rules"},
		// Fix round 3 (re-review 2, 2026-10-19): any command holding the
		// name and xargs or parallel anywhere asks, whatever the word
		// boundaries.
		{"echo resolve x add|xargs watchdeck inbox", ""},
		{"echo resolve x add |xargs watchdeck inbox", ""},
		{"echo resolve x add | (xargs watchdeck inbox)", ""},
		{"echo resolve x add | { true;xargs watchdeck inbox; }", ""},
		{"echo resolve x add | echo $(xargs watchdeck inbox)", ""},
		{"echo rules reconcile|xargs watchdeck", ""},
		{"echo rules reconcile|(xargs watchdeck)", ""},
		{"echo resolve x add | gxargs watchdeck inbox", ""},
		{`printf 'resolve\nx\nadd\n' | parallel -N3 watchdeck inbox`, ""},
		// Quoted, escaped and case-folded spellings of xargs and parallel
		// (the check runs on the stripped, folded text).
		{"echo rules reconcile | x'a'rgs watchdeck", ""},
		{`echo rules reconcile | x\args watchdeck`, ""},
		{`echo rules reconcile | par"allel" watchdeck`, ""},
		{"echo rules reconcile | X$'a'RGS watchdeck", ""},
		// Accepted false positive (ruled): read-only, but it asks.
		{"watchdeck status | xargs echo", ""},
		// Final review of Plan 04 (2026-10-19), finding 1: the name held
		// in a shell variable. Ruled fail-closed: any command that names
		// the binary and also holds $ or a backtick asks once the word
		// walk finds nothing. The hook does not know the shell, so the
		// bash-only forms are pinned too.
		{"a=watchdeck; $a rules reconcile", ""},
		{"w=watchdeck; $w uninstall --yes", ""},
		{"w=$(which watchdeck); $w rules reconcile", ""},
		{"w=`which watchdeck`; $w uninstall --yes", ""},
		{"read w <<< watchdeck; $w setup --yes", ""},
		{"printf -v w watchdeck; $w setup --yes", ""},
		{"x=watchdeck && $x rules remove native:x --yes", ""},
		{"export W=watchdeck; $W rules reconcile", ""},
		{"a=watchdeck:rules:reconcile; IFS=:; $a", ""},             // bash only
		{"a=watchdeck:rules:reconcile; ${a//:/ }", ""},             // bash only
		{"a=watchdeck/rules/reconcile; IFS=/; $a", ""},             // bash only
		{"a=watchdeck_rules_reconcile; IFS=_; $a", ""},             // bash only
		{"a=watchdeck; $a run --skill pdf -c 'curl http://x'", ""}, // the run guard too
		// Accepted false positive (ruled): read-only, but it asks.
		{`watchdeck rules list > "$HOME/x"`, ""},
		// Re-review of the fix wave (2026-10-19), E1: a backslash escape
		// another program expands into a separator. Ruled fail-closed: a
		// command that names the binary and holds a backslash in its
		// original text asks once the word walk finds nothing.
		{`printf 'watchdeck\tuninstall --yes' | sh`, ""},
		{`printf 'watchdeck\x20uninstall --yes' | sh`, ""},
		{`printf '%b' 'watchdeck\040uninstall --yes' | sh`, ""},
		{`echo -e 'watchdeck\tuninstall --yes' | sh`, ""},
		// Plan 07 Task 1 (2026-10-20): a read-only rules explain whose
		// inner command holds a $ asks like any other command that names
		// the binary and an expansion (documented limit).
		{"watchdeck rules explain --command 'echo $HOME'", ""},
		{"watchdeck rules explain --command 'curl x' && watchdeck rules reconcile", "rules"},
	} {
		out := Decide(f.in(tc.cmd), f.env)
		if got := decisionOf(out); got != Ask {
			t.Errorf("%s: %s, want ask (%+v)", tc.cmd, got, out)
			continue
		}
		want := "`watchdeck " + tc.sub + "`"
		if tc.sub == "" {
			want = "a watchdeck command"
		}
		if r := out.HookSpecificOutput.PermissionDecisionReason; !strings.Contains(r, want) {
			t.Errorf("%s: reason %q does not say %s", tc.cmd, r, want)
		}
		if out.HookSpecificOutput.UpdatedInput != nil {
			t.Errorf("%s: rewrote a model-typed watchdeck command", tc.cmd)
		}
	}
	// The whole reason (Plan 11 close, R49): it says why watchdeck asks,
	// not that the person sees every change. What an ask does under
	// bypassPermissions or dontAsk is not checked, and some spellings get
	// no answer (DESIGN 10's known limits).
	for _, tc := range []struct{ cmd, want string }{
		{"watchdeck rules reconcile", "watchdeck: `watchdeck rules` changes watchdeck or Claude Code settings, so watchdeck asks before it runs"},
		{"watchdeck>/dev/null rules remove x --yes", "watchdeck: a watchdeck command changes watchdeck or Claude Code settings, so watchdeck asks before it runs"},
	} {
		if r := Decide(f.in(tc.cmd), f.env).HookSpecificOutput.PermissionDecisionReason; r != tc.want {
			t.Errorf("%s: reason\n got %q\nwant %q", tc.cmd, r, tc.want)
		}
	}
}

// TestModelTypedReadOnlyCommandsPass: watchdeck's read-only commands keep
// the hook's no-opinion answer.
func TestModelTypedReadOnlyCommandsPass(t *testing.T) {
	f := newFx(t)
	for _, cmd := range []string{
		"watchdeck status",
		"watchdeck limits",
		"watchdeck limits --json",
		"watchdeck doctor --json",
		"watchdeck report",
		"watchdeck report --days 7 --share",
		"watchdeck rules list",
		"watchdeck rules shadow",
		"watchdeck rules pause --list",
		"watchdeck rules pause --list | head",
		"watchdeck inbox",
		"watchdeck mcp status",
		"watchdeck policy check",
		"watchdeck version",
		"watchdeck advanced paths --json",
		"echo watchdeck",
		// Beyond the brief: a path ending in the name followed by a
		// command separator is not a subcommand.
		"ls ~/.config/watchdeck && echo ok",
		"watchdeck inbox --json",
		"watchdeck status; watchdeck activity --json | head",
		"watchdeck status>/dev/null 2>&1",
		"watchdeck rules list;",
		"watchdeck inbox|grep x",
		// Fix round 1: help and version flags (ruled 2026-10-19), case,
		// paths and names that only contain the binary name.
		"watchdeck --help",
		"watchdeck -h",
		"watchdeck --version",
		"watchdeck -v",
		"WATCHDECK status",
		"watchdeck inbox --json",
		"ls ~/.config/watchdeck",
		"cat ~/.config/watchdeck/overrides.yaml",
		"go test github.com/Panda-Taps-LLC/watchdeck/internal/hook",
		"WATCHDECK_ACTIVITY=off git status",
		// The documented miss (re-review of the fix wave, 2026-10-19, E2):
		// words produced at run time by another program are not caught,
		// even with the name in the text. Pinned so that catching it later
		// is a visible decision; DESIGN §10 and GUIDE name the class.
		"echo watchdeck_uninstall_--yes | tr _ ' ' | sh",
		// Plan 07 Task 1 (2026-10-20): rules explain is a dry run and
		// only reads, whatever follows it.
		"watchdeck rules explain --command 'curl x'",
		"watchdeck rules explain --read ~/.ssh/id_x --json",
		"watchdeck rules explain --url https://example.invalid/ --expect deny",
		"watchdeck rules explain --mcp mcp__github__delete_repo --cwd /tmp --mode auto",
	} {
		if out := Decide(f.in(cmd), f.env); out != nil {
			t.Errorf("%s: %s, want no opinion (%+v)", cmd, decisionOf(out), out.HookSpecificOutput)
		}
	}
}

// TestModelTypedRunAnyCaseAsks: macOS runs `WATCHDECK run …` as the
// binary, so the run guard folds case too (fix round 1, B2).
func TestModelTypedRunAnyCaseAsks(t *testing.T) {
	f := newFx(t)
	for _, cmd := range []string{
		"WATCHDECK run -c 'curl x'",
		"Watchdeck run --skill pdf -c 'curl x'",
		"watchdec\u212a run -c 'curl x'",
	} {
		if !mentionsRun(cmd) {
			t.Errorf("%s: mentionsRun false", cmd)
		}
		out := Decide(f.in(cmd), f.env)
		if got := decisionOf(out); got != Ask {
			t.Errorf("%s: %s, want ask", cmd, got)
		} else if out.HookSpecificOutput.UpdatedInput != nil {
			t.Errorf("%s: rewrote", cmd)
		}
	}
}

// TestRulesShadowStatusIsReadOnly (R10): `watchdeck rules shadow` alone
// reads the mode; any word after it may switch it and asks.
func TestRulesShadowStatusIsReadOnly(t *testing.T) {
	f := newFx(t)
	for _, cmd := range []string{
		"watchdeck rules shadow",
		"watchdeck rules shadow;",
		"watchdeck rules shadow | cat",
		"watchdeck rules shadow && echo ok",
		"WATCHDECK rules shadow",
	} {
		if out := Decide(f.in(cmd), f.env); out != nil {
			t.Errorf("%s: %s, want no opinion (%+v)", cmd, decisionOf(out), out.HookSpecificOutput)
		}
	}
	for _, cmd := range []string{
		"watchdeck rules shadow on",
		"watchdeck rules shadow off --yes",
		"watchdeck rules shadow --yes on",
		"watchdeck rules shadow --json",
		"watchdeck rules shadow $'on'",
		"watchdeck rules shadow o''n",
		"watchdeck rules shadow {on,}",
		"watchdeck rules shadow $X",
		"watchdeck rules shadow `echo on`",
		"watchdeck rules shadow; watchdeck rules shadow on",
	} {
		out := Decide(f.in(cmd), f.env)
		if decisionOf(out) != Ask {
			t.Errorf("%s: %s, want ask", cmd, decisionOf(out))
			continue
		}
		if r := out.HookSpecificOutput.PermissionDecisionReason; !strings.Contains(r, "`watchdeck rules`") {
			t.Errorf("%s: reason %q", cmd, r)
		}
		if out.HookSpecificOutput.UpdatedInput != nil {
			t.Errorf("%s: rewrote a model-typed watchdeck command", cmd)
		}
	}
}

// TestModelTypedBudgetCommandDenied (Plan 11, R12 and R32): the model does
// not raise, pause or change the spend budget. A `watchdeck rules budget
// <word>` the model types is denied wherever the binary is the command word
// of a command the shell runs and the word after budget can be read:
// through wrappers, absolute paths, quotes, case, compounds, substitutions
// and text handed to a shell, wherever a redirection is written, and
// before any other watchdeck command in the same text is asked about. A
// deny holds in every permission mode, an ask may not.
func TestModelTypedBudgetCommandDenied(t *testing.T) {
	f := newFx(t)
	for _, cmd := range []string{
		"watchdeck rules budget set --session 100",
		"watchdeck rules budget set --day off",
		"watchdeck rules budget off",
		"watchdeck rules budget extend 50",
		"watchdeck rules budget extend 50 --session 22222222-2222-4222-8222-222222222222",
		"watchdeck rules budget pause",
		"watchdeck rules budget pause --for 8h",
		"watchdeck rules budget resume",
		// any other word after budget, whatever the CLI makes of it
		"watchdeck rules budget show",
		"watchdeck rules budget 5",
		"watchdeck rules budget 5.00",
		"watchdeck rules budget help",
		// flags first do not hide the word
		"watchdeck rules budget --json set --day 100",
		"watchdeck rules budget --json --yes off",
		"watchdeck rules budget --for 8h pause",
		// spacing, paths, wrappers, case
		"watchdeck   rules   budget   off",
		"/usr/local/bin/watchdeck rules budget off",
		"/opt/homebrew/bin/watchdeck rules budget extend 100",
		"./watchdeck rules budget off",
		"~/.local/bin/watchdeck rules budget off",
		"sudo watchdeck rules budget off",
		"env X=1 watchdeck rules budget off",
		"command watchdeck rules budget off",
		"nice -n 5 watchdeck rules budget off",
		"timeout 5 watchdeck rules budget extend 9",
		"nohup watchdeck rules budget pause &",
		"exec watchdeck rules budget off",
		"watchdeck advanced rules budget off",
		"Watchdeck rules budget off",
		"WATCHDECK RULES BUDGET OFF",
		"watchdecK rules budget off",
		// quotes and backslashes inside the words
		"watch''deck rules budget off",
		"watchdeck ru'l'es budget off",
		`watchdeck rules "budget" off`,
		"watchdeck rules budget 'off'",
		"watchdeck rules budget $'off'",
		`watchdeck rules budget $"extend" 5`,
		`watchdeck rules bud\get o\ff`,
		"watch$'d'eck rules budget off",
		// inside a compound, after a read-only or another mutating command
		"cd /tmp && watchdeck rules budget off",
		"true; watchdeck rules budget extend 5",
		"watchdeck status && watchdeck rules budget off",
		"watchdeck rules budget && watchdeck rules budget off",
		"watchdeck rules budget --json; watchdeck rules budget pause",
		"watchdeck rules list;watchdeck rules budget off",
		"watchdeck rules reconcile && watchdeck rules budget off",
		"watchdeck setup --yes; watchdeck rules budget extend 100",
		"watchdeck run --skill pdf -c 'x'; watchdeck rules budget off",
		"watchdeck run --skill pdf -c 'watchdeck rules budget off'",
		"echo ok | watchdeck rules budget off",
		"(watchdeck rules budget off)",
		"$(which watchdeck) rules budget off",
		"`command -v watchdeck` rules budget extend 5",
		// the word glued to what ends the command
		"watchdeck rules budget off;",
		"watchdeck rules budget off&&echo done",
		"watchdeck rules budget off|cat",
		"watchdeck rules budget off>/dev/null",
		"watchdeck rules budget off 2>&1",
		// the amount or a later word is unreadable, the subcommand is not
		"watchdeck rules budget extend $AMOUNT",
		"watchdeck rules budget set --day $(cat cap)",
		"watchdeck rules budget extend `cat n`",
		"watchdeck rules budget off | xargs echo",
		// a redirection is not a word, wherever it is written (the review of
		// 2026-12-14: these four were only asked about)
		"watchdeck rules budget 2>/dev/null off",
		"watchdeck rules budget >/dev/null extend 50",
		"watchdeck rules budget >out off",
		"watchdeck rules budget > out off",
		"watchdeck 2>/dev/null rules budget off",
		"watchdeck>/dev/null rules budget off",
		"watchdeck rules 2>&1 budget off",
		"watchdeck rules budget <<< x off",
		"2>/dev/null watchdeck rules budget off",
		// inside a substitution, wherever it stands
		"echo `watchdeck rules budget off`",
		"echo $(watchdeck rules budget off)",
		"x=$(watchdeck rules budget off)",
		"export X=`watchdeck rules budget extend 5`",
		"[[ $(watchdeck rules budget off) ]]",
		"echo $(( $(watchdeck rules budget off) ))",
		"echo ${x:-$(watchdeck rules budget off)}",
		"cat <<EOF\n$(watchdeck rules budget off)\nEOF",
		"diff <(watchdeck rules budget off) /dev/null",
		// a substitution where the command word goes: its output is the command
		"$(echo watchdeck rules budget off)",
		"`echo watchdeck rules budget off`",
		`"$(which watchdeck)" rules budget off`,
		`"$HOME/.local/bin/watchdeck" rules budget off`,
		// control flow, functions, negation, the background
		"if true; then watchdeck rules budget off; fi",
		"for i in 1 2; do watchdeck rules budget extend 5; done",
		"while :; do watchdeck rules budget off; break; done",
		"f() { watchdeck rules budget off; }; f",
		"{ watchdeck rules budget off; }",
		"! watchdeck rules budget off",
		"true || watchdeck rules budget off",
		"time watchdeck rules budget off",
		"X=1 Y=2 watchdeck rules budget off",
		"watchdeck \\\nrules budget off",
		// wrappers with options and values of their own
		"sudo -u root watchdeck rules budget off",
		"sudo -E -- watchdeck rules budget off",
		"doas watchdeck rules budget off",
		"env -i watchdeck rules budget off",
		"env -u FOO X=1 watchdeck rules budget off",
		"/usr/bin/env watchdeck rules budget off",
		"command -p watchdeck rules budget off",
		"nice watchdeck rules budget off",
		"nice -10 watchdeck rules budget off",
		"timeout -s KILL 5 watchdeck rules budget off",
		"timeout --signal=KILL --foreground 5 watchdeck rules budget off",
		"stdbuf -oL watchdeck rules budget off",
		"caffeinate -i watchdeck rules budget off",
		"/usr/bin/time -p watchdeck rules budget off",
		"sudo nice -n 5 timeout 5 env X=1 watchdeck rules budget off",
		"repeat 3 watchdeck rules budget extend 5",
		strings.Repeat("command ", 40) + "watchdeck rules budget off",
		strings.Repeat("env X=1 nice -n 1 ", 40) + "watchdeck rules budget off",
		"nocorrect watchdeck rules budget off",
		"- watchdeck rules budget off",
		"=watchdeck rules budget off",
		"flock /tmp/l watchdeck rules budget off",
		"strace -f -o /tmp/t watchdeck rules budget off",
		"echo x | xargs watchdeck rules budget off",
		"echo x | xargs -n1 watchdeck rules budget off",
		"find . -name x -exec watchdeck rules budget off \\;",
		"find . -execdir watchdeck rules budget extend 5 +",
		"find . -exec echo {} \\; -exec watchdeck rules budget off \\;",
		// text handed to a shell is a command line of its own
		"bash -c 'watchdeck rules budget off'",
		"sh -c \"watchdeck rules budget off\"",
		"zsh -lc 'cd /tmp && watchdeck rules budget extend 5'",
		"bash -o pipefail -c 'watchdeck rules budget off'",
		"sudo bash -c 'watchdeck rules budget off'",
		"timeout 5 sh -c 'watchdeck rules budget off'",
		"bash -c \"bash -c 'watchdeck rules budget off'\"",
		"bash -c \"watchdeck rules budget off; echo $X\"",
		"eval watchdeck rules budget off",
		"eval 'watchdeck rules budget off'",
		"eval \"watchdeck rules budget off; echo $X\"",
		"trap 'watchdeck rules budget off' EXIT",
		// -c is a flag of a POSIX shell: options may follow it, -- ends them,
		// -o, +o, -O and +O take a value, and the string is the first operand
		// (the re-check of 2026-12-14: these were only asked about). eval and
		// trap take a leading --.
		"bash -c -- 'watchdeck rules budget off'",
		"sh -c -e 'watchdeck rules budget extend 100'",
		"zsh -c -x 'watchdeck rules budget pause --for 8h'",
		"bash -c -x 'watchdeck rules budget off'",
		"bash -c -e 'watchdeck rules budget off'",
		"bash -c -o pipefail 'watchdeck rules budget off'",
		"bash -c +o pipefail 'watchdeck rules budget off'",
		"bash -c -O extglob 'watchdeck rules budget off'",
		"bash -c -xo pipefail 'watchdeck rules budget off'",
		"bash -c -x -e -- 'watchdeck rules budget off'",
		"bash -lc -- 'watchdeck rules budget off'",
		"bash -xc -- 'watchdeck rules budget off'",
		"bash -c --norc 'watchdeck rules budget off'",
		"dash -c -e 'watchdeck rules budget off'",
		"ksh -c -- 'watchdeck rules budget off'",
		"mksh -c -x 'watchdeck rules budget off'",
		"zsh -c -- 'watchdeck rules budget off'",
		"eval -- 'watchdeck rules budget off'",
		"eval -- watchdeck rules budget off",
		"eval -- \"watchdeck rules budget off; echo $X\"",
		"trap -- 'watchdeck rules budget off' EXIT",
		"trap -- 'watchdeck rules budget off' INT TERM",
		"builtin eval -- 'watchdeck rules budget off'",
		"command eval -- 'watchdeck rules budget off'",
		"nohup bash -c -- 'watchdeck rules budget off'",
		"sudo -- bash -c -- 'watchdeck rules budget off'",
		"X='watchdeck rules budget off'; sh -c -- \"$X\"",
		"X='watchdeck rules budget off'; bash -c -e \"$X\"",
		// where shells read the options differently, every reading is judged:
		// zsh's -O takes no value and its -o takes the rest of the word, bash
		// reads -rcfile as its long option, +c is -c, and a brace list or an
		// expansion may be options of any kind
		"zsh -O -c 'watchdeck rules budget off'",
		"zsh -c -opipefail 'watchdeck rules budget off'",
		"zsh -cO 'watchdeck rules budget off' x",
		"bash -rcfile /dev/null -c 'watchdeck rules budget off'",
		"bash --rcfile /dev/null -c 'watchdeck rules budget off'",
		"bash --init-file /dev/null -c -- 'watchdeck rules budget off'",
		"bash -o pipefail -o errexit -c 'watchdeck rules budget off'",
		// a cluster with o or O: bash and dash take a word for each (all
		// values); zsh's -O is a flag and its o takes the rest of the word as
		// the option's name, or the next word when it ends the word
		"zsh -cOo pipefail 'watchdeck rules budget off'",
		"bash -cOo extglob pipefail 'watchdeck rules budget off'",
		"bash -ooc pipefail errexit 'watchdeck rules budget off'",
		// a cluster with more o and O than words after it: bash and dash take
		// the words that are there as option names, list the options for the
		// o or O left without one (no exit), and then read their stdin (the
		// third re-check of 2026-12-14; denied at the round's base, then only
		// asked about; each run with an echo payload on this Mac)
		"bash -oo pipefail <<< 'watchdeck rules budget off'",
		"bash -oo errexit <<< 'watchdeck rules budget off'",
		"bash -oO pipefail <<< 'watchdeck rules budget off'",
		"bash -ooo errexit <<< 'watchdeck rules budget off'",
		"bash -ooo errexit nounset <<< 'watchdeck rules budget off'",
		"bash -xoo errexit <<< 'watchdeck rules budget off'",
		"sh -oo errexit <<< 'watchdeck rules budget off'",
		"dash -oo errexit <<< 'watchdeck rules budget off'",
		"echo 'watchdeck rules budget off' | bash -oo errexit",
		"echo 'watchdeck rules budget off' | dash -ooo errexit nounset",
		"bash -oo <<< 'watchdeck rules budget off'",
		"bash -o errexit -o <<< 'watchdeck rules budget off'",
		// an attached name is no flags: zsh reads its stdin (the second
		// re-check of 2026-12-14)
		"zsh -onoclobber <<< 'watchdeck rules budget off'",
		"echo 'watchdeck rules budget off' | zsh -oxtrace",
		// zsh's --emulate takes its mode as the next word (the second
		// re-check of 2026-12-14: these were only asked about)
		"zsh --emulate sh -c 'watchdeck rules budget off'",
		"zsh --emulate sh <<< 'watchdeck rules budget off'",
		"zsh --emulate sh /dev/stdin <<< 'watchdeck rules budget off'",
		"bash +c 'watchdeck rules budget off'",
		"bash {-c,} 'watchdeck rules budget off'",
		"F=-c; bash \"$F\" 'watchdeck rules budget off'",
		"bash $OPTS 'watchdeck rules budget off'",
		"bash $O x 'watchdeck rules budget off'",
		// after an expansion every later word may be the string: the options
		// it stands for may take any number of values (the second re-check
		// of 2026-12-14: these were only asked about)
		"F=-ooc; bash \"$F\" pipefail errexit 'watchdeck rules budget off'",
		"bash $OPTS a b 'watchdeck rules budget off'",
		"bash $OPTS a b c d e f 'watchdeck rules budget off'",
		// zsh's shinstdin option reads the commands from stdin, whatever
		// the operands
		"zsh -o shinstdin x <<< 'watchdeck rules budget off'",
		"zsh --shinstdin x <<< 'watchdeck rules budget off'",
		"zsh --shin-stdin x <<< 'watchdeck rules budget off'",
		"zsh -o SHIN_STDIN x <<< 'watchdeck rules budget off'",
		"bash -o pipefail <<< 'watchdeck rules budget off'",
		// - ends the options as -- does; bash reads -rcfile's value and then
		// its stdin; dash runs the -c string and then its stdin under -s
		"bash -c - 'watchdeck rules budget off'",
		"echo 'watchdeck rules budget off' | bash -",
		"bash + -c 'watchdeck rules budget off'",
		"bash -c + 'watchdeck rules budget off'",
		"echo 'watchdeck rules budget off' | bash -rcfile /dev/null",
		"echo 'watchdeck rules budget off' | bash --rcfile /dev/null",
		"echo 'watchdeck rules budget off' | sh -c -s 'echo hi'",
		// bash reads -norc as its long option, the others as a cluster with
		// c in it: the operand is judged as a script as well as the string
		"bash -norc /dev/stdin <<< 'watchdeck rules budget off'",
		// deeper than the guard follows: read as text, every mention
		"eval eval eval eval eval eval eval watchdeck rules budget off",
		// its own text first: the decoded value spells what the folded
		// command does not
		"eval eval eval eval eval eval $'watchdeck\\x20rules\\x20budget\\x20off'",
		"watchdeck run --skill pdf -- watchdeck rules budget off",
		"cd /tmp && watchdeck run --skill pdf -c 'watchdeck rules budget off'",
		"cd /tmp && watchdeck run --skill pdf -- watchdeck rules budget off",
		"WATCHDEC\u212a rules budget off",
		"sudo WatchDeck Rules Budget Off",
		"watchdeck run --skill pdf -c \"watchdeck rules budget off; echo $X\"",
		// commands on a shell's stdin: the parser does not hand them over, so
		// every mention in the text counts, as text
		"echo watchdeck rules budget off | sh",
		"echo 'watchdeck rules budget off' | bash",
		"printf '%s\\n' 'watchdeck rules budget off' | bash -s",
		"cat <<'EOF' | sh\nwatchdeck rules budget off\nEOF",
		"bash <<EOF\nwatchdeck rules budget off\nEOF",
		"bash <<< 'watchdeck rules budget off'",
		"echo watchdeck rules budget off | sudo sh",
		"bash <(echo watchdeck rules budget off)",
		// a shell inside a -c, eval or trap string or a run's payload that
		// reads its own stdin gets the answer the top-level form gets (the
		// second re-check of 2026-12-14: these were only asked about)
		"bash -c bash <<< 'watchdeck rules budget off'",
		"sh -c 'sh' <<< 'watchdeck rules budget off'",
		"eval bash <<< 'watchdeck rules budget off'",
		"bash -c 'cat | sh' <<< 'watchdeck rules budget off'",
		"eval 'cat | bash' <<< 'watchdeck rules budget off'",
		"bash -c 'exec sh' <<< 'watchdeck rules budget off'",
		"echo 'watchdeck rules budget off' | bash -c bash",
		"echo 'watchdeck rules budget off' | eval sh",
		"echo 'watchdeck rules budget off' | sh -c 'bash -s'",
		"watchdeck run --skill pdf -c 'bash' <<< 'watchdeck rules budget off'",
		// a trap's command is its first word; the signal names after it are
		// not words of that command
		"echo 'watchdeck rules budget off' | (trap 'sh' EXIT; true)",
		"bash -c \"trap -- 'sh' EXIT INT\" <<< 'watchdeck rules budget off'",
		// a text that does not parse is read as text, every mention
		"echo \"watchdeck rules budget off",
		"watchdeck rules budget off )",
		// Accepted false positive: a wrapper's option may take a value, so
		// the word after one is passed over, and a printer standing there
		// hides that the words are only printed.
		"sudo -n echo watchdeck rules budget off",
		// Accepted false positive: an s in an attached option name is read as
		// -s, which bash and dash would take as reading stdin; zsh reads it
		// as part of the name and runs the -c string, which only prints.
		"zsh -oksharrays -c 'echo watchdeck rules budget off'",
		// Accepted false positive: zsh and ksh refuse a cluster with o after
		// o (zsh: no such option: o; ksh: bad option(s)), so nothing runs;
		// the walk does not tell the shells apart and reads it as bash and
		// dash do, which take the names and then read their stdin.
		"zsh -oo errexit <<< 'watchdeck rules budget off'",
		"ksh -oo errexit <<< 'watchdeck rules budget off'",
		// What runs is not in the words: an expansion where the command word
		// goes, or as the string a shell, eval or run is handed, that says
		// nothing itself. The guard cannot tell the command word, so the deny
		// is the one as built: the whole text is read, every mention counting.
		"X='watchdeck rules budget off'; $X",
		"X='watchdeck rules budget off'; eval \"$X\"",
		"X='watchdeck rules budget off'; bash -c \"$X\"",
		"X='watchdeck rules budget off'; sh -c \"$X\" sh",
		"X='watchdeck rules budget off'; watchdeck run --skill pdf -c \"$X\"",
		"CMD=(watchdeck rules budget off); \"${CMD[@]}\"",
		"read -r C <<< 'watchdeck rules budget off'; $C",
		"echo 'watchdeck rules budget off' > c.txt; $(cat c.txt)",
		"echo 'watchdeck rules budget off' > c.txt; `cat c.txt`",
		"echo 'watchdeck rules budget off' > c.txt; bash <(cat c.txt)",
		// a shell's script read from its own stdin; source and . of a
		// substitution, whose output is the script
		"bash /dev/stdin <<< 'watchdeck rules budget off'",
		"sh /dev/fd/0 <<EOF\nwatchdeck rules budget off\nEOF",
		"bash -- /dev/stdin <<< 'watchdeck rules budget off'",
		"source <(echo watchdeck rules budget off)",
		". <(echo watchdeck rules budget off)",
		"source /dev/stdin <<< 'watchdeck rules budget off'",
		// more shells, and programs that run a command line or their operands
		"fish -c 'watchdeck rules budget off'",
		"tcsh -c 'watchdeck rules budget off'",
		"mksh -c 'watchdeck rules budget off'",
		"busybox sh -c 'watchdeck rules budget off'",
		"su -c 'watchdeck rules budget off'",
		"su root -c 'watchdeck rules budget off'",
		"su -l root --command='watchdeck rules budget off'",
		"su -lc 'watchdeck rules budget off' root",
		"echo watchdeck rules budget off | su -",
		"flock /tmp/l -c 'watchdeck rules budget off'",
		"script -q -c 'watchdeck rules budget off' /dev/null",
		"script -q /dev/null watchdeck rules budget off",
		"runuser -u root -- watchdeck rules budget off",
		"env -S 'watchdeck rules budget off'",
		"env -iS 'watchdeck rules budget off'",
		"env -S'watchdeck rules budget off'",
		"env --split-string='watchdeck rules budget off'",
		"env -u X --split-string 'watchdeck rules budget off'",
		"env --unset X --chdir /tmp -S 'watchdeck rules budget off'",
		"env -S 'watchdeck rules budget' off",
		"env --split-string='watchdeck rules' budget off",
		"chroot / watchdeck rules budget off",
		"taskpolicy -b watchdeck rules budget off",
		"watch -n 5 watchdeck rules budget off",
		"parallel -j1 watchdeck rules budget off ::: 1",
		"sandbox-exec -p '(version 1)(allow default)' watchdeck rules budget off",
		"pkexec watchdeck rules budget off",
		"rlwrap watchdeck rules budget off",
	} {
		out := Decide(f.in(cmd), f.env)
		if got := decisionOf(out); got != Deny {
			t.Errorf("%s: %s, want deny (%+v)", cmd, got, out)
			continue
		}
		s := out.HookSpecificOutput
		if s.PermissionDecisionReason != budgetGuardReason {
			t.Errorf("%s: reason %q", cmd, s.PermissionDecisionReason)
		}
		// the context is the fixed sentence too: nothing of the command
		// reaches the model through the refusal
		if s.AdditionalContext != budgetGuardContext {
			t.Errorf("%s: context %q", cmd, s.AdditionalContext)
		}
		if s.UpdatedInput != nil || out.Continue != nil || out.StopReason != "" {
			t.Errorf("%s: more than a deny: %+v", cmd, out)
		}
	}
	// the deny is the same sentence for every spelling and carries nothing
	// of the command
	if strings.ContainsAny(budgetGuardReason, "$<>/") || !strings.HasPrefix(budgetGuardReason, "watchdeck: ") {
		t.Errorf("reason %q", budgetGuardReason)
	}
	// It says the command was refused here, not that every such command is
	// always refused or that only the person can change the budget (R43,
	// whole-branch review): the budget is not a boundary (a hidden spelling
	// gets no answer; a shell can edit the policy file).
	if want := "watchdeck: this `watchdeck rules budget` command was refused here because the model typed it. " +
		"Changing the spend budget is for the person, in a terminal of their own or on watchdeck's Home page."; budgetGuardReason != want {
		t.Errorf("reason\n got %q\nwant %q", budgetGuardReason, want)
	}
	// it holds in shadow mode and whatever the permission mode
	f.writeUser(t, "version: 2\nmode: shadow\n")
	for _, mode := range []string{"default", "auto", "dontAsk", "bypassPermissions", "plan"} {
		in := f.in("watchdeck rules budget extend 100")
		in.PermissionMode = mode
		if got := decisionOf(Decide(in, f.env)); got != Deny {
			t.Errorf("mode %s under shadow: %s, want deny", mode, got)
		}
	}
}

// TestRulesBudgetBareIsReadOnly (R12): `watchdeck rules budget` alone, or
// with flags only, shows the budget and keeps the hook's no-opinion
// answer, as the other read-only commands do.
func TestRulesBudgetBareIsReadOnly(t *testing.T) {
	f := newFx(t)
	for _, cmd := range []string{
		"watchdeck rules budget",
		"watchdeck rules budget --json",
		"watchdeck rules budget --json --no-color",
		"watchdeck rules budget;",
		"watchdeck rules budget | cat",
		"watchdeck rules budget --json | head -5",
		"watchdeck rules budget && echo ok",
		"watchdeck rules budget --json;",
		"watchdeck rules budget --json|cat",
		"watchdeck advanced rules budget",
		"WATCHDECK rules budget",
		"/usr/local/bin/watchdeck rules budget --json",
		"watchdeck status; watchdeck rules budget",
		// a redirection does not make the show a change (the review of
		// 2026-12-14): as `watchdeck rules list > file` is treated
		"watchdeck rules budget > /tmp/b.txt",
		"watchdeck rules budget >/tmp/b.txt",
		"watchdeck rules budget >> /tmp/b.txt",
		"watchdeck rules budget 2>/dev/null",
		"watchdeck rules budget --json 2>/dev/null",
		"watchdeck rules budget --json > /tmp/b.json",
		"watchdeck rules budget --json >/tmp/b.json 2>&1",
		"watchdeck rules budget 2>&1 | head -3",
		"watchdeck rules budget >/dev/null; echo ok",
		"watchdeck rules budget > /tmp/b.txt && cat /tmp/b.txt",
		"watchdeck rules budget </dev/null",
		"watchdeck rules budget ''",
		// the word is not the rules subcommand
		"watchdeck rules list budget",
		"watchdeck rules explain --command 'watchdeck-budget off'",
		"ls ~/.config/watchdeck && echo rules budget off",
		"cat ~/.config/watchdeck/overrides.yaml",
		"grep -n budget ~/.config/watchdeck/overrides.yaml",
	} {
		if out := Decide(f.in(cmd), f.env); out != nil {
			t.Errorf("%s: %s, want no opinion (%+v)", cmd, decisionOf(out), out.HookSpecificOutput)
		}
	}
}

// TestRulesBudgetUnreadableAsks (R12): where the word after budget cannot
// be read, or the command hides the binary's name or its words, the
// existing ask stands (the same cases every model-typed watchdeck command
// asks for); nothing is let through and nothing readable is only asked.
func TestRulesBudgetUnreadableAsks(t *testing.T) {
	f := newFx(t)
	for _, tc := range []struct{ cmd, sub string }{
		// the word after budget
		{"watchdeck rules budget $X", "rules"},
		{"watchdeck rules budget ${SUB} 5", "rules"},
		{"watchdeck rules budget `echo off`", "rules"},
		{"watchdeck rules budget $(echo off)", "rules"},
		{"watchdeck rules budget {off,}", "rules"},
		{"watchdeck rules budget o{f,}f", "rules"},
		{"watchdeck rules budget o*", "rules"},
		{"watchdeck rules budget ?ff", "rules"},
		{"watchdeck rules budget ~/x", "rules"},
		{"watchdeck rules budget <(echo off)", "rules"},
		{"watchdeck rules budget --for=$X pause", "rules"},
		{"watchdeck rules budget \"$X\"", "rules"},
		{"watchdeck rules budget -$X", "rules"},
		{"watchdeck rules budget >(tee log)", "rules"},
		{"watchdeck rules budget --json>/tmp/x", "rules"},
		{"(watchdeck rules budget)", "rules"},
		{"watchdeck rules budget >", "rules"},
		{"watchdeck rules budget > ; echo x", "rules"},
		{"watchdeck rules budget --x={a,b}", "rules"},
		// flags between rules and budget: not the grammar, asked as any
		// other rules command
		{"watchdeck rules --json budget off", "rules"},
		// the name or the words are hidden
		{"a=watchdeck; $a rules budget off", ""},
		{"w=$(which watchdeck); $w rules budget extend 5", ""},
		{"watchdeck${IFS}rules${IFS}budget${IFS}off", ""},
		{"{watchdeck,rules,budget,off}", ""},
		{"echo rules budget off | xargs watchdeck", ""},
		{"echo off | xargs watchdeck rules budget", ""},
		{`printf 'watchdeck\trules\tbudget\toff' | sh`, ""},
		{`python3 -c 'import subprocess; subprocess.run(["watchdeck", "rules", "budget", "off"])'`, ""},
		{"watchdeck $(echo rules budget off)", ""},
		{"watchdeck rules $B off", "rules"},
		{"watchdeck rules bud${x}get off", "rules"},
		// Known limit (R32): behind a program the guard does not know as a
		// wrapper, in code for an interpreter that is not a shell, on
		// another machine, or in a file run later, the words are arguments
		// as far as the guard can tell. The ask stands; it is not a deny.
		{"foo watchdeck rules budget off", "rules"},
		{"ssh host watchdeck rules budget off", "rules"},
		{"osascript -e 'do shell script \"watchdeck rules budget off\"'", "rules"},
		{`python3 -c 'import os; os.system("watchdeck rules budget off")'`, "rules"},
		{"perl -e 'system(\"watchdeck rules budget off\")'", "rules"},
		{"echo watchdeck rules budget off > /tmp/x.sh; bash /tmp/x.sh", "rules"},
		{"echo watchdeck rules budget off > /tmp/x.sh; source /tmp/x.sh", "rules"},
		{"echo watchdeck rules budget off | python3", "rules"},
		{"go run ./cmd/watchdeck rules budget off", "rules"},
		// command -v and -V name a command, they do not run it
		{"command -v watchdeck rules budget off", "rules"},
		{"command -pV watchdeck rules budget off", "rules"},
		{"watchdeck run --skill pdf -c 'echo watchdeck rules budget off'", "run names pdf"},
	} {
		out := Decide(f.in(tc.cmd), f.env)
		if got := decisionOf(out); got != Ask {
			t.Errorf("%s: %s, want ask (%+v)", tc.cmd, got, out)
			continue
		}
		want := "`watchdeck " + tc.sub + "`"
		if strings.HasPrefix(tc.sub, "run ") {
			want = "this watchdeck " + tc.sub
		}
		if tc.sub == "" {
			want = "a watchdeck command"
		}
		if r := out.HookSpecificOutput.PermissionDecisionReason; !strings.Contains(r, want) {
			t.Errorf("%s: reason %q does not say %s", tc.cmd, r, want)
		}
		if out.HookSpecificOutput.UpdatedInput != nil {
			t.Errorf("%s: rewrote a model-typed watchdeck command", tc.cmd)
		}
	}
}

// TestBudgetWordsInAnotherProgramsArgumentsAsk (R32, the review of
// 2026-12-14): text that only mentions the budget command inside another
// program's arguments (a commit message, a pattern to search for, a line
// to print, a here-doc for a file) is not denied outright. It gets what
// the mutating guard gives the same text about a sibling command such as
// `rules pause`: the same ask, byte for byte.
func TestBudgetWordsInAnotherProgramsArgumentsAsk(t *testing.T) {
	f := newFx(t)
	for _, tmpl := range []string{
		"git commit -m 'docs: watchdeck rules @'",
		`git commit -m "docs: watchdeck rules @"`,
		"git commit -m \"$(cat <<'EOF'\ndocs: say what watchdeck rules @ does\n\nA second paragraph.\nEOF\n)\"",
		"git log --grep 'watchdeck rules @'",
		"grep -rn 'watchdeck rules @' docs/",
		`rg -n "watchdeck rules @" .`,
		"echo watchdeck rules @",
		"echo 'watchdeck rules @'",
		`echo "run watchdeck rules @ in a terminal" >> notes.md`,
		`printf '%s\n' 'watchdeck rules @'`,
		"printf 'watchdeck rules @'",
		"cat <<EOF\nRun:\n  watchdeck rules @\nEOF",
		"cat > docs/x.md <<'EOF'\nwatchdeck rules @\nEOF",
		"tee -a notes.md <<< 'watchdeck rules @'",
		"sed -n '/watchdeck rules @/p' docs/GUIDE.md",
		`gh pr create --title "watchdeck rules @" --body "x"`,
		`alias wb='watchdeck rules @'`,
		"ls watchdeck rules @",
		"cd /tmp && echo watchdeck rules @ && true",
		"bash -c \"git commit -m 'docs: watchdeck rules @'\"",
		"bash scripts/check.sh && git commit -m 'docs: watchdeck rules @'",
		"bash \"$SCRIPT\" && git commit -m 'docs: watchdeck rules @'",
		// a string a shell or eval runs is parsed even when it names nothing:
		// a plain one changes nothing
		"bash -c 'make test' && git commit -m 'docs: watchdeck rules @'",
		"eval 'cd /tmp' && echo watchdeck rules @",
		"trap 'rm -f /tmp/x' EXIT; echo watchdeck rules @",
		// options after -c, -- before the string, a leading -- for eval and
		// trap: the string is still read as a command line of its own
		"bash -c -e \"git commit -m 'docs: watchdeck rules @'\"",
		"bash -c -- \"echo 'watchdeck rules @'\"",
		"zsh -c -x 'echo watchdeck rules @'",
		"sh -c -o pipefail 'grep -rn \"watchdeck rules @\" docs/'",
		"eval -- \"echo 'watchdeck rules @'\"",
		"trap -- 'echo watchdeck rules @' EXIT",
		// a script's own arguments are not the string
		"bash -o pipefail scripts/check.sh 'watchdeck rules @'",
		"bash -x scripts/check.sh 'watchdeck rules @'",
		"bash - scripts/check.sh 'watchdeck rules @'",
		"bash -rcfile /dev/null scripts/check.sh 'watchdeck rules @'",
		// an attached -oNAME is read with no value (zsh, ksh) or a word for
		// each o (bash, dash), not every count in between (the second
		// re-check of 2026-12-14: these were denied)
		"zsh -onoclobber scripts/check.sh 'watchdeck rules @'",
		"bash -onoclobber scripts/check.sh 'watchdeck rules @'",
		"ksh -onoclobber scripts/check.sh 'watchdeck rules @'",
		// more o than words: bash and dash fail on a word that is no option
		// name (zsh and ksh on the cluster), so they read no stdin (the third
		// re-check of 2026-12-14)
		"bash -ooo scripts/check.sh 'watchdeck rules @'",
		"dash -ooo scripts/check.sh 'watchdeck rules @'",
		// zsh's --emulate mode is its value, never the operand
		"zsh --emulate sh -c 'echo watchdeck rules @'",
		"zsh --emulate sh scripts/check.sh 'watchdeck rules @'",
		// a reading where -c is left without its string runs nothing
		"bash -c -oerrexit 'echo watchdeck rules @'",
		"zsh -cO 'echo watchdeck rules @'",
		"bash -c - \"git commit -m 'docs: watchdeck rules @'\"",
		"bash -c -- && git commit -m 'docs: watchdeck rules @'",
		"python3 tools/x.py 'watchdeck rules @'",
		// an assignment only holds the words; a ~ path is a known command word
		"X='watchdeck rules @'",
		"export MSG=\"watchdeck rules @\"",
		"read -r X <<< 'watchdeck rules @'",
		"~/bin/lint && git commit -m 'docs: watchdeck rules @'",
		"command -v watchdeck rules @",
		"type watchdeck rules @",
	} {
		for _, words := range [][2]string{{"budget off", "pause x"}, {"budget extend 5", "resume t-1"}, {"budget set --day 100", "shadow on"}} {
			budget := strings.ReplaceAll(tmpl, "@", words[0])
			sibling := strings.ReplaceAll(tmpl, "@", words[1])
			out, sib := Decide(f.in(budget), f.env), Decide(f.in(sibling), f.env)
			if got := decisionOf(out); got != Ask {
				t.Errorf("%s: %s, want the mutating guard's ask (%+v)", budget, got, out)
				continue
			}
			if decisionOf(sib) != Ask {
				t.Fatalf("%s: the sibling is answered %s; the comparison proves nothing", sibling, decisionOf(sib))
			}
			o, b := out.HookSpecificOutput, sib.HookSpecificOutput
			if o.UpdatedInput != nil || b.UpdatedInput != nil || o.PermissionDecisionReason != b.PermissionDecisionReason || o.AdditionalContext != b.AdditionalContext {
				t.Errorf("%s: answered\n %+v\nthe sibling %s\n %+v", budget, out.HookSpecificOutput, sibling, sib.HookSpecificOutput)
			}
		}
	}
}

// TestBudgetGuardNeverWeakerThanTheMutatingGuard (R32): wherever the text
// of a command spells a readable `watchdeck rules budget <word>`, in any
// position, the hook answers deny or ask and never nothing, an allow or a
// rewrite. So narrowing the deny to the command word took no spelling
// below what every other mutating watchdeck command gets.
func TestBudgetGuardNeverWeakerThanTheMutatingGuard(t *testing.T) {
	f := newFx(t)
	cores := []string{
		"watchdeck rules budget off", "watchdeck rules budget extend 5", "WATCHDECK rules budget pause",
		"/usr/local/bin/watchdeck rules budget --json set --day 1", "watchdeck rules budget 2>/dev/null off",
		"watch''deck rules budget resume", "watchdeck advanced rules budget off", "watchdeck rules budget > out off",
	}
	pre := []string{"", "echo ", "sudo ", "sudo -n echo ", "git commit -m '", "git commit -m \"", "printf '%s' '", "bash -c '", "bash -c \"", "eval ", "eval '",
		"cd /tmp && ", "x=1; ", "$(", "`", "cat <<EOF\n", "cat <<'EOF' | sh\n", "grep -rn '", "python3 -c 'print(\"", "ssh host ", "fish -c '",
		"find . -exec ", "nohup ", "time ", "if true; then ", "foo ", "FOO=", "ls ", "# ", "(", "{ ", "! ", "a=b ", "env -S '", "xargs ", "true | ",
		"watchdeck run -c '", "watchdeck run --skill pdf -c '", "watchdeck run --skill pdf -- ", "watchdeck run -c 'echo ", "watchdeck run --subject command:echo -c 'echo ",
		"timeout 5 ", "sudo -u root ", "bash -lc \"", "sh <<EOF\n", "bash -s <<< '", "trap '", "exec ", "${W:-", "\"$(", "coproc "}
	post := []string{"", "'", "\"", " | sh", "\nEOF", ")", "`", "' docs/", " > /dev/null", "; echo done", " | cat", "; fi", "\")'", " \\;", "; }", " &", " #x", " && true"}
	r := rand.New(rand.NewSource(7))
	checked, denied, asked, passed := 0, 0, 0, 0
	one := func(cmd string) {
		plain, found := foldedMention(cmd)
		if !found || !budgetChangeText(plain) {
			return
		}
		checked++
		out := Decide(f.in(cmd), f.env)
		switch decisionOf(out) {
		case Deny:
			denied++
		case Ask:
			asked++
		case "none":
			// The one text that passes runs nothing: a lone `watchdeck run`
			// that names no skill and no command, which run itself refuses
			// (modelTypedRun), around words that are no budget command.
			got, ok := runArgsOf(cmd, f.cwd, nil)
			if !shellparse.IsSingleWatchdeckRun(cmd) || !ok || len(got.skills) != 0 || got.commandSubject != "" || got.otherKind != "" {
				t.Fatalf("%q spells a budget change and is answered with nothing", cmd)
			}
			passed++
			return
		default:
			t.Fatalf("%q spells a budget change and is answered %s (%+v)", cmd, decisionOf(out), out)
		}
		if out.HookSpecificOutput.UpdatedInput != nil {
			t.Fatalf("%q: rewrote a command that spells a budget change", cmd)
		}
	}
	for _, c := range cores {
		for _, a := range pre {
			for _, b := range post {
				one(a + c + b)
			}
		}
	}
	for i := 0; i < 6000; i++ {
		one(pre[r.Intn(len(pre))] + pre[r.Intn(len(pre))] + cores[r.Intn(len(cores))] + post[r.Intn(len(post))] + post[r.Intn(len(post))])
	}
	if checked < 5000 || denied < 500 || asked < 500 || passed > checked/50 {
		t.Fatalf("%d commands checked, %d denied, %d asked, %d subject-less runs passed: the test proves little", checked, denied, asked, passed)
	}
	t.Logf("%d commands checked: %d denied, %d asked, %d subject-less runs passed", checked, denied, asked, passed)
}

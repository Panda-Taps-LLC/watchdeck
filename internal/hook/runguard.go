package hook

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
	"github.com/Panda-Taps-LLC/watchdeck/internal/shellparse"
)

// Model-typed `watchdeck run` (M6.3, M6.7 verifier findings). The hook's
// own rewrite is the legitimate producer of `watchdeck run`; Claude Code
// runs the rewritten command without calling the hook again. A model that
// types one itself must not borrow a grant the hook would not have given
// (a skill's network or auto_allow for an arbitrary payload, a command
// subject's grant, an MCP server's launch grant). So a lone run the model
// typed gets the hook's normal answer only when its subjects are exactly
// the ones the hook itself would produce for its -c payload:
//
//   - `--subject mcp:<name>` (or any kind but skill and command): ask. An
//     MCP server's launch grant is for the configured server command only,
//     and Claude Code never starts MCP servers through Bash.
//   - `--skill` / `--subject skill:` / `--subject command:`: the payload is
//     run through the sandbox stage as if the model had typed it plainly.
//     When that rewrites it to the same skill set (high confidence) or the
//     same command subject, the answer is the rewrite's decision (ask, or
//     allow when auto-allowed), without a new rewrite. Otherwise, or in the
//     `--` argv form, ask.
//
// A leading assignment or a redirection makes the command not a lone run
// (shellparse.IsSingleWatchdeckRun), so it is asked about as a compound.

// mentionsRun reports whether command may invoke `watchdeck run`: the
// text "watchdeck run", or a word ending in watchdeck (quotes trimmed)
// followed by the word run, whatever the spacing.
func mentionsRun(command string) bool { return mentionsSub(command, "run") }

// mutatingSub reports the first watchdeck subcommand in command that may
// change watchdeck's or Claude Code's settings (Plan 04 Task 16,
// 2026-10-19). A model-typed one asks, as `watchdeck allow` has since
// 2026-10-14, so a --yes does not weaken watchdeck's own rules before
// watchdeck has asked. The spelling tolerance is mentionsSub's
// (quotes, $' and $" openers and backslashes stripped, ASCII case folded
// since macOS finds the binary under any case, any word ending in
// watchdeck, any spacing, inside a compound), and every mention is
// checked, so a read-only one first does not hide a later one.
// `advanced` is skipped: `watchdeck advanced enforce install` reports
// enforce. A word after the name that starts a new command (&&, ||, |, ;)
// is not a subcommand; any other word is. sub is "" when the subcommand
// cannot be read: the name glued to a redirection, an expansion or a list
// (watchdeck>x, watchdeck${IFS}rules, {watchdeck,rules}, a script's
// ["watchdeck", "rules"]), any command that also holds xargs or
// parallel, a word that is not a plain name, or any $ or backtick
// (in the folded text) or backslash (in the original) anywhere in a
// command that names the binary. `run` is handled before
// this, except a run reached through a variable, which lands here.
func mutatingSub(command string) (string, bool) {
	plain, found := foldedMention(command)
	if !found {
		return "", false
	}
	// xargs and parallel append words from stdin to whatever follows
	// them. A word walk around them was evaded twice (separators glued to
	// xargs, gxargs), so any command that also holds either text asks,
	// whatever the word boundaries (ruled 2026-10-19; the accepted false
	// positive is a read-only command such as `watchdeck status | xargs
	// echo`).
	if strings.Contains(plain, "xargs") || strings.Contains(plain, "parallel") {
		return "", true
	}
	for k := strings.Index(plain, paths.BinaryName); k >= 0; {
		e := k + len(paths.BinaryName)
		if e < len(plain) && (strings.IndexByte("<>{},[]$", plain[e]) >= 0 || strings.HasPrefix(plain[e:], "&>")) {
			return "", true
		}
		n := strings.Index(plain[e:], paths.BinaryName)
		if n < 0 {
			break
		}
		k = e + n
	}
	f := strings.Fields(plain)
	for i := 0; i < len(f); i++ {
		// $(which watchdeck) rules … and `which watchdeck` rules …
		if !strings.HasSuffix(strings.TrimRight(f[i], ")`"), paths.BinaryName) {
			continue
		}
		j := i + 1
		for j < len(f) && f[j] == "advanced" {
			j++
		}
		if j >= len(f) || startsCommand(f[j]) {
			continue
		}
		sub, ended := shellWord(f[j])
		if !plainSub(sub) {
			// A redirection, an expansion or a parenthesis where the
			// subcommand goes.
			return "", true
		}
		var rest []string
		if !ended {
			rest = f[j+1:]
		}
		if !readOnlySub(sub, rest) {
			return sub, true
		}
	}
	// The name held in a shell variable (a=watchdeck; $a rules reconcile,
	// read w <<< watchdeck; $w setup, IFS splits, ${a//:/ }) is never a
	// word that ends in the name, so the walk above finds nothing. Ruled
	// fail-closed (final review of Plan 04, 2026-10-19): a command that
	// names the binary and holds any expansion or backtick asks. The walk
	// runs first, so `$(which watchdeck) rules …` still reports rules. The
	// accepted false positives are read-only commands with an expansion,
	// such as `watchdeck rules list > "$HOME/x"`.
	//
	// A backslash in the original text asks too (re-review of the fix
	// wave, 2026-10-19): plain has every backslash stripped, so
	// `printf 'watchdeck\tuninstall --yes' | sh` reads as watchdecktuninstall,
	// and printf, echo -e or %b turn the escape into a separator at run
	// time. The accepted false positive is a read-only command with an
	// escape, such as `grep 'watchdeck\b' notes`.
	if strings.ContainsAny(plain, "$`") || strings.IndexByte(command, '\\') >= 0 {
		return "", true
	}
	return "", false
}

// foldedMention is the cheap pre-check shared by both guards: whether
// command may name the binary once single, double, $'…' and $"…" quotes,
// backslashes and ASCII case are set aside. plain is that text, lower-cased; it is
// only built when the name may be there.
func foldedMention(command string) (plain string, found bool) {
	// U+212A KELVIN SIGN: the case-insensitive APFS volume folds it to
	// k, so watchdec\u212a runs the binary. The re-review of 2026-10-19
	// checked that no other Unicode character folds to a letter of the
	// name; ASCII case is folded below.
	plain = command
	if strings.ContainsAny(command, "'\"\\\u212a") {
		plain = strings.NewReplacer("$'", "", `$"`, "", "'", "", `"`, "", `\`, "", "\u212a", "k").Replace(command)
	}
	if !containsFoldASCII(plain, paths.BinaryName) {
		return "", false
	}
	return strings.ToLower(plain), true
}

// containsFoldASCII reports whether s contains sub (lower-case ASCII)
// with ASCII letters of s compared case-insensitively. No allocation.
func containsFoldASCII(s, sub string) bool {
	if sub == "" {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i]|0x20 != sub[0] {
			continue
		}
		j := 1
		for ; j < len(sub); j++ {
			c := s[i+j]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != sub[j] {
				break
			}
		}
		if j == len(sub) {
			return true
		}
	}
	return false
}

// plainSub reports whether sub reads as a subcommand or flag name.
func plainSub(sub string) bool {
	if sub == "" {
		return false
	}
	for i := 0; i < len(sub); i++ {
		c := sub[i]
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// startsCommand reports whether word begins a new shell command.
func startsCommand(word string) bool {
	return word != "" && strings.IndexByte(";&|", word[0]) >= 0 && !strings.HasPrefix(word, "&>")
}

// shellWord cuts word at its first shell operator character; ended
// reports that the cut started a new command (;, &, |), so nothing
// after it belongs to this one.
func shellWord(word string) (w string, ended bool) {
	k := strings.IndexAny(word, ";&|<>()")
	if k < 0 {
		return word, false
	}
	return word[:k], strings.IndexByte(";&|", word[k]) >= 0 && !strings.HasPrefix(word[k:], "&>")
}

// readOnlySub reports whether `watchdeck <sub> <rest...>` only reads.
// A switch, not a map: internal/hook is init-free.
func readOnlySub(sub string, rest []string) bool {
	next := ""
	if len(rest) > 0 && !startsCommand(rest[0]) {
		next, _ = shellWord(rest[0])
	}
	switch sub {
	case "version", "paths", "status", "doctor", "audit", "validate",
		"sessions", "report", "activity", "help", "index", "demo",
		"--help", "-h", "--version", "-v":
		return true
	case "rules":
		// list and explain (a dry run, Plan 07) only read, whatever
		// follows; an inner command with $ or a backtick still asks
		// through the expansion rule below.
		if next == "list" || next == "explain" {
			return true
		}
		// `rules shadow` alone reads the mode. Any word after it may switch
		// it (on, off, or a flag before on: --yes on), so only the end of the
		// command or a new command keeps it read-only.
		if next == "pause" {
			// `rules pause --list` reads the temporaries (Plan 08); any
			// other word, before or after --list, may pause a rule.
			if len(rest) < 2 || startsCommand(rest[1]) {
				return false
			}
			w, ended := shellWord(rest[1])
			return w == "--list" && (ended || len(rest) < 3 || startsCommand(rest[2]))
		}
		if next == "budget" {
			// `rules budget` alone or with flags only shows the budget
			// (Plan 11), also with a redirection. Any word after it asks:
			// a readable one the shell would run was already denied
			// (typedBudgetChange), so here it is another program's argument
			// or cannot be read.
			return budgetWords(rest) == budgetShow
		}
		return next == "shadow" && (len(rest) < 2 || startsCommand(rest[1]))
	case "limits":
		// shows the plan limits; `limits record` stores what it is given
		return next == "" || strings.HasPrefix(next, "-")
	case "mcp":
		return next == "status"
	case "policy":
		return next == "check"
	case "inbox":
		// Read-only unless resolve follows anywhere later in the
		// command: a spurious ask is harmless, a missed resolve is not.
		// The CLI resolves only when resolve is the first argument, and
		// any spelling of it ($'resolve', res$()olve, {resolve,}) is a
		// word that does not start with "-": read-only only with no
		// argument or a flag first.
		for _, w := range rest {
			if w, _ := shellWord(w); w == "resolve" {
				return false
			}
		}
		return next == "" || strings.HasPrefix(next, "-")
	}
	return false
}

// Model-typed `watchdeck rules budget …` (Plan 11, R12 and R32). Only the
// person sets, raises, pauses or removes the spend budget, so a budget
// command the model types is denied, not asked about: an ask may be settled
// without a person in bypassPermissions and dontAsk, a deny holds in every
// mode.
//
// The deny is for a command the shell would run, not for text that spells
// one. The command is parsed (shellparse.Commands: every simple command at
// any depth, redirections set aside) and denied when one of its commands
// has the binary as its command word (a word that ends in the binary's
// name: any path, case or quoting) followed by the word rules, the word
// budget and then, after any flags, a plain word (set, off, extend, pause,
// resume, or anything else: an amount, a word the CLI does not know). The
// command word is looked for behind the wrappers that run their operands
// (budgetWrapper, find -exec) and inside text that is a command line of
// its own: the string of `sh -c`, of eval and trap, the payload of
// `watchdeck run`. `rules budget` alone or with flags only shows the
// budget and is read-only, with or without a redirection.
//
// Where the guard cannot tell the command word, the deny is the one as
// built: text is read, every mention in it counting (a word ending in the
// name, rules, budget, a plain word, wherever they stand). That is so for
// a command that does not parse; for the whole command when a shell in it
// takes its commands from stdin (a pipe, a here-doc, a here-string, its
// script named /dev/stdin), also a shell inside the string of sh -c, eval
// or trap or a run's payload (bash -c bash <<< …); and wherever what runs
// is a value the words do not hold (budgetUnknown): an expansion or a
// substitution where the command word goes, the string a shell, eval,
// trap, su, flock, env -S or a run is handed, a process substitution a
// shell or source reads its script from. Such a value's own text is read
// first (a substitution's text is the command that prints the line); when
// it says nothing, the whole command is read, so `X='watchdeck rules
// budget off'; $X` is denied.
//
// Everywhere else the words are another program's arguments (a commit
// message, a pattern, a line to print, a here-doc for a file, an
// assignment's value, code for an interpreter that is not a shell, a
// command for another machine) or cannot be read (an expansion where an
// argument goes, the name itself held in a variable, a program the guard
// does not know as a wrapper, a script file), and the mutating guard's ask
// stands (mutatingSub): the same answer a sibling such as `rules pause`
// gets there. So a command that spells a budget change is denied or asked
// about, never passed (TestBudgetGuardNeverWeakerThanTheMutatingGuard); the
// one exception runs nothing: a lone `watchdeck run` that names no subject,
// which run itself refuses (modelTypedRun).

// budgetGuardReason is the deny reason for a model-typed budget command: a
// fixed sentence that carries nothing of the command. It speaks of this
// command only: the budget is not a boundary (a spelling the guard cannot
// read gets an ask or nothing, and a shell can edit the policy file).
const budgetGuardReason = "watchdeck: this `watchdeck rules budget` command was refused here because the model typed it. " +
	"Changing the spend budget is for the person, in a terminal of their own or on watchdeck's Home page."

const budgetGuardContext = "watchdeck refused this command: the spend budget is the person's to set, raise, pause or remove. " +
	"Do not try another spelling and do not edit watchdeck's files; tell the person, who can run the command themselves."

// What follows `watchdeck rules` (budgetWords, budgetArgs).
const (
	budgetNot        = iota // the word after rules is not budget
	budgetShow              // budget alone or with flags only: read-only
	budgetChange            // budget and a readable word: a change
	budgetUnreadable        // budget and something that cannot be read: asked
)

// budgetNest bounds how deep the guard follows text handed to a shell;
// deeper text is read as text.
const budgetNest = 4

// typedBudgetChange reports whether command runs a readable
// `watchdeck rules budget <word>`. Where one of its commands, at any depth,
// is a shell reading its stdin (callText), the whole command is read as
// text.
func typedBudgetChange(command string) bool {
	plain, found := foldedMention(command)
	if !found {
		return false
	}
	switch budgetLine(command, 0) {
	case callChange:
		return true
	case callText:
		return budgetChangeText(plain)
	}
	return false
}

// budgetLine parses a command line and judges each of its simple commands
// (budgetCall): the strongest answer of them (worse). A line that does not
// parse, or one deeper than budgetNest, is read as text (callText).
func budgetLine(command string, depth int) int {
	if depth > budgetNest {
		return callText
	}
	cmds, err := shellparse.Commands(command)
	if err != nil {
		return callText // not a command line the parser reads: every mention counts
	}
	v := callNo
	for _, c := range cmds {
		if v = worse(v, budgetCall(c.Words, c.Literal, depth)); v == callChange {
			break
		}
	}
	return v
}

// What one simple command means for the budget (budgetCall).
const (
	callNo     = iota // nothing: another program, a show, something unreadable
	callChange        // it runs a readable `watchdeck rules budget <word>`
	callText          // a shell reading its commands from stdin: judge the whole text
)

func callIf(change bool) int {
	if change {
		return callChange
	}
	return callNo
}

// budgetCall reads one simple command: its command word, behind any
// wrappers, is the binary and its words read rules budget <word>
// (callChange), or it hands such a command to a shell (callChange), or it
// is a shell that takes its commands from stdin (callText). lit says which
// words are values (shellparse.Command). Each turn of the loop steps over
// one wrapper, so it ends with the words.
func budgetCall(words []string, lit []bool, depth int) int {
	for len(words) > 0 {
		w := foldWord(words[0])
		base := w[strings.LastIndexByte(w, '/')+1:]
		switch {
		case binaryWord(w):
			return budgetBinary(words, lit, depth)
		case !lit[0]:
			// An expansion where the command word goes: what runs is its
			// value.
			return budgetUnknown(words[0])
		case base == "eval" || base == "trap":
			// both take a leading -- (eval -- CMD, trap -- CMD SIG)
			k := 1
			if len(words) > 1 && lit[1] && words[1] == "--" {
				k = 2
			}
			if base == "trap" {
				// the command is the first word, the signal names follow it
				if k >= len(words) {
					return callNo
				}
				return budgetNested(words[k], lit[k], depth)
			}
			return budgetNested(strings.Join(words[k:], " "), allLiteral(lit[k:]), depth)
		case shellName(base):
			return budgetShell(words, lit, depth)
		case base == "source" || base == ".":
			for k := 1; k < len(words); k++ {
				if words[k] != "--" {
					return budgetScript(words[k], lit[k])
				}
			}
			return callNo
		case base == "command" && commandQuery(words):
			return callNo // command -v and -V name a command, they do not run it
		case base == "env" || base == "su" || base == "flock" || base == "script" || base == "runuser":
			// a command line handed over as one string: env -S, the -c of
			// the others
			if v, vlit, ok := commandString(base, words, lit); ok {
				return budgetNested(v, vlit, depth)
			}
			if base == "su" {
				return callText // a login shell, reading its commands from stdin
			}
		case base == "find":
			// each -exec runs the words up to its ; or +
			verdict := callNo
			for k := 1; k < len(words); k++ {
				switch foldWord(words[k]) {
				case "-exec", "-execdir", "-ok", "-okdir":
					end := k + 1
					for end < len(words) && words[end] != ";" && words[end] != "+" {
						end++
					}
					switch budgetCall(words[k+1:end], lit[k+1:end], depth) {
					case callChange:
						return callChange
					case callText:
						verdict = callText
					}
					k = end
				}
			}
			return verdict
		}
		k := wrapperCommand(base, words)
		if k < 0 {
			return callNo // another program: the words are its arguments
		}
		words, lit = words[k:], lit[k:]
	}
	return callNo
}

// foldWord lower-cases a word the way foldedMention folds the text: macOS
// finds the binary under any case, and U+212A (which ToLower maps to k)
// folds to k there.
func foldWord(w string) string { return strings.ToLower(w) }

// binaryWord reports whether w (folded) may be the binary: a word that
// ends in its name, as mutatingSub reads one, also when a substitution or
// a quoted expansion ends in it ($(which watchdeck), "$HOME/bin/watchdeck").
func binaryWord(w string) bool {
	return strings.HasSuffix(strings.TrimRight(w, ")`\"'"), paths.BinaryName)
}

func allLiteral(lit []bool) bool {
	for _, l := range lit {
		if !l {
			return false
		}
	}
	return true
}

// budgetBinary reads the words after the binary: `rules budget <word>`,
// or a run, whose payload is a command line of its own.
func budgetBinary(words []string, lit []bool, depth int) int {
	j := 1
	for j < len(words) && lit[j] && foldWord(words[j]) == "advanced" {
		j++
	}
	if j >= len(words) || !lit[j] {
		return callNo
	}
	switch foldWord(words[j]) {
	case "rules":
		return callIf(budgetArgs(words[j+1:], lit[j+1:]) == budgetChange)
	case "run":
		r := parseRunArgs(words[j-1:])
		if r.hasPayload {
			if v := budgetNested(r.payload, allLiteral(lit), depth); v != callNo {
				return v
			}
		}
		for k := j + 1; r.argvForm && k < len(words); k++ {
			if words[k] == "--" {
				return budgetCall(words[k+1:], lit[k+1:], depth)
			}
		}
	}
	return callNo
}

// budgetArgs classifies the words after `watchdeck rules` of a parsed
// command: values with their quotes removed, or source text where a word
// holds an expansion.
func budgetArgs(rest []string, lit []bool) int {
	if len(rest) == 0 || !lit[0] || foldWord(rest[0]) != "budget" {
		return budgetNot
	}
	for i := 1; i < len(rest); i++ {
		w := foldWord(rest[i])
		switch {
		case !lit[i]:
			return budgetUnreadable // an expansion, a substitution, a ~
		case w == "":
			// '' is a word, and no change the CLI knows
		case w[0] == '-':
			if !budgetChars(w, true) {
				return budgetUnreadable
			}
		case budgetChars(w, false):
			return budgetChange
		default:
			return budgetUnreadable // a glob, a brace list, a path
		}
	}
	return budgetShow
}

// budgetNested judges text that a shell will run as a command line (the
// string of sh -c, eval or trap, a run's payload). A literal string is
// parsed like the command itself, also when it does not name the binary:
// a shell inside it that reads its own stdin (bash -c bash <<< …) makes
// the whole command text (callText), as it does at the top level. Its own
// text is read first, so a change it spells is one wherever it stands. One
// that holds an expansion is not what the shell will be handed
// (budgetUnknown).
func budgetNested(text string, literal bool, depth int) int {
	if !literal {
		return budgetUnknown(text)
	}
	v := budgetLine(text, depth+1)
	if v == callText {
		if plain, found := foldedMention(text); found && budgetChangeText(plain) {
			return callChange
		}
	}
	return v
}

// budgetUnknown judges a word whose value is the command line that runs
// and is not in the words: an expansion or a substitution where the
// command word goes, or in the string a shell is handed. Its own text is
// read first: what a substitution prints is the command line, so its text
// is read as one (the backticks around it are not part of a word). When it
// says nothing, the guard cannot tell the command word, and the whole
// command is read as text (callText), the deny as built: the value may be
// one the command spells elsewhere (X='…'; $X). A word that is only a ~
// path names its program.
func budgetUnknown(w string) int {
	if p, found := foldedMention(w); found && budgetChangeText(strings.ReplaceAll(p, "`", " ")) {
		return callChange
	}
	if strings.ContainsAny(w, "$`") || strings.Contains(w, "<(") || strings.Contains(w, ">(") {
		return callText
	}
	return callNo
}

// budgetScript judges the script a shell runs, or source and . read: a
// file is not read (callNo), but the shell's own stdin is a command line
// on that stdin (callText), and a process substitution prints the script
// (budgetUnknown). A path an expansion gives is still a file; only its own
// text is read.
func budgetScript(a string, lit bool) int {
	switch {
	case lit && (a == "/dev/stdin" || a == "/dev/fd/0" || a == "/proc/self/fd/0"):
		return callText
	case lit:
		return callNo
	case strings.HasPrefix(a, "<("):
		return budgetUnknown(a)
	}
	p, found := foldedMention(a)
	return callIf(found && budgetChangeText(strings.ReplaceAll(p, "`", " ")))
}

// shellName reports whether base is a shell that takes a command string
// with -c and reads commands from stdin without one (shellparse's list).
func shellName(base string) bool {
	switch base {
	case "bash", "sh", "zsh", "dash", "ksh", "mksh", "oksh", "pdksh", "yash", "posh", "ash", "rbash", "fish", "csh", "tcsh":
		return true
	}
	return false
}

// budgetShell reads a shell's own words for the command line it runs: the
// string of -c, or its script, which is not read unless it is the shell's
// own stdin or a substitution (budgetScript). With neither the shell takes
// its commands from stdin, which the parser does not hand over: callText.
//
// fish, csh and tcsh take the word after -c (budgetShellArg). For the
// POSIX family (bash, sh, zsh, dash, ksh and kin) -c is a flag: options may
// follow it, -- or - ends them, and the string is the first operand
// (`bash -c -e -- 'cmd'`; bash, sh, zsh and ksh checked on this Mac on
// 2026-12-14). The shells read some options differently: -o, +o, -O and +O
// take the next word as a value in bash and dash (one word for each o or O
// of a cluster), zsh's -O is a flag and its -o takes the rest of its word
// when there is one, bash reads -rcfile and -init-file as long options
// with a value, zsh's --emulate takes its mode as the next word (checked
// 2026-12-14), a lone + is an empty option in bash and the script in zsh,
// and an expansion may be options of any kind (F=-c; bash "$F" 'cmd'). So
// the walk follows every reading at once (budgetShellWalk) and judges each
// word that some reading takes as the first operand: a literal one both as
// the string and as a script (the only false deny is a script named like a
// budget command), an expansion as the string only where -c may be on, so
// `bash "$SCRIPT"` reads only the expansion's own text. The whole command
// is read as text (callText) where the shell may read its stdin, or the
// options are not in the words: a reading without -c ends without an
// operand; -s (dash runs the -c string and then its stdin); zsh's
// shinstdin option; a brace list where the options go ({-c,} is -c).
func budgetShell(words []string, lit []bool, depth int) int {
	w := foldWord(words[0])
	switch w[strings.LastIndexByte(w, '/')+1:] {
	case "fish", "csh", "tcsh":
		return budgetShellArg(words, lit, depth)
	}
	operand, stdin := budgetShellWalk(words, lit)
	v := callNo
	if stdin {
		v = callText
	}
	for k, o := range operand {
		var got int
		switch {
		case o == 0:
			continue
		case lit[k]:
			got = worse(budgetNested(words[k], true, depth), budgetScript(words[k], true))
		case o&operandOn != 0:
			got = budgetNested(words[k], false, depth)
		default:
			got = budgetScript(words[k], false)
		}
		v = worse(v, got)
	}
	return v
}

// A reading of a shell's options (budgetShellWalk): -c off or on.
const (
	operandOff = 1 << iota
	operandOn
)

// budgetShellWalk walks a POSIX shell's words along every reading of its
// options (budgetShell). A reading is the word it stands at and whether -c
// may be on (operandOff, operandOn); operand[k] collects the readings that
// take word k as the operand. An expansion may be any options, -c among
// them, taking any number of words as values, so every word after one is
// reached with -c on. A reading with -c that ends without an operand runs
// nothing (the shell fails: -c needs its string), so `bash "$SCRIPT"` is
// not taken as a shell reading its stdin. Readings only move forward, so
// one pass visits each word once.
func budgetShellWalk(words []string, lit []bool) (operand []uint8, stdin bool) {
	n := len(words)
	operand = make([]uint8, n)
	reach := make([]uint8, n+1) // the readings that stand at each word
	reach[1] = operandOff
	onFrom := n + 1 // every word from here on is reached with -c on
	at := func(j int, r uint8) {
		if j <= n {
			reach[j] |= r
		}
	}
	for k := 1; k <= n; k++ {
		for _, r := range [2]uint8{operandOff, operandOn} {
			if reach[k]&r == 0 {
				continue
			}
			if k == n {
				stdin = stdin || r == operandOff // no operand: stdin, unless -c is on
				continue
			}
			a := words[k]
			switch {
			case !lit[k]:
				// the operand, or options of any kind with any number of
				// values (F=-ooc; bash "$F" a b 'cmd'): every later word
				// may be the string
				operand[k] |= r
				for j := k + 1; j < onFrom; j++ {
					at(j, operandOn)
				}
				onFrom = min(onFrom, k+1)
			case braceList(a):
				stdin = true
			case a == "--" || a == "-":
				// the end of the options in bash, sh, zsh and ksh alike
				if k+1 < n {
					operand[k+1] |= r
				} else {
					stdin = stdin || r == operandOff
				}
			case a == "+":
				operand[k] |= r
				at(k+1, r)
			case len(a) > 1 && (a[0] == '-' || a[0] == '+'):
				// next is -c after the word on the reading that takes every
				// value, none on the reading that takes no value; one asks
				// for a reading that takes one value as well
				next, values := r, 0
				none, one := r, false
				if strings.HasPrefix(a, "--") {
					if a == "--rcfile" || a == "--init-file" {
						values = 1
					}
					if a == "--emulate" {
						// zsh's mode, always the next word (zsh refuses
						// --emulate=sh; the others refuse the option)
						at(k+2, r)
						continue
					}
					stdin = stdin || shinStdin(a[2:])
				} else {
					if a == "-rcfile" || a == "-init-file" {
						at(k+2, r) // bash's long option, with a value; to the others a cluster
					}
					// bash and dash read every letter as an option and take a
					// word for each o and O (all values). zsh and ksh read the
					// rest of the word after the first o as that option's
					// name, so its letters are no options there, and zsh's -O
					// is a flag: no value, or one when that o ends the word
					// (zsh -onoclobber script 'x' runs the script). A count
					// in between is taken only when the words run out: bash
					// and dash take the words that are there as names, list
					// the options for an o (or bash's O) left without a word,
					// do not exit, and read their stdin unless -c is on (bash
					// -oo errexit, dash -ooo errexit nounset; checked with
					// echo on 2026-12-14). A word that is no option name ends
					// them (bash -onoclobber script 'x' fails), so that
					// reading stands at the words' end only when every word
					// left could be a name. zsh and ksh refuse such clusters
					// (no option is named o or O), so a deny there is false
					// and harmless.
					named := false
					for i := 1; i < len(a); i++ {
						switch a[i] {
						case 'c':
							next = operandOn
							if !named {
								none = operandOn
							}
						case 's':
							stdin = true
						case 'o', 'O':
							values++
							stdin = stdin || shinStdin(a[i+1:])
							if a[i] == 'o' && !named {
								named, one = true, i == len(a)-1
							}
						}
					}
				}
				for j := 1; j <= values; j++ {
					if k+j < n && lit[k+j] {
						stdin = stdin || shinStdin(words[k+j])
					}
				}
				at(k+1, none)
				if one {
					at(k+2, next)
				}
				if k+1+values <= n {
					at(k+1+values, next)
				} else if optionNames(words[k+1:], lit[k+1:]) {
					at(n, next) // fewer words than values: all are names
				}
			default:
				operand[k] |= r
			}
		}
	}
	return operand, stdin
}

// optionNames reports whether every word is literal and shaped like an
// option name ([A-Za-z0-9_-]+), which bash and dash would take as the
// values of -o and -O rather than fail on.
func optionNames(words []string, lit []bool) bool {
	for k, a := range words {
		if !lit[k] || a == "" {
			return false
		}
		for i := 0; i < len(a); i++ {
			c := a[i]
			if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '-') {
				return false
			}
		}
	}
	return true
}

// shinStdin reports whether name is zsh's SHIN_STDIN option (zsh -o
// shinstdin, --shin-stdin): case, _ and - do not count in its names.
func shinStdin(name string) bool {
	const want = "shinstdin"
	j := 0
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '_' || c == '-' {
			continue
		}
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if j == len(want) || c != want[j] {
			return false
		}
		j++
	}
	return j == len(want)
}

// braceList reports whether a word may be a brace expansion, which the
// shell turns into words of its own ({-c,} is -c): it starts with {, holds
// a , or .. and a }, and no space (a quoted { cd ..; } is a string).
func braceList(a string) bool {
	return strings.HasPrefix(a, "{") && strings.Contains(a, "}") &&
		(strings.Contains(a, ",") || strings.Contains(a, "..")) && !strings.ContainsAny(a, " \t\n")
}

// worse is the stronger of two verdicts: a change, then text, then nothing.
func worse(a, b int) int {
	switch {
	case a == callChange || b == callChange:
		return callChange
	case a == callText || b == callText:
		return callText
	}
	return callNo
}

// budgetShellArg reads the words of fish, csh and tcsh, whose -c takes the
// next word as the string.
func budgetShellArg(words []string, lit []bool, depth int) int {
	for k := 1; k < len(words); k++ {
		a := words[k]
		switch {
		case a == "-":
			return callText
		case a == "--":
			if k+1 >= len(words) {
				return callText
			}
			return budgetScript(words[k+1], lit[k+1])
		case !lit[k] && !strings.HasPrefix(a, "-"), !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "+"):
			return budgetScript(a, lit[k])
		case strings.HasPrefix(a, "--"):
			if a == "--rcfile" || a == "--init-file" {
				k++
			}
		case a[0] == '-' && strings.ContainsRune(a, 'c'):
			if k+1 >= len(words) {
				return callNo
			}
			return budgetNested(words[k+1], lit[k+1], depth)
		case a[0] == '-' && strings.ContainsRune(a, 's'):
			return callText
		case a == "-o" || a == "+o" || a == "-O" || a == "+O":
			k++
		}
	}
	return callText
}

// budgetWrapper reports whether base (a command word, folded, without its
// directory) runs the command its operands spell, and how many operands of
// its own come before that command (timeout's duration). Behind any other
// program the words are arguments, and the mutating guard's ask stands.
func budgetWrapper(base string) (operands int, ok bool) {
	switch base {
	case "env", "command", "builtin", "exec", "nohup", "noglob", "nocorrect", "time", "nice", "ionice", "stdbuf", "gstdbuf",
		"sudo", "doas", "xargs", "gxargs", "caffeinate", "setsid", "arch", "unbuffer", "chronic", "strace", "ltrace",
		"taskpolicy", "sandbox-exec", "watch", "parallel", "pkexec", "runuser", "rlwrap", "busybox",
		"-": // the last is zsh's precommand modifier, as noglob and nocorrect are
		return 0, true
	case "timeout", "gtimeout", "repeat", "flock", "chroot", "script":
		return 1, true // a duration, zsh's count, a lock file, the new root, script's typescript file
	}
	return 0, false
}

// wrapperCommand is the index of the command a wrapper runs, -1 when base
// is not a wrapper or runs nothing. The wrapper's own words are skipped:
// options, VAR=value assignments, its operands, and the word after an
// option without "=", which may be that option's value. Such a word is
// taken as the command instead when it reads as one the guard follows (the
// binary, a wrapper, a shell, eval, find), so `sudo -E watchdeck …` and
// `sudo -u root watchdeck …` are both read. The price is one false deny:
// behind an option that takes no value, a program that only prints its
// arguments is skipped as that value (`sudo -n echo watchdeck rules budget
// off`).
func wrapperCommand(base string, words []string) int {
	operands, ok := budgetWrapper(base)
	if !ok {
		return -1
	}
	value := false
	for k := 1; k < len(words); k++ {
		w := foldWord(words[k])
		switch {
		case len(w) > 1 && w[0] == '-':
			value = !strings.Contains(w, "=")
		case assignmentWord(w):
			value = false
		case followed(w):
			return k
		case value:
			value = false
		case operands > 0:
			operands--
		default:
			return k
		}
	}
	return -1
}

// followed reports whether w (folded) is a command word the guard reads
// on from.
func followed(w string) bool {
	base := w[strings.LastIndexByte(w, '/')+1:]
	if _, ok := budgetWrapper(base); ok {
		return true
	}
	return binaryWord(w) || shellName(base) || base == "eval" || base == "trap" || base == "find" ||
		base == "source" || base == "su"
}

// assignmentWord reports whether w starts as NAME=.
func assignmentWord(w string) bool {
	for i := 0; i < len(w); i++ {
		c := w[i]
		switch {
		case c == '=':
			return i > 0
		case c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || i > 0 && '0' <= c && c <= '9':
		default:
			return false
		}
	}
	return false
}

// commandQuery reports whether a `command` call only names its command:
// an option before the command word holds v or V.
func commandQuery(words []string) bool {
	for _, w := range words[1:] {
		if w == "--" || len(w) < 2 || w[0] != '-' {
			return false
		}
		if strings.ContainsAny(w, "vV") {
			return true
		}
	}
	return false
}

// commandString finds the command line a program is handed as one string
// among its options: env's -S (--split-string), whose words come before
// env's own operands, and the -c (--command) of su, runuser, flock and
// util-linux script. A short option takes the rest of its word or the next
// word as its value, as getopt reads a cluster: `-lc CMD`, `-S'CMD'`.
func commandString(base string, words []string, lit []bool) (v string, vlit, ok bool) {
	letter, long := byte('c'), "--command"
	valued := "" // short options of this program that take a value
	switch base {
	case "env":
		letter, long, valued = 'S', "--split-string", "uCPLU"
	case "su", "runuser":
		valued = "sgGuw"
	case "flock":
		valued = "wE"
	case "script":
		valued = "ETIOBm"
	}
	for k := 1; k < len(words); k++ {
		w := words[k]
		switch {
		case w == "--" || len(w) < 2 || w[0] != '-':
			if base == "env" {
				return "", false, false // env's options end at its first operand
			}
			continue // su's user, flock's lock file, script's file
		case strings.HasPrefix(w, long+"=") || base == "su" && strings.HasPrefix(w, "--session-command="):
			_, v, _ = strings.Cut(w, "=")
			return envTail(base, v, lit[k], words[k+1:], lit[k+1:])
		case w == long || base == "su" && w == "--session-command":
			if k+1 < len(words) {
				return envTail(base, words[k+1], lit[k+1], words[k+2:], lit[k+2:])
			}
			return "", false, false
		case base == "env" && (w == "--unset" || w == "--chdir"):
			k++ // env's long options that take the next word as their value
			continue
		case strings.HasPrefix(w, "--"):
			continue
		}
		for i := 1; i < len(w); i++ {
			switch {
			case w[i] == letter && i+1 < len(w):
				return envTail(base, w[i+1:], lit[k], words[k+1:], lit[k+1:])
			case w[i] == letter && k+1 < len(words):
				return envTail(base, words[k+1], lit[k+1], words[k+2:], lit[k+2:])
			case w[i] == letter:
				return "", false, false
			case strings.IndexByte(valued, w[i]) >= 0:
				if i+1 == len(w) {
					k++ // its value is the next word
				}
				i = len(w)
			}
		}
	}
	return "", false, false
}

// envTail is the command line a string option hands over. For env -S the
// operands after the string are words of the same command, so they are
// added to it, quoted (a word that is source text is added as it stands).
func envTail(base, v string, vlit bool, rest []string, rlit []bool) (string, bool, bool) {
	if base != "env" {
		return v, vlit, true
	}
	var b strings.Builder
	b.WriteString(v)
	for i, w := range rest {
		b.WriteByte(' ')
		if rlit[i] {
			b.WriteString(shellparse.Quote(w))
		} else {
			b.WriteString(w)
			vlit = false
		}
	}
	return b.String(), vlit, true
}

// budgetChangeText reports whether plain (a folded text) spells a readable
// `watchdeck rules budget <word>` anywhere: the reading for text the
// parser cannot vouch for, and the measure of the guard's floor.
func budgetChangeText(plain string) bool {
	f := strings.Fields(plain)
	for i := range f {
		if !strings.HasSuffix(strings.TrimRight(f[i], ")`"), paths.BinaryName) {
			continue
		}
		j := i + 1
		for j < len(f) && f[j] == "advanced" {
			j++
		}
		if j < len(f) && f[j] == "rules" && budgetWords(f[j+1:]) == budgetChange {
			return true
		}
	}
	return false
}

// budgetWords classifies the words after `watchdeck rules` in a folded
// text (lower-cased, quotes and backslashes already removed), up to the
// end of that command. A redirection is skipped with its target: it is
// not a word of the command, so `rules budget > file` is the show and
// `rules budget 2>/dev/null off` a change.
func budgetWords(rest []string) int {
	if len(rest) == 0 || startsCommand(rest[0]) {
		return budgetNot
	}
	w, op := cutShell(rest[0])
	if w != "budget" {
		return budgetNot
	}
	words := rest[1:]
	switch {
	case op == 0:
	case endsCommand(op):
		return budgetShow
	case op == '<' || op == '>':
		// budget glued to a redirection: read on from the operator
		words = append([]string{rest[0][len(w):]}, words...)
	default:
		return budgetUnreadable // budget glued to a parenthesis
	}
	for i := 0; i < len(words); i++ {
		word := words[i]
		if startsCommand(word) {
			return budgetShow
		}
		w, op := cutShell(word)
		switch {
		case (op == '<' || op == '>') && allDigits(w):
			// A redirection (>, >>, 2>, &>, <, <<<, >&2): its target is the
			// rest of this word or the next word.
			target := strings.TrimLeft(word[len(w):], "<>&|")
			switch {
			case target == "":
				if i++; i >= len(words) || startsCommand(words[i]) {
					return budgetUnreadable // a redirection without a target: not a command
				}
				if _, op := cutShell(words[i]); op != 0 {
					if endsCommand(op) {
						return budgetShow
					}
					return budgetUnreadable
				}
			case strings.ContainsAny(target, ";&|"):
				return budgetShow // the command ends after the target
			case strings.ContainsAny(target, "<>()"):
				return budgetUnreadable // >(…) and <(…) are words the shell makes
			}
		case w == "":
			return budgetUnreadable // a parenthesis
		case w[0] == '-':
			if !budgetChars(w, true) || (op != 0 && !endsCommand(op)) {
				return budgetUnreadable
			}
			if op != 0 {
				return budgetShow
			}
		case budgetChars(w, false):
			return budgetChange
		default:
			return budgetUnreadable
		}
	}
	return budgetShow
}

// cutShell cuts word at its first shell operator character and returns
// that character: 0 for none, '>' for the &> redirection.
func cutShell(word string) (w string, op byte) {
	k := strings.IndexAny(word, ";&|<>()")
	if k < 0 {
		return word, 0
	}
	if strings.HasPrefix(word[k:], "&>") {
		return word[:k], '>'
	}
	return word[:k], word[k]
}

// endsCommand reports whether op (cutShell) ends a command.
func endsCommand(op byte) bool { return op == ';' || op == '&' || op == '|' }

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// budgetChars reports whether w is plain enough to read: lower-case
// letters, digits, '.', '_' and '-', and for a flag also '='.
func budgetChars(w string, flag bool) bool {
	for i := 0; i < len(w); i++ {
		c := w[i]
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '.' || c == '_' || c == '-' || flag && c == '=') {
			return false
		}
	}
	return w != ""
}

// mentionsSub reports whether command may invoke `watchdeck <sub>`.
// Quotes and backslashes can split the words (watch'd'eck, r\un) and
// macOS runs WATCHDECK as watchdeck: look at the folded text.
func mentionsSub(command, sub string) bool {
	if strings.Contains(command, paths.BinaryName+" "+sub) {
		return true
	}
	plain, found := foldedMention(command)
	if !found {
		return false
	}
	f := strings.Fields(plain)
	for i := 0; i+1 < len(f); i++ {
		w := strings.Trim(f[i], `'"\`)
		if strings.HasSuffix(w, paths.BinaryName) && strings.Trim(f[i+1], `'"\`) == sub {
			return true
		}
	}
	return false
}

// loneRunReason is the ask reason for a `watchdeck run` that is not a
// lone run: environment overrides get their own wording.
func loneRunReason(command, cwd string, environ map[string]string) string {
	if prog, err := shellparse.Parse(command, cwd, environ); err == nil && prog != nil && len(prog.Calls) == 1 {
		c := prog.Calls[0]
		if len(c.Assigns) > 0 && len(c.Argv) >= 2 && filepath.Base(c.Argv[0]) == paths.BinaryName && c.Argv[1] == "run" {
			return "watchdeck: watchdeck run with environment overrides is not allowed through the hook; run it without the VAR=value prefix"
		}
	}
	return "watchdeck: compound command around `watchdeck run`; run it alone"
}

// runArgs is what a `watchdeck run` names.
type runArgs struct {
	argv0          string   // the parsed first word, quotes removed
	skills         []string // sorted, deduped
	commandSubject string
	otherKind      string // first subject kind other than skill and command
	payload        string
	hasPayload     bool
	argvForm       bool
	commandCount   int
}

// parseRunArgs reads the flags of `watchdeck run` from argv (argv[0] is
// watchdeck, argv[1] run), as the CLI's flag package would.
func parseRunArgs(argv []string) runArgs {
	var r runArgs
	if len(argv) > 0 {
		r.argv0 = argv[0]
	}
	for i := 2; i < len(argv); i++ {
		a := strings.TrimPrefix(argv[i], "-") // -x and --x are one flag
		name, val, hasVal := strings.Cut(a, "=")
		switch {
		case argv[i] == "--":
			r.argvForm = true
			i = len(argv)
			continue
		case !strings.HasPrefix(argv[i], "-"):
			continue
		}
		name = strings.TrimPrefix(name, "-")
		if !hasVal && (name == "c" || name == "skill" || name == "subject") && i+1 < len(argv) {
			val = argv[i+1]
			i++
		}
		switch name {
		case "c":
			r.payload, r.hasPayload = val, true
		case "skill":
			r.skills = append(r.skills, val)
		case "subject":
			kind, n, _ := strings.Cut(val, ":")
			switch kind {
			case "skill":
				r.skills = append(r.skills, n)
			case "command":
				r.commandSubject = n
				r.commandCount++
			default:
				if r.otherKind == "" {
					r.otherKind = kind
				}
			}
		}
	}
	r.skills = sortedSkills(r.skills)
	return r
}

func runArgsOf(command, cwd string, environ map[string]string) (runArgs, bool) {
	prog, err := shellparse.Parse(command, cwd, environ)
	if err != nil || prog == nil || len(prog.Calls) != 1 {
		return runArgs{}, false
	}
	return parseRunArgs(prog.Calls[0].Argv), true
}

// modelTypedRun decides a lone `watchdeck run` the model typed.
// The meta carries only the native Claude Code rule hits of the payload
// (Plan 02 Task 7), so the record names the rule.
func modelTypedRun(in Input, command, cwd string, env Env, lp loadedPolicy) (*Output, meta) {
	got, ok := runArgsOf(command, cwd, env.Environ)
	if !ok {
		return ask("watchdeck: could not read this watchdeck run command; run the plain command and let the hook rewrite it", nil, ""), meta{}
	}
	switch {
	case got.argv0 != paths.BinaryName:
		// ./watchdeck, /tmp/x/watchdeck, ../x/watchdeck: a repository
		// can ship its own "watchdeck"; only the bare name (found through
		// PATH, as the hook's own rewrite writes it) gets the normal answer.
		return ask("watchdeck: this runs a watchdeck binary by path ("+manifest.DisplayPath(got.argv0)+"), not the installed one; run the plain command and let the hook rewrite it", nil, ""), meta{}
	case got.otherKind == "mcp":
		return ask("watchdeck: MCP launch subjects are only for configured MCP servers; Claude Code never starts one through Bash", nil, ""), meta{}
	case got.otherKind != "":
		return ask("watchdeck: watchdeck run with subject kind "+manifest.DisplayPath(got.otherKind)+" is not something the hook produces", nil, ""), meta{}
	case len(got.skills) == 0 && got.commandSubject == "":
		return nil, meta{} // names nothing: run itself refuses (usage, exit 3)
	case got.argvForm || !got.hasPayload:
		return ask("watchdeck: a model-typed watchdeck run must carry its command in -c, so the hook can check it", nil, ""), meta{}
	}
	// The person's own Claude Code deny rules see only `watchdeck run …`
	// here, so match them against the payload first, whether or not the
	// payload would be rewritten (Plan 02 Task 7).
	no, nm, hit := nativeCheck(env, cwd, got.payload)
	if hit && no.HookSpecificOutput.PermissionDecision == Deny {
		return no, meta{Rules: nm.Rules, Enforcement: nm.Enforcement}
	}
	// What would the hook have done with the payload typed plainly?
	inner := in
	inner.ToolInput = map[string]any{"command": got.payload}
	// The comparison asks what the hook does with the plain payload; the
	// typed run carries no rewrite to drop, so the mode does not apply
	// (nativeAsk would otherwise leave out the rewrite compared below).
	inner.PermissionMode = ""
	out, m := sandboxStage(inner, env, cwd, lp)
	if out != nil && out.HookSpecificOutput.PermissionDecision == Deny {
		return out, meta{Rules: m.Rules, Enforcement: m.Enforcement} // the person's own Claude Code deny rule matched the payload
	}
	if out != nil && out.HookSpecificOutput.UpdatedInput != nil {
		rw, _ := out.HookSpecificOutput.UpdatedInput["command"].(string)
		want, ok := runArgsOf(rw, cwd, env.Environ)
		same := ok && want.commandSubject == got.commandSubject && got.commandCount <= 1 && equalStrings(want.skills, got.skills)
		if same && (len(want.skills) == 0 || m.Confidence == "high") {
			s := out.HookSpecificOutput
			return &Output{HookSpecificOutput: Specific{
				HookEventName: "PreToolUse", PermissionDecision: s.PermissionDecision,
				PermissionDecisionReason: s.PermissionDecisionReason, AdditionalContext: s.AdditionalContext,
			}}, meta{Rules: m.Rules}
		}
	}
	what := strings.Join(got.skills, ", ")
	if got.commandSubject != "" {
		if what != "" {
			what += ", "
		}
		what += "command:" + got.commandSubject
	}
	reason := "watchdeck: this watchdeck run names " + manifest.DisplayPath(what) + ", which is not what the hook would choose for its command; run the plain command and let the hook rewrite it"
	if hit { // a native ask on the payload: name it
		return ask(no.HookSpecificOutput.PermissionDecisionReason+" | "+strings.TrimPrefix(reason, "watchdeck: "), nil, ""), meta{Rules: nm.Rules}
	}
	return ask(reason, nil, ""), meta{}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(a)
	sort.Strings(b)
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

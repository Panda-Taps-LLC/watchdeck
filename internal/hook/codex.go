package hook

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/codexlog"
	"github.com/Panda-Taps-LLC/watchdeck/internal/shellparse"
)

// HarnessCodex is the --harness value Codex CLI's hook entry passes.
const HarnessCodex = codexlog.Harness

// CodexSeenFile, in the state dir, is touched on every hook call from
// Codex, so `doctor` can tell a hook that runs from one that is only
// registered: Codex runs none until the person trusts it. It is empty.
const CodexSeenFile = "codex-hook-seen"

// codexDecide is the pipeline for a Codex CLI tool call (DESIGN section 36).
// The gate stage is the one Claude Code's calls go through. Left out:
//
//   - the sandbox stage. `watchdeck run` cannot start its sandbox inside the
//     one Codex runs commands in, so a rewrite would only make every skill
//     script fail;
//   - the spend budget, which counts Claude Code transcripts;
//   - the person's Claude Code rules, which are Claude Code's to apply.
//
// The guards on watchdeck's own commands stay.
func codexDecide(in Input, env Env) (*Output, meta) {
	if in.ToolName == "" || in.HookEventName != "" && in.HookEventName != "PreToolUse" {
		return nil, meta{}
	}
	safely(func() { codexSeen(env.StateDir) })
	cwd := in.Cwd
	if cwd == "" {
		cwd = env.Home
	}
	lp := loadPolicy(env, cwd)
	command, _ := in.ToolInput["command"].(string)
	var g gateResult
	var guard *Output
	switch in.ToolName {
	case codexlog.ToolPatch:
		g = patchGate(in, env, cwd, lp, command)
	case codexlog.ToolBash:
		if strings.TrimSpace(command) == "" {
			return nil, meta{}
		}
		g = gateStage(in, env, cwd, lp)
		// Codex applies a patch given to the shell as `apply_patch <<EOF`
		// itself, and its hook call then shows only the shell command.
		if strings.Contains(command, "apply_patch") || strings.Contains(command, "applypatch") {
			g = stronger(g, patchGate(in, env, patchCwd(command, cwd, env), lp, command))
		}
		guard = codexGuard(command)
	default:
		if lp.relevant(in.ToolName) {
			g = gateStage(in, env, cwd, lp)
		}
	}
	return combine(g, guard, meta{}, lp.shadow())
}

// codexGuard refuses a command that changes watchdeck's own settings, as
// sandboxRewrite does for Claude Code.
func codexGuard(command string) *Output {
	if typedBudgetChange(command) {
		return &Output{HookSpecificOutput: Specific{HookEventName: "PreToolUse", PermissionDecision: Deny, PermissionDecisionReason: budgetGuardReason}}
	}
	if sub, ok := mutatingSub(command); ok {
		what := "`watchdeck " + sub + "`"
		if sub == "" {
			what = "a watchdeck command"
		}
		return ask("watchdeck: "+what+" changes watchdeck's own settings", nil, "")
	}
	return nil
}

// patchGate runs the gate stage once per file of a patch, as the file tool
// Claude Code would have used for it, and keeps the strongest answer.
func patchGate(in Input, env Env, cwd string, lp loadedPolicy, patch string) gateResult {
	var g gateResult
	if in.ToolName == codexlog.ToolPatch && lp.relevant(in.ToolName) {
		g = gateStage(in, env, cwd, lp) // a rule or gate that names apply_patch
	}
	if !lp.relevant("Write") && !lp.relevant("Edit") {
		return g
	}
	for _, f := range codexlog.PatchFiles(patch) {
		sub := in
		// Both tools: a rule may name either, and a patch is both.
		for _, t := range [...]struct{ tool, content string }{{"Edit", "new_string"}, {"Write", "content"}} {
			if !lp.relevant(t.tool) {
				continue
			}
			sub.ToolName = t.tool
			sub.ToolInput = map[string]any{"file_path": f.Path, t.content: f.Added}
			g = stronger(g, gateStage(sub, env, cwd, lp))
		}
	}
	return g
}

// stronger merges two gate results: the stronger one's action, subject and
// target, and every hit, reason and pause once.
func stronger(a, b gateResult) gateResult {
	if b.action > a.action || a.target == "" && b.action == a.action {
		a, b = b, a
	}
	for _, h := range b.hits {
		dup := false
		for _, x := range a.hits {
			dup = dup || x == h
		}
		if !dup {
			a.hits = append(a.hits, h)
		}
	}
	for _, r := range b.reasons {
		dup := false
		for _, x := range a.reasons {
			dup = dup || x == r
		}
		if !dup {
			a.reasons = append(a.reasons, r)
		}
	}
	for _, t := range b.temps {
		a.temps = appendTemp(a.temps, t)
	}
	return a
}

// patchCwd is the directory a shell command applies its patch in: the one
// a leading `cd` leaves it in.
func patchCwd(command, cwd string, env Env) string {
	prog, err := shellparse.Parse(command, cwd, env.Environ)
	if err != nil || prog == nil {
		return cwd
	}
	for _, c := range prog.Calls {
		if len(c.Argv) > 0 && (c.Argv[0] == "apply_patch" || c.Argv[0] == "applypatch") && filepath.IsAbs(c.Cwd) {
			return c.Cwd
		}
	}
	return cwd
}

// codexAskNote ends the reason of a call watchdeck would ask about.
const codexAskNote = " | watchdeck would ask you first, but Codex CLI cannot ask from a hook, so the call is blocked. " +
	"The user can run it themselves, or change or pause the rule (watchdeck rules)."

// codexAnswer turns an answer into one Codex CLI acts on. Codex runs the
// call when a PreToolUse hook answers in a shape it does not support, and
// "ask" is one (run with codex-cli 0.180.0, 2027-01-02). So only a deny with
// a reason ever leaves: an ask becomes one, and anything else is no answer.
func codexAnswer(out *Output) *Output {
	if out == nil {
		return nil
	}
	s := out.HookSpecificOutput
	reason := strings.TrimSpace(s.PermissionDecisionReason)
	if reason == "" {
		reason = "watchdeck: blocked"
	}
	switch s.PermissionDecision {
	case Ask:
		reason += codexAskNote
	case Deny:
	default:
		return nil
	}
	return &Output{HookSpecificOutput: Specific{HookEventName: "PreToolUse", PermissionDecision: Deny, PermissionDecisionReason: reason}}
}

// codexSeen touches CodexSeenFile, creating it the first time.
func codexSeen(stateDir string) {
	if stateDir == "" {
		return
	}
	p := filepath.Join(stateDir, CodexSeenFile)
	now := time.Now()
	if os.Chtimes(p, now, now) == nil {
		return
	}
	if os.MkdirAll(stateDir, 0o700) != nil {
		return
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		f.Close()
	}
}

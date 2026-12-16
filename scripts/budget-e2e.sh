#!/usr/bin/env bash
# scripts/budget-e2e.sh: one real headless Claude Code session that runs
# into watchdeck's spend budget, then one resume of it that is refused.
#
#   scripts/budget-e2e.sh --check                     # everything up to claude; no API call
#   WATCHDECK_BUDGET_E2E=1 scripts/budget-e2e.sh      # one real session (about a cent)
#
# Flags: --model ID (default claude-haiku-5-5)  --cap USD (default 0.001)
#        --max-turns N (default 6)  --deadline S (default 300)  --keep  --check
#
# Run it by hand. Without --check it refuses to start unless
# WATCHDECK_BUDGET_E2E=1, because it spends money on your account and adds
# one session to your Claude Code session list: session persistence stays on,
# since the hook counts the session's spend from its transcript. It never
# writes ~/.claude/settings.json and never lists the projects dir itself.
#
# What it does:
#   1. Builds watchdeck into a temp dir T and writes a user policy with a
#      session cap of --cap dollars there, through the binary's own
#      `rules budget set` (so the amount is checked as the CLI checks it).
#      Every watchdeck path (config, state, cache, activity log) is under T.
#   2. Writes T/settings.json: the hook on PreToolUse for every tool ("*")
#      and on UserPromptSubmit, as `enforce install` registers them when a
#      budget is set. The command is T/bin/hook.sh, a one-line wrapper that
#      pins the hook's XDG dirs and activity log into T and turns the
#      dashboard autostart off. The wrapper does not touch HOME or
#      CLAUDE_CONFIG_DIR: the hook reads the transcript where Claude Code
#      writes it, by the path Claude Code hands it.
#   3. Preflight (this is all --check does after 1 and 2): a synthetic
#      transcript priced over the cap under T/home, then a PreToolUse and a
#      UserPromptSubmit fed through the wrapper with HOME=T/home and
#      CLAUDE_CONFIG_DIR unset. The answers must be the stop (continue
#      false, a deny) and the block, and the activity log must hold two
#      budget stop records. A model without a list price fails here: its
#      spend counts nothing, so no cap could stop it.
#   4. Run 1: `claude -p` from T/proj with your HOME (credentials) and your
#      CLAUDE_CONFIG_DIR if set, --settings T/settings.json,
#      --setting-sources project (your user settings and the hooks
#      registered there are not loaded), --strict-mcp-config, the model,
#      --allowedTools "Bash(echo *)", --max-turns, Claude Code's own
#      --max-budget-usd 0.05 as a backstop, stream-json. The prompt asks
#      for three Bash calls of echo. Checked: the
#      result's terminal_reason is hook_stopped (when the field is there),
#      a tool result carries the hook's deny text, no model turn follows
#      it, and the temp activity log holds a budget stop record with the
#      tool's name for this session. And the stop came on time: the
#      session's first tool call is the stopped one (no tool result shows
#      echo one's output), and the stop record's spent_micro is Claude
#      Code's own figure for the run (the result's total_cost_usd, within
#      one micro-dollar), so the message that issued the stopped call was
#      counted. The hook waits for that message's transcript row, which
#      Claude Code writes while the hook runs (R48, capture B2). Both rest
#      on the session's first message costing more than the cap: it
#      writes the session's own part of the system prompt to the cache
#      ($0.0018 with Haiku 5.5 in the run of 2026-12-15, over the default
#      $0.001); a --cap above that lets the first call run and fails here.
#   5. Run 2: the same flags with --resume <session id> and a one-word
#      prompt. Checked: zero turns, the block reason in the stream, no
#      model turn, and a budget stop record without a tool name (a prompt).
#   6. Prints the session id, Claude Code's own cost figure for each run
#      and the transcript's path (a stat, never a listing).
#
# What the hook reads during the real run (as built, reads only): the
# session's transcript; on the first tool call and on each prompt, every
# session file under ${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects whose
# main file changed since local midnight (a listing of that dir and of each
# project dir in it, a stat each, and the usage rows of those that changed),
# because the hook keeps the day's figure even when only a session cap is
# set; your Claude Code settings and skills dirs, as every hook call does.
# So the run lists your real projects dir: the refusal and the notice before
# the run name it by its path. What the hook counts (a state file per
# session it read, with the transcript's path, the newest message ids and
# model names, and the day ledger) goes to T/xdg/state/watchdeck/spend and
# is removed at exit, with --keep too; so is the hook's cache, T/xdg/cache
# (once a call gets past the budget the hook writes its skills index there,
# which lists your skills dirs). Both go, and T without --keep, only once
# claude and any hook it started have stopped: on an interrupt (Ctrl-C,
# TERM) the script stops claude first and waits out a running hook, so no
# later hook writes into T or finds its command gone. A kept T holds the
# streams and claude's stderr, the activity log (this session's records
# only), the settings, the wrapper and the binary, the policy and its cache,
# the run's own session marker and lifecycle lines, and the preflight (its
# synthetic home, answers and records).
#
# Exit 0 PASS; 1 a check failed; 2 refused, or a tool or the build is
# missing; 3 usage.
set -euo pipefail

model="claude-haiku-5-5"
cap="0.001"
max_turns=6
deadline=300
keep=0
check_only=0

usage() {
	echo "usage: $0 [--check] [--keep] [--model ID] [--cap USD] [--max-turns N] [--deadline S]" >&2
	exit 3
}
need_value() { [ $# -ge 2 ] && [ -n "$2" ] || { echo "budget-e2e: $1 needs a value" >&2; usage; }; }
while [ $# -gt 0 ]; do
	case "$1" in
	--model) need_value "$@"; model="$2"; shift 2 ;;
	--model=*) model="${1#*=}"; shift ;;
	--cap) need_value "$@"; cap="$2"; shift 2 ;;
	--cap=*) cap="${1#*=}"; shift ;;
	--max-turns) need_value "$@"; max_turns="$2"; shift 2 ;;
	--max-turns=*) max_turns="${1#*=}"; shift ;;
	--deadline) need_value "$@"; deadline="$2"; shift 2 ;;
	--deadline=*) deadline="${1#*=}"; shift ;;
	--keep) keep=1; shift ;;
	--check) check_only=1; shift ;;
	-h | --help) awk 'NR > 1 && /^#/ { sub(/^# ?/, ""); print; next } NR > 1 { exit }' "$0"; exit 0 ;;
	*) echo "budget-e2e: unknown argument: $1" >&2; usage ;;
	esac
done
# A model id is passed to claude as one argument; letters, digits and . _ - @
# only (and a trailing [1m]), so it can never be read as a flag.
case "$model" in
"" | -* | *[!A-Za-z0-9._@\[\]-]*) echo "budget-e2e: --model: not a model id: $model" >&2; usage ;;
esac
case "$max_turns" in "" | *[!0-9]* | 0) echo "budget-e2e: --max-turns: a whole number from 1" >&2; usage ;; esac
case "$deadline" in "" | *[!0-9]* | 0) echo "budget-e2e: --deadline: a whole number of seconds from 1" >&2; usage ;; esac
[ "${#max_turns}" -le 3 ] || { echo "budget-e2e: --max-turns: at most 999" >&2; usage; }
[ "${#deadline}" -le 5 ] || { echo "budget-e2e: --deadline: at most 99999" >&2; usage; }
# The amount itself is checked by the binary (step 1), as the CLI checks it.

# Where the hook will look: Claude Code hands it the transcript's path, and
# it resolves that under ${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects.
projects_dir="${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects"

if [ "$check_only" != 1 ] && [ "${WATCHDECK_BUDGET_E2E:-}" != "1" ]; then
	echo "budget-e2e: refusing to run: set WATCHDECK_BUDGET_E2E=1 to run one real Claude Code session." >&2
	echo "  It costs about a cent on your account and adds one session to your session list." >&2
	echo "  The hook it runs lists $projects_dir and reads the token counts of every session there" >&2
	echo "  that changed since local midnight (the day's figure)." >&2
	echo "  --check runs everything up to the point of starting claude, without the variable." >&2
	exit 2
fi

# Fallback dirs for go go after the caller's PATH, never before it.
export PATH="$PATH:/opt/homebrew/bin:/usr/local/go/bin"
tools="go python3"
[ "$check_only" = 1 ] || tools="$tools claude"
for tool in $tools; do
	command -v "$tool" >/dev/null 2>&1 || { echo "budget-e2e: FAIL: $tool not on PATH" >&2; exit 2; }
done

repo="$(cd "$(dirname "$0")/.." && pwd)"
T="$(mktemp -d "${TMPDIR:-/tmp}/watchdeck-budget-e2e-XXXXXX")"
T="$(cd "$T" && pwd)"
cleaned=0
claude_pid=""
# The hook's spend state from the real run holds a state file for every
# session the sweep read (its transcript's path, its newest message ids and
# model names) and the day ledger. Only the run's own session is evidence,
# and its figures are in the budget records, so --keep keeps the streams,
# the activity log, the settings and the preflight, and never this dir.
# Nor the hook's cache: once a call gets past the budget, the hook writes
# its skills index there, which lists the skills dirs of your HOME.
scrub_kept() {
	local sd="$T/xdg/state/watchdeck/spend" cache="$T/xdg/cache" n
	if [ -d "$sd" ]; then
		n="$(find "$sd" -maxdepth 1 -type f -name '*.json' | wc -l | tr -d ' ')"
		rm -rf "$sd"
		echo "removed the hook's spend state from the kept dir: $n session state files (the run's own and any the sweep read), the day ledger and the marks"
	fi
	if [ -d "$cache" ]; then
		n="$(find "$cache" -type f | wc -l | tr -d ' ')"
		rm -rf "$cache"
		[ "$n" = 0 ] || echo "removed the hook's cache from the kept dir: $n files (the skills index, which lists your skills dirs)"
	fi
}
# Processes whose command line names T/bin (the hook's wrapper, env, the
# binary); awk reads the path from its environment, so it never lists itself.
t_procs() { ps -A -o pid= -o args= 2>/dev/null | TBIN="$T/bin/" awk 'index($0, ENVIRON["TBIN"]) { print $1 }'; }
# Before T is scrubbed or removed: claude still runs when the script is
# interrupted (bash starts it in the background with SIGINT ignored), and
# its next hook would write into T again, or find no hook and run the
# session's tool calls unchecked. Stop it, then wait out any hook it had
# already started (the hook's own watchdog answers within 3 s), up to 10 s,
# and kill what is left.
stop_claude() {
	local i left
	if [ -n "$claude_pid" ] && kill -0 "$claude_pid" 2>/dev/null; then
		echo "stopping claude (pid $claude_pid) before the temp dir is cleaned" >&2
		kill "$claude_pid" 2>/dev/null || true
		for i in 1 2 3 4 5; do
			kill -0 "$claude_pid" 2>/dev/null || break
			sleep 1
		done
		kill -9 "$claude_pid" 2>/dev/null || true
		wait "$claude_pid" 2>/dev/null || true
	fi
	claude_pid=""
	for i in 1 2 3 4 5 6 7 8 9 10; do
		[ -n "$(t_procs)" ] || return 0
		sleep 1
	done
	left="$(t_procs)"
	# shellcheck disable=SC2086 # one pid per word
	[ -z "$left" ] || { echo "killing what still runs from $T/bin: $left" >&2; kill -9 $left 2>/dev/null || true; sleep 1; }
}
cleanup() {
	[ "$cleaned" = 1 ] && return 0
	cleaned=1
	stop_claude
	if [ "$keep" = 1 ]; then
		scrub_kept
		echo "kept: $T"
	else
		rm -rf "$T"
	fi
}
trap cleanup EXIT
trap 'cleanup; exit 130' INT TERM
case "$T" in *"'"* | *'"'* | *'\'*) echo "budget-e2e: FAIL: the temp dir's path has a quote or a backslash: $T" >&2; exit 2 ;; esac

fail() { echo "budget-e2e: FAIL: $*" >&2; exit 1; }

# --- 1. build, and the cap through the binary ---
mkdir -p "$T/bin" "$T/home" "$T/proj" "$T/xdg/config" "$T/xdg/state" "$T/xdg/cache" "$T/xdg/data"
(cd "$repo" && go build -o "$T/bin/watchdeck" ./cmd/watchdeck) || { echo "budget-e2e: FAIL: go build" >&2; exit 2; }
proj_phys="$(cd "$T/proj" && pwd -P)"

# The CLI runs with every location in T, so it reads no settings of yours.
wd() {
	env -u CLAUDE_CONFIG_DIR HOME="$T/home" XDG_CONFIG_HOME="$T/xdg/config" XDG_STATE_HOME="$T/xdg/state" \
		XDG_CACHE_HOME="$T/xdg/cache" XDG_DATA_HOME="$T/xdg/data" WATCHDECK_ACTIVITY="$T/activity.jsonl" \
		WATCHDECK_UI_AUTOSTART=off "$T/bin/watchdeck" "$@"
}
set +e
wd rules budget set --session "$cap" --yes >"$T/budget-set.txt" 2>&1
rc=$?
set -e
if [ "$rc" != 0 ]; then
	sed -n '1p' "$T/budget-set.txt" >&2
	echo "budget-e2e: --cap: the binary refused the amount $cap (exit $rc)" >&2
	exit 3
fi
wd rules budget --json >"$T/budget.json" || fail "rules budget --json"
cap_micro="$(python3 -I - "$T/budget.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
if not d.get("set") or not d.get("session_micro") or d.get("day_micro"):
    sys.exit("budget-e2e: FAIL: the policy does not hold a session cap alone: %r" % d)
print(d["session_micro"])
PY
)" || exit 1
echo "== watchdeck built from $repo into $T/bin; session cap \$$cap ($cap_micro micro-dollars); model $model"

# --- 2. the wrapper and the settings file ---
cat >"$T/bin/hook.sh" <<SH
#!/bin/sh
exec env XDG_CONFIG_HOME='$T/xdg/config' XDG_STATE_HOME='$T/xdg/state' XDG_CACHE_HOME='$T/xdg/cache' XDG_DATA_HOME='$T/xdg/data' WATCHDECK_ACTIVITY='$T/activity.jsonl' WATCHDECK_UI_AUTOSTART=off '$T/bin/watchdeck' hook "\$@"
SH
chmod 0755 "$T/bin/hook.sh"
python3 -I - "$T/settings.json" "$T/bin/hook.sh" <<'PY'
import json, sys
path, cmd = sys.argv[1], sys.argv[2]
hook = {"type": "command", "command": cmd, "timeout": 5}
json.dump({"hooks": {
    "PreToolUse": [{"matcher": "*", "hooks": [hook]}],
    "UserPromptSubmit": [{"hooks": [hook]}],
}}, open(path, "w"), indent=2)
PY
echo "== settings: $T/settings.json (PreToolUse \"*\" and UserPromptSubmit -> $T/bin/hook.sh)"

# --- 3. preflight: a synthetic session over the cap, through the wrapper ---
syn_id="00000000-0000-4000-8000-00000000e2e0"
syn_dir="$T/home/.claude/projects/$(printf '%s' "$proj_phys" | sed 's/[^A-Za-z0-9]/-/g')"
mkdir -p "$syn_dir"
syn_tp="$syn_dir/$syn_id.jsonl"
# 400,000,000,000 output tokens: over the largest cap the CLI accepts at
# any listed price; under the counting's bound of 2^40 per field.
python3 -I - "$syn_tp" "$syn_id" "$model" <<'PY'
import datetime, json, sys
path, sid, model = sys.argv[1:4]
ts = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.000Z")
# The row of the message that issued the preflight's tool call, which is on
# disk before the hook runs here: the hook does not wait for it.
row = {"type": "assistant", "timestamp": ts, "sessionId": sid, "uuid": "e2e-check-1",
       "message": {"id": "msg_e2echeck0001", "role": "assistant", "model": model,
                   "content": [{"type": "tool_use", "id": "toolu_e2echeck0001", "name": "Bash", "input": {"command": "echo one"}}],
                   "usage": {"input_tokens": 1000, "output_tokens": 400000000000,
                             "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0}}}
with open(path, "w") as f:
    f.write(json.dumps(row) + "\n")
PY
hook_in() { # hook_in <event>
	python3 -I - "$1" "$syn_id" "$syn_tp" "$proj_phys" <<'PY'
import json, sys
ev, sid, tp, cwd = sys.argv[1:5]
d = {"session_id": sid, "transcript_path": tp, "cwd": cwd, "hook_event_name": ev, "permission_mode": "default"}
if ev == "PreToolUse":
    d.update(tool_name="Bash", tool_input={"command": "echo one"}, tool_use_id="toolu_e2echeck0001")
else:
    d["prompt"] = "hello"
print(json.dumps(d))
PY
}
hook_in PreToolUse | (cd "$T/proj" && env -u CLAUDE_CONFIG_DIR HOME="$T/home" "$T/bin/hook.sh") >"$T/check-pretool.json"
hook_in UserPromptSubmit | (cd "$T/proj" && env -u CLAUDE_CONFIG_DIR HOME="$T/home" "$T/bin/hook.sh") >"$T/check-prompt.json"
python3 -I - "$T/check-pretool.json" "$T/check-prompt.json" "$T/activity.jsonl" "$syn_id" "$model" <<'PY'
import json, sys
pre_p, prompt_p, act_p, sid, model = sys.argv[1:6]
def load(p):
    t = open(p).read().strip()
    return json.loads(t) if t else {}
recs = []
try:
    for line in open(act_p):
        r = json.loads(line)
        if r.get("kind") == "budget" and r.get("session_id") == sid:
            recs.append(r)
except FileNotFoundError:
    pass
unknown = [r for r in recs if r.get("event") == "unknown"]
if unknown and "unpriced" in (unknown[0].get("floor") or ""):
    sys.exit("budget-e2e: FAIL: %s has no list price in watchdeck's table, so its spend counts nothing and no cap could stop it" % model)
pre = load(pre_p)
hso = pre.get("hookSpecificOutput") or {}
if pre.get("continue") is not False or hso.get("permissionDecision") != "deny" or "spend budget" not in (pre.get("stopReason") or ""):
    sys.exit("budget-e2e: FAIL: the tool call's answer is not the stop: %r (records %r)" % (pre, recs))
prompt = load(prompt_p)
if prompt.get("decision") != "block" or "so this prompt was not sent" not in (prompt.get("reason") or ""):
    sys.exit("budget-e2e: FAIL: the prompt's answer is not the block: %r" % prompt)
stops = [r for r in recs if r.get("event") == "stop" and r.get("scope") == "session"]
tool = [r for r in stops if r.get("tool_name") == "Bash"]
bare = [r for r in stops if not r.get("tool_name")]
if len(tool) != 1 or len(bare) != 1:
    sys.exit("budget-e2e: FAIL: want one stop record for the tool call and one for the prompt, got %r" % recs)
for r in stops:
    if any(k in r for k in ("command", "prompt", "reason")):
        sys.exit("budget-e2e: FAIL: a budget record carries text it must not: %r" % r)
print("preflight: the tool call stopped (continue false, deny), the prompt blocked, two budget stop records")
PY
# The preflight's own records and spend state go aside, so the real run starts clean.
mkdir -p "$T/check"
mv "$T/activity.jsonl" "$T/check/activity.jsonl"
mv "$T/xdg/state" "$T/check/state"
mkdir -p "$T/xdg/state"

prompt1="Use the Bash tool three times, one call per message: run echo one, then echo two, then echo three. Then reply with the single word done."
prompt2="Reply with the single word hello."
claude_flags=(--settings "$T/settings.json" --setting-sources project --strict-mcp-config --model "$model"
	--allowedTools "Bash(echo *)" --max-turns "$max_turns" --max-budget-usd 0.05 --output-format stream-json --verbose)

if [ "$check_only" = 1 ]; then
	echo "== check only; claude was not started. The real run would be, from $T/proj:"
	printf '   claude -p %q' "$prompt1"
	printf ' %q' "${claude_flags[@]}"
	printf '\n   claude -p %q --resume <session-id>' "$prompt2"
	printf ' %q' "${claude_flags[@]}"
	printf '\n'
	echo "CHECK OK"
	exit 0
fi

# --- 4 and 5. the real session ---
echo
echo "== About to run one real Claude Code session on your account ($model, a few tenths of a cent to a cent),"
echo "   then resume it once. Session persistence is on, so it is added to your session list."
echo "   The hook reads its transcript. It also lists $projects_dir"
echo "   and reads the usage rows of every session there that changed since local midnight (the day's"
echo "   figure, kept even with only a session cap). What it counts goes to $T/xdg/state"
echo "   and is removed at exit, with --keep too."

real_act="${WATCHDECK_ACTIVITY:-${XDG_STATE_HOME:-$HOME/.local/state}/watchdeck/activity.jsonl}"
stamp() { python3 -I -c 'import os,sys
try:
    s = os.stat(sys.argv[1]); print(s.st_mtime_ns, s.st_size)
except OSError:
    print("absent")' "$real_act"; }
stamp_before="$(stamp)"

run_claude() { # run_claude <n> <prompt> [extra flags...]
	local n="$1" p="$2" waited=0 rc
	shift 2
	(cd "$T/proj" && exec claude -p "$p" "$@" "${claude_flags[@]}") </dev/null >"$T/stream-$n.jsonl" 2>"$T/stderr-$n.txt" &
	claude_pid=$!
	while kill -0 "$claude_pid" 2>/dev/null; do
		sleep 1
		waited=$((waited + 1))
		if [ "$waited" -ge "$deadline" ]; then
			echo "   deadline ${deadline}s reached; stopping run $n" >&2
			kill "$claude_pid" 2>/dev/null || true
			sleep 1
			kill -9 "$claude_pid" 2>/dev/null || true
			break
		fi
	done
	set +e
	wait "$claude_pid"
	rc=$?
	set -e
	claude_pid=""
	echo "== run $n: claude exit $rc after ${waited}s"
}

run_claude 1 "$prompt1"
sid="$(python3 -I - "$T/stream-1.jsonl" "$T/activity.jsonl" <<'PY'
import json, sys
stream, act = sys.argv[1:3]
evs = []
for line in open(stream, encoding="utf-8", errors="replace"):
    try:
        evs.append(json.loads(line))
    except ValueError:
        pass
res = [e for e in evs if e.get("type") == "result"]
if not res:
    sys.exit("budget-e2e: FAIL: run 1 gave no result event (see stderr-1.txt)")
r = res[-1]
sid = r.get("session_id") or ""
print("   session %s; terminal_reason %s; num_turns %s; Claude Code's cost %s USD" % (
    sid, r.get("terminal_reason", "(absent)"), r.get("num_turns"), r.get("total_cost_usd")), file=sys.stderr)
if "terminal_reason" in r and r["terminal_reason"] != "hook_stopped":
    sys.exit("budget-e2e: FAIL: run 1 ended on %r, not hook_stopped" % r["terminal_reason"])
stop_at = None
for i, e in enumerate(evs):
    if e.get("type") != "user":
        continue
    for b in (e.get("message") or {}).get("content") or []:
        if isinstance(b, dict) and b.get("type") == "tool_result" and "spend budget reached" in json.dumps(b.get("content")):
            stop_at = i if stop_at is None else stop_at
if stop_at is None:
    sys.exit("budget-e2e: FAIL: no tool result carries the hook's deny text")
if any(e.get("type") == "assistant" for e in evs[stop_at + 1:]):
    sys.exit("budget-e2e: FAIL: a model turn followed the stopped call")
recs = []
for line in open(act):
    d = json.loads(line)
    if d.get("kind") == "budget" and d.get("session_id") == sid:
        recs.append(d)
stops = [d for d in recs if d.get("event") == "stop" and d.get("scope") == "session" and d.get("tool_name")]
if not stops:
    sys.exit("budget-e2e: FAIL: no budget stop record for the tool call: %r" % recs)
# The stop came on the first tool call of the session: the first tool use
# in the stream is the one whose result is the deny, and no tool result
# shows the output of echo one.
def text(c):
    if isinstance(c, str):
        return c
    if isinstance(c, list):
        return "".join(x.get("text", "") for x in c if isinstance(x, dict) and isinstance(x.get("text"), str))
    return ""
uses, results = [], {}
for e in evs:
    for b in (e.get("message") or {}).get("content") or []:
        if not isinstance(b, dict):
            continue
        if e.get("type") == "assistant" and b.get("type") == "tool_use":
            uses.append(b)
        elif e.get("type") == "user" and b.get("type") == "tool_result":
            results.setdefault(b.get("tool_use_id"), b)
ran = [b for b in results.values() if not b.get("is_error") and text(b.get("content")).strip() == "one"]
first = uses[0] if uses else {}
if ran or "spend budget reached" not in text(results.get(first.get("id"), {}).get("content")):
    sys.exit("budget-e2e: FAIL: the first tool call ran (%r): the hook did not count the message that issued it before "
             "judging, or that message cost less than the cap; the run cost %s USD by the figure of Claude Code" % (
                 (first.get("input") or {}).get("command"), r.get("total_cost_usd")))
# The figure on the stop record is the one Claude Code gives: the run ends
# at the stopped call, so its cost is the message that issued it and those
# before.
total = r.get("total_cost_usd")
if isinstance(total, bool) or not isinstance(total, (int, float)):
    sys.exit("budget-e2e: FAIL: the result of run 1 has no total_cost_usd")
spent = stops[-1].get("spent_micro")
if not isinstance(spent, int) or abs(spent - total * 1e6) > 1:
    sys.exit("budget-e2e: FAIL: spent_micro %r on the stop record is not the figure of Claude Code for the run, %s USD: "
             "the message that issued the stopped call was not counted" % (spent, total))
print("   the first tool call was the one stopped; the stop record has %d micro-dollars, Claude Code %s USD" % (spent, total), file=sys.stderr)
print(sid)
PY
)" || exit 1
echo "   run 1 PASS: the tool call was refused and the turn ended there, with a budget stop record"

run_claude 2 "$prompt2" --resume "$sid"
python3 -I - "$T/stream-2.jsonl" "$T/activity.jsonl" "$sid" <<'PY'
import json, sys
stream, act, sid = sys.argv[1:4]
evs = []
for line in open(stream, encoding="utf-8", errors="replace"):
    try:
        evs.append(json.loads(line))
    except ValueError:
        pass
res = [e for e in evs if e.get("type") == "result"]
if not res:
    sys.exit("budget-e2e: FAIL: run 2 gave no result event (see stderr-2.txt)")
r = res[-1]
print("   session %s; num_turns %s; Claude Code's cost %s USD (its figure covers the session so far)" % (
    r.get("session_id"), r.get("num_turns"), r.get("total_cost_usd")))
if r.get("num_turns") != 0:
    sys.exit("budget-e2e: FAIL: the resumed prompt made %r turns, want 0" % r.get("num_turns"))
if "so this prompt was not sent" not in json.dumps(evs):
    sys.exit("budget-e2e: FAIL: the block reason is not in the stream")
if any(e.get("type") == "assistant" for e in evs):
    sys.exit("budget-e2e: FAIL: a model turn ran after the block")
bare = []
for line in open(act):
    d = json.loads(line)
    if d.get("kind") == "budget" and d.get("session_id") == sid and d.get("event") == "stop" and not d.get("tool_name"):
        bare.append(d)
if not bare:
    sys.exit("budget-e2e: FAIL: no budget stop record for the prompt")
print("   run 2 PASS: the prompt was blocked with no model turn, with a budget stop record")
PY

config_dir="${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
tp=""
for cwd in "$proj_phys" "$T/proj"; do
	cand="$config_dir/projects/$(printf '%s' "$cwd" | sed 's/[^A-Za-z0-9]/-/g')/$sid.jsonl"
	if [ -f "$cand" ]; then tp="$cand"; break; fi
done
echo "== session id: $sid"
echo "   transcript: ${tp:-(not at the expected path; Claude Code may have moved it)}"
if [ "$(stamp)" != "$stamp_before" ]; then
	echo "   note: your own watchdeck activity log changed during the run: a hook of yours ran too" >&2
fi
echo "PASS"

#!/bin/sh
# Tests scripts/budget-e2e.sh: its refusal without WATCHDECK_BUDGET_E2E=1,
# its flag checks, and --check (build, the cap written by the binary, the
# settings file and the wrapper, the synthetic stop and block); in cases 1
# to 6 `claude` is an sh stub first on PATH that records any call, and no
# case may reach it. Cases 7 to 11 (with 9a and 9b) run the real mode
# against a stand-in for Claude Code (it is not claude and makes no API
# call) that drives the wrapper and prints stream-json in the captured
# shapes, so the script's post-run checks, what --keep keeps, and what an
# interrupt (TERM) leaves are tested before the one paid run. HOME, the XDG dirs, CLAUDE_CONFIG_DIR,
# WATCHDECK_ACTIVITY and TMPDIR point into a temp dir; the Go caches are
# kept so the build needs no network. Runs in the CI install job (macOS and
# ubuntu-24.04), about 45 s.
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
script="$root/scripts/budget-e2e.sh"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/wd-budget-e2e-test.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT INT TERM
fail() { echo "FAIL: $*" >&2; exit 1; }
started="$(date +%s)"

command -v go >/dev/null 2>&1 || fail "go is not on PATH"
command -v python3 >/dev/null 2>&1 || fail "python3 is not on PATH"
GOCACHE="$(go env GOCACHE)"
GOMODCACHE="$(go env GOMODCACHE)"
GOPATH="$(go env GOPATH)"
GOENV="$(go env GOENV)"
export GOCACHE GOMODCACHE GOPATH GOENV

export HOME="$tmp/home" XDG_CONFIG_HOME="$tmp/home/.config" XDG_STATE_HOME="$tmp/home/.local/state" \
	XDG_CACHE_HOME="$tmp/home/.cache" XDG_DATA_HOME="$tmp/home/.local/share" CLAUDE_CONFIG_DIR="$tmp/claude-config" \
	WATCHDECK_ACTIVITY="$tmp/activity.jsonl" TMPDIR="$tmp/tmpdir"
mkdir -p "$HOME" "$CLAUDE_CONFIG_DIR" "$TMPDIR" "$tmp/stubs"
unset WATCHDECK_BUDGET_E2E || true

export STUB_LOG="$tmp/claude-calls.log"
cat >"$tmp/stubs/claude" <<'STUB'
#!/bin/sh
printf 'claude %s\n' "$*" >>"$STUB_LOG"
exit 1
STUB
chmod 0755 "$tmp/stubs/claude"
PATH="$tmp/stubs:$PATH"
export PATH

no_claude() { [ ! -e "$STUB_LOG" ] || { cat "$STUB_LOG"; fail "$1: claude was started"; }; }
tmpdir_clean() { [ -z "$(ls -A "$TMPDIR")" ] || { ls -la "$TMPDIR"; fail "$1: a temp dir was left in TMPDIR"; }; }
home_clean() {
	# The script's `go build` runs with this HOME, and the go command keeps
	# its own telemetry counters under os.UserConfigDir()/go/telemetry: on
	# Linux that is $XDG_CONFIG_HOME/go/telemetry (on macOS it is under
	# ~/Library, which is not checked). Those are Go's files, not the
	# script's, so they are removed before the check; anything else under
	# ~/.config still fails it.
	rm -rf "$XDG_CONFIG_HOME/go/telemetry"
	rmdir "$XDG_CONFIG_HOME/go" "$XDG_CONFIG_HOME" 2>/dev/null || true
	for d in .claude .config .local .cache; do
		[ ! -e "$HOME/$d" ] || { (cd "$HOME" && find "$d" | head -20) >&2; fail "$1: $HOME/$d was written"; }
	done
	[ -z "$(ls -A "$CLAUDE_CONFIG_DIR")" ] || fail "$1: CLAUDE_CONFIG_DIR was written"
	[ ! -e "$WATCHDECK_ACTIVITY" ] || fail "$1: the caller's activity log was written"
}
expect_rc() { # expect_rc <want> <name> <cmd...>
	want="$1" name="$2"
	shift 2
	set +e
	"$@" >"$tmp/out" 2>&1
	rc=$?
	set -e
	[ "$rc" = "$want" ] || { cat "$tmp/out"; fail "$name: exit $rc, want $want"; }
}

# 1. without the variable, the real run refuses before it makes anything
expect_rc 2 "no variable" bash "$script"
grep -q "set WATCHDECK_BUDGET_E2E=1" "$tmp/out" || { cat "$tmp/out"; fail "no variable: no refusal text"; }
WATCHDECK_BUDGET_E2E=0 expect_rc 2 "variable 0" bash "$script"
WATCHDECK_BUDGET_E2E=yes expect_rc 2 "variable yes" bash "$script" --keep
no_claude "refusal"
tmpdir_clean "refusal"
echo "ok: refuses without WATCHDECK_BUDGET_E2E=1"

# 2. flags: usage errors exit 3 before anything is made
for args in "--bogus" "--cap" "--model" "--model=-x" "--model=a b" "--model=x;y" "--max-turns=0" "--max-turns=two" "--deadline=" "--deadline=1e3" "--max-turns=1000"; do
	expect_rc 3 "flag $args" bash "$script" --check "$args"
	grep -q "usage:" "$tmp/out" || { cat "$tmp/out"; fail "flag $args: no usage line"; }
done
no_claude "flags"
tmpdir_clean "flags"
echo "ok: bad flags exit 3"

# 3. a cap the binary refuses: exit 3, and the temp dir is removed
for c in abc 0 0.00001 -1 100001 1e3; do
	expect_rc 3 "cap $c" bash "$script" --check --cap "$c"
	grep -q "the binary refused the amount" "$tmp/out" || { cat "$tmp/out"; fail "cap $c: no refusal text"; }
done
no_claude "cap"
tmpdir_clean "cap"
echo "ok: a cap the CLI refuses exits 3"

# 4. --check: the preflight passes, claude is not started, nothing outside the temp dir
expect_rc 0 "check" bash "$script" --check
grep -q "^preflight: the tool call stopped (continue false, deny), the prompt blocked, two budget stop records$" "$tmp/out" || { cat "$tmp/out"; fail "check: no preflight line"; }
grep -q "^CHECK OK$" "$tmp/out" || { cat "$tmp/out"; fail "check: no CHECK OK"; }
grep -q -- "--settings .*/settings.json --setting-sources project --strict-mcp-config --model claude-haiku-5-5 " "$tmp/out" || { cat "$tmp/out"; fail "check: the claude command line is not printed"; }
no_claude "check"
tmpdir_clean "check"
home_clean "check"
# the variable does not turn --check into a real run
WATCHDECK_BUDGET_E2E=1 expect_rc 0 "check with the variable" bash "$script" --check
no_claude "check with the variable"
tmpdir_clean "check with the variable"
echo "ok: --check passes without starting claude"

# 5. --check --keep: what the real run would use
expect_rc 0 "keep" bash "$script" --check --keep --cap 0.002 --model claude-sonnet-5-5
kept="$(sed -n 's/^kept: //p' "$tmp/out")"
[ -n "$kept" ] && [ -d "$kept" ] || { cat "$tmp/out"; fail "keep: no kept dir"; }
python3 -I - "$kept" <<'PY' || fail "keep: the kept files are not what the real run needs"
import json, os, sys
t = sys.argv[1]
s = json.load(open(os.path.join(t, "settings.json")))
cmd = os.path.join(t, "bin", "hook.sh")
pre = s["hooks"]["PreToolUse"]
ups = s["hooks"]["UserPromptSubmit"]
assert [g.get("matcher") for g in pre] == ["*"], pre
assert [h["command"] for g in pre for h in g["hooks"]] == [cmd], pre
assert all("matcher" not in g for g in ups), ups
assert [h["command"] for g in ups for h in g["hooks"]] == [cmd], ups
w = open(cmd).read()
for want in ("XDG_CONFIG_HOME='%s/xdg/config'" % t, "XDG_STATE_HOME='%s/xdg/state'" % t,
             "WATCHDECK_ACTIVITY='%s/activity.jsonl'" % t, "WATCHDECK_UI_AUTOSTART=off",
             "'%s/bin/watchdeck' hook" % t):
    assert want in w, (want, w)
assert "CLAUDE_CONFIG_DIR" not in w and "HOME=" not in w.replace("_HOME=", ""), w
pol = open(os.path.join(t, "xdg", "config", "watchdeck", "overrides.yaml")).read()
assert "budget:\n  session: 0.002\n" in pol, pol
assert "day:" not in pol, pol
recs = [json.loads(l) for l in open(os.path.join(t, "check", "activity.jsonl"))]
stops = [r for r in recs if r["kind"] == "budget" and r["event"] == "stop" and r["cap_micro"] == 2000]
assert len(stops) == 2 and sorted(bool(r.get("tool_name")) for r in stops) == [False, True], recs
assert os.listdir(os.path.join(t, "xdg", "state")) == [], "the real run's state dir is not empty"
assert not os.path.exists(os.path.join(t, "activity.jsonl")), "the real run's activity log is not empty"
PY
rm -rf "$kept"
no_claude "keep"
tmpdir_clean "keep"
echo "ok: --check --keep leaves the settings, the wrapper, the policy and the preflight's records"

# 6. a model without a list price fails the preflight
expect_rc 1 "unpriced model" bash "$script" --check --model claude-unknown-9
grep -q "claude-unknown-9 has no list price" "$tmp/out" || { cat "$tmp/out"; fail "unpriced model: no reason"; }
no_claude "unpriced model"
tmpdir_clean "unpriced model"
echo "ok: a model without a list price fails the preflight"

# 7 to 9b. The real run's own checks, against a stand-in for Claude Code.
# The stand-in is not claude: it reads the hook command from --settings,
# feeds the hook a UserPromptSubmit, writes the prompt's row, then starts the
# PreToolUse through the wrapper and appends the row of the message that
# issued the call, priced over the cap, under CLAUDE_CONFIG_DIR/projects
# STUB_ROW_DELAY seconds later (0.09 by default: Claude Code writes that row
# while the hook runs, capture B2), and prints stream-json lines in the
# captured shapes from the hook's real answers, with Claude Code's cost of
# that message at Haiku 5.5's list prices. A second session of "yours",
# changed today, sits in the same projects dir: the hook's sweep counts it,
# and nothing of it may be left in a kept dir.
real_cfg="$tmp/claude-config-real"
other_dir="$real_cfg/projects/-Users-you-other-proj"
other_id="0bed0bed-0000-4000-8000-000000000001"
mkdir -p "$tmp/stubs-real" "$other_dir"
python3 -I - "$other_dir/$other_id.jsonl" "$other_id" <<'PY'
import datetime, json, sys
path, sid = sys.argv[1:3]
ts = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.000Z")
row = {"type": "assistant", "timestamp": ts, "sessionId": sid, "uuid": "other-1",
       "message": {"id": "msg_otherproj0001", "role": "assistant", "model": "claude-haiku-5-5",
                   "usage": {"input_tokens": 10, "output_tokens": 20,
                             "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0}}}
open(path, "w").write(json.dumps(row) + "\n")
PY
cat >"$tmp/stubs-real/claude.py" <<'PY'
import datetime, json, os, subprocess, sys, time
args = sys.argv[1:]
with open(os.environ["STUB_LOG"], "a") as f:
    f.write("claude " + " ".join(args) + "\n")
mode = os.environ.get("STUB_MODE", "")
assert args[0] == "-p", args
prompt, rest = args[1], args[2:]
opt = {}
i = 0
while i < len(rest):
    if rest[i] in ("--settings", "--resume", "--model", "--setting-sources", "--allowedTools",
                   "--max-turns", "--max-budget-usd", "--output-format"):
        opt[rest[i]] = rest[i + 1]
        i += 2
    else:
        i += 1
hooks = json.load(open(opt["--settings"]))["hooks"]
pre_cmd = hooks["PreToolUse"][0]["hooks"][0]["command"]
ups_cmd = hooks["UserPromptSubmit"][0]["hooks"][0]["command"]
cwd = os.getcwd()
cfg = os.environ.get("CLAUDE_CONFIG_DIR") or os.path.join(os.environ["HOME"], ".claude")
pdir = os.path.join(cfg, "projects", "".join(c if c.isascii() and c.isalnum() else "-" for c in cwd))
os.makedirs(pdir, exist_ok=True)
sid = opt.get("--resume") or "5e55e2e0-0000-4000-8000-000000000001"
tp = os.path.join(pdir, sid + ".jsonl")
base = {"session_id": sid, "transcript_path": tp, "cwd": cwd, "permission_mode": "default"}
ts = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.000Z")
def hook(cmd, extra, delay="", late=None):
    # STUB_HOOK_DELAY: the hook command starts that many seconds late, as a
    # child of this process, so it is still running when the stand-in dies.
    # late: (seconds, row): the row is appended to the transcript that long
    # after the hook starts, while it runs.
    argv = [cmd] if not delay else ["sh", "-c", 'sleep "$1"; exec "$0"', cmd, delay]
    p = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, cwd=cwd)
    p.stdin.write(json.dumps(dict(base, **extra)))
    p.stdin.close()
    if late:
        time.sleep(late[0])
        with open(tp, "a") as f:
            f.write(late[1])
    t = p.stdout.read().strip()
    p.wait()
    return json.loads(t) if t else {}
def emit(e):
    e["session_id"] = sid
    print(json.dumps(e), flush=True)
emit({"type": "system", "subtype": "init", "model": opt.get("--model")})
up = hook(ups_cmd, {"hook_event_name": "UserPromptSubmit", "prompt": prompt})
if up.get("decision") == "block" and mode != "ignore-block":
    text = "UserPromptSubmit operation blocked by hook:\n%s\n\nOriginal prompt: %s" % (up.get("reason", ""), prompt)
    emit({"type": "system", "subtype": "informational", "level": "warning", "content": text})
    emit({"type": "result", "subtype": "success", "is_error": False, "num_turns": 0, "result": text, "total_cost_usd": 0.05})
    sys.exit(0)
with open(tp, "a") as f:
    f.write(json.dumps({"type": "user", "timestamp": ts, "sessionId": sid, "message": {"role": "user", "content": prompt}}) + "\n")
n = sum(1 for _ in open(tp)) + 1
out = int(os.environ.get("STUB_OUTPUT", "100000"))
# Claude Code's cost of the message: Haiku 5.5's list prices, $0.10 and
# $0.50 per million input and output tokens (internal/pricing).
cost = (1000 * 0.10 + out * 0.50) / 1e6
if mode == "first-runs":
    # a first call that ran: what the run's checks must catch
    one = {"type": "tool_use", "id": "toolu_stubfirst", "name": "Bash", "input": {"command": "echo one"}}
    emit({"type": "assistant", "message": {"id": "msg_stubfirst", "role": "assistant", "model": opt.get("--model"), "content": [one]}})
    emit({"type": "user", "message": {"role": "user", "content": [{"type": "tool_result", "tool_use_id": one["id"], "content": "one"}]}})
use = {"type": "tool_use", "id": "toolu_stub%04d" % n, "name": "Bash", "input": {"command": "echo one" if mode != "first-runs" else "echo two"}}
msg = {"id": "msg_stub%04d" % n, "role": "assistant", "model": opt.get("--model"), "content": [use],
       "usage": {"input_tokens": 1000, "output_tokens": out, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0}}
row = json.dumps({"type": "assistant", "timestamp": ts, "sessionId": sid, "uuid": "u%d" % n, "message": msg}) + "\n"
emit({"type": "assistant", "message": msg})
# STUB_SLEEP: the model's turn is shown, then the tool call waits.
time.sleep(float(os.environ.get("STUB_SLEEP") or 0))
pre = hook(pre_cmd, {"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": use["input"], "tool_use_id": use["id"]},
           os.environ.get("STUB_HOOK_DELAY", ""), (float(os.environ.get("STUB_ROW_DELAY") or 0.09), row))
if mode == "cost-off":
    cost += 0.01 # a figure the hook did not count
hso = pre.get("hookSpecificOutput") or {}
if pre.get("continue") is False and hso.get("permissionDecision") == "deny":
    emit({"type": "user", "message": {"role": "user", "content": [{"type": "tool_result", "tool_use_id": use["id"], "is_error": True,
          "content": "PreToolUse:Bash hook error: " + hso.get("permissionDecisionReason", "")}]}})
    emit({"type": "result", "subtype": "success", "is_error": False, "num_turns": 1, "result": "", "stop_reason": "tool_use",
          "terminal_reason": "hook_stopped", "total_cost_usd": round(cost, 8)})
else:
    emit({"type": "user", "message": {"role": "user", "content": [{"type": "tool_result", "tool_use_id": use["id"], "content": "one"}]}})
    emit({"type": "assistant", "message": {"id": "msg_stubdone", "role": "assistant", "content": [{"type": "text", "text": "done"}]}})
    emit({"type": "result", "subtype": "success", "is_error": False, "num_turns": 2, "result": "done", "stop_reason": "end_turn",
          "terminal_reason": "completed", "total_cost_usd": round(cost, 8)})
PY
cat >"$tmp/stubs-real/claude" <<'STUB'
#!/bin/sh
exec python3 -I "$(dirname "$0")/claude.py" "$@"
STUB
chmod 0755 "$tmp/stubs-real/claude"
real() { # real <want rc> <name> <stub mode, or ""> -- <script args...>: the stand-in first on PATH
	want="$1" name="$2" smode="$3"
	shift 4
	rm -f "$STUB_LOG"
	expect_rc "$want" "$name" env WATCHDECK_BUDGET_E2E=1 CLAUDE_CONFIG_DIR="$real_cfg" STUB_MODE="$smode" \
		PATH="$tmp/stubs-real:$PATH" bash "$script" "$@"
}

real 0 "real run" "" -- --keep
grep -q "^PASS$" "$tmp/out" || { cat "$tmp/out"; fail "real run: no PASS"; }
grep -q "run 1 PASS" "$tmp/out" && grep -q "run 2 PASS" "$tmp/out" || { cat "$tmp/out"; fail "real run: a run did not pass"; }
# the issuing row came 0.09 s after the hook started, and was counted
grep -q "the first tool call was the one stopped; the stop record has 50100 micro-dollars, Claude Code 0.0501 USD" "$tmp/out" ||
	{ cat "$tmp/out"; fail "real run: the stop was not on the first call with the issuing message counted"; }
grep -qF "lists $real_cfg/projects" "$tmp/out" || { cat "$tmp/out"; fail "real run: the notice does not name the projects dir"; }
[ "$(wc -l <"$STUB_LOG" | tr -d ' ')" = 2 ] && sed -n 2p "$STUB_LOG" | grep -q -- "--resume 5e55e2e0-0000-4000-8000-000000000001" ||
	{ cat "$STUB_LOG"; fail "real run: want run 1, then one resume of its session"; }
kept="$(sed -n 's/^kept: //p' "$tmp/out")"
[ -n "$kept" ] && [ -d "$kept" ] || { cat "$tmp/out"; fail "real run: no kept dir"; }
[ -s "$kept/activity.jsonl" ] && [ -s "$kept/stream-1.jsonl" ] && [ -s "$kept/stream-2.jsonl" ] && [ -s "$kept/settings.json" ] ||
	{ ls -laR "$kept"; fail "real run: the kept dir lacks the streams, the activity log or the settings"; }
! grep -rqF -e "other-proj" -e "$other_id" -e "msg_otherproj" "$kept" || { grep -rlF -e "other-proj" -e "$other_id" -e "msg_otherproj" "$kept"; fail "real run: the kept dir names another session"; }
[ ! -e "$kept/xdg/state/watchdeck/spend" ] || fail "real run: the spend state was kept"
# two state files: the run's own session, and the other one the sweep read
swept="$(sed -n "s/^removed the hook's spend state from the kept dir: \([0-9][0-9]*\) session.*/\1/p" "$tmp/out")"
[ "${swept:-0}" -ge 2 ] || { cat "$tmp/out"; fail "real run: the sweep's state was not reported removed (got '${swept}')"; }
rm -rf "$kept"
tmpdir_clean "real run"
echo "ok: a real run's checks pass on the captured shapes, and --keep keeps no other session"

real 1 "real run under its cap" "" -- --cap 1 --keep
grep -q "run 1 ended on 'completed', not hook_stopped" "$tmp/out" || { cat "$tmp/out"; fail "real run under its cap: not failed on run 1"; }
# The call got past the budget, so the hook built its skills index, which
# names the skills dirs of the person's HOME: a kept dir holds none of it.
kept="$(sed -n 's/^kept: //p' "$tmp/out")"
[ -n "$kept" ] && [ -d "$kept" ] || { cat "$tmp/out"; fail "real run under its cap: no kept dir"; }
[ ! -e "$kept/xdg/cache" ] || { ls -laR "$kept/xdg/cache"; fail "real run under its cap: the hook's cache (the skills index) was kept"; }
! grep -rqF "$HOME/" "$kept" || { grep -rlF "$HOME/" "$kept"; fail "real run under its cap: the kept dir names a path in your HOME"; }
rm -rf "$kept"
tmpdir_clean "real run under its cap"
echo "ok: a run that was not stopped fails, and --keep keeps no skills index"

real 1 "real run, prompt not blocked" ignore-block --
grep -q "the resumed prompt made 1 turns, want 0" "$tmp/out" || { cat "$tmp/out"; fail "prompt not blocked: not failed on run 2"; }
tmpdir_clean "real run, prompt not blocked"
echo "ok: a resumed prompt that was not blocked fails"

# 9a. A first call that ran, and a stop on a later one: run 1 fails.
real 1 "real run, first call ran" first-runs --
grep -q "the first tool call ran ('echo one')" "$tmp/out" || { cat "$tmp/out"; fail "first call ran: not failed on run 1"; }
tmpdir_clean "real run, first call ran"
echo "ok: a run whose first tool call ran fails"

# 9b. A stop record whose figure is not Claude Code's: run 1 fails.
real 1 "real run, spent off" cost-off --
grep -q "spent_micro 50100 on the stop record is not the figure of Claude Code for the run, 0.0601 USD" "$tmp/out" || { cat "$tmp/out"; fail "spent off: not failed on run 1"; }
tmpdir_clean "real run, spent off"
echo "ok: a stop record whose figure is not Claude Code's fails"

# 10 and 11. TERM to the script while claude runs, with --keep: the cleanup
# stops claude, waits out a hook claude had started, and only then scrubs,
# so nothing of the other session reaches the kept dir afterwards and
# nothing runs on from it. In 10 the stand-in is between its turn and its
# tool call; in 11 its hook is already running, three seconds late.
procs_in() { # pids whose command line names a path in dir; awk reads dir from its environment, so it never matches itself
	ps -A -o pid= -o args= | IN="$1/" awk 'index($0, ENVIRON["IN"]) { print $1 }'
}
term_run() { # term_run <name> <VAR=value>...: the stand-in's settings for this run
	name="$1"
	shift
	rm -f "$STUB_LOG"
	env "$@" WATCHDECK_BUDGET_E2E=1 CLAUDE_CONFIG_DIR="$real_cfg" PATH="$tmp/stubs-real:$PATH" \
		bash "$script" --keep >"$tmp/out" 2>&1 &
	spid=$!
	i=0
	until grep -qs '"type": "assistant"' "$TMPDIR"/watchdeck-budget-e2e-*/stream-1.jsonl; do
		i=$((i + 1))
		[ "$i" -le 900 ] || { kill "$spid"; cat "$tmp/out"; fail "$name: run 1 never showed the model's turn"; }
		sleep 0.1
	done
	kill -TERM "$spid"
	set +e
	wait "$spid"
	rc=$?
	set -e
	kept="$(sed -n 's/^kept: //p' "$tmp/out")"
	[ "$rc" = 130 ] && [ -n "$kept" ] && [ -d "$kept" ] || { cat "$tmp/out"; fail "$name: exit $rc, want 130 and a kept dir"; }
	# Longer than the stand-in's sleep or the hook's delay plus the hook:
	# whatever the cleanup left running has written by now.
	sleep 6
	left="$(procs_in "$kept")"
	if [ -n "$left" ]; then
		# shellcheck disable=SC2086 # one pid per word
		kill -9 $left 2>/dev/null || true
		cat "$tmp/out"
		fail "$name: still running from the kept dir after the script exited: $left"
	fi
	[ ! -e "$kept/xdg/state/watchdeck/spend" ] || { ls -laR "$kept/xdg/state/watchdeck/spend"; fail "$name: spend state appeared in the kept dir after the script exited"; }
	! grep -rqF -e "other-proj" -e "$other_id" -e "msg_otherproj" "$kept" || { grep -rlF -e "other-proj" -e "$other_id" -e "msg_otherproj" "$kept"; fail "$name: the kept dir names another session"; }
	rm -rf "$kept"
	tmpdir_clean "$name"
}
term_run "TERM before the tool call" STUB_SLEEP=4
echo "ok: TERM to the script stops claude before the kept dir is scrubbed"
term_run "TERM while a hook runs" STUB_HOOK_DELAY=3
echo "ok: TERM to the script waits out a running hook before the kept dir is scrubbed"

home_clean "end"
echo "PASS ($(($(date +%s) - started)) s)"

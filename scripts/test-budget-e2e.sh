#!/bin/sh
# Tests scripts/budget-e2e.sh up to the point where it would start Claude
# Code: its refusal without WATCHDECK_BUDGET_E2E=1, its flag checks, and
# --check (build, the cap written by the binary, the settings file and the
# wrapper, the synthetic stop and block). No API call: `claude` is an sh
# stub first on PATH that records any call, and no case may reach it. HOME,
# the XDG dirs, CLAUDE_CONFIG_DIR, WATCHDECK_ACTIVITY and TMPDIR point into
# a temp dir; the Go caches are kept so the build needs no network. Runs in
# the CI install job (macOS and ubuntu-24.04), about 10 s.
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
	for d in .claude .config .local .cache; do
		[ ! -e "$HOME/$d" ] || fail "$1: $HOME/$d was written"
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

home_clean "end"
echo "PASS ($(($(date +%s) - started)) s)"

#!/bin/bash
# Tests watchdeck setup against Ubuntu's AppArmor restriction on user
# namespaces, on a real Ubuntu kernel. It changes AppArmor rules and a kernel
# setting with sudo, so it runs on a throwaway CI machine only.
#
# 1. without a rule for bubblewrap, setup explains the block and writes nothing
# 2. the commands setup prints make it pass, with the restriction still on
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
fail() { echo "FAIL: $*" >&2; exit 1; }
[ "${GITHUB_ACTIONS:-}" = true ] || fail "changes system settings; for GitHub Actions only"
[ "$(id -u)" != 0 ] || fail "root is not restricted; run as a normal user"

key=kernel.apparmor_restrict_unprivileged_userns
rule=/etc/apparmor.d/bwrap-userns-restrict
. /etc/os-release
echo "$PRETTY_NAME, kernel $(uname -r), $(bwrap --version), $key was $(sysctl -n "$key")"
sudo sysctl -qw "$key=1"

tmp="$(mktemp -d /var/tmp/watchdeck-userns-test.XXXXXX)"
trap 'rm -rf "$tmp"' EXIT
(cd "$root" && go build -o "$tmp/watchdeck" ./cmd/watchdeck)
export HOME="$tmp/home" CLAUDE_CONFIG_DIR="$tmp/home/.claude"
unset XDG_CONFIG_HOME XDG_STATE_HOME XDG_CACHE_HOME XDG_DATA_HOME
mkdir -p "$CLAUDE_CONFIG_DIR" "$tmp/work"
cd "$tmp/work"

setup() { rc=0; "$tmp/watchdeck" setup --yes >"$tmp/out" 2>&1 || rc=$?; cat "$tmp/out"; }

# 26.04 has the rule: setup passes as it is. Then switch the rule off, the
# way a person would, to get the same block.
if [ -e "$rule" ]; then
	setup
	[ "$rc" -eq 0 ] || fail "with Ubuntu's own rule in place: exit $rc"
	echo "ok: passes on stock $PRETTY_NAME"
	"$tmp/watchdeck" uninstall --yes >/dev/null
	sudo mkdir -p /etc/apparmor.d/disable
	sudo ln -s "$rule" /etc/apparmor.d/disable/
	sudo apparmor_parser -R "$rule"
elif [ "$VERSION_ID" != 24.04 ]; then
	fail "no $rule on $PRETTY_NAME: the guide says it is there"
fi

rm -f "$CLAUDE_CONFIG_DIR/settings.json"
setup
[ "$rc" -eq 1 ] || fail "blocked: exit $rc, want 1"
grep -q "Ubuntu's AppArmor restriction on user namespaces stops bubblewrap" "$tmp/out" || fail "the block is not explained"
[ ! -e "$CLAUDE_CONFIG_DIR/settings.json" ] || fail "blocked, but the settings were written"
"$tmp/watchdeck" doctor >"$tmp/doctor" 2>&1 || true
grep "sandbox self-test" "$tmp/doctor" | grep -q "AppArmor restriction" || { cat "$tmp/doctor"; fail "doctor does not explain the block"; }
echo "ok: the block is explained and nothing is written"

grep -E '^ +(sudo|cd) ' "$tmp/out" | sed 's/^ *//' >"$tmp/fix"
[ -s "$tmp/fix" ] || fail "no commands printed"
bash -euxo pipefail "$tmp/fix"

setup
[ "$rc" -eq 0 ] || fail "after the printed commands: exit $rc"
"$tmp/watchdeck" demo --no-open | tee "$tmp/demo"
grep -q 'net: DENIED' "$tmp/demo" || fail "the demo's connection was not refused"
[ "$(sysctl -n "$key")" = 1 ] || fail "the restriction is off"
if unshare --user --map-root-user true 2>/dev/null; then fail "another program got a user namespace"; fi
echo "ok: the printed commands work, and other programs stay restricted"
echo PASS

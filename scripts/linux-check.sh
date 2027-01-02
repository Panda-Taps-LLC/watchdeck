#!/bin/sh
# Checks watchdeck on a real Linux machine: installs the published release,
# runs setup, demo, doctor --prove, report and uninstall, and prints a short
# result to paste into an issue.
#
# Everything happens in a throwaway home under /var/tmp, removed at the end.
# Your own Claude Code settings, sessions and watchdeck install are not read
# or changed. No sudo, and Claude Code is not needed. The network is used only
# to download the installer (when it is not beside this script) and the
# release. The result is printed, never sent; it leaves out your user name,
# home and host name.
#
# Usage: linux-check.sh [--version vX.Y.Z] [--from DIR] [--clipboard] [--keep]
#
#   --version    release to test (default: the latest)
#   --from       take the release archive and checksums.txt from a local
#                directory instead of GitHub (needs --version; for tests)
#   --clipboard  also test `report --share --copy`; this REPLACES what is on
#                your clipboard, and needs a terminal on a desktop session
#   --keep       keep the throwaway home, and print where it is
#
# Exit codes: 0 every check passed, 1 at least one failed, 2 the checks could
# not start, 3 usage.

RAW="https://raw.githubusercontent.com/Panda-Taps-LLC/watchdeck/main/scripts/install.sh"

die() { echo "linux-check: $1" >&2; exit "${2:-2}"; }

usage() {
	cat <<'USAGE'
Usage: linux-check.sh [--version vX.Y.Z] [--from DIR] [--clipboard] [--keep]
  --version    release to test (default: the latest)
  --from       local directory holding the archive and checksums.txt (needs --version)
  --clipboard  also test report --share --copy; REPLACES what is on your clipboard
  --keep       keep the throwaway home
Tests watchdeck in a throwaway home; your own settings and sessions are not touched.
USAGE
}

# scrub: the result is meant to be posted, so no home, user or host name.
# \b keeps a short name from being cut out of the middle of other words.
scrub() {
	sed -e "s|$tmp|<throwaway>|g" -e "s|$real_home|<home>|g" |
		if [ -n "$me" ] && [ "$me" != root ]; then sed -e "s|\\b$me\\b|<user>|g"; else cat; fi |
		if [ -n "$host" ]; then sed -e "s|\\b$host\\b|<host>|g"; else cat; fi
}

line() { printf '%-5s %s\n' "$1" "$2" | tee -a "$tmp/result"; }

# details: the output of a failed step, in the result as well as on screen.
details() { scrub <"$1" | tail -n 40 | sed 's/^/        /' | tee -a "$tmp/result"; }

# step <label> <command...>: exit 0 is a pass. The output is in $tmp/out.
step() {
	label="$1"
	shift
	rc=0
	timeout 180 "$@" >"$tmp/out" 2>&1 || rc=$?
	if [ "$rc" -eq 0 ]; then
		line PASS "$label"
		return 0
	fi
	line FAIL "$label (exit $rc)"
	details "$tmp/out"
	failed=$((failed + 1))
	return 1
}

# expect <label> <condition...>: a check on what the last step left behind.
expect() {
	label="$1"
	shift
	if "$@"; then
		line PASS "$label"
	else
		line FAIL "$label"
		details "$tmp/out"
		failed=$((failed + 1))
	fi
}

not() { ! "$@"; }

# proved: the proofs that matter passed, and none did worse.
proved() {
	for p in rewrite sandbox 'read rule'; do
		grep -Eq "^pass +prove: $p" "$tmp/out" || return 1
	done
	not grep -Eq '^(warn|fail|skip) +prove:' "$tmp/out"
}

# shared: the posted version has the made-up session's model, not its project.
shared() { grep -q 'sonnet' "$tmp/out" && not grep -q 'linux-check-project' "$tmp/out"; }

main() {
	set -eu
	version=""
	from=""
	clipboard=""
	keep=""
	while [ $# -gt 0 ]; do
		case "$1" in
		--version) [ $# -ge 2 ] || die "--version needs a value" 3; version="$2"; shift 2 ;;
		--from) [ $# -ge 2 ] || die "--from needs a value" 3; from="$2"; shift 2 ;;
		--clipboard) clipboard=1; shift ;;
		--keep) keep=1; shift ;;
		-h | --help) usage; exit 0 ;;
		*) usage >&2; die "unknown argument: $1" 3 ;;
		esac
	done
	[ -z "$from" ] || [ -n "$version" ] || die "--from needs --version" 3
	[ "$(uname -s)" = Linux ] || die "this checks Linux only; this machine runs $(uname -s)"
	for t in timeout mktemp sed grep tar; do
		command -v "$t" >/dev/null 2>&1 || die "needs $t"
	done
	[ -z "$from" ] || from="$(cd "$from" && pwd)" || die "no such directory for --from"

	installer=""
	here="$(cd "$(dirname "$0")" && pwd)"
	# Only watchdeck's own: a downloads folder can hold another install.sh.
	if grep -q '^REPO="Panda-Taps-LLC/watchdeck"$' "$here/install.sh" 2>/dev/null; then
		installer="$here/install.sh"
	fi

	real_home="${HOME:-/nonexistent}"
	me="$(id -un 2>/dev/null || true)"
	host="$(uname -n 2>/dev/null || true)"
	failed=0
	# /var/tmp, not /tmp: a sandboxed script may write to the temp directory.
	tmp="$(mktemp -d /var/tmp/watchdeck-linux-check.XXXXXX)" || die "cannot write to /var/tmp"
	if [ -n "$keep" ]; then
		trap 'echo "Kept: $tmp"' EXIT
	else
		trap 'rm -rf "$tmp"' EXIT
	fi
	trap 'exit 130' INT TERM

	# From here on nothing may see the real home or the person's own settings.
	mkdir -p "$tmp/home/.local/bin" "$tmp/work"
	export HOME="$tmp/home" XDG_CONFIG_HOME="$tmp/home/.config" XDG_STATE_HOME="$tmp/home/.local/state" \
		XDG_CACHE_HOME="$tmp/home/.cache" XDG_DATA_HOME="$tmp/home/.local/share" \
		CLAUDE_CONFIG_DIR="$tmp/home/.claude" CODEX_HOME="$tmp/home/.codex" COPILOT_HOME="$tmp/home/.copilot" PATH="$tmp/home/.local/bin:$PATH"
	unset WATCHDECK_VERIFY WATCHDECK_ACTIVITY WATCHDECK_LIFECYCLE WATCHDECK_PROFILE
	mkdir -p "$CLAUDE_CONFIG_DIR"
	cd "$tmp/work"
	settings="$CLAUDE_CONFIG_DIR/settings.json"

	distro="$(. /etc/os-release 2>/dev/null && echo "${PRETTY_NAME:-}")" || distro=""
	virt="$(systemd-detect-virt 2>/dev/null || true)"
	userns="$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null || echo "not present")"
	{
		echo "watchdeck Linux check, $(date -u +%Y-%m-%d)"
		echo "System:      ${distro:-unknown}, kernel $(uname -r), $(uname -m)"
		echo "Virtual:     ${virt:-unknown}"
		echo "Session:     ${XDG_SESSION_TYPE:-none}, ${XDG_CURRENT_DESKTOP:-no desktop}"
		echo "Run as root: $([ "$(id -u)" = 0 ] && echo yes || echo no)"
		echo "bubblewrap:  $(bwrap --version 2>/dev/null || echo "not installed")"
		echo "python3:     $(python3 --version 2>/dev/null || echo "not installed")"
		echo "apparmor_restrict_unprivileged_userns: $userns"
		echo
	} | tee "$tmp/result"

	if ! command -v bwrap >/dev/null 2>&1; then
		line FAIL "bubblewrap is not installed; install your distribution's bubblewrap package and run this again"
		failed=$((failed + 1))
		finish
	fi
	step "bubblewrap can start a sandbox" \
		bwrap --ro-bind / / --dev /dev --proc /proc --unshare-net -- /bin/true || true

	# 1. install
	if [ -z "$installer" ]; then
		installer="$tmp/install.sh"
		if command -v curl >/dev/null 2>&1; then
			step "download the installer" curl -fsSL --proto '=https' "$RAW" -o "$installer" || finish
		else
			step "download the installer" wget -q "$RAW" -O "$installer" || finish
		fi
	fi
	set -- --no-setup
	[ -z "$version" ] || set -- "$@" --version "$version"
	[ -z "$from" ] || set -- "$@" --from "$from"
	step "install" sh "$installer" "$@" || finish
	wd="$HOME/.local/bin/watchdeck"
	step "watchdeck runs from ~/.local/bin" "$wd" version || finish
	line INFO "$(head -n 1 "$tmp/out")"

	# 2. setup, with its sandbox self-test
	if step "setup" "$wd" setup --yes; then
		expect "setup wrote the hooks" grep -qs 'watchdeck/bin/watchdeck"' "$settings"
	fi

	# 3. demo: exit 0 also means "no python3, nothing run", so look for the refusal
	if step "demo" "$wd" demo --no-open; then
		expect "demo: the sandbox refused the network" grep -q 'net: DENIED' "$tmp/out"
	fi

	# 4. doctor --prove runs the registered hook against a canary
	if step "doctor --prove" "$wd" doctor --prove; then
		expect "doctor --prove: every proof passed" proved
		grep '^warn' "$tmp/out" | scrub | sed 's/^/        /' | tee -a "$tmp/result" || true
	fi

	# 5. report, on one made-up session
	fixture
	if step "report" "$wd" report; then
		expect "report: found the made-up session" grep -q 'linux-check-project' "$tmp/out"
	fi
	if step "report --share" "$wd" report --share; then
		expect "report --share: counts the session and names no project" shared
	fi
	if [ -z "$clipboard" ]; then
		line SKIP "report --share --copy (add --clipboard to test it; it replaces your clipboard)"
	elif [ ! -t 0 ]; then
		line SKIP "report --share --copy (needs a terminal)"
	else
		step "report --share --copy" "$wd" report --share --copy || true
	fi

	# 6. uninstall
	if step "uninstall" "$wd" uninstall --yes --purge; then
		expect "uninstall: the program is gone" not test -e "$HOME/.local/share/watchdeck/bin/watchdeck"
		expect "uninstall: the settings are clean" not grep -qs watchdeck "$settings"
	fi
	finish
}

# fixture: one invented session, so report has something to count.
fixture() {
	now="$(date -u +%Y-%m-%dT%H:%M:%S.000Z)"
	id="00000000-0000-4000-8000-000000000001"
	dir="$CLAUDE_CONFIG_DIR/projects/-linux-check-project"
	mkdir -p "$dir"
	common="\"sessionId\":\"$id\",\"cwd\":\"/linux-check-project\",\"version\":\"2.1.337\",\"isSidechain\":false,\"timestamp\":\"$now\""
	{
		echo "{\"type\":\"user\",\"uuid\":\"u1\",\"parentUuid\":null,$common,\"message\":{\"role\":\"user\",\"content\":\"made-up prompt\"}}"
		echo "{\"type\":\"assistant\",\"uuid\":\"a1\",\"parentUuid\":\"u1\",\"requestId\":\"req_1\",$common,\"message\":{\"model\":\"claude-sonnet-4-5\",\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"Done.\"}],\"stop_reason\":\"end_turn\",\"usage\":{\"input_tokens\":100000,\"output_tokens\":10000}}}"
	} >"$dir/$id.jsonl"
}

finish() {
	echo | tee -a "$tmp/result"
	if [ "$failed" -eq 0 ]; then
		echo "RESULT: every check passed" | tee -a "$tmp/result"
	else
		echo "RESULT: $failed failed" | tee -a "$tmp/result"
	fi
	echo "To report it, copy everything from \"watchdeck Linux check\" down to RESULT into an issue:"
	echo "  https://github.com/Panda-Taps-LLC/watchdeck/issues"
	[ "$failed" -eq 0 ] || exit 1
	exit 0
}

main "$@"

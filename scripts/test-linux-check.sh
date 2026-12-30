#!/bin/sh
# Tests scripts/linux-check.sh against fake local releases, without the
# network. Linux with bubblewrap and python3 only. The check itself runs in
# its own throwaway home; HOME here is a temp dir too, to see that it is left
# alone.
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/sp-linux-check-test.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT INT TERM
fail() { echo "FAIL: $*" >&2; exit 1; }
[ "$(uname -s)" = Linux ] || fail "Linux only"

case "$(uname -m)" in arm64 | aarch64) arch=arm64 ;; *) arch=amd64 ;; esac
ver=9.9.9
archive="watchdeck_${ver}_linux_${arch}.tar.gz"

release() { # release <dir>: pack <dir>/watchdeck as a release in <dir>
	tar -czf "$1/$archive" -C "$1" watchdeck
	(cd "$1" && sha256sum "$archive" >checksums.txt)
}
check() { # check <dir>: run the check on it; output in $tmp/out, exit in $rc
	rc=0
	sh "$root/scripts/linux-check.sh" --version "v$ver" --from "$1" >"$tmp/out" 2>&1 </dev/null || rc=$?
}
left() { find /var/tmp -maxdepth 1 -name 'watchdeck-linux-check.*' | sort; }

mkdir "$tmp/good" "$tmp/broken" "$tmp/hollow" "$tmp/home"
(cd "$root" && go build -ldflags "-X main.version=$ver" -o "$tmp/good/watchdeck" ./cmd/watchdeck)
release "$tmp/good"
export HOME="$tmp/home"
before="$(left)"

# 1. a working release passes every check, and the caller's home stays empty
check "$tmp/good"
[ "$rc" -eq 0 ] || { cat "$tmp/out"; fail "a working release: exit $rc"; }
grep -q '^RESULT: every check passed$' "$tmp/out" || { cat "$tmp/out"; fail "no passing result"; }
grep -q "^INFO  watchdeck $ver" "$tmp/out" || { cat "$tmp/out"; fail "tested another version"; }
[ -z "$(ls -A "$HOME")" ] || fail "wrote to the caller's home"
echo "ok: a working release passes; the caller's home is untouched"

# 2. a program that cannot run stops the check
printf '#!/bin/sh\necho "cannot start in %s" >&2\nexit 1\n' "$HOME" >"$tmp/broken/watchdeck"
chmod 0755 "$tmp/broken/watchdeck"
release "$tmp/broken"
check "$tmp/broken"
[ "$rc" -eq 1 ] || { cat "$tmp/out"; fail "a broken release: exit $rc, want 1"; }
grep -q '^FAIL  watchdeck runs from' "$tmp/out" || { cat "$tmp/out"; fail "the broken program is not named"; }
grep -q 'cannot start in <home>' "$tmp/out" || { cat "$tmp/out"; fail "the home path is not taken out of the result"; }
echo "ok: a broken release fails, without the home path"

# 3. a program that does nothing and says it worked is not a pass
printf '#!/bin/sh\nexit 0\n' >"$tmp/hollow/watchdeck"
chmod 0755 "$tmp/hollow/watchdeck"
release "$tmp/hollow"
check "$tmp/hollow"
[ "$rc" -eq 1 ] || { cat "$tmp/out"; fail "a hollow release: exit $rc, want 1"; }
for want in 'setup wrote the hooks' 'demo: the sandbox refused the network' 'doctor --prove: every proof passed' \
	'report: found the made-up session' 'report --share: counts' 'uninstall: the program is gone'; do
	grep -q "^FAIL  $want" "$tmp/out" || { cat "$tmp/out"; fail "not caught: $want"; }
done
echo "ok: exit 0 alone is not a pass"

[ "$(left)" = "$before" ] || fail "left a throwaway home in /var/tmp"
echo "ok: nothing left behind"
echo "PASS"

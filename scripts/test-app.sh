#!/bin/sh
# Tests the macOS app (desktop/macos) on a Mac: builds it, then runs its
# tests against a real dashboard in a fixture home, then starts the built app
# itself on that home. The developer's own home, settings and dashboard are
# never touched: HOME and the XDG dirs all point into a temp dir.
#
# Usage: test-app.sh [OUTDIR]
#
# OUTDIR (default: a temp dir, removed) keeps the app, its archive and the
# pictures. It needs a desktop session, Go, python3 and the Swift compiler.
set -eu

fail() { echo "FAIL: $*" >&2; exit 1; }
root="$(cd "$(dirname "$0")/.." && pwd)"
[ "$(uname -s)" = Darwin ] || fail "needs macOS"
tmp="$(mktemp -d /var/tmp/watchdeck-app-test.XXXXXX)"
out="${1:-$tmp/out}"
mkdir -p "$out"
out="$(cd "$out" && pwd)"
app_pid=""
bin=""
cleanup() {
	[ -z "$app_pid" ] || kill "$app_pid" 2>/dev/null || true
	[ -z "$bin" ] || "$bin" ui --stop >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

sh "$root/scripts/build-app.sh" --version 9.9.9 --out "$out" --test
(cd "$root" && go build -o "$tmp/watchdeck" ./cmd/watchdeck)
bash "$root/scripts/fixture-home.sh" "$tmp/fx" --many 40 --live 2 --installed >/dev/null

export HOME="$tmp/fx/home"
export XDG_CONFIG_HOME="$HOME/.config" XDG_STATE_HOME="$HOME/.local/state" XDG_CACHE_HOME="$HOME/.cache" CLAUDE_CONFIG_DIR="$HOME/.claude"
unset WATCHDECK_ACTIVITY WATCHDECK_LIFECYCLE || true
mkdir -p "$HOME/.local/share/watchdeck/bin"
bin="$HOME/.local/share/watchdeck/bin/watchdeck"
cp "$tmp/watchdeck" "$bin"

"$out/app-tests" "$out" || fail "app tests"
rm -f "$out/app-tests"

# The built app itself, unpacked from the archive a person gets.
mkdir "$tmp/x"
tar -xzf "$out/watchdeck-app_9.9.9_darwin_universal.tar.gz" -C "$tmp/x"
app="$tmp/x/Watchdeck.app"
codesign --verify --strict "$app" || fail "the signature does not survive the archive"
[ "$(lipo -archs "$app/Contents/MacOS/Watchdeck")" = "x86_64 arm64" ] || fail "not universal: $(lipo -archs "$app/Contents/MacOS/Watchdeck")"
[ "$(plutil -extract CFBundleShortVersionString raw "$app/Contents/Info.plist")" = 9.9.9 ] || fail "wrong version in Info.plist"
# Through LaunchServices, as a double click does, so Gatekeeper is asked too.
open -n --stderr "$tmp/app.err" --env HOME="$HOME" --env XDG_CONFIG_HOME="$XDG_CONFIG_HOME" --env XDG_STATE_HOME="$XDG_STATE_HOME" \
	--env XDG_CACHE_HOME="$XDG_CACHE_HOME" --env CLAUDE_CONFIG_DIR="$CLAUDE_CONFIG_DIR" "$app" || fail "macOS did not open the app"
n=0
until "$bin" ui --counts | grep -q '"running":true'; do
	n=$((n + 1))
	[ "$n" -lt 40 ] || { cat "$tmp/app.err"; fail "the app did not start the dashboard"; }
	sleep 0.5
done
sleep 8
app_pid="$(pgrep -f "$app/Contents/MacOS/Watchdeck" | head -n 1)" # macOS may spell /var as /private/var
[ -n "$app_pid" ] && kill -0 "$app_pid" 2>/dev/null || { cat "$tmp/app.err"; fail "the app is not running"; }
if grep -q '#t=' "$tmp/app.err"; then fail "the app wrote the launch link to stderr"; fi
screencapture -x "$out/screen.png" || echo "note: no screen picture"
# TEMPORARY: the pictures, small, in the log
for p in window screen; do echo "PIC $p"; sips -s format jpeg -s formatOptions 45 -Z 1100 "$out/$p.png" --out "$tmp/$p.jpg" >/dev/null; base64 -b 180 -i "$tmp/$p.jpg" | sed 's/^/PICDATA /'; done
echo "app: $(du -sk "$app" | cut -f1) KB on disk, $(ps -o rss= -p "$app_pid" | tr -d ' ') KB resident with the window open"
echo "ok: the built app runs"
echo PASS

#!/bin/sh
# Builds Watchdeck.app, the macOS menu bar app (desktop/macos), with the
# Swift compiler that comes with Xcode or its command line tools. No package
# manager and no dependency.
#
# Usage: build-app.sh [--version X.Y.Z] [--out DIR] [--test]
#
#   --version  the version in the app's Info.plist (default: 0.0.0)
#   --out      where the results go (default: dist-app)
#   --test     also build DIR/app-tests, which scripts/test-app.sh runs
#
# Writes DIR/Watchdeck.app and DIR/watchdeck-app_<version>_darwin_universal.tar.gz.
#
# The app is for Apple silicon and Intel, macOS 13 and later. Its signature
# is ad hoc: it needs no Apple developer account, and it is not notarized, so
# a copy downloaded with a browser is blocked until the person allows it
# (docs/GUIDE.md, "The Mac app"). One that scripts/install.sh --app puts in
# place opens without a warning.
set -eu

die() { echo "build-app.sh: $*" >&2; exit 1; }

root="$(cd "$(dirname "$0")/.." && pwd)"
version=0.0.0
out="$root/dist-app"
tests=""
while [ $# -gt 0 ]; do
	case "$1" in
	--version) [ $# -ge 2 ] || die "--version needs a value"; version="$2"; shift 2 ;;
	--out) [ $# -ge 2 ] || die "--out needs a value"; out="$2"; shift 2 ;;
	--test) tests=1; shift ;;
	*) die "unknown argument: $1" ;;
	esac
done
printf '%s\n' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' || die "version must look like 0.1.0, got: $version"
[ "$(uname -s)" = Darwin ] || die "needs macOS"
command -v swiftc >/dev/null 2>&1 || die "needs the Swift compiler: xcode-select --install"

src="$root/desktop/macos"
mkdir -p "$out"
out="$(cd "$out" && pwd)"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/watchdeck-app.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT

app="$tmp/Watchdeck.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
for arch in arm64 x86_64; do
	swiftc -O -swift-version 5 -warnings-as-errors -target "$arch-apple-macos13.0" \
		-module-name Watchdeck -o "$tmp/$arch" "$src/App.swift" "$src/main.swift"
done
lipo -create -output "$app/Contents/MacOS/Watchdeck" "$tmp/arm64" "$tmp/x86_64"
strip -x "$app/Contents/MacOS/Watchdeck"
sed "s/{{VERSION}}/$version/g" "$src/Info.plist.in" >"$app/Contents/Info.plist"
plutil -lint -s "$app/Contents/Info.plist"
cp "$root/LICENSE" "$root/NOTICE" "$app/Contents/Resources/"

# The plugin's icon at the sizes macOS asks for.
set="$tmp/AppIcon.iconset"
mkdir "$set"
for px in 16 32 128 256 512; do
	sips -z $px $px "$root/plugin/.claude-plugin/icon.png" --out "$set/icon_${px}x${px}.png" >/dev/null
	sips -z $((px * 2)) $((px * 2)) "$root/plugin/.claude-plugin/icon.png" --out "$set/icon_${px}x${px}@2x.png" >/dev/null
done
iconutil -c icns -o "$app/Contents/Resources/AppIcon.icns" "$set"

codesign --force --sign - --options runtime "$app"
codesign --verify --strict "$app"

rm -rf "$out/Watchdeck.app"
ditto "$app" "$out/Watchdeck.app"
archive="watchdeck-app_${version}_darwin_universal.tar.gz"
# COPYFILE_DISABLE: no ._ files in the archive.
COPYFILE_DISABLE=1 tar -czf "$out/$archive" -C "$tmp" Watchdeck.app
echo "built $out/Watchdeck.app"
echo "built $out/$archive"

if [ -n "$tests" ]; then
	swiftc -swift-version 5 -module-name WatchdeckTests -o "$out/app-tests" "$src/App.swift" "$src/tests/main.swift"
	echo "built $out/app-tests"
fi

#!/bin/bash
# The README's picture of `watchdeck report`, from a fixture home. Developer
# tool, never CI; never reads the real ~/.claude.
#
#   scripts/report-image.sh [--now T] [OUT]   (default docs/images/report.png)
#
# Builds the binary, builds a fixture home (400 synthetic sessions, seed 7),
# runs the report there and renders its output with Playwright (scripts/walk's
# install). The closing lines, from the blank line after "nothing was sent or
# saved.", are cut, so the picture does not change with them. Exit 2 when the
# environment is not wholly the fixture's (scripts/fixture-env-check.sh; the
# report never runs then), 1 when the text names a path of this machine.
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
out="$repo/docs/images/report.png"
while [ $# -gt 0 ]; do
  case "$1" in
    -h|--help) sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    --now) now=${2:?--now needs a time}; shift 2 ;;
    -*) echo "report-image: unknown option $1" >&2; exit 2 ;;
    *) out=$1; shift ;;
  esac
done
case "$out" in /*) ;; *) out="$PWD/$out" ;; esac
cd "$repo"
if [ ! -d scripts/walk/node_modules/playwright ]; then
  echo "report-image: run 'npm install --no-audit --no-fund && npx playwright install chromium' in scripts/walk first" >&2
  exit 2
fi

tmp=$(mktemp -d /var/tmp/watchdeck-fixture-report-XXXXXX)
trap 'rm -rf "$tmp"' EXIT
go build -o "$tmp/watchdeck" ./cmd/watchdeck
scripts/fixture-home.sh "$tmp/fixture" --many 400 --seed 7 --now "$now" --env "$tmp/env.sh"
(
  set -e
  . "$tmp/env.sh"
  "$repo/scripts/fixture-env-check.sh" "$tmp/fixture" || exit 2
  "$tmp/watchdeck" report --now "$now" >"$tmp/full.txt"
)
grep -q 'nothing was sent or saved' "$tmp/full.txt" || { echo "report-image: the report did not finish" >&2; exit 1; }
sed '/nothing was sent or saved/q' "$tmp/full.txt" >"$tmp/report.txt"
if grep -qF -e "$HOME" -e "$repo" -e "$tmp" -e "$(id -un)" "$tmp/report.txt"; then
  echo "report-image: the report names a path or the user of this machine; no picture made" >&2
  exit 1
fi
mkdir -p "$(dirname "$out")"
node scripts/demo/report.mjs --in "$tmp/report.txt" --out "$out"
cat "$tmp/report.txt"
echo "report-image: $out, $(wc -c <"$out" | tr -d ' ') bytes (now $now)"

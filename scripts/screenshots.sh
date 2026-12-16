#!/bin/bash
# The README screenshots, from a fixture home. Developer tool, never on
# push; never touches the real ~/.claude, config or state dirs.
#
#   scripts/screenshots.sh [--only NAME]... [OUTDIR]
#
# Runs scripts/walk.sh once on a fixture home built with
# --many 400 --live 3 --installed --seed 7 --now <this run's UTC second>,
# takes the shots below into OUTDIR (default: a new dir under /var/tmp),
# copies them into docs/images, prints each size, and exits 1 if any PNG is
# over 400 KB. Nothing is resized or quantized. The --now value is printed
# first; docs/images/README.md records it. --only NAME (repeatable) takes
# and copies only the named shots, so adding one image does not retake the
# others; an unknown name exits 2. Every --only goes before OUTDIR: a word
# after OUTDIR, or an unknown option, exits 2 before anything is taken.
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
only=()
while [ $# -gt 0 ]; do
  case "$1" in
    --only) [ $# -ge 2 ] && [ -n "$2" ] || { echo "screenshots: --only needs a name" >&2; exit 2; }; only+=("$2"); shift 2 ;;
    -*) echo "screenshots: unknown option $1 (usage: screenshots.sh [--only NAME]... [OUTDIR])" >&2; exit 2 ;;
    *) break ;;
  esac
done
dir=${1:-}
if [ $# -gt 1 ]; then
  shift
  echo "screenshots: unexpected words after OUTDIR: $* (every --only goes before OUTDIR)" >&2
  exit 2
fi
limit=409600
# Each image and the shot that takes it, in order.
shots=(
  'sessions-live=#/sessions'
  'sessions-cost=#/sessions#cost-column'
  'needs-resolve=#/#confirm-open'
  'session-map=#/sessions/<C>/timeline#fit'
  'rules=#/rules'
  'rules-try=#/rules#try-open'
  'home-leak=#/#leak-row'
  'home-dark=#/@dark'
  'rules-budget=#/rules#rules-budget'
  'home-budget=#/#home-budget'
)
names=()
args=()
for s in "${shots[@]}"; do
  n=${s%%=*}
  if [ ${#only[@]} -gt 0 ]; then
    keep=0
    for o in "${only[@]}"; do [ "$o" = "$n" ] && keep=1; done
    [ "$keep" = 1 ] || continue
  fi
  names+=("$n")
  args+=(--shot "$s")
done
for o in ${only[@]+"${only[@]}"}; do
  found=0
  for n in ${names[@]+"${names[@]}"}; do [ "$o" = "$n" ] && found=1; done
  [ "$found" = 1 ] || { echo "screenshots: no shot named $o" >&2; exit 2; }
done

out=${dir:-$(mktemp -d /var/tmp/watchdeck-shots-XXXXXX)}
mkdir -p "$out"
out=$(cd "$out" && pwd)
now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
echo "screenshots: --now $now, into $out"
"$repo/scripts/walk.sh" --many 400 --live 3 --installed --seed 7 --now "$now" \
  --screenshots "$out" "${args[@]}"

fail=0
for n in "${names[@]}"; do
  f="$out/$n.png"
  [ -s "$f" ] || { echo "screenshots: $n.png missing" >&2; fail=1; continue; }
  cp "$f" "$repo/docs/images/$n.png"
  size=$(wc -c < "$f" | tr -d ' ')
  mark=ok
  if [ "$size" -gt "$limit" ]; then mark="OVER 400 KB"; fail=1; fi
  printf '%-18s %8d bytes  %s\n' "$n.png" "$size" "$mark"
done
[ "$fail" = 0 ] && echo "screenshots: PASS (${#names[@]}, copied to docs/images)" || echo "screenshots: FAIL" >&2
exit $fail

#!/bin/sh
# Builds the npm packages for a published release, from files that passed
# scripts/verify-release.sh in the same run. Publishes nothing: that is
# scripts/npm-publish.sh, on the directory this leaves.
#
# Usage: npm-release.sh <tag> --out DIR [--from DIR]
#
#   --out    a new or empty directory; gets one directory per package
#   --from   read the release files from a local directory instead of
#            downloading them (tests)
#
# The signed checksums.txt covers the archives, verify-release.sh checks both,
# and packaging/npm/build.mjs takes each binary out of the checked archive, so
# the npm packages hold the release's own bytes.
#
# Needs what verify-release.sh needs (gh signed in, cosign 3.x) and Node.
# The whole script is inside main(), called on the last line.

REPO="Panda-Taps-LLC/watchdeck"

die() { echo "npm-release.sh: $*" >&2; exit 1; }

main() {
	set -eu
	root="$(cd "$(dirname "$0")/.." && pwd)"
	tag=""
	out=""
	from=""
	while [ $# -gt 0 ]; do
		case "$1" in
		--out) [ $# -ge 2 ] || die "--out needs a value"; out="$2"; shift 2 ;;
		--from) [ $# -ge 2 ] || die "--from needs a value"; from="$2"; shift 2 ;;
		-*) die "unknown argument: $1" ;;
		*) [ -z "$tag" ] || die "one tag only, got: $tag and $1"; tag="$1"; shift ;;
		esac
	done
	[ -n "$tag" ] && [ -n "$out" ] || die "usage: npm-release.sh <tag> --out DIR [--from DIR]"
	printf '%s\n' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' || die "tag must look like v0.1.0, got: $tag"
	command -v node >/dev/null 2>&1 || die "need Node.js"

	tmp="$(mktemp -d "${TMPDIR:-/tmp}/watchdeck-npm.XXXXXX")"
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 130' INT TERM
	if [ -z "$from" ]; then
		draft="$(gh release view "$tag" --repo "$REPO" --json isDraft --jq .isDraft </dev/null)" || die "no release $tag in $REPO"
		[ "$draft" = "false" ] || die "$tag is a draft; publish the release first"
		gh release download "$tag" --repo "$REPO" --dir "$tmp" </dev/null || die "could not download $tag"
		from="$tmp"
	fi
	sh "$root/scripts/verify-release.sh" "$tag" --from "$from"
	node "$root/packaging/npm/build.mjs" "${tag#v}" "$from" "$out"
	echo "Packages for $tag are in $out. Next: sh scripts/npm-publish.sh $out"
}

main "$@"

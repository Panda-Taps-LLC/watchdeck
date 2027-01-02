#!/bin/sh
# Publishes the packages scripts/npm-release.sh built. An npm version can
# never be replaced, so without --publish this is a dry run.
#
# Usage: npm-publish.sh DIR [--publish]
#
# The platform packages go first and the launcher last, so that `npx
# watchdeck` never finds a launcher whose binary is missing. A package whose
# version is already on npm is skipped, so a run that stopped half way can be
# repeated. A pre-release gets the dist-tag `next`, not `latest`.

die() { echo "npm-publish.sh: $*" >&2; exit 1; }

main() {
	set -eu
	dir=""
	publish=""
	while [ $# -gt 0 ]; do
		case "$1" in
		--publish) publish=1; shift ;;
		-*) die "unknown argument: $1" ;;
		*) [ -z "$dir" ] || die "one directory only"; dir="$1"; shift ;;
		esac
	done
	[ -n "$dir" ] || die "usage: npm-publish.sh DIR [--publish]"
	[ -f "$dir/watchdeck/package.json" ] || die "$dir does not hold packages built by scripts/npm-release.sh"
	dir="$(cd "$dir" && pwd)"

	for p in "$dir"/watchdeck-*/ "$dir/watchdeck/"; do
		name="$(node -p 'require(process.argv[1]).name' "${p}package.json")"
		version="$(node -p 'require(process.argv[1]).version' "${p}package.json")"
		case "$version" in *-*) disttag=next ;; *) disttag=latest ;; esac
		if err="$(npm view "$name@$version" version 2>&1)"; then
			# npm prints nothing when the package exists without this version
			if [ -n "$err" ]; then
				echo "skip: $name@$version is already on npm"
				continue
			fi
		else
			case "$err" in *E404*) ;; *) die "could not ask npm about $name: $err" ;; esac
		fi
		if [ -z "$publish" ]; then
			(cd "$p" && npm publish --dry-run --access public --tag "$disttag") || die "dry run failed for $name"
			continue
		fi
		(cd "$p" && npm publish --access public --tag "$disttag") || die "$name was not published; fix it and run this again"
		echo "published $name@$version"
	done
	[ -n "$publish" ] || echo "Dry run only. To publish: sh scripts/npm-publish.sh $dir --publish"
}

main "$@"

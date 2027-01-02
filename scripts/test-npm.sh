#!/bin/sh
# Tests the npm packages end to end: builds watchdeck, fakes a release, makes
# the packages with scripts/npm-release.sh, serves them from a registry on
# 127.0.0.1 and runs them with the real npx. gh and cosign are stubs; nothing
# reaches npm, GitHub or the real home. Needs Go and Node 18 or later.
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/wd-npm-test.XXXXXX")"
tmp="$(cd "$tmp" && pwd -P)"
servers=""
trap '[ -z "$servers" ] || kill $servers 2>/dev/null; chmod -R u+w "$tmp" 2>/dev/null; rm -rf "$tmp"' EXIT INT TERM
fail() { echo "FAIL: $*" >&2; exit 1; }
has() { grep -q -- "$1" "$2" || { cat "$2" >&2; fail "$3"; }; }

case "$(uname -s)" in Darwin) os=darwin ;; *) os=linux ;; esac
case "$(uname -m)" in arm64 | aarch64) arch=arm64 cpu=arm64 ;; *) arch=amd64 cpu=x64 ;; esac
ver=9.9.9
sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi | awk '{print $1}'
}

# The fake release: the real binary for this machine, a script that says
# where it came from for the others.
mkdir "$tmp/rel" "$tmp/stage" "$tmp/stubs" "$tmp/tgz"
cp "$root/LICENSE" "$root/NOTICE" "$tmp/stage"
for o in darwin linux; do
	for a in arm64 amd64; do
		rm -f "$tmp/stage/watchdeck"
		if [ "$o-$a" = "$os-$arch" ]; then
			(cd "$root" && go build -ldflags "-X main.version=$ver" -o "$tmp/stage/watchdeck" ./cmd/watchdeck)
			host_sum="$(sha256_of "$tmp/stage/watchdeck")"
		else
			printf '#!/bin/sh\necho "wrong platform: %s"\n' "$o-$a" >"$tmp/stage/watchdeck"
			chmod 0755 "$tmp/stage/watchdeck"
		fi
		f="watchdeck_${ver}_${o}_${a}.tar.gz"
		tar -czf "$tmp/rel/$f" -C "$tmp/stage" watchdeck LICENSE NOTICE
		echo '{}' >"$tmp/rel/$f.sbom.json"
		for x in "$f" "$f.sbom.json"; do echo "$(sha256_of "$tmp/rel/$x")  $x" >>"$tmp/rel/checksums.txt"; done
	done
done
echo '{}' >"$tmp/rel/checksums.txt.sigstore.json"
for t in gh cosign; do
	printf '#!/bin/sh\n[ "$1" = auth ] || [ -z "${STUB_RC:-}" ] || { echo "stub refuses" >&2; exit "$STUB_RC"; }\n' >"$tmp/stubs/$t"
	chmod 0755 "$tmp/stubs/$t"
done

# From here on nothing may see the real home or the developer's npm settings.
for v in $(env | sed -n 's/^\([Nn][Pp][Mm]_[A-Za-z0-9_]*\)=.*/\1/p'); do unset "$v"; done
unset WATCHDECK_VERIFY GH_TOKEN GITHUB_TOKEN NODE_OPTIONS || true
export HOME="$tmp/home" XDG_CONFIG_HOME="$tmp/home/.config" XDG_STATE_HOME="$tmp/home/.local/state" \
	XDG_CACHE_HOME="$tmp/home/.cache" CLAUDE_CONFIG_DIR="$tmp/home/.claude" WATCHDECK_ACTIVITY="$tmp/activity.jsonl" \
	npm_config_cache="$tmp/npm-cache" npm_config_userconfig="$tmp/npmrc" npm_config_update_notifier=false \
	PATH="$tmp/stubs:$PATH"
mkdir -p "$CLAUDE_CONFIG_DIR" "$tmp/work"
stable="$HOME/.local/share/watchdeck/bin/watchdeck"
# The launcher also looks in these fixed places; a real install there would
# change what the cases below see.
for p in /opt/homebrew/bin/watchdeck /usr/local/bin/watchdeck /home/linuxbrew/.linuxbrew/bin/watchdeck; do
	[ ! -e "$p" ] || fail "$p exists; run this where watchdeck is not installed (CI does)"
done

# 1. nothing is built when the signature check fails or an archive was changed
if STUB_RC=1 sh "$root/scripts/npm-release.sh" "v$ver" --from "$tmp/rel" --out "$tmp/no" >"$tmp/o" 2>&1; then fail "built from an unverified release"; fi
has "stub refuses" "$tmp/o" "no reason for the refusal"
[ ! -e "$tmp/no" ] || fail "an unverified release left packages"
cp -R "$tmp/rel" "$tmp/bad"
echo x >>"$tmp/bad/watchdeck_${ver}_linux_arm64.tar.gz"
if sh "$root/scripts/npm-release.sh" "v$ver" --from "$tmp/bad" --out "$tmp/no" >"$tmp/o" 2>&1; then fail "built from a changed archive"; fi
if node "$root/packaging/npm/build.mjs" "$ver" "$tmp/bad" "$tmp/no" >"$tmp/o" 2>&1; then fail "build.mjs took a changed archive"; fi
has "checksum mismatch" "$tmp/o" "build.mjs did not name the mismatch"
echo "ok 1: an unverified or changed release builds nothing"

# 2. a good release: five packages, the binary unchanged, no install scripts
sh "$root/scripts/npm-release.sh" "v$ver" --from "$tmp/rel" --out "$tmp/pkgs" >"$tmp/o" 2>&1 || { cat "$tmp/o"; fail "npm-release.sh failed"; }
[ "$(ls "$tmp/pkgs" | wc -l | tr -d ' ')" = 5 ] || fail "expected five packages"
[ "$(sha256_of "$tmp/pkgs/watchdeck-$os-$cpu/watchdeck")" = "$host_sum" ] || fail "the packaged binary is not the released one"
if grep -l '"scripts"' "$tmp"/pkgs/*/package.json; then fail "a package has scripts"; fi
for p in "$tmp"/pkgs/*/; do (cd "$tmp/tgz" && npm_config_cache="$tmp/pack-cache" npm pack --silent "$p" >/dev/null); done
echo "ok 2: five packages hold the release's binaries"

serve() { # serve <tarball-dir> <port-file> <request-log>
	node "$root/packaging/npm/test-registry.mjs" "$1" "$2" "$3" &
	servers="$servers $!"
	i=0
	while [ ! -s "$2" ]; do i=$((i + 1)); [ "$i" -lt 100 ] || fail "the test registry did not start"; sleep 0.1; done
}
serve "$tmp/tgz" "$tmp/port" "$tmp/requests"
export npm_config_registry="http://127.0.0.1:$(cat "$tmp/port")/"
cd "$tmp/work"
wd() { npx --yes watchdeck "$@"; }

# 3. bare npx prints the report, writes nothing in the home, and fetches only
# this platform's binary
wd >"$tmp/o" 2>&1 || { cat "$tmp/o"; fail "npx watchdeck failed"; }
has "No Claude Code sessions in the last 30 days" "$tmp/o" "bare npx did not run the report"
[ -z "$(find "$HOME" ! -type d)" ] || { find "$HOME" ! -type d; fail "the report wrote to the home"; }
[ "$(grep -c '^GET /-/' "$tmp/requests")" = 2 ] || { cat "$tmp/requests"; fail "expected two tarballs"; }
has "^GET /-/panda-taps-llc-watchdeck-$os-$cpu-$ver.tgz" "$tmp/requests" "the wrong platform's binary was fetched"
wd version >"$tmp/o" 2>&1
has "watchdeck $ver" "$tmp/o" "wrong version"
echo "ok 3: npx watchdeck reports and writes nothing"

# 4. arguments and exit codes pass through; looking installs nothing
rc=0; wd report --days 0 >"$tmp/o" 2>&1 || rc=$?
[ "$rc" = 3 ] || fail "exit code $rc, want 3"
wd setup --help >"$tmp/o" 2>&1 || true
has "usage: watchdeck setup" "$tmp/o" "no setup help"
wd status >"$tmp/o" 2>&1 || true
[ ! -e "$stable" ] || fail "looking installed a copy"
echo "ok 4: exit codes pass through; reports, help and status install nothing"

# 5. the hooks name the copy in the home, which works without npm's cache
settings="$CLAUDE_CONFIG_DIR/settings.json"
PATH="$PATH:$HOME/.local/bin" npx --yes watchdeck enforce install --file "$settings" >"$tmp/o" 2>&1 || { cat "$tmp/o"; fail "enforce install failed"; }
[ "$(sha256_of "$stable")" = "$host_sum" ] || fail "the installed copy differs"
has "$stable" "$settings" "the hooks do not name the installed copy"
if grep -q "_npx\|node_modules" "$settings"; then fail "the hooks name npm's cache"; fi
[ "$(readlink "$HOME/.local/bin/watchdeck")" = "$stable" ] || fail "no link in ~/.local/bin"
mv "$npm_config_cache" "$tmp/cache-gone"
echo '{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls"}}' | "$stable" hook >/dev/null || fail "the hook fails without npm's cache"
mv "$tmp/cache-gone" "$npm_config_cache"
echo "ok 5: hooks survive npm clearing its cache"

# 6. an older copy is replaced, a newer one and a developer's build are kept
fake() { rm -f "$stable"; printf '#!/bin/sh\necho "watchdeck %s"\n' "$1" >"$stable"; chmod 0755 "$stable"; }
for v in 9.9.8 9.10.0 9.9.9-rc1 dev; do
	fake "$v"
	wd paths >/dev/null 2>&1 || true
	has "$v" "$stable" "looking replaced $v"
	wd rules >/dev/null 2>&1 || true
	case "$v" in
	9.9.8 | 9.9.9-rc1) [ "$(sha256_of "$stable")" = "$host_sum" ] || fail "$v was not replaced" ;;
	*) has "$v" "$stable" "$v was replaced" ;;
	esac
done
echo "ok 6: only an older release is replaced"

# 7. bare npx runs the installed copy once there is one
fake 9.10.0
wd >"$tmp/o" 2>&1
has "^watchdeck 9.10.0$" "$tmp/o" "bare npx did not run the installed copy"
echo "ok 7: once installed, bare npx opens what is installed"

# 8. uninstall takes the copy and the link away
fake dev
rm "$stable"
wd enforce install --file "$settings" >/dev/null 2>&1
wd uninstall --yes >"$tmp/o" 2>&1 || { cat "$tmp/o"; fail "uninstall failed"; }
[ ! -e "$stable" ] && [ ! -L "$HOME/.local/bin/watchdeck" ] || { cat "$tmp/o"; fail "uninstall left the binary or the link"; }
echo "ok 8: npx watchdeck uninstall removes the copy"

# 9. a missing binary package and an unsupported platform are explained
npm install --silent --omit=optional --prefix "$tmp/omit" watchdeck >/dev/null 2>&1
if "$tmp/omit/node_modules/.bin/watchdeck" version >"$tmp/o" 2>&1; then fail "ran without a binary"; fi
has "npm did not install @panda-taps-llc/watchdeck-$os-$cpu" "$tmp/o" "no explanation for the missing package"
echo 'Object.defineProperty(process, "platform", { value: "sunos" });' >"$tmp/sunos.js"
if node -r "$tmp/sunos.js" "$tmp/omit/node_modules/watchdeck/bin/watchdeck.js" version >"$tmp/o" 2>&1; then fail "ran on sunos"; fi
has "no build for sunos-$cpu (only darwin-arm64, darwin-x64, linux-arm64, linux-x64)" "$tmp/o" "no list of platforms"
echo "ok 9: missing and unsupported binaries are explained"

# 10. npm-publish.sh without --publish sends nothing; versions already on the
# registry are skipped. The first run asks a registry with no packages.
mkdir "$tmp/none"
serve "$tmp/none" "$tmp/port2" "$tmp/requests2"
npm_config_registry="http://127.0.0.1:$(cat "$tmp/port2")/" sh "$root/scripts/npm-publish.sh" "$tmp/pkgs" >"$tmp/o" 2>&1 || { cat "$tmp/o"; fail "the dry run failed"; }
has "Dry run only" "$tmp/o" "no dry run line"
if grep '^skip: ' "$tmp/o"; then fail "the dry run skipped an unpublished version"; fi
: >"$tmp/requests"
sh "$root/scripts/npm-publish.sh" "$tmp/pkgs" --publish >"$tmp/o" 2>&1 || { cat "$tmp/o"; fail "the repeat run failed"; }
[ "$(grep -c '^skip: ' "$tmp/o")" = 5 ] || { cat "$tmp/o"; fail "expected five skips"; }
[ "$(tail -n 1 "$tmp/o")" = "skip: watchdeck@$ver is already on npm" ] || fail "the launcher is not last"
if grep -v '^GET' "$tmp/requests" "$tmp/requests2"; then fail "something was sent to a registry"; fi
echo "ok 10: publishing is a dry run by default and can be repeated"

echo PASS
